package ladoqueue

import (
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// fakeHeavyWaits is the contract's HeavyRuns side (ladoheavy.Board.Waited)
// for these tests: how long each session waited for its heavy run turns.
type fakeHeavyWaits struct {
	mu     sync.Mutex
	waited map[domain.SessionID]time.Duration
}

func (f *fakeHeavyWaits) Waited(session domain.SessionID) time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.waited[session]
}

func (f *fakeHeavyWaits) set(session domain.SessionID, waited time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.waited[session] = waited
}

// #118: a worker's deadline moves by the time it waited for heavy run turns;
// once the moved deadline passes, it is stopped as before.
func TestLadoDeadlineMovesByTheHeavyWait(t *testing.T) {
	f := newFixture(t)
	waits := &fakeHeavyWaits{waited: map[domain.SessionID]time.Duration{}}
	f.svc.deps.HeavyRuns = waits
	deadline := t0.Add(-10 * time.Minute)
	run := func(session domain.SessionID) domain.LadoExecution {
		return domain.LadoExecution{SessionID: session, TaskID: "task-1", Attempt: 1, StartedAt: deadline.Add(-8 * time.Hour), DeadlineAt: deadline}
	}
	f.store.overdue = []domain.LadoExecution{run("proj-1-3"), run("proj-1-4"), run("proj-1-5")}
	waits.set("proj-1-3", 15*time.Minute) // moved to t0+5m
	waits.set("proj-1-4", 5*time.Minute)  // moved to t0-5m: past
	// proj-1-5 never waited.

	f.tick(t, t0)
	if kills := f.sessions.killed(); !reflect.DeepEqual(kills, []domain.SessionID{"proj-1-4", "proj-1-5"}) {
		t.Fatalf("stopped %v, want the workers whose moved deadline passed", kills)
	}

	// The waiting worker's moved deadline passes later.
	f.tick(t, t0.Add(6*time.Minute))
	if kills := f.sessions.killed(); !reflect.DeepEqual(kills, []domain.SessionID{"proj-1-4", "proj-1-5", "proj-1-3"}) {
		t.Fatalf("stopped %v, want proj-1-3 once its moved deadline passed", kills)
	}
	runs, events := f.store.timedOut()
	for _, exec := range runs {
		if exec.TimedOutAt.IsZero() {
			t.Fatalf("%s not timed out: %+v", exec.SessionID, runs)
		}
	}
	if len(events) != 3 {
		t.Fatalf("audit events %d, want 3", len(events))
	}
}
