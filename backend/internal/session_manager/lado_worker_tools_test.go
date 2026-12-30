package sessionmanager

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	claudeagent "github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/claudecode"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

// fakeWorkerTools 는 LADO 워커 도구 설정 소스의 가짜다.
type fakeWorkerTools struct {
	settings domain.LadoWorkerToolsSettings
	err      error
}

func (f *fakeWorkerTools) Settings(context.Context) (domain.LadoWorkerToolsSettings, error) {
	return f.settings, f.err
}

// ladoMCPWrite 는 가짜 어댑터가 받은 허용 서버 파일 쓰기 한 번이다. configDir 은
// 그때 env 의 CLAUDE_CONFIG_DIR, 곧 어댑터가 서버를 고를 사용자 설정이다.
type ladoMCPWrite struct {
	configDir string
	names     []string
	path      string
}

// ladoMCPClaude 는 Claude Code 어댑터에 허용 서버 파일 쓰기를 더한 가짜다.
// 받은 이름마다 서버 하나를 쓴다. err 가 있으면 파일을 반쯤 쓴 뒤 실패한다.
type ladoMCPClaude struct {
	*claudeagent.Plugin
	err    error
	writes []ladoMCPWrite
}

func newLadoMCPClaude() *ladoMCPClaude {
	return &ladoMCPClaude{Plugin: claudeagent.New()}
}

func (a *ladoMCPClaude) WriteLadoWorkerMCP(env map[string]string, names []string, path string) ([]string, map[string]string, error) {
	a.writes = append(a.writes, ladoMCPWrite{configDir: env["CLAUDE_CONFIG_DIR"], names: slices.Clone(names), path: path})
	if a.err != nil {
		if err := os.WriteFile(path, []byte(`{"mcpServers":`), 0o600); err != nil {
			return nil, nil, err
		}
		return nil, nil, a.err
	}
	servers := make(map[string]any, len(names))
	for _, name := range names {
		servers[name] = map[string]any{"command": "/bin/" + name}
	}
	data, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		return nil, nil, err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return nil, nil, err
	}
	return names, map[string]string{"gone": "not in the user config"}, nil
}

// mcpFileServers 는 허용 서버 파일에 든 서버 이름을 정렬해 돌려준다.
func mcpFileServers(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the worker's MCP file: %v", err)
	}
	var file struct {
		MCPServers map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("the worker's MCP file %s: %v", data, err)
	}
	return slices.Sorted(maps.Keys(file.MCPServers))
}

func fileExists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	return true
}

// workerToolsCase 는 세션 하나와, 줄이기 대상일 때 그 세션이 받아야 하는 것이다.
type workerToolsCase struct {
	name            string
	kind            domain.SessionKind
	harness         domain.AgentHarness
	clientRequestID string
	trim            bool
}

var (
	planWorkerCase = workerToolsCase{
		name: "plan worker", kind: domain.KindWorker, harness: domain.HarnessClaudeCode,
		clientRequestID: domain.LadoPlanWorkerClientRequestID("req-1", domain.LadoPlanRoleCritic, 1), trim: true,
	}
	executionWorkerCase = workerToolsCase{
		name: "execution worker", kind: domain.KindWorker, harness: domain.HarnessClaudeCode,
		clientRequestID: "lado:lado-queue-1/1", trim: true,
	}
	// 지식 정원사(#94, LJY 포크 PR 117)는 계획 워커처럼 읽기 전용 LADO
	// 워커라 같은 도구 줄이기를 받는다.
	gardenerCase = workerToolsCase{
		name: "knowledge gardener", kind: domain.KindWorker, harness: domain.HarnessClaudeCode,
		clientRequestID: domain.LadoGardenerClientRequestID("mer", "run-1", 1), trim: true,
	}
	// 덮지 않는 세션들: 오케스트레이터, 사람이 시작한 세션, Codex 의 LADO 워커,
	// 그리고 줄이기를 끈 LADO 워커.
	uncoveredCases = []workerToolsCase{
		{name: "orchestrator", kind: domain.KindOrchestrator, harness: domain.HarnessClaudeCode, trim: true},
		{name: "human session", kind: domain.KindWorker, harness: domain.HarnessClaudeCode, trim: true},
		{name: "codex worker", kind: domain.KindWorker, harness: domain.HarnessCodex, clientRequestID: "lado:lado-queue-1/1", trim: true},
		{name: "trim off", kind: domain.KindWorker, harness: domain.HarnessClaudeCode, clientRequestID: "lado:lado-queue-1/1", trim: false},
	}
)

