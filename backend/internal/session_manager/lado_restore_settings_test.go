package sessionmanager

// LADO fork (v0.15.10 sync): a restore on a picked model or effort (upstream 9403) asks
// LADO's gate as an agent switch does, so an execution is not relaunched on
// another model; a restore without picks asks only the restore gate, as
// before; an ordinary session restores on its picks.

import (
	"context"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladogate"
)

// ladoRestoreSessions answers the gate's session read from the real store,
// with the client request id of an execution when one is set.
type ladoRestoreSessions struct {
	store interface {
		GetSession(context.Context, domain.SessionID) (domain.SessionRecord, bool, error)
	}
	clientRequestID string
}

func (s ladoRestoreSessions) GetSession(ctx context.Context, id domain.SessionID) (domain.SessionRecord, bool, error) {
	rec, found, err := s.store.GetSession(ctx, id)
	rec.ClientRequestID = s.clientRequestID
	return rec, found, err
}

// ladoRestoreExecutions answers the restore gate: the session is an execution
// when execution is set, stopped for good when it timed out.
type ladoRestoreExecutions struct {
	execution *domain.LadoExecution
}

func (e ladoRestoreExecutions) LadoExecution(context.Context, domain.SessionID) (domain.LadoExecution, bool, error) {
	if e.execution == nil {
		return domain.LadoExecution{}, false, nil
	}
	return *e.execution, true, nil
}

func (ladoRestoreExecutions) LadoTask(context.Context, domain.LadoTaskID) (domain.LadoTask, bool, error) {
	return domain.LadoTask{}, false, nil
}

func TestRestoreWithSettingsAsksTheLadoGate(t *testing.T) {
	execution := domain.LadoClientRequestID("entry-1", 1)
	running := &domain.LadoExecution{TaskID: "task-1"}
	stopped := &domain.LadoExecution{TaskID: "task-1", TimedOutAt: time.Now()}
	cases := []struct {
		name            string
		clientRequestID string
		execution       *domain.LadoExecution
		picks           RestoreSettings
		refused         bool
		wantModel       string
		wantEffort      string
	}{
		{name: "execution with a picked model", clientRequestID: execution, execution: running, picks: RestoreSettings{Model: "opus"}, refused: true},
		{name: "execution with a picked effort", clientRequestID: execution, execution: running, picks: RestoreSettings{Effort: "low"}, refused: true},
		{name: "execution without picks", clientRequestID: execution, execution: running, wantModel: "fable", wantEffort: "high"},
		{name: "execution LADO stopped, without picks", clientRequestID: execution, execution: stopped, refused: true},
		{name: "ordinary session with picks", picks: RestoreSettings{Model: "opus", Effort: "low"}, wantModel: "opus", wantEffort: "low"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newTerminatedSession(t, domain.SessionModeTUI)
			ctx := context.Background()
			policies := ladoPoliciesByRequest{execution: {Ceiling: domain.PermissionModeAuto}}
			sessions := ladoRestoreSessions{store: f.store, clientRequestID: tc.clientRequestID}
			f.manager.SetWorkGate(ladogate.New(ladoModeOn{}, sessions, nil, policies, ladoRestoreExecutions{execution: tc.execution}))

			_, err := f.manager.RestoreWithSettings(ctx, f.rec.ID, tc.picks)
			if tc.refused {
				if !ladoExecutionFixed(err) {
					t.Fatalf("RestoreWithSettings error = %v, want LADO_EXECUTION_FIXED", err)
				}
				if _, _, launched := f.launched(t, domain.SessionModeTUI); launched {
					t.Fatal("a refused restore launched the agent")
				}
				rec, _, err := f.store.GetSession(ctx, f.rec.ID)
				if err != nil || !rec.IsTerminated || rec.Metadata.Model != "fable" || rec.Metadata.Effort != "high" {
					t.Fatalf("after a refusal: %v, terminated %v, model %q, effort %q; want the session as it was",
						err, rec.IsTerminated, rec.Metadata.Model, rec.Metadata.Effort)
				}
				return
			}
			if err != nil {
				t.Fatalf("RestoreWithSettings: %v", err)
			}
			model, effort, launched := f.launched(t, domain.SessionModeTUI)
			if !launched || model != tc.wantModel || effort != tc.wantEffort {
				t.Fatalf("launched=%t model=%q effort=%q, want %q %q", launched, model, effort, tc.wantModel, tc.wantEffort)
			}
		})
	}
}

