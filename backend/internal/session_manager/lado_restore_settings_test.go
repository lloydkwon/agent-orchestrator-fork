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
