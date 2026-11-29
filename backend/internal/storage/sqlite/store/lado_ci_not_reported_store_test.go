package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// agent-orchestrator-fork#22: an execution read with its record says when
// the record's required_checks item needs confirming as ci_not_reported, so
// the notices and the phone can say the head has no CI results.
func TestLadoExecutionReadsCINotReported(t *testing.T) {
	s := openLadoVerifyStore(t)
	ctx := context.Background()
	at := ladoVerifyAt
	noCI := mustLadoVerifyItem(t, domain.LadoVerifyRequiredChecks, domain.LadoVerifyConfirm, domain.LadoCodeCINotReported, domain.LadoRequiredChecksDetails{
		CIConfig: []string{".github/workflows/go.yml"},
	})
	noneReported := mustLadoVerifyItem(t, domain.LadoVerifyRequiredChecks, domain.LadoVerifyPass, domain.LadoCodeNoneReported, domain.LadoRequiredChecksDetails{})
	for _, c := range []struct {
		key    string
		number int
		head   byte
		item   domain.LadoVerifyItem
		want   bool
	}{
		{"1", 61, 'a', noCI, true},
		{"2", 62, 'b', noneReported, false},
	} {
		exec := mustLadoExecution(t, s, c.key, at.Add(time.Minute), false)
		pr := mustObserveLadoPR(t, s, exec.SessionID, c.number, false, ladoHead(c.head), at.Add(time.Hour), time.Time{})
		mustUpsertLadoVerification(t, s, ladoVerification(t, exec.SessionID, pr.URL, pr.HeadSHA, at.Add(time.Hour), c.item))
		task, ok, err := s.LadoTask(ctx, domain.LadoTaskID("lado-task-"+c.key))
		if err != nil || !ok {
			t.Fatalf("LadoTask %s = (%v, %v)", c.key, ok, err)
		}
		got := task.Execution.Verification
		if got.HeadSHA != pr.HeadSHA || got.CINotReported != c.want {
			t.Fatalf("execution %s verification = %+v, want CINotReported %v", c.key, got, c.want)
		}
		if task.State() != domain.LadoTaskIntegrationPending {
			t.Fatalf("execution %s state = %s (%s), want integration_pending", c.key, task.State(), task.StateReason())
		}
	}
}
