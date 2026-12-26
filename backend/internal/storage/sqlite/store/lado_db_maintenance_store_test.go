package store_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/store"
)

// fill writes rows of 8 KiB text each.
func (f *retentionFixture) fill(t *testing.T, rows int) {
	t.Helper()
	f.exec(t, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO conversation_provider_events (conversation_id, session_id, method, payload_json, received_at)
		SELECT ?, ?, 'message.delta', hex(randomblob(4096)), ? FROM n`, rows, f.conversation, f.session, f.now.AddDate(0, 0, -20))
}

func (f *retentionFixture) path(t *testing.T) string {
	t.Helper()
	var path string
	if err := f.raw.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	return path
}

func (f *retentionFixture) fileSize(t *testing.T) int64 {
	t.Helper()
	if done, err := f.s.CheckpointLadoDB(context.Background()); err != nil || !done {
		t.Fatalf("checkpoint = %t, %v", done, err)
	}
	info, err := os.Stat(f.path(t))
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

func (f *retentionFixture) dbSize(t *testing.T) domain.LadoDBSize {
	t.Helper()
	size, err := f.s.LadoDBSize(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return size
}

func (f *retentionFixture) tempDir(t *testing.T) string {
	t.Helper()
	var dir string
	if err := f.raw.QueryRow(`PRAGMA temp_store_directory`).Scan(&dir); err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return dir
}

func (f *retentionFixture) turnOrder(t *testing.T) []string {
	t.Helper()
	rows, err := f.raw.Query(`SELECT id FROM conversation_turns ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ids
}

// On an auto_vacuum NONE file a clean only leaves free pages; a compaction
// makes the file smaller and incremental, and from then on an incremental
// vacuum after a clean does.
func TestCompactLadoDBThenIncrementalVacuum(t *testing.T) {
	f := newRetentionFixture(t)
	ctx := context.Background()
	// LADO fork: upstream's migration 20261028124744441 makes every database
	// incremental (agent-orchestrator-fork#93); a file from before it was NONE,
	// as made here. One statement, so the pragma and VACUUM share a connection.
	f.exec(t, `PRAGMA auto_vacuum = NONE; VACUUM`)
	// Turns whose rowids have gaps and do not follow their ids.
	for _, id := range []string{"z", "a", "m", "b", "y"} {
		f.turn(t, id, "completed", id, f.now.AddDate(0, 0, -1))
	}
	f.exec(t, `DELETE FROM conversation_turns WHERE id = 'a'`)
	f.turn(t, "c", "completed", "c", f.now.AddDate(0, 0, -2))
	order := f.turnOrder(t)
	f.fill(t, 600)
	full := f.fileSize(t)
	if size := f.dbSize(t); size.AutoVacuum != 0 || size.TotalBytes() != full || size.LiveBytes() > full {
		t.Fatalf("size = %+v, want auto_vacuum 0 and %d bytes", size, full)
	}

	f.clean(t, f.s.LadoRetentionEventBatch, f.boundary(t, 14))
	if pages, err := f.s.IncrementalVacuumLadoDB(ctx, 2000); err != nil || pages != 0 {
		t.Fatalf("incremental vacuum without auto_vacuum = %d, %v", pages, err)
	}
	if size := f.dbSize(t); f.fileSize(t) != full || size.FreeBytes() < 4<<20 {
		t.Fatalf("a clean alone changed the file: %+v, was %d bytes", size, full)
	}

	// What a dead daemon left is removed, and nothing else in the folder.
	data := filepath.Join(t.TempDir(), "it's 100%? #데이터")
	temp := filepath.Join(data, "lado-compact")
	if err := os.MkdirAll(temp, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{filepath.Join(temp, "packed.db"), filepath.Join(data, "other")} {
		if err := os.WriteFile(name, []byte("left"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	result, err := f.s.CompactLadoDB(ctx, data)
	if err != nil || !result.Vacuumed {
		t.Fatalf("compact = %+v, %v", result, err)
	}
	info, err := os.Stat(f.path(t))
	if err != nil {
		t.Fatal(err)
	}
	size := f.dbSize(t)
	if info.Size() >= full/2 || info.Size() != size.TotalBytes() || size != result.After || size.FreelistCount != 0 ||
		size.AutoVacuum != domain.LadoAutoVacuumIncremental || result.Before.TotalBytes() != full {
		t.Fatalf("file = %d bytes, was %d; size %+v, result %+v", info.Size(), full, size, result)
	}
	if got := f.turnOrder(t); !slices.Equal(got, order) {
		t.Fatalf("turn order = %v, want %v", got, order)
	}
	if dir := f.tempDir(t); dir != "" {
		t.Fatalf("temp_store_directory = %q, want none", dir)
	}
	if _, err := os.Stat(temp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary folder is left: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "other")); err != nil {
		t.Fatalf("another file of the data folder: %v", err)
	}

	f.fill(t, 600)
	full = f.fileSize(t)
	f.clean(t, f.s.LadoRetentionEventBatch, f.boundary(t, 14))
	if pages, err := f.s.IncrementalVacuumLadoDB(ctx, 0); err != nil || pages != 0 {
		t.Fatalf("incremental vacuum of no pages = %d, %v", pages, err)
	}
	if pages, err := f.s.IncrementalVacuumLadoDB(ctx, 100); err != nil || pages < 100 || pages > 102 {
		t.Fatalf("incremental vacuum of 100 pages = %d, %v", pages, err)
	}
	for f.dbSize(t).FreelistCount > 0 {
		pages, err := f.s.IncrementalVacuumLadoDB(ctx, 2000)
		if err != nil || pages == 0 {
			t.Fatalf("incremental vacuum = %d, %v", pages, err)
		}
	}
	if got := f.fileSize(t); got >= full/2 {
		t.Fatalf("file after the incremental vacuum = %d bytes, was %d", got, full)
	}
	if got := f.turnOrder(t); !slices.Equal(got, order) {
		t.Fatalf("turn order = %v, want %v", got, order)
	}
	// A second compaction of an incremental file works too.
	if result, err := f.s.CompactLadoDB(ctx, data); err != nil || !result.Vacuumed {
		t.Fatalf("second compact = %+v, %v", result, err)
	}
	var check string
	if err := f.raw.QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil || check != "ok" {
		t.Fatalf("integrity check = %q, %v", check, err)
	}
}

// LADO fork (agent-orchestrator-fork#93): a database of this fork is
// incremental from upstream's migration on, so a clean and an incremental
// vacuum give the space back without a compaction, and a compaction, through
// upstream's timestamp wrapper of the writer connection, still packs it.
func TestIncrementalDatabaseShrinksWithoutACompaction(t *testing.T) {
	f := newRetentionFixture(t)
	ctx := context.Background()
	if got := f.dbSize(t).AutoVacuum; got != domain.LadoAutoVacuumIncremental {
		t.Fatalf("auto_vacuum of a new database = %d, want incremental", got)
	}
	f.fill(t, 600)
	full := f.fileSize(t)
	f.clean(t, f.s.LadoRetentionEventBatch, f.boundary(t, 14))
	for f.dbSize(t).FreelistCount > 0 {
		pages, err := f.s.IncrementalVacuumLadoDB(ctx, 2000)
		if err != nil || pages == 0 {
			t.Fatalf("incremental vacuum = %d, %v", pages, err)
		}
	}
	if got := f.fileSize(t); got >= full/2 {
		t.Fatalf("file after the clean = %d bytes, was %d", got, full)
	}

	f.fill(t, 300)
	f.exec(t, `DELETE FROM conversation_provider_events WHERE id % 2 = 0`)
	before := f.dbSize(t)
	result, err := f.s.CompactLadoDB(ctx, t.TempDir())
	if err != nil || !result.Vacuumed || result.Before != before {
		t.Fatalf("compact = %+v, %v; before %+v", result, err, before)
	}
	if size := f.dbSize(t); size.FreelistCount != 0 || size.AutoVacuum != domain.LadoAutoVacuumIncremental || size.PageCount > before.PageCount {
		t.Fatalf("size after the compaction = %+v, was %+v", size, before)
	}
	var check string
	if err := f.raw.QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil || check != "ok" {
		t.Fatalf("integrity check = %q, %v", check, err)
	}
}

// A compaction that is stopped, or runs out of time, returns soon and leaves
// the rows, auto_vacuum and the temporary folder setting as they were; writes
// go on, also into a compaction that then ends.
func TestCompactLadoDBStopsAndTimesOut(t *testing.T) {
	f := newRetentionFixture(t)
	f.fill(t, 3000)
	size := f.dbSize(t)
	var sum int64
	checksum := `SELECT TOTAL(unicode(payload_json)) + COUNT(*) FROM conversation_provider_events`
	if err := f.raw.QueryRow(checksum).Scan(&sum); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	// A folder someone set before comes back.
	previous := t.TempDir()
	f.exec(t, `PRAGMA temp_store_directory = '`+previous+`'`)
	t.Cleanup(func() { _, _ = f.raw.Exec(`PRAGMA temp_store_directory = ''`) })

	for name, tc := range map[string]struct {
		ctx  func() (context.Context, context.CancelFunc)
		want error
	}{
		"stopped": {func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(10*time.Millisecond, cancel)
			return ctx, cancel
		}, context.Canceled},
		"timed out": {func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 10*time.Millisecond)
		}, context.DeadlineExceeded},
		"already stopped": {func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, cancel
		}, context.Canceled},
	} {
		ctx, cancel := tc.ctx()
		began := time.Now()
		result, err := f.s.CompactLadoDB(ctx, data)
		cancel()
		if took := time.Since(began); took > 5*time.Second {
			t.Errorf("%s: took %s", name, took)
		}
		if !errors.Is(err, tc.want) || result.Vacuumed {
			t.Fatalf("%s: %+v, %v; want %v", name, result, err, tc.want)
		}
		if got := f.dbSize(t); got != size {
			t.Errorf("%s: size = %+v, want %+v", name, got, size)
		}
		var got int64
		if err := f.raw.QueryRow(checksum).Scan(&got); err != nil || got != sum {
			t.Errorf("%s: rows changed: %d, want %d (%v)", name, got, sum, err)
		}
		if left, err := os.ReadDir(data); err != nil || len(left) != 0 {
			t.Errorf("%s: left %v, %v", name, left, err)
		}
		if dir := f.tempDir(t); dir != previous {
			t.Errorf("%s: temp_store_directory = %q, want %q", name, dir, previous)
		}
		if _, err := f.s.AppendLadoAuditEvent(context.Background(), sampleLadoAuditEvent("after."+name)); err != nil {
			t.Errorf("%s: write after it: %v", name, err)
		}
		size = f.dbSize(t)
	}

	if result, err := f.s.CompactLadoDB(context.Background(), data); err != nil || !result.Vacuumed {
		t.Fatalf("compact after the stops = %+v, %v", result, err)
	}
	if got := f.dbSize(t).AutoVacuum; got != domain.LadoAutoVacuumIncremental {
		t.Fatalf("auto_vacuum = %d", got)
	}
}

