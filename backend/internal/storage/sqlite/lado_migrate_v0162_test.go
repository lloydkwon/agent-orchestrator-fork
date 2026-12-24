package sqlite

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/pressly/goose/v3"
)

// v0162Migrations are the migrations upstream v0.16.2 brought to the fork
// (GitHub issue #108). 35 of them are numbered before the fork's last one.
var v0162Migrations = []int64{
	20261107222615402, 20261110081433531, 20261119200201916, 20261123085539604, 20261123090620327,
	20261123180000000, 20261125055918805, 20261125084210509, 20261126171748993, 20261126171749183,
	20261126171749354, 20261126224834572, 20261127085740884, 20261127183058106, 20261127190513090,
	20261128072745042, 20261128100000000, 20261128110000000, 20261128170539000, 20261129095254135,
	20261130123509238, 20261130152106684, 20261130152106924, 20261201073627152, 20261201214435151,
	20261202090404360, 20261202150000000, 20261203143023430, 20261203170000000, 20261204100000000,
	20261204100002889, 20261204164523378, 20261204194446022, 20261204194542788, 20261205071720950,
	20261205125655954, 20261205130000000, 20261206130229175, 20261208094931183, 20261208095001276,
	20261208165929682, 20261208193803682, 20261209221500000, 20261210073958715, 20261210221132980,
	20261213094616272, 20261213124755171, 20261213153049918, 20261213211941578, 20261213213340892,
	20261214200000000, 20261214200100000, 20261214200200000, 20261214200300000, 20261214200400000,
	20261214200500000, 20261214200600000, 20261215065337461, 20261215102110633, 20261216132855659,
	20261216135312664,
}

var forkMainDatabase struct {
	sync.Once
	image []byte
	err   error
}

// forkMainDatabaseCopy writes a database the fork's build before v0.16.2 left behind
// to a new data directory: 270 upstream migrations, then the LADO track.
func forkMainDatabaseCopy(t *testing.T) string {
	t.Helper()
	forkMainDatabase.Do(func() { forkMainDatabase.image, forkMainDatabase.err = buildForkMainDatabase(t.TempDir()) })
	if forkMainDatabase.err != nil {
		t.Fatalf("build the fork's v0.15.10 database: %v", forkMainDatabase.err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ao.db"), forkMainDatabase.image, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func buildForkMainDatabase(dir string) ([]byte, error) {
	upstream, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return nil, err
	}
	before := fstest.MapFS{}
	entries, err := fs.ReadDir(upstream, ".")
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		prefix, _, _ := strings.Cut(entry.Name(), "_")
		if version, err := strconv.ParseInt(prefix, 10, 64); err != nil || slices.Contains(v0162Migrations, version) {
			continue
		}
		body, err := fs.ReadFile(upstream, entry.Name())
		if err != nil {
			return nil, err
		}
		before[entry.Name()] = &fstest.MapFile{Data: body}
	}
	path := filepath.Join(dir, "ao.db")
	db, err := sql.Open("sqlite", "file:"+path+snapshotDSN)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, before, goose.WithLogger(goose.NopLogger()), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return nil, err
	}
	if err := upLadoTrack(context.Background(), db, provider); err != nil {
		return nil, err
	}
	if err := migrateLado(db); err != nil {
		return nil, err
	}
	if err := db.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