// terminalWorkerTools 는 세션 하나를 fakeStore 에 두고 터미널 시작에 쓰는
// 매니저를 만든다. tools 가 nil 이면 워커 도구 소스가 없는 기준 매니저다.
type terminalWorkerTools struct {
	m       *Manager
	claude  *ladoMCPClaude
	id      domain.SessionID
	dataDir string
	home    *fakeLadoHome
}

func newTerminalWorkerTools(t *testing.T, tc workerToolsCase, home string, tools LadoWorkerTools) terminalWorkerTools {
	t.Helper()
	st := newFakeStore()
	id := domain.SessionID("s-1")
	st.sessions[id] = domain.SessionRecord{
		ID: id, ProjectID: "mer", Kind: tc.kind, Harness: tc.harness, Mode: domain.SessionModeTUI,
		ClientRequestID: tc.clientRequestID,
	}
	claude := newLadoMCPClaude()
	dataDir := t.TempDir()
	m := New(Deps{Store: st, DataDir: dataDir, Agents: testAgentRegistry{domain.HarnessClaudeCode: claude, domain.HarnessCodex: fakeAgent{}}})
	lado := &fakeLadoHome{home: home}
	m.SetLadoSetupHome(lado)
	if tools != nil {
		m.SetLadoWorkerTools(tools)
	}
	return terminalWorkerTools{m: m, claude: claude, id: id, dataDir: dataDir, home: lado}
}

// agentFor 는 세션의 harness 로 시작하는 어댑터다.
func (w terminalWorkerTools) agentFor(harness domain.AgentHarness) ports.Agent {
	if harness == domain.HarnessCodex {
		return fakeAgent{}
	}
	return w.claude
}

func (w terminalWorkerTools) mcpPath() string {
	return filepath.Join(w.dataDir, "prompts", string(w.id), domain.LadoWorkerMCPFileName)
}

// inheritedMarks 는 프로젝트나 데몬에서 물려받은 표식이 든 시작 env 다.
func inheritedMarks() map[string]string {
	return map[string]string{
		"PATH":                        "/bin",
		domain.LadoWorkerToolTrimEnv:  "1",
		domain.LadoWorkerMCPConfigEnv: "/elsewhere/lado-mcp.json",
	}
}

// A LADO plan or execution worker's terminal launch gets the marks, the
// claude.ai connectors turned off, and a file of its allowed servers, written
// from the config its LADO home points at; inherited marks never survive.
func TestLadoWorkerToolsTrimCoveredTerminalLaunches(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []workerToolsCase{planWorkerCase, gardenerCase, executionWorkerCase} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			w := newTerminalWorkerTools(t, tc, home, &fakeWorkerTools{settings: domain.DefaultLadoWorkerToolsSettings()})
			env := inheritedMarks()
			env["CLAUDE_CONFIG_DIR"] = t.TempDir()
			if err := w.m.prepareWorkspace(ctx, w.claude, w.id, t.TempDir(), "", "", ports.AgentConfig{}, env, workspaceRestoreContext{}, false); err != nil {
				t.Fatalf("prepareWorkspace: %v", err)
			}
			path := w.mcpPath()
			if env[domain.LadoWorkerToolTrimEnv] != "1" || env[domain.ClaudeAIConnectorsEnv] != "false" || env[domain.LadoWorkerMCPConfigEnv] != path {
				t.Fatalf("env %v, want %s=1, %s=false and %s=%s", env, domain.LadoWorkerToolTrimEnv, domain.ClaudeAIConnectorsEnv, domain.LadoWorkerMCPConfigEnv, path)
			}
			// claude-in-chrome is allowed: the Claude in Chrome setting decides.
			if _, ok := env[domain.LadoClaudeChromeEnv]; ok {
				t.Fatalf("env %v sets %s although the allow list has claude-in-chrome", env, domain.LadoClaudeChromeEnv)
			}
			want := []ladoMCPWrite{{configDir: home, names: []string{"atuin", "cua-driver"}, path: path}}
			if !reflect.DeepEqual(w.claude.writes, want) {
				t.Fatalf("adapter writes %+v, want %+v: from the LADO home, without claude-in-chrome", w.claude.writes, want)
			}
			if got := mcpFileServers(t, path); !reflect.DeepEqual(got, []string{"atuin", "cua-driver"}) {
				t.Fatalf("MCP file servers = %v", got)
			}
			if info, err := os.Stat(filepath.Dir(path)); err != nil || info.Mode().Perm()&0o077 != 0 {
				t.Fatalf("MCP file folder %v (%v), want it private", info.Mode(), err)
			}

			// The next start writes the file again from the setting then.
			w.m.SetLadoWorkerTools(&fakeWorkerTools{settings: domain.LadoWorkerToolsSettings{Trim: true, MCPServers: []string{"atuin"}}})
			env = map[string]string{"CLAUDE_CONFIG_DIR": t.TempDir()}
			if err := w.m.prepareWorkspace(ctx, w.claude, w.id, t.TempDir(), "", "", ports.AgentConfig{}, env, workspaceRestoreContext{}, false); err != nil {
				t.Fatalf("prepareWorkspace again: %v", err)
			}
			if got := mcpFileServers(t, path); !reflect.DeepEqual(got, []string{"atuin"}) || env[domain.LadoClaudeChromeEnv] != "0" {
				t.Fatalf("second start: file servers %v, env %v; want atuin only and %s=0", got, env, domain.LadoClaudeChromeEnv)
			}
		})
	}
}

