package ladoretention

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

// fakeClock is moved by the service's rests and by the fake store's work.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// fakeBatch is a batch the fake store gives once a pass is before through.
type fakeBatch struct {
	through, bytes int64
	rows           int
	took           time.Duration
}

type fakeStore struct {
	clock *fakeClock

	mu            sync.Mutex
	settings      domain.LadoChatRetention
	runs          map[domain.LadoRetentionRunKind]domain.LadoRetentionRun
	saved         []domain.LadoRetentionRun
	audits        []string
	conversations []string
	protection    domain.LadoChatRetentionProtection
	events        map[string][]fakeBatch
	outputs       map[string][]fakeBatch
	boundaries    []time.Time
	reads         []string
	writes        []string
	busy          bool
	size          domain.LadoDBSize
	freePages     int64
	checkpoints   int
	calls         []string

	readErr error
	onWrite func()
	compact func(ctx context.Context) (domain.LadoDBCompaction, error)
}

func (f *fakeStore) LadoChatRetention(context.Context) (domain.LadoChatRetention, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.settings, nil
}

func (f *fakeStore) SetLadoChatRetention(_ context.Context, settings domain.LadoChatRetention, audit domain.LadoAuditEvent) (domain.LadoChatRetention, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settings = settings
	f.audits = append(f.audits, audit.Action)
	return settings, nil
}

func (f *fakeStore) RequestLadoCompact(_ context.Context, audit domain.LadoAuditEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settings.CompactRequestedAt = &audit.At
	f.audits = append(f.audits, audit.Action)
	return nil
}

func (f *fakeStore) TakeLadoCompactRequest(_ context.Context, audit domain.LadoAuditEvent) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.settings.CompactRequestedAt == nil {
		return false, nil
	}
	f.settings.CompactRequestedAt = nil
	f.audits = append(f.audits, audit.Action)
	f.calls = append(f.calls, "take")
	return true, nil
}

func (f *fakeStore) LadoRetentionRuns(context.Context) (map[domain.LadoRetentionRunKind]domain.LadoRetentionRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[domain.LadoRetentionRunKind]domain.LadoRetentionRun{}
	for kind, run := range f.runs {
		out[kind] = run
	}
	return out, nil
}

func (f *fakeStore) SaveLadoRetentionRun(ctx context.Context, run domain.LadoRetentionRun, audit *domain.LadoAuditEvent) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.runs == nil {
		f.runs = map[domain.LadoRetentionRunKind]domain.LadoRetentionRun{}
	}
	f.runs[run.Kind] = run
	f.saved = append(f.saved, run)
	f.calls = append(f.calls, "save "+string(run.Outcome))
	if audit != nil {
		f.audits = append(f.audits, audit.Action)
	}
	return nil
}

func (f *fakeStore) LadoRetentionConversations(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.conversations), nil
}

func (f *fakeStore) LadoRetentionBusy(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.busy, nil
}

func (f *fakeStore) LadoRetentionProtection(context.Context, string) (domain.LadoChatRetentionProtection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.protection, nil
}

func (f *fakeStore) LadoRetentionEventBatch(ctx context.Context, id string, after int64, boundary time.Time) (domain.LadoRetentionBatch, error) {
	return f.read(ctx, "events", f.events, id, after, boundary)
}

func (f *fakeStore) LadoRetentionOutputBatch(ctx context.Context, id string, after int64, boundary time.Time) (domain.LadoRetentionBatch, error) {
	return f.read(ctx, "outputs", f.outputs, id, after, boundary)
}

