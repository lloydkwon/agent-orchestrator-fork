package sessionmanager

import (
	"context"
	"errors"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// A real Kill marks the row terminated and then keeps the session's guard
// through its workspace cleanup (issue #249). While it is stopped there the
// reaper's guard is busy and its callback does not run; once Kill is done the
// callback runs.
func TestLadoReapGuardWaitsForKillToFinishItsCleanup(t *testing.T) {
	m, st, _, ws := newManager()
	rec := mkLive("mer-1")
	rec.ClientRequestID = "lado:lado-queue-1/1"
	st.sessions[rec.ID] = rec
	calls := 0
	reap := func(context.Context) error { calls++; return nil }
	hooked := false
	ws.destroyHook = func() {
		hooked = true
		if !st.sessions[rec.ID].IsTerminated {
			t.Error("the row should already be terminated when the workspace goes")
		}
		got, err := m.WithEndedLadoRunSession(ctx, rec.ID, reap)
		if got != LadoReapBusy || err != nil {
			t.Errorf("during Kill's cleanup = %v %v, want busy", got, err)
		}
	}
	if _, err := m.Kill(ctx, rec.ID); err != nil {
		t.Fatalf("kill: %v", err)
	}
	if !hooked || calls != 0 {
		t.Fatalf("hooked=%v calls=%d, want the hook run and no callback", hooked, calls)
	}
	got, err := m.WithEndedLadoRunSession(ctx, rec.ID, reap)
	if got != LadoReapRan || err != nil || calls != 1 {
		t.Fatalf("after Kill = %v %v calls=%d, want ran once", got, err, calls)
	}
	// The guard is released again: a restore could take it now.
	if err := m.beginAgentOperation(ctx, rec.ID, agentOperationRestore); err != nil {
		t.Fatalf("the reaper kept the guard: %v", err)
	}
	m.endAgentOperation(rec.ID, agentOperationRestore)
}

// Only an ended LADO execution worker is a target; a live one (a part worker
// waiting for its review), a missing row, a plan worker and a plain session
// are not. A guard another operation holds is busy, and fn's error comes
// back with ran.
func TestLadoReapGuardTargets(t *testing.T) {
	m, st, _, _ := newManager()
	ended := func(id domain.SessionID, crid string, terminated bool) {
		st.sessions[id] = domain.SessionRecord{ID: id, ProjectID: "mer", ClientRequestID: crid, IsTerminated: terminated}
	}
	ended("worker", "lado:lado-queue-1/1", true)
	ended("part-waiting", domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: "lado-queue-1", Role: domain.LadoRolePart, Part: "scm", Attempt: 1}), false)
	ended("plan", domain.LadoPlanWorkerClientRequestID("req-1", domain.LadoPlanRoleDesigner, 1), true)
	ended("plain", "", true)
	for id, want := range map[domain.SessionID]LadoReapGuard{
		"worker": LadoReapRan, "part-waiting": LadoReapNotTarget, "plan": LadoReapNotTarget,
		"plain": LadoReapNotTarget, "missing": LadoReapNotTarget, "": LadoReapNotTarget,
	} {
		ran := false
		got, err := m.WithEndedLadoRunSession(ctx, id, func(context.Context) error { ran = true; return nil })
		if got != want || err != nil || ran != (want == LadoReapRan) {
			t.Errorf("%q = %v %v ran=%v, want %v", id, got, err, ran, want)
		}
	}

	for _, kind := range []agentOperationKind{agentOperationRestore, agentOperationResume, agentOperationHibernate, agentOperationKill} {
		if err := m.beginAgentOperation(ctx, "worker", kind); err != nil {
			t.Fatal(err)
		}
		got, err := m.WithEndedLadoRunSession(ctx, "worker", func(context.Context) error {
			t.Errorf("%s: ran under another operation", kind)
			return nil
		})
		m.endAgentOperation("worker", kind)
		if got != LadoReapBusy || err != nil {
			t.Errorf("%s held = %v %v, want busy", kind, got, err)
		}
	}

	release, ok := m.AcquireSessionInput("worker")
	if !ok {
		t.Fatal("input lease refused")
	}
	if got, _ := m.WithEndedLadoRunSession(ctx, "worker", func(context.Context) error { return nil }); got != LadoReapBusy {
		t.Errorf("with an admitted input = %v, want busy", got)
	}
	release()

	boom := errors.New("boom")
	if got, err := m.WithEndedLadoRunSession(ctx, "worker", func(context.Context) error { return boom }); got != LadoReapRan || !errors.Is(err, boom) {
		t.Errorf("fn error = %v %v", got, err)
	}

	st.getSessionErr = errors.New("disk gone")
	if got, err := m.WithEndedLadoRunSession(ctx, "worker", func(context.Context) error { return nil }); got != LadoReapBusy || err == nil {
		t.Errorf("unreadable row = %v %v, want busy with the error", got, err)
	}
}

// While the reaper holds the guard, a restore is refused rather than started
// under it.
func TestLadoReapGuardRefusesARestoreMeanwhile(t *testing.T) {
	m, st, _, _ := newManager()
	st.sessions["worker"] = domain.SessionRecord{ID: "worker", ProjectID: "mer", ClientRequestID: "lado:lado-queue-1/1", IsTerminated: true}
	got, err := m.WithEndedLadoRunSession(ctx, "worker", func(context.Context) error {
		if err := m.beginAgentOperation(ctx, "worker", agentOperationRestore); !errors.Is(err, errAgentOperationInProgress) {
			t.Errorf("restore under the reaper's guard = %v, want in progress", err)
		}
		return nil
	})
	if got != LadoReapRan || err != nil {
		t.Fatalf("= %v %v", got, err)
	}
}