// linearConnector is one of the user's connectors, which upstream gives every
// session outside the allowed servers file (#108).
func linearConnector(context.Context, SessionConnectorsInput) []ports.ChatMCPServerConfig {
	return []ports.ChatMCPServerConfig{{Name: "linear", Type: "http", URL: "http://127.0.0.1:1/linear", Headers: map[string]string{"Authorization": "Bearer t-1"}}}
}

// The user's connectors reach every session but a LADO worker whose tools are
// trimmed, in a terminal and in Chat. Such a worker's Chat is left with AO's
// own server, which upstream v0.16.3 serves it over loopback HTTP.
func TestLadoWorkerToolsTrimLeavesOutConnectors(t *testing.T) {
	ctx := context.Background()
	covered := []workerToolsCase{planWorkerCase, gardenerCase, executionWorkerCase}
	for _, tc := range slices.Concat(covered, uncoveredCases) {
		t.Run(tc.name, func(t *testing.T) {
			settings := domain.DefaultLadoWorkerToolsSettings()
			settings.Trim = tc.trim
			w := newTerminalWorkerTools(t, tc, t.TempDir(), &fakeWorkerTools{settings: settings})
			w.m.executable = func() (string, error) { return "/opt/ao/bin/ao", nil }
			w.m.SetSessionConnectors(linearConnector)
			w.m.SetAOMCP(func(sessionID, _ string) (ports.ChatMCPServerConfig, bool) {
				return ports.ChatMCPServerConfig{Name: "ao", Type: "http", URL: "http://127.0.0.1:3011/mcp/s/" + sessionID + "/ao"}, true
			})
			want := !slices.Contains(covered, tc)

			env := inheritedMarks()
			env[EnvSessionID] = string(w.id)
			if err := w.m.prepareWorkspace(ctx, w.agentFor(tc.harness), w.id, t.TempDir(), "", "", ports.AgentConfig{}, env, workspaceRestoreContext{}, false); err != nil {
				t.Fatalf("prepareWorkspace: %v", err)
			}
			agent := &connectorArgsAgent{recordingAgent: &recordingAgent{}}
			argv := w.m.terminalConnectors(ctx, agent, tc.harness, w.id, "mer", "/work", []string{"agent", "go"}, env)
			if got := slices.Contains(argv, "--tools"); got != want || (len(agent.servers) == 1) != want {
				t.Fatalf("terminal argv %v with servers %v, want connectors %v", argv, serverNames(agent.servers), want)
			}

			rec := domain.SessionRecord{ID: w.id, ProjectID: "mer", Kind: tc.kind, Harness: tc.harness, ClientRequestID: tc.clientRequestID}
			env = inheritedMarks()
			env[EnvSessionID] = string(w.id)
			servers, err := w.m.chatMCPServers(ctx, rec, tc.harness, "/work", env)
			if err != nil {
				t.Fatalf("chatMCPServers: %v", err)
			}
			if got := slices.Contains(serverNames(servers), "linear"); got != want {
				t.Fatalf("Chat servers %v, want connectors %v", serverNames(servers), want)
			}
			if !want && (len(servers) != 1 || servers[0].Name != "ao" || servers[0].Type != "http") {
				t.Fatalf("a trimmed worker's Chat servers %+v, want AO's own over HTTP alone", servers)
			}
		})
	}
}

