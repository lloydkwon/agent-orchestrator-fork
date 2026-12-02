package sessionmanager

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// 워커 화면 소스의 가짜가 돌려주는 값이다.
const (
	testWorkerDisplay    = ":90"
	testWorkerXAuthority = "/ao-data/lado/worker-display/xauthority"
)

// fakeWorkerDisplay 는 LADO 워커 화면 소스의 가짜다. 불린 횟수를 센다.
type fakeWorkerDisplay struct {
	mu    sync.Mutex
	err   error
	calls int
}

func (f *fakeWorkerDisplay) WorkerDisplay(context.Context) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return "", "", f.err
	}
	return testWorkerDisplay, testWorkerXAuthority, nil
}

func (f *fakeWorkerDisplay) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// displayCase 는 실제 Spawn 으로 시작하는 세션 하나다.
type displayCase struct {
	name            string
	kind            domain.SessionKind
	harness         domain.AgentHarness
	mode            domain.SessionMode
	clientRequestID string
}

const testLadoExecutionID = "lado:lado-queue-1/1"

var (
	// LADO 가 시작한 워커: 터미널·Chat 의 Claude Code 와 Codex.
	ladoDisplayCases = []displayCase{
		{"terminal claude code", domain.KindWorker, domain.HarnessClaudeCode, domain.SessionModeTUI, testLadoExecutionID},
		{"chat claude code", domain.KindWorker, domain.HarnessClaudeCode, domain.SessionModeChat, testLadoExecutionID},
		{"terminal codex", domain.KindWorker, domain.HarnessCodex, domain.SessionModeTUI, testLadoExecutionID},
		{"chat codex", domain.KindWorker, domain.HarnessCodex, domain.SessionModeChat, testLadoExecutionID},
		{"plan worker", domain.KindWorker, domain.HarnessClaudeCode, domain.SessionModeChat,
			domain.LadoPlanWorkerClientRequestID("req-1", domain.LadoPlanRoleCritic, 1)},
	}
	// LADO 워커가 아닌 세션: 오케스트레이터와 사람이 시작한 세션.
	otherDisplayCases = []displayCase{
		{"terminal orchestrator", domain.KindOrchestrator, domain.HarnessClaudeCode, domain.SessionModeTUI, ""},
		{"chat orchestrator", domain.KindOrchestrator, domain.HarnessClaudeCode, domain.SessionModeChat, ""},
		{"terminal human session", domain.KindWorker, domain.HarnessClaudeCode, domain.SessionModeTUI, ""},
		{"chat human session", domain.KindWorker, domain.HarnessClaudeCode, domain.SessionModeChat, ""},
		{"chat human codex", domain.KindWorker, domain.HarnessCodex, domain.SessionModeChat, ""},
	}
)

// displayManager 는 실제 Spawn 을 부를 매니저와 그 가짜들이다.
type displayManager struct {
	m        *Manager
	runtime  *fakeRuntime
	launcher *recordingLauncher
	logs     *lockedLog
}

// newDisplayManager 는 프로젝트 env 가 projectEnv 인 매니저를 만든다. Claude
// Code 와 Codex 의 어댑터를 따로 두어 applyLadoSetupHome 의 두 갈래를 모두
// 거친다. display 가 nil 이면 워커 화면 소스가 없는 기준 매니저다. 두 매니저를
// 맞댈 수 있게 데이터 폴더는 부르는 쪽이 정한다.
func newDisplayManager(projectEnv map[string]string, dataDir string, display LadoWorkerDisplay) displayManager {
	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: domain.ProjectConfig{Env: maps.Clone(projectEnv)}}
	rt := &fakeRuntime{}
	launcher := &recordingLauncher{}
	logs := &lockedLog{}
	m := New(Deps{
		Runtime:   rt,
		Agents:    testAgentRegistry{domain.HarnessClaudeCode: &recordingAgent{}, domain.HarnessCodex: fakeAgent{}},
		Workspace: &fakeWorkspace{},
		Store:     st,
		Messenger: &fakeMessenger{},
		Chat:      launcher,
		Lifecycle: &fakeLCM{store: st},
		DataDir:   dataDir,
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
		Logger:    slog.New(slog.NewTextHandler(logs, nil)),
	})
	m.executable = func() (string, error) { return "/opt/ao/bin/ao", nil }
	// 런치 id 는 시작마다 새로 만들어져 두 매니저의 env 를 맞댈 수 없게 한다.
	m.newLaunchID = func() string { return "launch-1" }
	if display != nil {
		m.SetLadoWorkerDisplay(display)
	}
	return displayManager{m: m, runtime: rt, launcher: launcher, logs: logs}
}

