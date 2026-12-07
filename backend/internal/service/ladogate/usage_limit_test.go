package ladogate_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladogate"
)

// LADO's watch resumes an execution after a usage limit; a plan worker, an
// ordinary session and an orchestrator keep AO's own auto-resume (v0.15.10 sync).
func TestResumesUsageLimitOnlyForExecutions(t *testing.T) {
	ctx := context.Background()
	gate := executionGate(nil, nil)
	plan := domain.LadoPlanWorkerClientRequestID("plan-1", domain.LadoPlanRoleDesigner, 1)
	withPlan := ladogate.New(ladoProject(), fakeSessions{records: map[domain.SessionID]domain.SessionRecord{
		"plan-1": {ID: "plan-1", ProjectID: "lado", Kind: domain.KindWorker, ClientRequestID: plan},
	}}, fakeGrants{}, fakePolicies{policies: map[string]domain.LadoEntryPolicy{plan: {Ceiling: domain.PermissionModeAuto}}}, fakeExecutions{})
	cases := []struct {
		name   string
		gate   *ladogate.Gate
		target domain.SessionID
		want   bool
	}{
		{"execution", gate, "lado-1", true},
		{"ordinary session", gate, "plain-1", false},
		{"orchestrator", gate, "lado-orchestrator-1", false},
		{"missing session", gate, "missing-1", false},
		{"plan worker", withPlan, "plan-1", false},
	}
	for _, tc := range cases {
		got, err := tc.gate.ResumesUsageLimit(ctx, tc.target)
		if err != nil || got != tc.want {
			t.Fatalf("%s: ResumesUsageLimit = %v, %v; want %v", tc.name, got, err, tc.want)
		}
	}

	// A failed read is returned, never read as an answer either way.
	readErr := errors.New("database is locked")
	for name, failing := range map[string]*ladogate.Gate{
		"session read": executionGate(readErr, nil),
		"policy read":  executionGate(nil, readErr),
	} {
		if got, err := failing.ResumesUsageLimit(ctx, "lado-1"); !errors.Is(err, readErr) || got {
			t.Fatalf("%s failing: ResumesUsageLimit = %v, %v; want the read error", name, got, err)
		}
	}
}