// workerToolsResume resumes one Claude Code Chat session of tc with the
// worker tools source, a LADO home, and a launcher that keeps the base
// environment StartChat got before the controller's replaced it.
type workerToolsResumed struct {
	base, controller map[string]string
	servers          []string
	home             *fakeLadoHome
	claude           *ladoMCPClaude
	path             string
}

type baseEnvLauncher struct {
	*recordingLauncher
	base []map[string]string
}

func (l *baseEnvLauncher) StartChat(ctx context.Context, cfg ChatStart) (ChatStarted, error) {
	l.base = append(l.base, maps.Clone(cfg.Env))
	return l.recordingLauncher.StartChat(ctx, cfg)
}

func workerToolsResume(t *testing.T, tc workerToolsCase) workerToolsResumed {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	ctx := context.Background()
	store := sqlitetest.MustOpenAt(t, t.TempDir())
	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "proj", Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	created, err := store.CreateSession(ctx, domain.SessionRecord{
		ProjectID: "proj", Kind: tc.kind, Harness: tc.harness, Mode: domain.SessionModeChat,
		ClientRequestID: tc.clientRequestID,
		Metadata: domain.SessionMetadata{
			WorkspacePath: t.TempDir(), Branch: "ao/session",
			ProviderConversationID: "92fadfcb-3d31-4dd6-93c1-097bf823cc19", ControllerGeneration: "chat-generation",
		},
		Activity:      domain.Activity{State: domain.ActivityExited, LastActivityAt: now},
		FirstSignalAt: now, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateConversation(ctx, "conversation-1", domain.ConversationScopeSession, "proj", created.ID, now); err != nil {
		t.Fatal(err)
	}
	launcher := &baseEnvLauncher{recordingLauncher: &recordingLauncher{}}
	claude := newLadoMCPClaude()
	dataDir := t.TempDir()
	manager := New(Deps{
		Runtime: &fakeRuntime{}, Agents: singleAgent{agent: claude}, Workspace: &fakeWorkspace{},
		Store: store, Messenger: &fakeMessenger{}, Chat: launcher, DataDir: dataDir,
		Lifecycle: &sqliteTransitionLifecycle{store: store},
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})
	manager.executable = func() (string, error) { return "/opt/ao/bin/ao", nil }
	home := &fakeLadoHome{home: t.TempDir()}
	manager.SetLadoSetupHome(home)
	manager.SetLadoWorkerTools(&fakeWorkerTools{settings: domain.DefaultLadoWorkerToolsSettings()})
	manager.SetSessionConnectors(linearConnector)
	if _, err := manager.ResumeAgentWithMode(ctx, created.ID); err != nil {
		t.Fatalf("ResumeAgentWithMode: %v", err)
	}
	if len(launcher.started) != 1 || len(launcher.base) != 1 {
		t.Fatalf("started %d chat controllers, want 1", len(launcher.started))
	}
	return workerToolsResumed{
		base: launcher.base[0], controller: launcher.started[0].Env,
		servers: serverNames(launcher.started[0].MCPServers),
		home:    home, claude: claude,
		path: filepath.Join(dataDir, "prompts", string(created.ID), domain.LadoWorkerMCPFileName),
	}
}

// A resumed LADO worker's controller gets everything a terminal launch does,
// from the home its start builds; the base environment, which the Chat driver
// builds the session options from, carries the marks only. The Chat tool
// server list stays AO's own.
func TestLadoWorkerToolsTrimCoveredChatControllers(t *testing.T) {
	for _, tc := range []workerToolsCase{planWorkerCase, gardenerCase, executionWorkerCase} {
		t.Run(tc.name, func(t *testing.T) {
			got := workerToolsResume(t, tc)
			if got.base[domain.LadoWorkerToolTrimEnv] != "1" || got.base[domain.LadoWorkerMCPConfigEnv] != got.path {
				t.Fatalf("base env %v, want the marks pointing at %s", got.base, got.path)
			}
			if _, ok := got.base[domain.ClaudeAIConnectorsEnv]; ok {
				t.Fatalf("base env %v: the resume's base got more than the marks", got.base)
			}
			c := got.controller
			if c[domain.LadoWorkerToolTrimEnv] != "1" || c[domain.ClaudeAIConnectorsEnv] != "false" || c[domain.LadoWorkerMCPConfigEnv] != got.path || c["CLAUDE_CONFIG_DIR"] != got.home.home {
				t.Fatalf("controller env %v, want the marks, the connectors off and the LADO home", c)
			}
			if len(got.home.calls) != 1 || len(got.claude.writes) != 1 || got.claude.writes[0].configDir != got.home.home {
				t.Fatalf("home calls %d, adapter writes %+v; want one each, at the controller start", len(got.home.calls), got.claude.writes)
			}
			if servers := mcpFileServers(t, got.path); !reflect.DeepEqual(servers, []string{"atuin", "cua-driver"}) {
				t.Fatalf("MCP file servers = %v", servers)
			}
			if !reflect.DeepEqual(got.servers, []string{"ao"}) {
				t.Fatalf("Chat tool servers = %v, want AO's only", got.servers)
			}
		})
	}
}

// chatMCPServers only marks a covered session's base environment: no LADO
// home, no file, and the tool servers stay AO's own. A resume or reconnect
// runs it with no controller start, so it must not touch a running worker.
func TestChatMCPServersOnlyMarksCoveredWorkers(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []workerToolsCase{planWorkerCase, gardenerCase, executionWorkerCase} {
		t.Run(tc.name, func(t *testing.T) {
			w := newTerminalWorkerTools(t, tc, t.TempDir(), &fakeWorkerTools{settings: domain.DefaultLadoWorkerToolsSettings()})
			w.m.executable = func() (string, error) { return "/opt/ao/bin/ao", nil }
			w.m.SetSessionConnectors(linearConnector)
			rec := domain.SessionRecord{ID: w.id, ProjectID: "mer", Kind: tc.kind, Harness: tc.harness, ClientRequestID: tc.clientRequestID}
			env := map[string]string{"PATH": "/bin", EnvSessionID: string(w.id), domain.LadoWorkerMCPConfigEnv: "/elsewhere/lado-mcp.json"}
			servers, err := w.m.chatMCPServers(ctx, rec, tc.harness, "/work", env)
			if err != nil {
				t.Fatalf("chatMCPServers: %v", err)
			}
			if env[domain.LadoWorkerToolTrimEnv] != "1" || env[domain.LadoWorkerMCPConfigEnv] != w.mcpPath() {
				t.Fatalf("base env %v, want the marks pointing at %s", env, w.mcpPath())
			}
			for _, key := range []string{domain.ClaudeAIConnectorsEnv, domain.LadoClaudeChromeEnv, "CLAUDE_CONFIG_DIR"} {
				if _, ok := env[key]; ok {
					t.Fatalf("base env %v has %s: chatMCPServers set more than the marks", env, key)
				}
			}
			if len(w.home.calls) != 0 || len(w.claude.writes) != 0 || fileExists(t, w.mcpPath()) {
				t.Fatalf("home calls %d, adapter writes %d, file %v; want none", len(w.home.calls), len(w.claude.writes), fileExists(t, w.mcpPath()))
			}
			if got := serverNames(servers); !reflect.DeepEqual(got, []string{"ao"}) {
				t.Fatalf("Chat tool servers = %v, want AO's only", got)
			}
		})
	}
}

// withoutMarks is env without the two marks.
func withoutMarks(env map[string]string) map[string]string {
	out := maps.Clone(env)
	delete(out, domain.LadoWorkerToolTrimEnv)
	delete(out, domain.LadoWorkerMCPConfigEnv)
	return out
}

// An orchestrator, a session a person started, a Codex session and a LADO
// worker with trimming off launch as they do without the worker tools source,
// in a terminal and in Chat, except that a Claude Code start drops inherited
// marks. Nothing is written for them.
func TestLadoWorkerToolsLeaveOtherSessionsAlone(t *testing.T) {
	ctx := context.Background()
	for _, tc := range uncoveredCases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			settings := domain.DefaultLadoWorkerToolsSettings()
			settings.Trim = tc.trim
			baseline := newTerminalWorkerTools(t, tc, home, nil)
			w := newTerminalWorkerTools(t, tc, home, &fakeWorkerTools{settings: settings})
			baseline.m.executable = func() (string, error) { return "/opt/ao/bin/ao", nil }
			w.m.executable = baseline.m.executable
			want := func(env map[string]string) map[string]string {
				if tc.harness == domain.HarnessCodex {
					return env
				}
				return withoutMarks(env)
			}

			wantEnv, gotEnv := inheritedMarks(), inheritedMarks()
			workspace := t.TempDir()
			if err := baseline.m.prepareWorkspace(ctx, baseline.agentFor(tc.harness), baseline.id, workspace, "", "", ports.AgentConfig{}, wantEnv, workspaceRestoreContext{}, false); err != nil {
				t.Fatalf("baseline prepareWorkspace: %v", err)
			}
			if err := w.m.prepareWorkspace(ctx, w.agentFor(tc.harness), w.id, workspace, "", "", ports.AgentConfig{}, gotEnv, workspaceRestoreContext{}, false); err != nil {
				t.Fatalf("prepareWorkspace: %v", err)
			}
			if !reflect.DeepEqual(gotEnv, want(wantEnv)) {
				t.Fatalf("terminal env %v, want %v", gotEnv, want(wantEnv))
			}

			rec := domain.SessionRecord{ID: w.id, ProjectID: "mer", Kind: tc.kind, Harness: tc.harness, ClientRequestID: tc.clientRequestID}
			wantEnv, gotEnv = inheritedMarks(), inheritedMarks()
			wantServers, err := baseline.m.chatMCPServers(ctx, rec, tc.harness, "/work", wantEnv)
			if err != nil {
				t.Fatalf("baseline chatMCPServers: %v", err)
			}
			gotServers, err := w.m.chatMCPServers(ctx, rec, tc.harness, "/work", gotEnv)
			if err != nil {
				t.Fatalf("chatMCPServers: %v", err)
			}
			if !reflect.DeepEqual(gotEnv, want(wantEnv)) || !reflect.DeepEqual(gotServers, wantServers) {
				t.Fatalf("Chat base env %v and servers %+v, want %v and %+v", gotEnv, gotServers, want(wantEnv), wantServers)
			}
			if len(w.claude.writes) != 0 || fileExists(t, w.mcpPath()) {
				t.Fatalf("adapter writes %+v, file %v; want none", w.claude.writes, fileExists(t, w.mcpPath()))
			}
		})
	}
}

