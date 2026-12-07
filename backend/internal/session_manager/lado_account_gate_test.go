package sessionmanager

// LADO fork: an account move (by hand, or on a usage limit through upstream's
// account handoff) asks LADO's gate first (docs/LJY-PRD/TDD.md §6.4). The real
// gate refuses an execution, a plan worker included, and lets every other
// session move as upstream moves it.

import (
	"context"
	"errors"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladogate"
)

// ladoPoliciesByRequest answers the gate's rule snapshot read: a client
// request id it holds is an execution with that policy.
type ladoPoliciesByRequest map[string]domain.LadoEntryPolicy

func (p ladoPoliciesByRequest) LadoEntryPolicyByClientRequest(_ context.Context, id string) (domain.LadoEntryPolicy, bool, error) {
	policy, ok := p[id]
	return policy, ok, nil
}

// ladoExecutionFixed reports whether err is the gate's LADO_EXECUTION_FIXED.
func ladoExecutionFixed(err error) bool {
	var apiErr *apierr.Error
	return errors.As(err, &apiErr) && apiErr.Code == "LADO_EXECUTION_FIXED"
}

func TestStartAccountTransitionAsksTheLadoGate(t *testing.T) {
	execution := domain.LadoClientRequestID("entry-1", 1)
	cases := []struct {
		name            string
		kind            domain.SessionKind
		clientRequestID string
		refused         bool
	}{
		{name: "LADO execution", kind: domain.KindWorker, clientRequestID: execution, refused: true},
		{name: "LADO plan worker", kind: domain.KindWorker, clientRequestID: domain.LadoPlanWorkerClientRequestID("plan-1", domain.LadoPlanRoleDesigner, 1), refused: true},
		{name: "ordinary worker", kind: domain.KindWorker},
		{name: "orchestrator", kind: domain.KindOrchestrator},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, store, _, _, accounts, log := newAccountTransitionManager(t, domain.SessionModeTUI)
			store.mu.Lock()
			rec := store.sessions["session-1"]
			rec.Kind, rec.ClientRequestID = tc.kind, tc.clientRequestID
			store.sessions["session-1"] = rec
			store.mu.Unlock()
			policies := ladoPoliciesByRequest{execution: {Ceiling: domain.PermissionModeAuto}}
			manager.SetWorkGate(ladogate.New(ladoModeOn{}, store, nil, policies, nil))

			transition, err := manager.StartAccountTransition(context.Background(), "session-1", "acct-b", domain.SessionInterfaceTransitionDrain)
			if tc.refused {
				if !ladoExecutionFixed(err) {
					t.Fatalf("StartAccountTransition error = %v, want LADO_EXECUTION_FIXED", err)
				}
				store.mu.Lock()
				transitions := len(store.transitions)
				store.mu.Unlock()
				if transitions != 0 || len(*log) != 0 || accounts.boundTo("session-1") != "device-claude" {
					t.Fatalf("after a refusal: %d transitions, steps %v, binding %q; want none and still device-claude", transitions, *log, accounts.boundTo("session-1"))
				}
				return
			}
			if err != nil {
				t.Fatalf("StartAccountTransition: %v", err)
			}
			settled := awaitTransition(t, store, transition.ID)
			if settled.Phase != domain.SessionInterfaceTransitionCompleted || accounts.boundTo("session-1") != "acct-b" {
				t.Fatalf("phase %s (%s %s), binding %q; want a completed move to acct-b",
					settled.Phase, settled.ErrorCode, settled.ErrorDetail, accounts.boundTo("session-1"))
			}
		})
	}
}