// seedForkMainRows writes what the upgrade must keep: LADO rows, a report of a
// session without a project (LADO 0027 stored it as NULL), and live workers
// with their "end when the PR merges" value off and on.
func seedForkMainRows(t *testing.T, dir string) {
	t.Helper()
	db := openLadoInspection(t, dir)
	mustExec(t, db, `INSERT INTO projects (id, path, registered_at) VALUES ('p', '/p', CURRENT_TIMESTAMP)`)
	mustExec(t, db, `INSERT INTO sessions (id, project_id, num, kind, client_request_id, terminate_on_pr_merge, is_terminated, created_at, updated_at, activity_last_at)
		VALUES ('lado-stays', 'p', 1, 'worker', 'lado:execution:1', 0, 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP),
		       ('lado-ends', 'p', 2, 'worker', 'lado:execution:2', 1, 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP),
		       ('lado-over', 'p', 3, 'worker', 'lado:execution:3', 0, 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP),
		       ('plain-off', 'p', 4, 'worker', '', 0, 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP),
		       ('plain-on', 'p', 5, 'worker', '', 1, 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP),
		       ('plain-merged', 'p', 6, 'worker', '', 0, 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP),
		       ('s', NULL, 1, 'worker', '', 0, 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`)
	mustExec(t, db, `INSERT INTO pr (url, session_id, number, pr_state, is_merged, updated_at)
		VALUES ('https://github.com/o/r/pull/1', 'plain-merged', 1, 'merged', 1, CURRENT_TIMESTAMP)`)
	insertLadoSnapshotFixture(t, db)
	insertLadoAuditFixture(t, db, "p")
	insertReport := `INSERT INTO reports (id, session_id, project_id, state, note, created_at, available_at)
		VALUES (?, ?, ?, 'checkpoint', 'note', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`
	mustExec(t, db, insertReport, "rpt_project", "plain-on", "p")
	mustExec(t, db, insertReport, "rpt_standalone", "s", nil)
	mustExec(t, db, `INSERT INTO report_outputs (report_id, position, kind, reference) VALUES ('rpt_standalone', 0, 'artifact', 'kept')`)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func ladoTableRows(t *testing.T, db *sql.DB) map[string]int {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM sqlite_schema WHERE type = 'table' AND name LIKE 'lado\_%' ESCAPE '\' AND name <> 'lado_goose_db_version'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, name := range names {
		counts[name] = countRows(t, db, "SELECT COUNT(*) FROM "+name)
	}
	return counts
}

func wantBothTracksApplied(t *testing.T, db *sql.DB) {
	t.Helper()
	const applied = `SELECT COUNT(DISTINCT version_id) FROM %s WHERE is_applied = 1 AND version_id > 0`
	if got := countRows(t, db, strings.Replace(applied, "%s", "goose_db_version", 1)); got != 331 {
		t.Errorf("upstream migrations applied = %d, want 331", got)
	}
	if got := countRows(t, db, strings.Replace(applied, "%s", ladoVersionTable, 1)); got != 31 {
		t.Errorf("LADO migrations applied = %d, want 31", got)
	}
	var check string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil || check != "ok" {
		t.Errorf("integrity_check = %q, %v", check, err)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM pragma_foreign_key_check`); got != 0 {
		t.Errorf("foreign_key_check = %d rows, want 0", got)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM pragma_table_info('reports') WHERE name = 'project_id' AND "notnull" = 1`); got != 1 {
		t.Error("reports.project_id is not upstream's NOT NULL column")
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM sqlite_schema WHERE type = 'trigger' AND name = 'report_outputs_pr_created_cdc' AND instr(sql, 'NULLIF(r.project_id') > 0`); got != 1 {
		t.Error("upstream's reported-PR trigger would copy a blank project into change_log")
	}
	if tableExists(t, db, ladoKeepOpenTable) {
		t.Errorf("%s is left behind", ladoKeepOpenTable)
	}
}

func wantForkMainRowsKept(t *testing.T, db *sql.DB, before map[string]int) {
	t.Helper()
	after := ladoTableRows(t, db)
	for name, count := range before {
		if after[name] != count {
			t.Errorf("%s has %d rows, want the %d it had", name, after[name], count)
		}
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM reports WHERE id = 'rpt_standalone' AND project_id = ''`); got != 1 {
		t.Error("the report without a project is not kept with a blank project")
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM reports WHERE typeof(project_id) = 'null'`); got != 0 {
		t.Errorf("%d reports still have a NULL project", got)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM report_outputs WHERE report_id = 'rpt_standalone'`); got != 1 {
		t.Error("the report without a project lost its output")
	}
	for id, want := range map[string]int{
		// LADO sessions keep what the fork decided for them.
		"lado-stays": 0, "lado-ends": 1, "lado-over": 0,
		// Others follow upstream's migration 20261210073958715.
		"plain-off": 1, "plain-on": 1, "plain-merged": 0,
	} {
		if got := countRows(t, db, `SELECT terminate_on_pr_merge FROM sessions WHERE id = '`+id+`'`); got != want {
			t.Errorf("%s: terminate_on_pr_merge = %d, want %d", id, got, want)
		}
	}
}

