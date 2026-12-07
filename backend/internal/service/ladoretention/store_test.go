package ladoretention

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

var _ Store = (*sqlite.Store)(nil)

// realFixture is the service on a real database with 600 old events of 8 KiB.
type realFixture struct {
	*Service
	store *sqlite.Store
	raw   *sql.DB
	now   time.Time
}

func newRealFixture(t *testing.T) *realFixture {
	t.Helper()
	dir := t.TempDir()
	store := sqlitetest.MustOpenAt(t, dir)
	raw, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "ao.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	ctx := context.Background()
	now := time.Now().UTC()
	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "p", Path: filepath.Join(dir, "p"), RegisteredAt: now}); err != nil {
		t.Fatal(err)
	}
	session, err := store.CreateSession(ctx, domain.SessionRecord{
		ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeChat,
		Activity:  domain.Activity{State: domain.ActivityActive, LastActivityAt: now},
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	conversation, err := store.CreateConversation(ctx, "c", domain.ConversationScopeSession, "p", session.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 600)
		INSERT INTO conversation_provider_events (conversation_id, session_id, method, payload_json, received_at)
		SELECT ?, ?, 'message.delta', hex(randomblob(4096)), ? FROM n`, conversation.ID, session.ID, now.AddDate(0, 0, -20)); err != nil {
		t.Fatal(err)
	}
	s := New(Deps{
		Store: store, DataDir: dir, FreeDisk: func(string) (uint64, error) { return 1 << 40, nil },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return &realFixture{Service: s, store: store, raw: raw, now: now}
}

func (f *realFixture) count(t *testing.T, query string) int {
	t.Helper()
	var n int
	if err := f.raw.QueryRow(query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// fingerprint is everything a clean could change.
func (f *realFixture) fingerprint(t *testing.T) string {
	t.Helper()
	var out string
	if err := f.raw.QueryRow(`SELECT
		(SELECT count(*) || ':' || sum(length(payload_json)) || ':' || min(id) FROM conversation_provider_events)
		|| '/' || (SELECT count(*) FROM lado_chat_retention_runs) || '/' || (SELECT count(*) FROM lado_audit_events)
		|| '/' || (SELECT count(*) FROM change_log)`).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *realFixture) lastRun(t *testing.T, kind domain.LadoRetentionRunKind) domain.LadoRetentionRun {
	t.Helper()
	runs, err := f.store.LadoRetentionRuns(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return runs[kind]
}

// With the default settings the automatic clean changes no row.
func TestDefaultSettingsChangeNothing(t *testing.T) {
	f := newRealFixture(t)
	before := f.fingerprint(t)
	ctx, cancel := context.WithCancel(context.Background())
	waits := 0
	f.sleep = func(context.Context, time.Duration) {
		if waits++; waits == 4 {
			cancel()
		}
	}
	f.Start(ctx)
	<-ctx.Done()
	f.Wait()
	if waits != 4 {
		t.Fatalf("the loop waited %d times", waits)
	}
	if after := f.fingerprint(t); after != before {
		t.Fatalf("the rows went from %s to %s", before, after)
	}
}

// A chat's write commits while a clean rests between two batches.
func TestRealWritesCommitDuringAClean(t *testing.T) {
	f := newRealFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		f.Wait()
	}()
	// The write comes in the third rest, with left events to go.
	var rests, left int
	var writeErr error
	f.sleep = func(ctx context.Context, d time.Duration) {
		if d == f.firstRun {
			sleepContext(ctx, d)
			return
		}
		if rests++; rests != 3 {
			return
		}
		writeCtx, done := context.WithTimeout(ctx, 5*time.Second)
		defer done()
		writeErr = f.store.UpsertProject(writeCtx, domain.ProjectRecord{ID: "chat", Path: "/chat", RegisteredAt: f.now})
		_ = f.raw.QueryRow(`SELECT count(*) FROM conversation_provider_events`).Scan(&left)
	}
	f.deps.Store = &shortBatches{f.store}
	f.Start(ctx)
	if _, err := f.Clean(ctx, true); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	j := f.job
	f.mu.Unlock()
	if j != nil {
		<-j.done
	}
	if writeErr != nil || left != 585 {
		t.Fatalf("the write = %v with %d events left, want 585", writeErr, left)
	}
	run := f.lastRun(t, domain.LadoRetentionRunClean)
	if run.Outcome != domain.LadoRetentionCompleted || run.EventsDeleted != 600 || f.count(t, `SELECT count(*) FROM conversation_provider_events`) != 0 {
		t.Fatalf("result = %+v", run)
	}
}

// shortBatches gives the real store's batches five rows at a time.
type shortBatches struct{ *sqlite.Store }

func (s *shortBatches) LadoRetentionEventBatch(ctx context.Context, id string, after int64, boundary time.Time) (domain.LadoRetentionBatch, error) {
	batch, err := s.Store.LadoRetentionEventBatch(ctx, id, after, boundary)
	if err != nil || len(batch.DeleteEvents) <= 5 {
		return batch, err
	}
	batch.DeleteEvents = batch.DeleteEvents[:5]
	batch.Rows, batch.Through, batch.Done = 5, batch.DeleteEvents[4], false
	return batch, nil
}

// A requested compaction runs once at the next start. From then on a clean
// makes the file smaller itself.
func TestRealCompactionAndClean(t *testing.T) {
	f := newRealFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		f.Wait()
	}()
	// LADO fork (agent-orchestrator-fork#93): upstream's migration
	// 20261028124744441 makes a new database incremental; a file from before
	// it is NONE, as made here, so auto_vacuum tells whether a compaction ran.
	if _, err := f.raw.Exec(`PRAGMA auto_vacuum = NONE; VACUUM`); err != nil {
		t.Fatal(err)
	}
	before := f.fingerprint(t)
	if _, err := f.RequestCompact(ctx, true); err != nil {
		t.Fatal(err)
	}
	// A stop and a time limit leave everything as it was, take moments, and
	// the daemon goes on writing.
	for _, end := range []domain.LadoRetentionRunOutcome{domain.LadoRetentionTimedOut, domain.LadoRetentionStopped} {
		if _, err := f.RequestCompact(ctx, true); err != nil {
			t.Fatal(err)
		}
		startCtx, stop := context.WithCancel(ctx)
		f.compactTimeout = domain.LadoCompactTimeout
		if end == domain.LadoRetentionTimedOut {
			f.compactTimeout = time.Nanosecond
		}
		f.deps.Store = &stoppingStore{Store: f.store, stop: func() {
			if end == domain.LadoRetentionStopped {
				stop()
			}
		}}
		started := time.Now()
		f.CompactAtStartup(startCtx)
		stop()
		if took := time.Since(started); took > 5*time.Second {
			t.Fatalf("%s took %s", end, took)
		}
		size, err := f.store.LadoDBSize(ctx)
		if err != nil || size.AutoVacuum != 0 {
			t.Fatalf("size = %+v, %v", size, err)
		}
		if run := f.lastRun(t, domain.LadoRetentionRunCompact); run.Outcome != end {
			t.Fatalf("result = %+v, want %s", run, end)
		}
		if n := f.count(t, `SELECT count(*) FROM conversation_provider_events`); n != 600 {
			t.Fatalf("%d events are left of %s", n, before)
		}
		var temp string
		if err := f.raw.QueryRow(`PRAGMA temp_store_directory`).Scan(&temp); err == nil && temp != "" {
			t.Fatalf("temp_store_directory = %q", temp)
		}
	}
	f.deps.Store = f.store
	f.compactTimeout = domain.LadoCompactTimeout

	if _, err := f.RequestCompact(ctx, true); err != nil {
		t.Fatal(err)
	}
	f.CompactAtStartup(ctx)
	size, err := f.store.LadoDBSize(ctx)
	if err != nil || size.AutoVacuum != domain.LadoAutoVacuumIncremental {
		t.Fatalf("size = %+v, %v", size, err)
	}
	if run := f.lastRun(t, domain.LadoRetentionRunCompact); run.Outcome != domain.LadoRetentionCompleted || run.DBBytesAfter != size.TotalBytes() {
		t.Fatalf("result = %+v", run)
	}
	if settings, err := f.Settings(ctx); err != nil || settings.CompactRequestedAt != nil {
		t.Fatalf("settings = %+v, %v", settings, err)
	}

	f.Start(ctx)
	if _, err := f.Clean(ctx, true); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	j := f.job
	f.mu.Unlock()
	if j != nil {
		<-j.done
	}
	run := f.lastRun(t, domain.LadoRetentionRunClean)
	if run.Outcome != domain.LadoRetentionCompleted || run.EventsDeleted != 600 || run.DBBytesAfter > run.DBBytesBefore-4<<20 {
		t.Fatalf("result = %+v", run)
	}
}

// stoppingStore stops the daemon as a compaction starts.
type stoppingStore struct {
	*sqlite.Store
	stop func()
}

func (s *stoppingStore) CompactLadoDB(ctx context.Context, dataDir string) (domain.LadoDBCompaction, error) {
	s.stop()
	return s.Store.CompactLadoDB(ctx, dataDir)
}