// spawn 은 tc 를 실제 Spawn 으로 시작하고, 에이전트가 시작하는 env 를 돌려준다.
// 터미널은 런타임이 받은 env, Chat 은 컨트롤러 env 다.
func (d displayManager) spawn(t *testing.T, tc displayCase) (map[string]string, ChatStart) {
	t.Helper()
	cfg := ports.SpawnConfig{
		ProjectID: "mer", Kind: tc.kind, Harness: tc.harness, RequestedMode: tc.mode,
		ClientRequestID: tc.clientRequestID,
	}
	if tc.clientRequestID != "" {
		cfg.ClientRequestHash = "hash"
	}
	if _, _, _, err := d.m.Spawn(context.Background(), cfg); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if tc.mode == domain.SessionModeChat {
		if len(d.launcher.started) != 1 || d.runtime.created != 0 {
			t.Fatalf("started %d chat controllers and %d terminals, want one controller", len(d.launcher.started), d.runtime.created)
		}
		start := d.launcher.started[0]
		return maps.Clone(start.Env), start
	}
	if d.runtime.created != 1 || len(d.launcher.started) != 0 {
		t.Fatalf("started %d terminals and %d chat controllers, want one terminal", d.runtime.created, len(d.launcher.started))
	}
	return maps.Clone(d.runtime.lastCfg.Env), ChatStart{}
}

// A LADO worker starts on LADO's virtual X display whether or not the
// session's environment names a display: the daemon's own DISPLAY only joins
// when the runtime merges os.Environ(), so the hook must not wait for the key.
// A project's DISPLAY is covered too.
func TestLadoWorkerDisplayGoesOnEveryLadoWorkerStart(t *testing.T) {
	for _, project := range []struct {
		name string
		env  map[string]string
	}{
		{"project env without DISPLAY", map[string]string{"FOO": "bar"}},
		{"project env with DISPLAY", map[string]string{"FOO": "bar", ladoDisplayEnv: ":5", ladoXAuthorityEnv: "/home/me/.Xauthority"}},
	} {
		for _, tc := range ladoDisplayCases {
			t.Run(project.name+"/"+tc.name, func(t *testing.T) {
				dataDir := t.TempDir()
				baseline, _ := newDisplayManager(project.env, dataDir, nil).spawn(t, tc)
				if got, want := baseline[ladoDisplayEnv], project.env[ladoDisplayEnv]; got != want {
					t.Fatalf("baseline DISPLAY = %q, want the project's %q: the session env is not what the test assumes", got, want)
				}
				source := &fakeWorkerDisplay{}
				env, _ := newDisplayManager(project.env, dataDir, source).spawn(t, tc)
				if env[ladoDisplayEnv] != testWorkerDisplay || env[ladoXAuthorityEnv] != testWorkerXAuthority {
					t.Fatalf("env DISPLAY=%q XAUTHORITY=%q, want the worker display %s and its cookie %s",
						env[ladoDisplayEnv], env[ladoXAuthorityEnv], testWorkerDisplay, testWorkerXAuthority)
				}
				if env["FOO"] != "bar" {
					t.Fatalf("env %v lost the project's FOO", env)
				}
				if source.callCount() == 0 {
					t.Fatal("the worker display source was never asked")
				}
			})
		}
	}
}

// An orchestrator and a session a person started launch as they do without
// the worker display source, the project's DISPLAY included, and never start
// the worker display.
func TestLadoWorkerDisplayLeavesOtherSessionsAlone(t *testing.T) {
	projectEnv := map[string]string{"FOO": "bar", ladoDisplayEnv: ":5"}
	for _, tc := range otherDisplayCases {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			want, _ := newDisplayManager(projectEnv, dataDir, nil).spawn(t, tc)
			source := &fakeWorkerDisplay{}
			got, _ := newDisplayManager(projectEnv, dataDir, source).spawn(t, tc)
			if !maps.Equal(got, want) {
				t.Fatalf("env %v, want the baseline's %v", got, want)
			}
			if got[ladoDisplayEnv] != ":5" {
				t.Fatalf("DISPLAY = %q, want the project's :5", got[ladoDisplayEnv])
			}
			if n := source.callCount(); n != 0 {
				t.Fatalf("the worker display source was asked %d times for a session LADO did not start", n)
			}
		})
	}
}

