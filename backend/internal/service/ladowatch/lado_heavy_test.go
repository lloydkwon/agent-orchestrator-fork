package ladowatch

import (
	"slices"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// heavyWait is one wait for a heavy run turn; a zero end is a wait going on.
type heavyWait struct{ start, end time.Time }

// fakeHeavyRuns is the contract's HeavyRuns side (ladoheavy.Board.WaitedSince)
// for these tests: it counts only the waits after since.
type fakeHeavyRuns struct {
	clock func() time.Time
	waits map[domain.SessionID][]heavyWait
}

func (f *fakeHeavyRuns) WaitedSince(session domain.SessionID, since time.Time) time.Duration {
	var waited time.Duration
	for _, w := range f.waits[session] {
		start, end := w.start, w.end
		if end.IsZero() {
			end = f.clock()
		}
		if start.Before(since) {
			start = since
		}
		if end.After(start) {
			waited += end.Sub(start)
		}
	}
	return waited
}

func (f *fixture) withHeavyWaits(waits ...heavyWait) *fakeHeavyRuns {
	heavy := &fakeHeavyRuns{clock: func() time.Time { return f.now }, waits: map[domain.SessionID][]heavyWait{worker1: waits}}
	f.svc.deps.HeavyRuns = heavy
	return heavy
}

func (f *fixture) wantQuietWatch(when string) {
	f.t.Helper()
	if len(f.msgs.texts()) != 0 || len(f.store.alertKinds()) != 0 || f.watch().StallState != domain.LadoStallNone {
		f.t.Fatalf("%s: sent %v, alerts %v, watch %+v; want nothing", when, f.msgs.texts(), f.store.alertKinds(), f.watch().LadoWatchStall)
	}
}

// #118: a worker that waits for its heavy run turn is neither stalled nor
// past the background limit, however long the line is, whether or not AO
// knows of its background work.
func TestLadoHeavyWaitIsNeitherAStallNorOverdue(t *testing.T) {
	overdue := domain.LadoWatchDefaults().BackgroundOverdue()
	for name, known := range map[string]bool{"background known": true, "background unknown": false} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.withHeavyWaits(heavyWait{start: t0})
			if known {
				f.runInBackground(t0)
			}
			f.tick(t0.Add(domain.LadoWatchDefaults().Stall()))
			f.tick(t0.Add(overdue))
			f.tick(t0.Add(3 * overdue))
			f.wantQuietWatch("while it waits")
		})
	}
}

// #118: the time a worker holds its turn counts, so a run that hangs in its
// turn, which keeps every other worker waiting, still alerts.
func TestLadoHeavyRunPastTheLimitInItsTurnAlertsOverdue(t *testing.T) {
	f := newFixture(t)
	overdue := domain.LadoWatchDefaults().BackgroundOverdue()
	turn := t0.Add(5 * time.Hour)
	f.withHeavyWaits(heavyWait{start: t0, end: turn})
	f.runInBackground(t0)

	f.tick(t0.Add(overdue))
	f.tick(turn.Add(overdue - time.Minute))
	f.wantQuietWatch("before the run itself passed the limit")

	f.tick(turn.Add(overdue))
	if !slices.Equal(f.store.alertKinds(), []domain.LadoAlertKind{domain.LadoAlertBackgroundOverdue}) || len(f.msgs.texts()) != 0 {
		t.Fatalf("alerts %v, sent %v; want one background_overdue and no nudge", f.store.alertKinds(), f.msgs.texts())
	}
	if a, want := f.store.alerts[0], int64(overdue/time.Minute); a.Value != want || a.Threshold != want {
		t.Fatalf("alert %+v, want the minutes the run took without its wait, %d", a, want)
	}
}

// #118: once the wait is over, the quiet time is shorter by the wait and no
// more: a wait from before the worker went quiet takes nothing off.
func TestLadoHeavyWaitMovesTheStallByTheWaitOnly(t *testing.T) {
	f := newFixture(t)
	stall := domain.LadoWatchDefaults().Stall()
	const waited = 3 * time.Hour
	f.withHeavyWaits(heavyWait{start: t0.Add(-2 * time.Hour), end: t0.Add(waited)})

	f.tick(t0.Add(stall))
	f.tick(t0.Add(waited + stall - time.Minute))
	f.wantQuietWatch("before the stall time after the wait")

	f.tick(t0.Add(waited + stall))
	if !slices.Equal(f.msgs.texts(), []string{domain.LadoWakeStallNudgeText}) || f.watch().StallState != domain.LadoStallStalled {
		t.Fatalf("a stall time after the wait: sent %v, watch %+v; want the nudge", f.msgs.texts(), f.watch().LadoWatchStall)
	}
	if a, want := f.store.alerts[0], int64(stall/time.Minute); a.Kind != domain.LadoAlertStallNudged || a.Value != want {
		t.Fatalf("alert %+v, want the quiet minutes without the wait, %d", a, want)
	}
}
