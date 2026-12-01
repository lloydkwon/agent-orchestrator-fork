package ladowatch

import (
	"context"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// The observer's run of delivery failures raises one alert of the LADO
// worker; the same run told again adds nothing, a later run is a new level,
// and a session of no LADO execution raises none (issue #27).
func TestDeliveryFailingRaisesOneAlertARun(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	first := t0
	if err := f.svc.LifecycleDeliveryFailing(ctx, worker1, 11, first, first.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	// The observer told the same run again, as after a failed alert write.
	if err := f.svc.LifecycleDeliveryFailing(ctx, worker1, 12, first, first.Add(11*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if n := f.countAlerts(domain.LadoAlertDeliveryFailed); n != 1 {
		t.Fatalf("delivery alerts of one run = %d, want 1", n)
	}
	a := f.store.alerts[0]
	if a.TaskID != task1 || a.SessionID != worker1 || a.Level != 1 || a.Value != 11 || !a.CreatedAt.Equal(first.Add(10*time.Minute)) {
		t.Fatalf("alert = %+v, want task-1's worker at level 1 after 11 failures", a)
	}

	// A run after a delivery that went through is told again, one level up.
	second := first.Add(time.Hour)
	if err := f.svc.LifecycleDeliveryFailing(ctx, worker1, 4, second, second.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if n := f.countAlerts(domain.LadoAlertDeliveryFailed); n != 2 || f.store.alerts[1].Level != 2 || f.store.alerts[1].Value != 4 {
		t.Fatalf("alerts after a second run = %+v, want a level 2 alert", f.store.alerts)
	}

	// A session that runs no LADO execution is the observer's log only.
	if err := f.svc.LifecycleDeliveryFailing(ctx, "not-lado", 3, first, first.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(f.store.alerts) != 2 {
		t.Fatalf("a session of no LADO execution raised an alert: %+v", f.store.alerts)
	}
}