// A worker display that cannot start leaves a LADO worker with an empty
// DISPLAY, never the person's: without the key, the runtime's merge with the
// daemon's environment would bring the person's display back.
func TestLadoWorkerDisplayFailureBlanksTheDisplay(t *testing.T) {
	for _, project := range []struct {
		name string
		env  map[string]string
	}{
		{"project env without DISPLAY", map[string]string{"FOO": "bar"}},
		{"project env with DISPLAY", map[string]string{"FOO": "bar", ladoDisplayEnv: ":5"}},
	} {
		for _, tc := range ladoDisplayCases {
			t.Run(project.name+"/"+tc.name, func(t *testing.T) {
				source := &fakeWorkerDisplay{err: errors.New("LADO_WORKER_DISPLAY_FAILED")}
				d := newDisplayManager(project.env, t.TempDir(), source)
				env, _ := d.spawn(t, tc)
				display, ok := env[ladoDisplayEnv]
				if !ok || display != "" {
					t.Fatalf("DISPLAY = %q (set %v), want the key with an empty value", display, ok)
				}
				if _, ok := env[ladoXAuthorityEnv]; ok {
					t.Fatalf("env %v names a cookie for a display that did not start", env)
				}
				logs := d.logs.String()
				for _, want := range []string{"LADO could not give a worker its own X display", "sessionID=mer-1", "err=LADO_WORKER_DISPLAY_FAILED"} {
					if !strings.Contains(logs, want) {
						t.Fatalf("logs %q lack %q", logs, want)
					}
				}
			})
		}
	}
}

// aoServer 는 Chat 시작이 받은 서버 목록에서 AO 의 ao 서버를 찾는다.
func aoServer(t *testing.T, start ChatStart) ports.ChatMCPServerConfig {
	t.Helper()
	for _, server := range start.MCPServers {
		if server.Name == "ao" {
			return server
		}
	}
	t.Fatalf("Chat tool servers %+v have no ao server", start.MCPServers)
	return ports.ChatMCPServerConfig{}
}

// With "Let agents use this computer" on and the worker display in place, a
// LADO Chat worker gets neither AO's computer-use tools nor their standing
// instruction: they drive the daemon's (the person's) display. A person's
// Chat, and a LADO worker where there is no worker display, keep both.
func TestLadoWorkerDisplayWithholdsComputerUse(t *testing.T) {
	ladoClaude := ladoDisplayCases[1]
	ladoCodex := ladoDisplayCases[3]
	human := otherDisplayCases[3]
	for _, tc := range []struct {
		name     string
		spawn    displayCase
		display  bool
		withheld bool
	}{
		{"LADO claude code worker", ladoClaude, true, true},
		{"LADO codex worker", ladoCodex, true, true},
		{"human chat", human, true, false},
		{"LADO worker without a worker display", ladoClaude, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var source LadoWorkerDisplay
			if tc.display {
				source = &fakeWorkerDisplay{}
			}
			d := newDisplayManager(nil, t.TempDir(), source)
			d.m.SetComputerUseEnabled(func(context.Context) bool { return true })
			_, start := d.spawn(t, tc.spawn)
			server := aoServer(t, start)
			_, tools := server.Env[config.EnvComputerUse]
			section := strings.Contains(start.SystemPrompt, "## Computer use")
			if tools == tc.withheld || section == tc.withheld {
				t.Fatalf("ao server env %v and computer use section %v, want withheld=%v", server.Env, section, tc.withheld)
			}
			if server.Env[EnvSessionID] == "" {
				t.Fatalf("ao server env %v lost the session id", server.Env)
			}
		})
	}
}

// withoutAOComputerUse copies the ao server's env: the list and maps it gets
// stay as they were, and other servers keep theirs.
func TestWithoutAOComputerUseCopies(t *testing.T) {
	aoEnv := map[string]string{config.EnvComputerUse: "1", EnvSessionID: "s-1"}
	otherEnv := map[string]string{config.EnvComputerUse: "1"}
	servers := []ports.ChatMCPServerConfig{{Name: "ao", Env: aoEnv}, {Name: "other", Env: otherEnv}}
	got := withoutAOComputerUse(servers)
	if _, ok := got[0].Env[config.EnvComputerUse]; ok || got[0].Env[EnvSessionID] != "s-1" {
		t.Fatalf("ao server env %v, want the session id without computer use", got[0].Env)
	}
	if aoEnv[config.EnvComputerUse] != "1" || servers[0].Env[config.EnvComputerUse] != "1" {
		t.Fatalf("the given ao env changed to %v", aoEnv)
	}
	if got[1].Env[config.EnvComputerUse] != "1" {
		t.Fatalf("another server's env changed to %v", got[1].Env)
	}
}