// ladoAppDefaults is Settings with an app-wide permission mode and a default
// model and effort for every agent.
type ladoAppDefaults struct {
	permissions domain.PermissionMode
	saved       domain.HarnessDefault
}

func (ladoAppDefaults) DefaultSessionMode(context.Context) domain.SessionMode {
	return domain.SessionModeTUI
}

func (d ladoAppDefaults) DefaultPermissions(context.Context, domain.AgentHarness) domain.PermissionMode {
	return d.permissions
}

func (d ladoAppDefaults) HarnessDefault(context.Context, domain.AgentHarness) domain.HarnessDefault {
	return d.saved
}

func (ladoAppDefaults) StandaloneDefault(context.Context) domain.StandaloneDefault {
	return domain.StandaloneDefault{}
}

// Upstream v0.16.3 starts a session that names no permission mode or model on
// the ones saved in Settings. A session LADO starts takes neither (#114): it
// launches as it would with nothing saved in Settings, on what its plan gave
// it. Any other session takes them as upstream does.
func TestLadoSpawnsTakeNoAppWideDefaults(t *testing.T) {
	app := ladoAppDefaults{
		permissions: domain.PermissionModeBypassPermissions,
		saved:       domain.HarnessDefault{DefaultModel: "gpt-settings", DefaultEffort: "high"},
	}
	planned := ports.AgentConfig{Model: "gpt-plan", Permissions: domain.PermissionModeAuto}
	launched := func(t *testing.T, defaults SessionModeDefaults, request string, plan ports.AgentConfig) ports.AgentConfig {
		t.Helper()
		st := newFakeStore()
		st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: domain.ProjectConfig{Worker: domain.RoleOverride{Harness: domain.HarnessCodex}}}
		rt := &fakeRuntime{}
		m := New(Deps{
			Runtime: rt, Agents: singleAgent{agent: &recordingAgent{}}, Workspace: &fakeWorkspace{}, Store: st,
			Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: func(string) (string, error) { return "/bin/true", nil },
		})
		m.defaults = defaults
		rec, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, ClientRequestID: request, AgentConfig: plan})
		if err != nil {
			t.Fatal(err)
		}
		if got := rt.lastCfg.Env[EnvPermissionMode]; got != string(rec.Metadata.Permissions) {
			t.Fatalf("launched in %q, saved %q", got, rec.Metadata.Permissions)
		}
		return ports.AgentConfig{Model: rec.Metadata.Model, Effort: rec.Metadata.Effort, Permissions: rec.Metadata.Permissions}
	}
	requests := map[string]string{
		"run":         domain.LadoClientRequestID("lado-queue-1", 1),
		"part":        domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: "lado-queue-1", Role: domain.LadoRolePart, Part: "api", Attempt: 1}),
		"plan worker": domain.LadoPlanWorkerClientRequestID("lado-plan-1", domain.LadoPlanRoleDesigner, 1),
		"gardener":    domain.LadoGardenerClientRequestID("mer", "run-1", 1),
	}
	for name, request := range requests {
		for planName, plan := range map[string]ports.AgentConfig{"the plan names both": planned, "the plan names neither": {}} {
			t.Run(name+"/"+planName, func(t *testing.T) {
				want := launched(t, nil, request, plan)
				if got := launched(t, app, request, plan); got != want {
					t.Errorf("with Settings defaults saved it launched on %+v, want %+v as with none", got, want)
				}
			})
		}
	}
	want := ports.AgentConfig{Model: app.saved.DefaultModel, Effort: app.saved.DefaultEffort, Permissions: app.permissions}
	if got := launched(t, app, "", ports.AgentConfig{}); got != want {
		t.Errorf("a session outside LADO launched on %+v, want Settings' %+v", got, want)
	}
}