func (f *fakeStore) read(ctx context.Context, kind string, from map[string][]fakeBatch, id string, after int64, boundary time.Time) (domain.LadoRetentionBatch, error) {
	if err := ctx.Err(); err != nil {
		return domain.LadoRetentionBatch{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readErr != nil {
		return domain.LadoRetentionBatch{}, f.readErr
	}
	f.reads = append(f.reads, fmt.Sprintf("%s %s after %d", id, kind, after))
	f.boundaries = append(f.boundaries, boundary)
	batches := from[id]
	for i, b := range batches {
		if b.through <= after {
			continue
		}
		f.clock.add(b.took)
		batch := domain.LadoRetentionBatch{
			ConversationID: id, Through: b.through, Done: i == len(batches)-1, Rows: b.rows, Bytes: b.bytes,
		}
		if kind == "outputs" {
			batch.DetailBytes = 10
		}
		return batch, nil
	}
	return domain.LadoRetentionBatch{ConversationID: id, Through: after, Done: true}, nil
}

func (f *fakeStore) WriteLadoRetentionBatch(ctx context.Context, batch domain.LadoRetentionBatch) (domain.LadoRetentionWrite, error) {
	if err := ctx.Err(); err != nil {
		return domain.LadoRetentionWrite{}, err
	}
	f.mu.Lock()
	f.writes = append(f.writes, fmt.Sprintf("%s through %d", batch.ConversationID, batch.Through))
	onWrite := f.onWrite
	f.mu.Unlock()
	if onWrite != nil {
		onWrite()
	}
	return domain.LadoRetentionWrite{EventsDeleted: int64(batch.Rows), FreedBytes: batch.Bytes}, nil
}

func (f *fakeStore) LadoDBSize(ctx context.Context) (domain.LadoDBSize, error) {
	if err := ctx.Err(); err != nil {
		return domain.LadoDBSize{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.size, nil
}

func (f *fakeStore) IncrementalVacuumLadoDB(ctx context.Context, maxPages int) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	n := min(f.freePages, int64(maxPages))
	f.freePages -= n
	f.size.PageCount -= n
	return n, nil
}

func (f *fakeStore) CheckpointLadoDB(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checkpoints++
	return true, nil
}

func (f *fakeStore) CompactLadoDB(ctx context.Context, _ string) (domain.LadoDBCompaction, error) {
	f.mu.Lock()
	f.calls = append(f.calls, "compact")
	compact := f.compact
	f.mu.Unlock()
	return compact(ctx)
}

func (f *fakeStore) RemoveLadoCompactFiles(string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "remove")
	return nil
}

// take returns what was recorded since the last take.
func (f *fakeStore) take(list *[]string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := *list
	*list = nil
	return out
}

func (f *fakeStore) lastRun(kind domain.LadoRetentionRunKind) domain.LadoRetentionRun {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs[kind]
}

// fixture is a service on a fake store and clock, whose rests only move the
// clock and are recorded.
type fixture struct {
	*Service
	store *fakeStore
	clock *fakeClock
	// stop ends the daemon's context.
	stop context.CancelFunc

	restMu sync.Mutex
	rests  []time.Duration
	onRest func(ctx context.Context, d time.Duration)
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	clock := &fakeClock{now: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	store := &fakeStore{
		clock:    clock,
		settings: domain.DefaultLadoChatRetention(),
		size:     domain.LadoDBSize{PageSize: 4096, PageCount: 1000, FreelistCount: 100},
	}
	f := &fixture{store: store, clock: clock}
	f.Service = New(Deps{
		Store: store, DataDir: "/data", Clock: clock.Now,
		FreeDisk: func(string) (uint64, error) { return 1 << 40, nil },
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	f.sleep = func(ctx context.Context, d time.Duration) {
		// The loop's own waits end only with the daemon.
		if d == f.firstRun || d == f.every {
			<-ctx.Done()
			return
		}
		f.restMu.Lock()
		f.rests = append(f.rests, d)
		onRest := f.onRest
		f.restMu.Unlock()
		f.clock.add(d)
		if onRest != nil {
			onRest(ctx, d)
		}
	}
	return f
}

// run starts the service; the test's end stops it.
func (f *fixture) run(t *testing.T) *fixture {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	f.stop = cancel
	f.Start(ctx)
	t.Cleanup(func() {
		cancel()
		f.Wait()
	})
	return f
}

// wait returns the state once no job runs.
func (f *fixture) wait(t *testing.T) View {
	t.Helper()
	f.mu.Lock()
	j := f.job
	f.mu.Unlock()
	if j != nil {
		select {
		case <-j.done:
		case <-time.After(10 * time.Second):
			t.Fatal("the job does not end")
		}
	}
	view, err := f.View(context.Background())
	if err != nil {
		t.Fatalf("view: %v", err)
	}
	return view
}

func (f *fixture) takeRests() []time.Duration {
	f.restMu.Lock()
	defer f.restMu.Unlock()
	out := f.rests
	f.rests = nil
	return out
}

func wantCode(t *testing.T, err error, kind apierr.Kind, code string) {
	t.Helper()
	var api *apierr.Error
	if !errors.As(err, &api) || api.Kind != kind || api.Code != code {
		t.Fatalf("error = %v, want kind %d and code %s", err, kind, code)
	}
}

func ptr[T any](v T) *T { return &v }
