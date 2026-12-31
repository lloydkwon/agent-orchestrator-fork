package ladotask

import (
	"context"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// LJY981008 fork #257, here #118: the run input carries the heavy run turns
// of the dispatch settings, resolved on this computer's cores, which the
// dispatcher writes into every worker's prompt. A failed settings read falls
// back to the automatic value.
func TestLadoRunInputCarriesTheHeavyRuns(t *testing.T) {
	pf := newPlanFixture(t)
	ctx := context.Background()
	rev := pf.planned(t)
	if _, err := pf.svc.ApprovePlan(ctx, rev.ID, rev.SHA256, policyA, pf.proof(rev.ID)); err != nil {
		t.Fatalf("ApprovePlan: %v", err)
	}
	old := numCPU
	numCPU = func() int { return 20 }
	t.Cleanup(func() { numCPU = old })
	wantRuns := func(t *testing.T, name string, want int) {
		t.Helper()
		in, err := pf.svc.RunInput(ctx, pf.latest(t))
		if err != nil {
			t.Fatalf("%s: RunInput: %v", name, err)
		}
		if in.HeavyMaxRuns != want {
			t.Fatalf("%s: HeavyMaxRuns = %d, want %d", name, in.HeavyMaxRuns, want)
		}
	}
	set := func(t *testing.T, heavyRuns int) {
		t.Helper()
		settings, err := pf.store.LadoDispatchSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		settings.MaxHeavyRuns = heavyRuns
		if _, err := pf.store.SetLadoDispatchSettings(ctx, settings, domain.LadoAuditEvent{
			At: pf.now, Actor: "api", Action: "dispatch.settings_changed", SubjectKind: "dispatch_settings", SubjectID: "global",
		}); err != nil {
			t.Fatal(err)
		}
	}

	wantRuns(t, "the default on 20 cores", 2)
	set(t, 3)
	wantRuns(t, "a set number", 3)
	set(t, 0)
	wantRuns(t, "off", 0)

	// The settings cannot be read: the worker still starts, with the
	// automatic value rather than the stored 0.
	if _, err := pf.raw.ExecContext(ctx, "DROP TABLE lado_dispatch_settings"); err != nil {
		t.Fatalf("drop the settings: %v", err)
	}
	if _, err := pf.store.LadoDispatchSettings(ctx); err == nil {
		t.Fatal("the settings still read after the table went")
	}
	wantRuns(t, "unreadable settings", 2)
}
