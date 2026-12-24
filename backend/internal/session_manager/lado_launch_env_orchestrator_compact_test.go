package sessionmanager

import (
	"context"
	"testing"

	claudeagent "github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/claudecode"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladolaunch"
)

// orchestratorCompactValues returns ladolaunch over store, whose maps a test
// may change between starts.
func orchestratorCompactValues(t *testing.T, store compactStore) *ladolaunch.Service {
	t.Helper()
	return ladolaunch.New(ladolaunch.Options{
		DataDir: t.TempDir(), Home: t.TempDir(), Getenv: func(string) string { return "" },
		Store: store,
	})
}

// An orchestrator Chat of a project in LADO mode starts with the
// orchestrator compact window (issue #86), and a worker of the same project
// with the compact window. A /clear starts the new controller on the env
// PrepareControllerEnv returns again (service/chat ClearContext through
// prepareBranchControllerEnv), so it gets the setting as it is then: a
// changed orchestrator window, or the compact window once the orchestrator
// window is cleared.
func TestOrchestratorChatGetsItsOwnCompactWindowAndAClearTakesTheNewOne(t *testing.T) {
	ctx := context.Background()
	launcher := &recordingLauncher{}
	m, _, _ := newChatManager(t, launcher)
	store := compactStore{
		lado:         map[domain.ProjectID]bool{chatTestProject: true},
		windows:      map[domain.ProjectID]int{chatTestProject: 400_000},
		orchestrator: map[domain.ProjectID]int{chatTestProject: 600_000},
	}
	m.SetLadoLaunchValues(orchestratorCompactValues(t, store))

	for _, kind := range []domain.SessionKind{domain.KindOrchestrator, domain.KindWorker} {
		if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{
			ProjectID: chatTestProject, Kind: kind, Harness: domain.HarnessClaudeCode, RequestedMode: domain.SessionModeChat,
		}); err != nil {
			t.Fatalf("Spawn %s: %v", kind, err)
		}
	}
	if len(launcher.started) != 2 {
		t.Fatalf("started %d controllers, want 2", len(launcher.started))
	}
	orchestrator, worker := launcher.started[0], launcher.started[1]
	if orchestrator.Kind != domain.KindOrchestrator || worker.Kind != domain.KindWorker {
		t.Fatalf("started kinds = %s, %s", orchestrator.Kind, worker.Kind)
	}
	if got := orchestrator.Env[domain.LadoClaudeCompactWindowEnv]; got != "600000" {
		t.Fatalf("orchestrator %s = %q, want its own 600000", domain.LadoClaudeCompactWindowEnv, got)
	}
	if got := worker.Env[domain.LadoClaudeCompactWindowEnv]; got != "400000" {
		t.Fatalf("worker %s = %q, want the compact window 400000", domain.LadoClaudeCompactWindowEnv, got)
	}

	restart := func(start ChatStart) string {
		t.Helper()
		env, err := start.PrepareControllerEnv(ctx, start.ExpectedControllerOwner)
		if err != nil {
			t.Fatalf("prepare the controller after /clear: %v", err)
		}
		return env[domain.LadoClaudeCompactWindowEnv]
	}
	store.orchestrator[chatTestProject] = 700_000
	if got := restart(orchestrator); got != "700000" {
		t.Fatalf("orchestrator after /clear = %q, want the changed 700000", got)
	}
	if got := restart(worker); got != "400000" {
		t.Fatalf("worker's new controller = %q, want the compact window 400000", got)
	}
	delete(store.orchestrator, chatTestProject)
	if got := restart(orchestrator); got != "400000" {
		t.Fatalf("orchestrator after /clear without its window = %q, want the compact window 400000", got)
	}
}

// Every other start of an orchestrator gets its window too: a terminal
// Claude Code launch and a Codex start (applyLadoSetupHome); a worker's
// Codex start keeps the compact window.
func TestApplyLadoSetupHomeGivesTheOrchestratorItsOwnCompactWindow(t *testing.T) {
	ctx := context.Background()
	claude := claudeagent.New()
	st := newFakeStore()
	st.sessions["orch"] = domain.SessionRecord{ID: "orch", ProjectID: "lado", Kind: domain.KindOrchestrator, Harness: domain.HarnessClaudeCode}
	st.sessions["orch-codex"] = domain.SessionRecord{ID: "orch-codex", ProjectID: "lado", Kind: domain.KindOrchestrator, Harness: domain.HarnessCodex}
	st.sessions["worker-codex"] = domain.SessionRecord{ID: "worker-codex", ProjectID: "lado", Kind: domain.KindWorker, Harness: domain.HarnessCodex}
	m := New(Deps{Store: st, Agents: testAgentRegistry{domain.HarnessClaudeCode: claude, domain.HarnessCodex: fakeAgent{}}})
	m.SetLadoLaunchValues(orchestratorCompactValues(t, compactStore{
		lado:         map[domain.ProjectID]bool{"lado": true},
		windows:      map[domain.ProjectID]int{"lado": 400_000},
		orchestrator: map[domain.ProjectID]int{"lado": 600_000},
	}))

	env := map[string]string{"PATH": "/bin", domain.LadoClaudeCompactWindowEnv: "900000"}
	if err := m.applyLadoSetupHome(ctx, claude, "orch", env); err != nil {
		t.Fatal(err)
	}
	if env[domain.LadoClaudeCompactWindowEnv] != "600000" {
		t.Fatalf("orchestrator terminal env = %v, want its own window over the project's variable", env)
	}
	for id, want := range map[domain.SessionID]string{"orch-codex": "600000", "worker-codex": "400000"} {
		codexEnv := map[string]string{"PATH": "/bin"}
		if err := m.applyLadoSetupHome(ctx, fakeAgent{}, id, codexEnv); err != nil {
			t.Fatal(err)
		}
		if codexEnv[domain.LadoCodexCompactLimitEnv] != want {
			t.Fatalf("%s codex env = %v, want %s=%s", id, codexEnv, domain.LadoCodexCompactLimitEnv, want)
		}
	}
}
