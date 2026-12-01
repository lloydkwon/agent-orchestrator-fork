package daemon

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	scmobserve "github.com/aoagents/agent-orchestrator/backend/internal/observe/scm"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladowatch"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

// LADO fork (issue #27): the SCM observer tells the worker watch of a LADO
// worker it keeps failing to tell of its PR's changes; over the real store
// the run raises one delivery alert, whose line the orchestrator gets, and a
// later run raises its own.
func TestLadoDeliveryAlertIsRaisedOnceARunInTheStore(t *testing.T) {
	ctx := context.Background()
	store := sqlitetest.MustOpen(t)
	at := time.Now().UTC().Truncate(time.Second)
	worker := seedLadoConflictWorker(t, store, "single", domain.HarnessClaudeCode, domain.ActivityIdle, at)
	var alerter scmobserve.DeliveryAlerter = ladowatch.New(ladowatch.Deps{Store: store, Log: slog.New(slog.DiscardHandler)})

	first := at.Add(-10 * time.Minute)
	// The observer tells a run once; told again, as after a failed write,
	// it adds nothing.
	for i, failures := range []int{11, 12} {
		if err := alerter.LifecycleDeliveryFailing(ctx, worker, failures, first, at.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatalf("tell the run (%d failures): %v", failures, err)
		}
	}
	alerts := deliveryAlerts(t, store, "lado-task-1")
	if len(alerts) != 1 {
		t.Fatalf("delivery alerts of one run = %+v, want one", alerts)
	}
	want := "LADO 알림: 이슈 #12 세션 " + string(worker) + " 에게 CI·리뷰 결과를 11번 연달아 전하지 못함 — 데몬 로그에서 이유를 확인하세요"
	if got := alerts[0].Line(12); got != want || alerts[0].SessionID != worker || alerts[0].Level != 1 {
		t.Fatalf("alert = %+v line %q, want level 1 of %s with %q", alerts[0], got, worker, want)
	}

	// A run after a delivery that went through is a new alert.
	later := at.Add(time.Hour)
	if err := alerter.LifecycleDeliveryFailing(ctx, worker, 3, later, later.Add(10*time.Minute)); err != nil {
		t.Fatalf("tell the later run: %v", err)
	}
	if alerts := deliveryAlerts(t, store, "lado-task-1"); len(alerts) != 2 || alerts[0].Level != 2 || alerts[0].Value != 3 {
		t.Fatalf("delivery alerts after a later run = %+v, want a level 2 alert", alerts)
	}

	// A session of no LADO execution raises nothing.
	if err := alerter.LifecycleDeliveryFailing(ctx, "plain-1", 3, first, at); err != nil {
		t.Fatalf("tell a plain session: %v", err)
	}
	if alerts := deliveryAlerts(t, store, "lado-task-1"); len(alerts) != 2 {
		t.Fatalf("a plain session changed the task's alerts: %+v", alerts)
	}
}

// deliveryAlerts reads a task's delivery alerts, newest first.
func deliveryAlerts(t *testing.T, store interface {
	ListLadoAlertsByTask(context.Context, domain.LadoTaskID) ([]domain.LadoAlert, error)
}, task domain.LadoTaskID) []domain.LadoAlert {
	t.Helper()
	all, err := store.ListLadoAlertsByTask(context.Background(), task)
	if err != nil {
		t.Fatalf("list the task's alerts: %v", err)
	}
	var out []domain.LadoAlert
	for _, a := range all {
		if a.Kind == domain.LadoAlertDeliveryFailed {
			out = append(out, a)
		}
	}
	return out
}