// lateStopConnector opens connections on which SQLite takes statement and the
// caller still gets the end of its context back, because stop comes in between.
type lateStopConnector struct {
	base           driver.Driver
	dsn, statement string
	stop           context.CancelFunc
}

func (c lateStopConnector) Driver() driver.Driver { return c.base }

func (c lateStopConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.base.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return lateStopConn{conn.(sqliteTestConn), c}, nil
}

type sqliteTestConn interface {
	driver.Conn
	driver.ExecerContext
	driver.QueryerContext
}

type lateStopConn struct {
	sqliteTestConn
	connector lateStopConnector
}

func (c lateStopConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	result, err := c.sqliteTestConn.ExecContext(ctx, query, args)
	if err != nil || query != c.connector.statement {
		return result, err
	}
	c.connector.stop()
	return nil, ctx.Err()
}

// A stop that comes when SQLite has already taken the temporary folder puts the
// old one back too: the setting is the process's, and the folder is removed
// (agent-orchestrator-fork#110).
func TestCompactLadoDBStoppedWhileSettingTheTemporaryFolder(t *testing.T) {
	f := newRetentionFixture(t)
	data, previous := t.TempDir(), t.TempDir()
	f.exec(t, `PRAGMA temp_store_directory = '`+previous+`'`)
	t.Cleanup(func() { _, _ = f.raw.Exec(`PRAGMA temp_store_directory = ''`) })
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	writer := sql.OpenDB(lateStopConnector{
		base:      f.raw.Driver(),
		dsn:       "file:" + f.path(t),
		statement: `PRAGMA temp_store_directory = '` + filepath.Join(data, "lado-compact") + `'`,
		stop:      stop,
	})
	defer func() { _ = writer.Close() }()

	_, err := store.NewStore(writer, f.raw).CompactLadoDB(ctx, data)
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "restore") {
		t.Fatalf("compact = %v, want only %v", err, context.Canceled)
	}
	if dir := f.tempDir(t); dir != previous {
		t.Fatalf("temp_store_directory = %q, want %q", dir, previous)
	}
	if result, err := f.s.CompactLadoDB(context.Background(), data); err != nil || !result.Vacuumed {
		t.Fatalf("the next compact = %+v, %v", result, err)
	}
}
