package sessionmanager

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	claudeagent "github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/claudecode"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

// fakeLadoHome stands in for LADO's config homes: it points a launch at home
// and records what it was asked, after checking with before.
type fakeLadoHome struct {
	home   string
	err    error
	before func(ports.LadoSetupHomeInput)
	calls  []ports.LadoSetupHomeInput
}

func (h *fakeLadoHome) OwnsHome(configDir string) bool {
	return h.home != "" && filepath.Clean(configDir) == filepath.Clean(h.home)
}

func (h *fakeLadoHome) PrepareClaudeHome(_ context.Context, in ports.LadoSetupHomeInput) (map[string]string, error) {
	if h.before != nil {
		h.before(in)
	}
	// The caller sets the result over this very map.
	in.Env = maps.Clone(in.Env)
	h.calls = append(h.calls, in)
	if h.err != nil {
		return nil, h.err
	}
	return map[string]string{"CLAUDE_CONFIG_DIR": h.home, "CLAUDE_SECURESTORAGE_CONFIG_DIR": "/login"}, nil
}

// trusted reports whether the .claude.json in dir trusts the workspace.
func trusted(t *testing.T, dir, workspace string) bool {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, ".claude.json"))
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Projects map[string]struct {
			HasTrustDialogAccepted bool `json:"hasTrustDialogAccepted"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	return config.Projects[filepath.ToSlash(workspace)].HasTrustDialogAccepted
}

func TestPrepareWorkspaceBuildsTheLadoHomeFirst(t *testing.T) {
	ctx := context.Background()
	claude := claudeagent.New()
	st := newFakeStore()
	st.sessions["s-1"] = domain.SessionRecord{ID: "s-1", ProjectID: "mer", ClientRequestID: "lado:lado-queue-1/1"}
	m := New(Deps{Store: st, Agents: testAgentRegistry{domain.HarnessClaudeCode: claude, domain.HarnessCodex: fakeAgent{}}})
	workspace := t.TempDir()
	account := t.TempDir()
	home := t.TempDir()
	lado := &fakeLadoHome{home: home, before: func(ports.LadoSetupHomeInput) {
		if trusted(t, home, workspace) {
			t.Fatal("AO wrote the workspace's trust before LADO built the home")
		}
	}}

	// A nil hook keeps upstream behavior: the trust goes where the launch
	// environment points.
	env := map[string]string{"CLAUDE_CONFIG_DIR": account}
	if err := m.prepareWorkspace(ctx, claude, "s-1", workspace, "", "", ports.AgentConfig{}, env, workspaceRestoreContext{}, false); err != nil {
		t.Fatalf("prepareWorkspace without a hook: %v", err)
	}
	if env["CLAUDE_CONFIG_DIR"] != account || len(env) != 1 || !trusted(t, account, workspace) {
		t.Fatalf("env %v without a hook, want it as it was and the trust in the account folder", env)
	}

	m.SetLadoSetupHome(lado)
	env = map[string]string{"CLAUDE_CONFIG_DIR": account}
	if err := m.prepareWorkspace(ctx, claude, "s-1", workspace, "", "", ports.AgentConfig{}, env, workspaceRestoreContext{}, false); err != nil {
		t.Fatalf("prepareWorkspace: %v", err)
	}
	if len(lado.calls) != 1 || lado.calls[0].SessionID != "s-1" || lado.calls[0].ProjectID != "mer" || lado.calls[0].ClientRequestID != "lado:lado-queue-1/1" || lado.calls[0].Env["CLAUDE_CONFIG_DIR"] != account {
		t.Fatalf("hook calls %+v, want the session's project, client request and launch environment", lado.calls)
	}
	if env["CLAUDE_CONFIG_DIR"] != home || env["CLAUDE_SECURESTORAGE_CONFIG_DIR"] != "/login" {
		t.Fatalf("env %v, want the LADO home", env)
	}
	if !trusted(t, home, workspace) {
		t.Fatal("the workspace's trust is not in the home's .claude.json")
	}

	// Other agents never reach the hook.
	if err := m.prepareWorkspace(ctx, fakeAgent{}, "s-1", workspace, "", "", ports.AgentConfig{}, map[string]string{}, workspaceRestoreContext{}, false); err != nil || len(lado.calls) != 1 {
		t.Fatalf("prepareWorkspace for Codex = %v with %d hook calls, want no call", err, len(lado.calls))
	}

	// A hook error fails the launch before anything is installed.
	other := t.TempDir()
	lado.before, lado.err = nil, errors.New("LADO_SETUP_HOME_FAILED")
	if err := m.prepareWorkspace(ctx, claude, "s-1", other, "", "", ports.AgentConfig{}, map[string]string{"CLAUDE_CONFIG_DIR": account}, workspaceRestoreContext{}, false); !errors.Is(err, lado.err) {
		t.Fatalf("prepareWorkspace with a failing hook = %v, want its error", err)
	}
	if entries, err := os.ReadDir(other); err != nil || len(entries) != 0 {
		t.Fatalf("a failed launch installed %v (%v)", entries, err)
	}
}

func TestChatResumeBuildsTheLadoHome(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	ctx := context.Background()
	store := sqlitetest.MustOpenAt(t, t.TempDir())
	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "proj", Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	created, err := store.CreateSession(ctx, domain.SessionRecord{
		ProjectID: "proj", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeChat,
		ClientRequestID: "lado:lado-queue-1/1",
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
	launcher := &recordingLauncher{}
	manager := New(Deps{
		Runtime: &fakeRuntime{}, Agents: singleAgent{agent: claudeagent.New()}, Workspace: &fakeWorkspace{},
		Store: store, Messenger: &fakeMessenger{}, Chat: launcher,
		Lifecycle: &sqliteTransitionLifecycle{store: store},
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})
	lado := &fakeLadoHome{home: "/state/lado/homes/s/claude", err: errors.New("LADO_SETUP_HOME_FAILED")}
	manager.SetLadoSetupHome(lado)

	// A hook error fails the resume before a controller starts.
	if _, err := manager.ResumeAgentWithMode(ctx, created.ID); !errors.Is(err, lado.err) || len(launcher.started) != 0 {
		t.Fatalf("resume with a failing hook = %v with %d controllers, want its error and none", err, len(launcher.started))
	}

	lado.err = nil
	if _, err := manager.ResumeAgentWithMode(ctx, created.ID); err != nil {
		t.Fatalf("ResumeAgentWithMode: %v", err)
	}
	if len(launcher.started) != 1 {
		t.Fatalf("started %d chat controllers, want 1", len(launcher.started))
	}
	// The controller's own environment, which the driver launches with.
	if env := launcher.started[0].Env; env["CLAUDE_CONFIG_DIR"] != lado.home || env["CLAUDE_SECURESTORAGE_CONFIG_DIR"] != "/login" {
		t.Fatalf("controller env %v, want the LADO home", env)
	}
	last := lado.calls[len(lado.calls)-1]
	if last.SessionID != created.ID || last.ProjectID != "proj" || last.ClientRequestID != "lado:lado-queue-1/1" {
		t.Fatalf("hook call %+v, want the session's project and client request", last)
	}
}

// A LADO plan worker's Claude Code launch is marked, so AO's hook command
// decides its tool calls and the Chat driver passes its tool lists; another
// session's is not.
func TestApplyLadoSetupHomeMarksPlanWorkers(t *testing.T) {
	ctx := context.Background()
	claude := claudeagent.New()
	st := newFakeStore()
	st.sessions["plan-1"] = domain.SessionRecord{ID: "plan-1", ProjectID: "mer", ClientRequestID: domain.LadoPlanWorkerClientRequestID("req-1", domain.LadoPlanRoleCritic, 1)}
	st.sessions["s-1"] = domain.SessionRecord{ID: "s-1", ProjectID: "mer", ClientRequestID: "lado:lado-queue-1/1"}
	m := New(Deps{Store: st, Agents: testAgentRegistry{domain.HarnessClaudeCode: claude, domain.HarnessCodex: fakeAgent{}}})
	m.SetLadoSetupHome(&fakeLadoHome{home: t.TempDir()})
	for id, want := range map[domain.SessionID]string{"plan-1": "1", "s-1": ""} {
		env := map[string]string{"PATH": "/bin"}
		if err := m.applyLadoSetupHome(ctx, claude, id, env); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if env[domain.LadoPlanWorkerEnv] != want {
			t.Fatalf("%s: %s = %q, want %q", id, domain.LadoPlanWorkerEnv, env[domain.LadoPlanWorkerEnv], want)
		}
	}
}

// A knowledge gardener's launch is marked as a read-only session and as a
// gardener, on Claude Code and in the Chat base environment Codex and the
// Chat driver read; a plan worker drops a gardener mark it inherited, and
// another session gets neither (#113).
func TestLadoReadOnlySessionsAreMarked(t *testing.T) {
	ctx := context.Background()
	claude := claudeagent.New()
	st := newFakeStore()
	st.sessions["garden-1"] = domain.SessionRecord{ID: "garden-1", ProjectID: "mer", ClientRequestID: domain.LadoGardenerClientRequestID("mer", "run-1", 2)}
	st.sessions["plan-1"] = domain.SessionRecord{ID: "plan-1", ProjectID: "mer", ClientRequestID: domain.LadoPlanWorkerClientRequestID("req-1", domain.LadoPlanRoleDesigner, 1)}
	st.sessions["s-1"] = domain.SessionRecord{ID: "s-1", ProjectID: "mer", ClientRequestID: "lado:lado-queue-1/1"}
	st.sessions["fake-1"] = domain.SessionRecord{ID: "fake-1", ProjectID: "mer", ClientRequestID: "lado:garden/mer/run-1"}
	m := New(Deps{Store: st, Agents: testAgentRegistry{domain.HarnessClaudeCode: claude, domain.HarnessCodex: fakeAgent{}}})
	m.SetLadoSetupHome(&fakeLadoHome{home: t.TempDir()})
	want := map[domain.SessionID][2]string{"garden-1": {"1", "1"}, "plan-1": {"1", ""}, "s-1": {"", ""}, "fake-1": {"", ""}}
	for id, marks := range want {
		inherited := map[string]string{"PATH": "/bin"}
		if id == "plan-1" {
			inherited[domain.LadoKnowledgeGardenerEnv] = "1"
		}
		claudeEnv := maps.Clone(inherited)
		if err := m.applyLadoSetupHome(ctx, claude, id, claudeEnv); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		chatEnv := maps.Clone(inherited)
		if _, err := m.chatMCPServers(ctx, st.sessions[id], domain.HarnessCodex, "/work", chatEnv); err != nil {
			t.Fatalf("%s: chat servers: %v", id, err)
		}
		for name, env := range map[string]map[string]string{"claude": claudeEnv, "chat": chatEnv} {
			if env[domain.LadoPlanWorkerEnv] != marks[0] || env[domain.LadoKnowledgeGardenerEnv] != marks[1] {
				t.Errorf("%s %s: plan worker %q gardener %q, want %q %q", id, name,
					env[domain.LadoPlanWorkerEnv], env[domain.LadoKnowledgeGardenerEnv], marks[0], marks[1])
			}
		}
	}
}

// claudeHookMatchers lists the matchers ("" for none) that the workspace's
// Claude Code settings run command under for event.
func claudeHookMatchers(t *testing.T, workspace, event, command string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(workspace, ".claude", "settings.local.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	matchers := []string{}
	for _, group := range settings.Hooks[event] {
		for _, hook := range group.Hooks {
			if hook.Command == command {
				matchers = append(matchers, group.Matcher)
			}
		}
	}
	return matchers
}

// LADO's guards answer PreToolUse and PermissionRequest. Upstream's hook set
// for a Chat (v0.16.3) keeps the first for the Artifact tool only and drops
// the second, so a LADO session started as a Chat gets both back for every
// tool, and every other Chat gets upstream's set. A subagent that works in a
// worker's folder installs the terminal set there, which keeps both too.
func TestLadoChatSessionsKeepTheirGuardHooks(t *testing.T) {
	ctx := context.Background()
	claude := claudeagent.New()
	st := newFakeStore()
	const preToolUse, permissionRequest = "ao hooks claude-code pre-tool-use", "ao hooks claude-code permission-request"
	everyTool := []string{""}
	sessions := map[domain.SessionID]struct {
		clientRequestID string
		preToolUse      []string
		permission      []string
	}{
		"run":    {domain.LadoClientRequestID("lado-queue-1", 1), everyTool, everyTool},
		"plan":   {domain.LadoPlanWorkerClientRequestID("req-1", domain.LadoPlanRoleDesigner, 1), everyTool, everyTool},
		"garden": {domain.LadoGardenerClientRequestID("mer", "run-1", 2), everyTool, everyTool},
		"plain":  {"", []string{"^Artifact$"}, []string{}},
	}
	for id, session := range sessions {
		st.sessions[id] = domain.SessionRecord{ID: id, ProjectID: "mer", ClientRequestID: session.clientRequestID}
	}
	st.sessions["sub"] = domain.SessionRecord{ID: "sub", ProjectID: "mer", Kind: domain.KindSubagent}
	m := New(Deps{Store: st, Agents: testAgentRegistry{domain.HarnessClaudeCode: claude, domain.HarnessCodex: fakeAgent{}}})
	m.SetLadoSetupHome(&fakeLadoHome{home: t.TempDir()})

	workspaces := map[domain.SessionID]string{}
	for id, session := range sessions {
		workspace := t.TempDir()
		workspaces[id] = workspace
		if err := m.prepareWorkspace(ctx, claude, id, workspace, "", "", ports.AgentConfig{}, map[string]string{"PATH": "/bin"}, workspaceRestoreContext{}, true); err != nil {
			t.Fatalf("%s: prepareWorkspace: %v", id, err)
		}
		if got := claudeHookMatchers(t, workspace, "PreToolUse", preToolUse); !slices.Equal(got, session.preToolUse) {
			t.Errorf("%s: PreToolUse runs AO's hook under matchers %q, want %q", id, got, session.preToolUse)
		}
		if got := claudeHookMatchers(t, workspace, "PermissionRequest", permissionRequest); !slices.Equal(got, session.permission) {
			t.Errorf("%s: PermissionRequest runs AO's hook under matchers %q, want %q", id, got, session.permission)
		}
	}

	borrower := subagentLaunch{record: st.sessions["sub"], cfg: ports.SpawnConfig{Harness: domain.HarnessClaudeCode}}
	if !borrower.record.BorrowsWorkspace() {
		t.Fatal("the subagent does not borrow a folder; this test no longer tests that path")
	}
	if err := m.prepareSubagentWorkspace(ctx, claude, borrower, workspaces["run"], "", map[string]string{"PATH": "/bin"}); err != nil {
		t.Fatalf("prepareSubagentWorkspace: %v", err)
	}
	for event, command := range map[string]string{"PreToolUse": preToolUse, "PermissionRequest": permissionRequest} {
		if got := claudeHookMatchers(t, workspaces["run"], event, command); !slices.Equal(got, everyTool) {
			t.Errorf("after a subagent joined the worker's folder, %s runs AO's hook under matchers %q, want %q", event, got, everyTool)
		}
	}
}