func TestLadoMigratesForkMainSchemaToV0162(t *testing.T) {
	if len(v0162Migrations) != 61 {
		t.Fatalf("v0162Migrations lists %d versions, want 61", len(v0162Migrations))
	}
	t.Run("the fork's database", func(t *testing.T) {
		dir := forkMainDatabaseCopy(t)
		seedForkMainRows(t, dir)
		db := openLadoInspection(t, dir)
		if got := countRows(t, db, `SELECT COUNT(DISTINCT version_id) FROM goose_db_version WHERE is_applied = 1 AND version_id > 0`); got != 270 {
			t.Fatalf("the fork's database has %d upstream migrations, want 270", got)
		}
		before := ladoTableRows(t, db)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		openAndClose(t, dir)
		openAndClose(t, dir)
		db = openLadoInspection(t, dir)
		wantBothTracksApplied(t, db)
		wantForkMainRowsKept(t, db, before)
	})
	t.Run("a new database", func(t *testing.T) {
		db := openLadoDatabase(t, 2)
		wantBothTracksApplied(t, db)
	})
}

// Upstream's track can stop right after 20261210073958715 turned every live
// worker's value on. The next Open still has to put LADO's values back.
func TestLadoKeepOpenValuesSurviveAnInterruptedUpgrade(t *testing.T) {
	dir := forkMainDatabaseCopy(t)
	seedForkMainRows(t, dir)
	db := openLadoInspection(t, dir)
	before := ladoTableRows(t, db)
	// The next migration creates this index, so it fails.
	mustExec(t, db, `CREATE INDEX idx_sessions_live_subagents ON sessions(id)`)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err := Open(dir); err == nil {
		_ = st.Close()
		t.Fatal("Open succeeded, want upstream's next migration to fail")
	}

	db = openLadoInspection(t, dir)
	if got := appliedVersion(t, db, "goose_db_version"); got != upstreamArchiveOnMergeVersion {
		t.Fatalf("the interrupted upgrade stopped at %d, want %d", got, upstreamArchiveOnMergeVersion)
	}
	if got := countRows(t, db, `SELECT terminate_on_pr_merge FROM sessions WHERE id = 'lado-stays'`); got != 1 {
		t.Fatal("upstream's migration did not turn the value on; this test no longer tests the restore")
	}
	mustExec(t, db, `DROP INDEX idx_sessions_live_subagents`)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	openAndClose(t, dir)
	db = openLadoInspection(t, dir)
	wantBothTracksApplied(t, db)
	wantForkMainRowsKept(t, db, before)
}

// A stop between the two steps of reshapeStandaloneReports leaves the column
// NOT NULL with NULL rows in it, which SQLite's own IS NULL no longer finds.
func TestLadoReportsReshapeSurvivesAnInterruption(t *testing.T) {
	dir := forkMainDatabaseCopy(t)
	seedForkMainRows(t, dir)
	db := openLadoInspection(t, dir)
	before := ladoTableRows(t, db)
	if err := declareReportProjectRequired(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM reports WHERE typeof(project_id) = 'null'`); got != 1 {
		t.Fatalf("NULL projects after the declaration changed = %d, want 1", got)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	openAndClose(t, dir)
	db = openLadoInspection(t, dir)
	wantBothTracksApplied(t, db)
	wantForkMainRowsKept(t, db, before)
}