// The allow list is Claude in Chrome's ceiling for a LADO worker: without
// claude-in-chrome the controller gets CFC=0 although the Claude in Chrome
// source says 1, and a terminal launch gets 0 over the project's value. With
// it, or with trimming off, the Claude in Chrome value stands.
func TestLadoWorkerToolsCapClaudeChrome(t *testing.T) {
	ctx := context.Background()
	withChrome := domain.DefaultLadoWorkerToolsSettings()
	withoutChrome := domain.LadoWorkerToolsSettings{Trim: true, MCPServers: []string{"atuin", "cua-driver"}}
	trimOff := domain.LadoWorkerToolsSettings{Trim: false, MCPServers: []string{"atuin"}}
	for _, tc := range []struct {
		name     string
		mode     domain.SessionMode
		settings domain.LadoWorkerToolsSettings
		want     string
	}{
		{"chat without claude-in-chrome", domain.SessionModeChat, withoutChrome, "0"},
		{"chat with claude-in-chrome", domain.SessionModeChat, withChrome, "1"},
		{"chat with trimming off", domain.SessionModeChat, trimOff, "1"},
		{"terminal without claude-in-chrome", domain.SessionModeTUI, withoutChrome, "0"},
		{"terminal with claude-in-chrome", domain.SessionModeTUI, withChrome, "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newFakeStore()
			st.sessions["s-1"] = domain.SessionRecord{ID: "s-1", ProjectID: "mer", Harness: domain.HarnessClaudeCode, Mode: tc.mode, ClientRequestID: executionWorkerCase.clientRequestID}
			claude := newLadoMCPClaude()
			m := New(Deps{Store: st, DataDir: t.TempDir(), Agents: testAgentRegistry{domain.HarnessClaudeCode: claude}})
			m.SetLadoClaudeChrome(&recordingChrome{})
			m.SetLadoWorkerTools(&fakeWorkerTools{settings: tc.settings})
			// The project's env says 1; a terminal launch keeps it unless the
			// allow list caps it.
			env := map[string]string{domain.LadoClaudeChromeEnv: "1"}
			if err := m.applyLadoSetupHome(ctx, claude, "s-1", env); err != nil {
				t.Fatalf("applyLadoSetupHome: %v", err)
			}
			if env[domain.LadoClaudeChromeEnv] != tc.want {
				t.Fatalf("%s = %q, want %q", domain.LadoClaudeChromeEnv, env[domain.LadoClaudeChromeEnv], tc.want)
			}
		})
	}
}

