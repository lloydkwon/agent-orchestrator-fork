package ladoretention

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

func TestCleanWalksEveryConversationAndRests(t *testing.T) {
	f := newFixture(t)
	f.store.conversations = []string{"a", "b"}
	f.store.events = map[string][]fakeBatch{"a": {
		{through: 10, rows: 3, bytes: 100, took: 300 * time.Millisecond},
		{through: 20, took: 40 * time.Millisecond},
		{through: 30, rows: 1, bytes: 5},
	}}
	f.store.outputs = map[string][]fakeBatch{"b": {{through: 7, rows: 2, bytes: 50}}}
	f.store.freePages = 4500
	f.store.size.AutoVacuum = domain.LadoAutoVacuumIncremental
	f.run(t)

	if _, err := f.Clean(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	view := f.wait(t)
	if got, want := f.store.take(&f.store.writes), []string{"a through 10", "a through 30", "b through 7"}; !slices.Equal(got, want) {
		t.Fatalf("writes = %v, want %v", got, want)
	}
	// A batch rests as long as it took and at least 100 ms. A read without
	// rows counts toward the next rest.
	if got, want := f.takeRests(), []time.Duration{300 * time.Millisecond, 100 * time.Millisecond, 100 * time.Millisecond}; !slices.Equal(got[:3], want) {
		t.Fatalf("rests = %v, want first %v", got, want)
	}
	run := view.LastClean
	if run == nil || run.Outcome != domain.LadoRetentionCompleted || run.StartedBy != domain.LadoRetentionStartedManual ||
		run.EventsDeleted != 6 || run.FreedBytes != 155 || run.DBBytesBefore != 4096*1000 || run.DBBytesAfter != 4096*(1000-4500) {
		t.Fatalf("result = %+v", run)
	}
	if f.store.freePages != 0 || f.store.checkpoints != 1 {
		t.Fatalf("free pages %d, checkpoints %d", f.store.freePages, f.store.checkpoints)
	}
	if got, want := f.store.take(&f.store.audits), []string{AuditCleanStarted, AuditCleanFinished}; !slices.Equal(got, want) {
		t.Fatalf("audits = %v, want %v", got, want)
	}
	// What a crash in the middle leaves was stored before the first write.
	if first := f.store.saved[0]; first.Outcome != domain.LadoRetentionInterrupted {
		t.Fatalf("first stored result = %+v", first)
	}
	// The boundary of events is 14 days back and of outputs 30.
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if got := f.store.boundaries[0]; !got.Equal(now.AddDate(0, 0, -14)) {
		t.Fatalf("events boundary = %s", got)
	}

	// Cleaned events are not read again; activities are, as one can have been
	// passed over.
	f.store.take(&f.store.reads)
	if _, err := f.Clean(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	f.wait(t)
	want := []string{"a events after 30", "a outputs after 0", "b events after 0", "b outputs after 0"}
	if got := f.store.take(&f.store.reads); !slices.Equal(got, want) {
		t.Fatalf("reads = %v, want %v", got, want)
	}
}

func TestCleanGoesSlowerWhileATurnRuns(t *testing.T) {
	f := newFixture(t)
	f.store.conversations = []string{"a"}
	f.store.events = map[string][]fakeBatch{"a": {{through: 1, rows: 1, took: 200 * time.Millisecond}, {through: 2, rows: 1, took: time.Millisecond}}}
	f.store.busy = true
	f.store.freePages = 10
	f.run(t)
	if _, err := f.Clean(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	f.wait(t)
	if got, want := f.takeRests()[:2], []time.Duration{1800 * time.Millisecond, 500 * time.Millisecond}; !slices.Equal(got, want) {
		t.Fatalf("rests = %v, want %v", got, want)
	}
	// Bringing the log into the file would wait for the running chat's reads.
	if f.store.checkpoints != 0 {
		t.Fatalf("checkpoints = %d", f.store.checkpoints)
	}
}

// manyBatches are batches of one row and bytes each.
func manyBatches(n int, bytes int64, took time.Duration) []fakeBatch {
	out := make([]fakeBatch, n)
	for i := range out {
		out[i] = fakeBatch{through: int64(i + 1), rows: 1, bytes: bytes, took: took}
	}
	return out
}

func TestAutomaticCleanIsLimitedAndGoesOn(t *testing.T) {
	const batch = 8 << 20
	for name, tc := range map[string]struct {
		busy bool
		took time.Duration
		// writes is how many batches one run writes.
		writes int
	}{
		// A rest is 100 ms and 500 ms: the size comes first.
		"idle size": {false, 0, (1 << 30) / batch},
		"busy size": {true, 0, (128 << 20) / batch},
		// A batch of a second rests one, and nine while busy.
		"idle time": {false, time.Second, 30},
		"busy time": {true, time.Second, 3},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.store.settings.Enabled = true
			f.store.busy = tc.busy
			f.store.conversations = []string{"a", "b"}
			f.store.events = map[string][]fakeBatch{
				"a": manyBatches(1, batch, 0), "b": manyBatches(200, batch, tc.took),
			}
			f.run(t)
			f.autoClean(context.Background())
			if got := len(f.store.take(&f.store.writes)); got < tc.writes || got > tc.writes+1 {
				t.Fatalf("wrote %d batches, want %d", got, tc.writes)
			}
			run := f.store.lastRun(domain.LadoRetentionRunClean)
			if run.Outcome != domain.LadoRetentionLimited || run.StartedBy != domain.LadoRetentionStartedAuto {
				t.Fatalf("result = %+v", run)
			}
			if audits := f.store.take(&f.store.audits); len(audits) != 0 {
				t.Fatalf("an automatic clean audited %v", audits)
			}
			// The next one goes on in the conversation it stopped in.
			f.store.take(&f.store.reads)
			f.autoClean(context.Background())
			if got := f.store.take(&f.store.reads)[0]; got == "b events after 0" || got[:8] != "b events" {
				t.Fatalf("the next run starts with %q", got)
			}
		})
	}
}

func TestManualCleanHasNoLimit(t *testing.T) {
	f := newFixture(t)
	f.store.busy = true
	f.store.conversations = []string{"a"}
	f.store.events = map[string][]fakeBatch{"a": manyBatches(300, 8<<20, time.Second)}
	f.run(t)
	if _, err := f.Clean(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if view := f.wait(t); view.LastClean.Outcome != domain.LadoRetentionCompleted || len(f.store.writes) != 300 {
		t.Fatalf("result = %+v after %d writes", view.LastClean, len(f.store.writes))
	}
}

// An automatic clean that changes nothing does not hide an earlier result.
func TestAutomaticCleanKeepsTheLastResult(t *testing.T) {
	f := newFixture(t)
	f.store.settings.Enabled = true
	f.store.conversations = []string{"a"}
	f.run(t)
	f.autoClean(context.Background())
	if run := f.store.lastRun(domain.LadoRetentionRunClean); run.Outcome != domain.LadoRetentionCompleted {
		t.Fatalf("the first result = %+v", run)
	}
	f.autoClean(context.Background())
	f.autoClean(context.Background())
	if len(f.store.saved) != 1 {
		t.Fatalf("stored %d results, want 1", len(f.store.saved))
	}
	// A failure shows, and the next clean run replaces it.
	f.store.readErr = errors.New("disk I/O error")
	f.autoClean(context.Background())
	if run := f.store.lastRun(domain.LadoRetentionRunClean); run.Outcome != domain.LadoRetentionFailed || run.Reason != "disk I/O error" {
		t.Fatalf("failed result = %+v", run)
	}
	f.store.readErr = nil
	f.autoClean(context.Background())
	if run := f.store.lastRun(domain.LadoRetentionRunClean); run.Outcome != domain.LadoRetentionCompleted {
		t.Fatalf("result after the failure = %+v", run)
	}
}

// Turning the automatic clean off ends a running one before its next batch,
// and a longer period holds from the next batch on.
func TestCleanReadsTheSettingsForEachBatch(t *testing.T) {
	f := newFixture(t)
	f.store.settings.Enabled = true
	f.store.conversations = []string{"a"}
	f.store.events = map[string][]fakeBatch{"a": manyBatches(10, 1, 0)}
	f.store.onWrite = func() {
		f.store.mu.Lock()
		defer f.store.mu.Unlock()
		switch len(f.store.writes) {
		case 2:
			f.store.settings.EventDays = 60
		case 4:
			f.store.settings.Enabled = false
		}
	}
	f.run(t)
	f.autoClean(context.Background())
	if len(f.store.writes) != 4 {
		t.Fatalf("wrote %d batches, want 4", len(f.store.writes))
	}
	if run := f.store.lastRun(domain.LadoRetentionRunClean); run.Outcome != domain.LadoRetentionStopped || run.EventsDeleted != 4 {
		t.Fatalf("result = %+v", run)
	}
	if got := f.store.boundaries[1].Sub(f.store.boundaries[2]); got < 45*24*time.Hour {
		t.Fatalf("the boundary moved by %s", got)
	}
}

func TestCleanStopsBeforeProtectedTurns(t *testing.T) {
	f := newFixture(t)
	open := f.clock.Now().AddDate(0, 0, -100)
	f.store.protection.OpenSince = open
	f.store.conversations = []string{"a"}
	f.run(t)
	if _, err := f.Clean(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	f.wait(t)
	for _, boundary := range f.store.boundaries {
		if !boundary.Equal(open) {
			t.Fatalf("boundary = %s, want %s", boundary, open)
		}
	}
}

func TestStopAndTheDaemonsEndStopAClean(t *testing.T) {
	for name, end := range map[string]func(f *fixture){
		"stop": func(f *fixture) {
			if view, err := f.Stop(context.Background()); err != nil || (view.Job != nil && !view.Job.Stopping) {
				panic("stop")
			}
		},
		"daemon": func(f *fixture) { f.stop() },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.store.conversations = []string{"a"}
			f.store.events = map[string][]fakeBatch{"a": manyBatches(10, 1, 0)}
			resting := make(chan struct{})
			var once sync.Once
			f.onRest = func(ctx context.Context, _ time.Duration) {
				once.Do(func() { close(resting) })
				<-ctx.Done()
			}
			f.run(t)
			if _, err := f.Clean(context.Background(), true); err != nil {
				t.Fatal(err)
			}
			<-resting
			view, err := f.View(context.Background())
			if err != nil || view.Job == nil || view.Job.Kind != JobClean || view.Job.Written.EventsDeleted != 1 ||
				view.Job.Conversations != 1 || view.LastClean != nil {
				t.Fatalf("view = %+v, %v", view, err)
			}
			end(f)
			view = f.wait(t)
			if view.Job != nil || view.LastClean == nil || view.LastClean.Outcome != domain.LadoRetentionStopped || view.LastClean.EventsDeleted != 1 {
				t.Fatalf("result = %+v", view.LastClean)
			}
			if name == "daemon" {
				f.Wait()
				_, err := f.Clean(context.Background(), true)
				wantCode(t, err, apierr.KindUnavailable, CodeStopping)
			}
		})
	}
}

func TestOnlyOneJobAndTheAutomaticGivesWay(t *testing.T) {
	f := newFixture(t)
	f.store.settings.Enabled = true
	f.store.conversations = []string{"a"}
	f.store.events = map[string][]fakeBatch{"a": manyBatches(3, 1, 0)}
	resting := make(chan struct{}, 10)
	var hold sync.Mutex
	held := true
	f.onRest = func(ctx context.Context, _ time.Duration) {
		hold.Lock()
		h := held
		hold.Unlock()
		if h {
			resting <- struct{}{}
			<-ctx.Done()
		}
	}
	_, err := f.Count(context.Background())
	wantCode(t, err, apierr.KindUnavailable, CodeStopping)
	f.run(t)
	autoDone := make(chan struct{})
	go func() {
		defer close(autoDone)
		f.autoClean(context.Background())
	}()
	<-resting
	// The developer's clean takes the automatic one's place.
	view, err := f.Clean(context.Background(), true)
	if err != nil || view.Job == nil || view.Job.StartedBy != domain.LadoRetentionStartedManual {
		t.Fatalf("view = %+v, %v", view, err)
	}
	<-autoDone
	<-resting
	_, err = f.Count(context.Background())
	wantCode(t, err, apierr.KindConflict, CodeBusy)
	_, err = f.Clean(context.Background(), true)
	wantCode(t, err, apierr.KindConflict, CodeBusy)
	// An automatic clean waits for its next time.
	f.autoClean(context.Background())
	hold.Lock()
	held = false
	hold.Unlock()
	if _, err := f.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if view := f.wait(t); view.LastClean.StartedBy != domain.LadoRetentionStartedManual {
		t.Fatalf("result = %+v", view.LastClean)
	}
	// Both stopped ones kept what they did; the next one ends the rest.
	if _, err := f.Clean(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	f.wait(t)
	if want := []string{"a through 1", "a through 2", "a through 3"}; !slices.Equal(f.store.writes, want) {
		t.Fatalf("writes = %v, want %v", f.store.writes, want)
	}
}

// Another writer gets the write lock between the batches: it commits before
// the clean ends, however much there is to clean.
func TestOtherWritersCommitBetweenTheBatches(t *testing.T) {
	f := newFixture(t)
	f.store.conversations = []string{"a"}
	f.store.events = map[string][]fakeBatch{"a": manyBatches(20, 1, 0)}
	var writeMu sync.Mutex
	committed := make(chan int, 1)
	f.store.onWrite = func() {
		// The clean's transaction holds the lock a while; a chat's write that
		// comes meanwhile waits for it.
		writeMu.Lock()
		defer writeMu.Unlock()
		f.store.mu.Lock()
		writes := len(f.store.writes)
		f.store.mu.Unlock()
		if writes == 3 {
			go func() {
				writeMu.Lock()
				defer writeMu.Unlock()
				f.store.mu.Lock()
				defer f.store.mu.Unlock()
				committed <- len(f.store.writes)
			}()
		}
		time.Sleep(time.Millisecond)
	}
	f.onRest = func(context.Context, time.Duration) { time.Sleep(5 * time.Millisecond) }
	f.run(t)
	if _, err := f.Clean(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	view := f.wait(t)
	if at := <-committed; at >= 20 || view.LastClean.EventsDeleted != 20 {
		t.Fatalf("the other write committed after %d of %d batches", at, view.LastClean.EventsDeleted)
	}
}

// A batch that does not move would be read for ever.
func TestCleanFailsWhenItDoesNotGoOn(t *testing.T) {
	f := newFixture(t)
	f.store.conversations = []string{"a"}
	f.run(t)
	f.deps.Store = &stuckStore{f.store}
	if _, err := f.Clean(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if view := f.wait(t); view.LastClean.Outcome != domain.LadoRetentionFailed {
		t.Fatalf("result = %+v", view.LastClean)
	}
}

type stuckStore struct{ *fakeStore }

func (s *stuckStore) LadoRetentionEventBatch(_ context.Context, id string, after int64, _ time.Time) (domain.LadoRetentionBatch, error) {
	return domain.LadoRetentionBatch{ConversationID: id, Through: after}, nil
}

func TestCountFindsWhatACleanWouldFreeAndWritesNothing(t *testing.T) {
	f := newFixture(t)
	f.store.conversations = []string{"a", "b"}
	f.store.events = map[string][]fakeBatch{"a": {{through: 1, rows: 3, bytes: 100}, {through: 2, rows: 1, bytes: 20}}}
	f.store.outputs = map[string][]fakeBatch{"b": {{through: 1, rows: 2, bytes: 7}}}
	var during View
	var once sync.Once
	f.onRest = func(ctx context.Context, _ time.Duration) {
		once.Do(func() { during, _ = f.View(ctx) })
	}
	f.run(t)
	if _, err := f.Count(context.Background()); err != nil {
		t.Fatal(err)
	}
	view := f.wait(t)
	if e := during.Estimate; during.Job == nil || during.Job.Kind != JobCount || e == nil || e.EventRows != 3 || e.Outcome != "" || !e.FinishedAt.IsZero() {
		t.Fatalf("view during the count = %+v, estimate %+v", during, e)
	}
	want := Estimate{
		EventRows: 4, EventBytes: 120, OutputRows: 2, OutputBytes: 7, DetailBytes: 10,
		StartedAt: view.Estimate.StartedAt, FinishedAt: view.Estimate.FinishedAt, Outcome: domain.LadoRetentionCompleted,
	}
	if *view.Estimate != want || want.FinishedAt.IsZero() {
		t.Fatalf("estimate = %+v, want %+v", *view.Estimate, want)
	}
	if len(f.store.writes)+len(f.store.saved)+len(f.store.audits)+f.store.checkpoints != 0 || len(f.cursors) != 0 {
		t.Fatalf("a count wrote: %+v", f.store)
	}

	// Another period, and a clean, make it out of date.
	if view, err := f.SetSettings(context.Background(), SettingsChange{EventDays: ptr(20)}); err != nil || !view.Estimate.Stale {
		t.Fatalf("view = %+v, %v", view, err)
	}
	if _, err := f.Count(context.Background()); err != nil {
		t.Fatal(err)
	}
	if view := f.wait(t); view.Estimate.Stale {
		t.Fatal("a new count is stale")
	}
	if _, err := f.Clean(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if view := f.wait(t); !view.Estimate.Stale {
		t.Fatal("the count before a clean is not stale")
	}
}

func TestCountEndsAtItsLimit(t *testing.T) {
	f := newFixture(t)
	f.store.conversations = []string{"a"}
	f.store.events = map[string][]fakeBatch{"a": manyBatches(1000, 10, time.Second)}
	f.run(t)
	if _, err := f.Count(context.Background()); err != nil {
		t.Fatal(err)
	}
	view := f.wait(t)
	// Ten minutes of a second's read and a second's rest.
	if e := view.Estimate; e.Outcome != domain.LadoRetentionLimited || e.EventRows != 300 || e.FinishedAt.Sub(e.StartedAt) != 10*time.Minute {
		t.Fatalf("estimate = %+v", e)
	}
}