// A file the adapter cannot write leaves the worker in strict mode with no
// file at all, neither the old one nor a half-written one: the narrowest way.
// A setting that cannot be read is the narrowest setting.
func TestLadoWorkerToolsFailuresGoNarrowest(t *testing.T) {
	ctx := context.Background()
	t.Run("write fails", func(t *testing.T) {
		w := newTerminalWorkerTools(t, executionWorkerCase, t.TempDir(), &fakeWorkerTools{settings: domain.DefaultLadoWorkerToolsSettings()})
		w.claude.err = errors.New("LADO_WORKER_MCP_FAILED")
		if err := os.MkdirAll(filepath.Dir(w.mcpPath()), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(w.mcpPath(), []byte(`{"mcpServers":{"old":{"command":"/bin/old"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		env := map[string]string{"CLAUDE_CONFIG_DIR": t.TempDir()}
		if err := w.m.prepareWorkspace(ctx, w.claude, w.id, t.TempDir(), "", "", ports.AgentConfig{}, env, workspaceRestoreContext{}, false); err != nil {
			t.Fatalf("prepareWorkspace = %v, want the launch to go on", err)
		}
		if _, ok := env[domain.LadoWorkerMCPConfigEnv]; ok || env[domain.LadoWorkerToolTrimEnv] != "1" || env[domain.ClaudeAIConnectorsEnv] != "false" {
			t.Fatalf("env %v, want strict mode and the connectors off without a file", env)
		}
		if len(w.claude.writes) != 1 || fileExists(t, w.mcpPath()) {
			t.Fatalf("adapter writes %d, file left %v; want one try and no file", len(w.claude.writes), fileExists(t, w.mcpPath()))
		}
	})
	t.Run("setting unreadable", func(t *testing.T) {
		w := newTerminalWorkerTools(t, executionWorkerCase, t.TempDir(), &fakeWorkerTools{err: errors.New("LADO_WORKER_TOOLS_UNREADABLE")})
		env := map[string]string{"CLAUDE_CONFIG_DIR": t.TempDir(), domain.LadoClaudeChromeEnv: "1"}
		if err := w.m.prepareWorkspace(ctx, w.claude, w.id, t.TempDir(), "", "", ports.AgentConfig{}, env, workspaceRestoreContext{}, false); err != nil {
			t.Fatalf("prepareWorkspace: %v", err)
		}
		if env[domain.LadoWorkerToolTrimEnv] != "1" || env[domain.LadoClaudeChromeEnv] != "0" || env[domain.LadoWorkerMCPConfigEnv] != w.mcpPath() {
			t.Fatalf("env %v, want trimming on, Chrome off and a file", env)
		}
		if len(w.claude.writes) != 1 || len(w.claude.writes[0].names) != 0 || len(mcpFileServers(t, w.mcpPath())) != 0 {
			t.Fatalf("adapter writes %+v, want one with no servers", w.claude.writes)
		}
	})
}
