package sqlite

import (
	"context"
	"database/sql"
	"fmt"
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

// v0163Migrations are the migrations upstream v0.16.3 brought to the fork
// (GitHub issue #114). Two of them are numbered before the fork's last one.
var v0163Migrations = []int64{
	20261215114559574, 20261215125113438, 20261217141834809, 20261217160000000, 20261217205044000,
	20261218190633118, 20261219043000000, 20261219163000000, 20261219170000000, 20261219190000000,
	20261219200000000, 20261219210000000, 20261220024236444, 20261220092013000, 20261220140754261,
	20261220211156101, 20261220215437495, 20261221090000000, 20261221150535087, 20261222063955221,
	20261222090000782, 20261223095155257, 20261223150657288, 20261223155716666, 20261224060000000,
	20261224100449762, 20261224165821249, 20261224171214639, 20261224200401603, 20261225053208824,
	20261225195901742, 20261225210433599, 20261226075709114, 20261226145254391, 20261228153519405,
}

// forkBuild is a build of the fork that an upgrade starts from.
type forkBuild struct {
	name string
	// later lists the upstream migrations the build did not have yet. They
	// are a set, not a ceiling: some are numbered before the build's last one.
	later []int64
	// upstream counts the upstream migrations the build had.
	upstream int
	// finished says the build's Open already ran finishLadoAfterUpstream, so
	// its reports hold upstream's blank project and its live workers follow
	// upstream's 20261210073958715.
	finished bool

	once  sync.Once
	image []byte
	err   error
}

var (
	// 270 upstream migrations, then the LADO track.
	forkBeforeV0162 = &forkBuild{name: "v0.15.10", later: slices.Concat(v0162Migrations, v0163Migrations), upstream: 270}
	// Fork main at 5b6fc2e75: 331 upstream migrations, then the LADO track.
	forkBeforeV0163 = &forkBuild{name: "v0.16.2", later: v0163Migrations, upstream: 331, finished: true}
)

// forkMainDatabaseCopy writes a database the given build of the fork left
// behind to a new data directory.
func forkMainDatabaseCopy(t *testing.T, build *forkBuild) string {
	t.Helper()
	build.once.Do(func() { build.image, build.err = buildForkMainDatabase(t.TempDir(), build) })
	if build.err != nil {
		t.Fatalf("build the fork's %s database: %v", build.name, build.err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ao.db"), build.image, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func buildForkMainDatabase(dir string, build *forkBuild) ([]byte, error) {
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
		if version, err := strconv.ParseInt(prefix, 10, 64); err != nil || slices.Contains(build.later, version) {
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
	if build.finished {
		if err := finishLadoAfterUpstream(context.Background(), db); err != nil {
			return nil, err
		}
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
// session without a project (a NULL project under LADO 0027, upstream's blank
// since v0.16.2), and live workers with their "end when the PR merges" value
// off and on.
func seedForkMainRows(t *testing.T, dir string, build *forkBuild) {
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
	var standaloneProject any
	if build.finished {
		standaloneProject = ""
	}
	mustExec(t, db, insertReport, "rpt_standalone", "s", standaloneProject)
	mustExec(t, db, `INSERT INTO report_outputs (report_id, position, kind, reference) VALUES ('rpt_standalone', 0, 'artifact', 'kept')`)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// ladoTableRows reads every LADO table whole, a row as one string, so an
// upgrade is held to the rows and the values it started with.
func ladoTableRows(t *testing.T, db *sql.DB) map[string][]string {
	t.Helper()
	names, err := db.Query(`SELECT name FROM sqlite_schema WHERE type = 'table' AND name LIKE 'lado\_%' ESCAPE '\' AND name <> 'lado_goose_db_version'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = names.Close() }()
	var tables []string
	for names.Next() {
		var name string
		if err := names.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if err := names.Err(); err != nil {
		t.Fatal(err)
	}
	contents := map[string][]string{}
	for _, table := range tables {
		contents[table] = tableRows(t, db, table)
	}
	return contents
}

func tableRows(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	rows, err := db.Query(`SELECT * FROM ` + quoteSQLiteIdent(table) + ` ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	read := []string{}
	for rows.Next() {
		values := make([]any, len(columns))
		targets := make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			t.Fatal(err)
		}
		read = append(read, fmt.Sprintf("%q", values))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return read
}

func wantBothTracksApplied(t *testing.T, db *sql.DB) {
	t.Helper()
	const applied = `SELECT COUNT(DISTINCT version_id) FROM %s WHERE is_applied = 1 AND version_id > 0`
	if got := countRows(t, db, strings.Replace(applied, "%s", "goose_db_version", 1)); got != 366 {
		t.Errorf("upstream migrations applied = %d, want 366", got)
	}
	if got := countRows(t, db, strings.Replace(applied, "%s", ladoVersionTable, 1)); got != 32 {
		t.Errorf("LADO migrations applied = %d, want 32", got)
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
	// LADO 0021 widened these two CHECKs in the stored schema.
	if got := countRows(t, db, `SELECT COUNT(*) FROM sqlite_schema WHERE type = 'table' AND name IN ('lado_plan_requests', 'lado_plan_revisions') AND instr(sql, '''issue''') > 0`); got != 2 {
		t.Errorf("%d of the two plan tables still take an issue plan, want 2", got)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM sqlite_schema WHERE type = 'trigger' AND name LIKE 'lado\_cdc\_%' ESCAPE '\'`); got != len(ladoCDCTriggers) {
		t.Errorf("LADO change triggers = %d, want %d", got, len(ladoCDCTriggers))
	}
}

func wantForkMainRowsKept(t *testing.T, db *sql.DB, build *forkBuild, before map[string][]string) {
	t.Helper()
	after := ladoTableRows(t, db)
	for name, rows := range before {
		if !slices.Equal(after[name], rows) {
			t.Errorf("%s holds %q, want the rows it had: %q", name, after[name], rows)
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
	// A build before v0.16.2 meets upstream's 20261210073958715, which turns
	// the value on for every live worker that has no merged PR.
	plainOff := 1
	if build.finished {
		plainOff = 0
	}
	for id, want := range map[string]int{
		// LADO sessions keep what the fork decided for them.
		"lado-stays": 0, "lado-ends": 1, "lado-over": 0,
		"plain-off": plainOff, "plain-on": 1, "plain-merged": 0,
	} {
		if got := countRows(t, db, `SELECT terminate_on_pr_merge FROM sessions WHERE id = '`+id+`'`); got != want {
			t.Errorf("%s: terminate_on_pr_merge = %d, want %d", id, got, want)
		}
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM sessions WHERE id IN ('lado-stays', 'lado-ends') AND is_terminated = 0 AND kind = 'worker'`); got != 2 {
		t.Errorf("%d of the two live LADO workers are still live workers, want 2", got)
	}
}

// upgradedForkDatabase seeds a database of the given build, opens it twice
// with this build and returns it with the LADO rows it had before.
func upgradedForkDatabase(t *testing.T, build *forkBuild) (*sql.DB, map[string][]string) {
	t.Helper()
	dir := forkMainDatabaseCopy(t, build)
	seedForkMainRows(t, dir, build)
	db := openLadoInspection(t, dir)
	if got := countRows(t, db, `SELECT COUNT(DISTINCT version_id) FROM goose_db_version WHERE is_applied = 1 AND version_id > 0`); got != build.upstream {
		t.Fatalf("the fork's %s database has %d upstream migrations, want %d", build.name, got, build.upstream)
	}
	before := ladoTableRows(t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	openAndClose(t, dir)
	openAndClose(t, dir)
	return openLadoInspection(t, dir), before
}

func TestLadoMigratesForkMainSchemaToV0162(t *testing.T) {
	if len(v0162Migrations) != 61 {
		t.Fatalf("v0162Migrations lists %d versions, want 61", len(v0162Migrations))
	}
	t.Run("the fork's database", func(t *testing.T) {
		db, before := upgradedForkDatabase(t, forkBeforeV0162)
		wantBothTracksApplied(t, db)
		wantForkMainRowsKept(t, db, forkBeforeV0162, before)
	})
	t.Run("a new database", func(t *testing.T) {
		db := openLadoDatabase(t, 2)
		wantBothTracksApplied(t, db)
	})
}

// Fork main before the v0.16.3 sync (GitHub issue #114): upstream's 35 new
// migrations rebuild three tables, rewrite CHECKs in the stored schema of
// reports and sessions, and drop the bot tables and columns.
func TestLadoMigratesForkMainSchemaToV0163(t *testing.T) {
	if len(v0163Migrations) != 35 {
		t.Fatalf("v0163Migrations lists %d versions, want 35", len(v0163Migrations))
	}
	db, before := upgradedForkDatabase(t, forkBeforeV0163)
	wantBothTracksApplied(t, db)
	wantForkMainRowsKept(t, db, forkBeforeV0163, before)
	for _, gone := range []string{"bots", "bot_repos", "session_bot_repos"} {
		if tableExists(t, db, gone) {
			t.Errorf("upstream's drop_bots left %s", gone)
		}
	}
}

// An upgrade to v0.16.3 can stop once upstream's track is up to date, before
// LADO's work after it: here a list an earlier build left unreadable stops
// finishLadoAfterUpstream. The next Open still finishes.
func TestLadoFinishesAnUpgradeThatStoppedAfterUpstream(t *testing.T) {
	dir := forkMainDatabaseCopy(t, forkBeforeV0163)
	seedForkMainRows(t, dir, forkBeforeV0163)
	db := openLadoInspection(t, dir)
	before := ladoTableRows(t, db)
	mustExec(t, db, `CREATE TABLE `+ladoKeepOpenTable+` (unreadable TEXT)`)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err := Open(dir); err == nil {
		_ = st.Close()
		t.Fatal("Open succeeded, want LADO's work after upstream's track to fail")
	}

	db = openLadoInspection(t, dir)
	if got := countRows(t, db, `SELECT COUNT(DISTINCT version_id) FROM goose_db_version WHERE is_applied = 1 AND version_id > 0`); got != 366 {
		t.Fatalf("the interrupted upgrade applied %d upstream migrations, want all 366", got)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM sqlite_schema WHERE type = 'trigger' AND name LIKE 'lado\_cdc\_%' ESCAPE '\'`); got != 0 {
		t.Fatalf("the interrupted upgrade left %d LADO change triggers, want none; this test no longer stops before LADO's work", got)
	}
	mustExec(t, db, `DROP TABLE `+ladoKeepOpenTable)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	openAndClose(t, dir)
	db = openLadoInspection(t, dir)
	wantBothTracksApplied(t, db)
	wantForkMainRowsKept(t, db, forkBeforeV0163, before)
}

// Upstream's track can stop right after 20261210073958715 turned every live
// worker's value on. The next Open still has to put LADO's values back.
func TestLadoKeepOpenValuesSurviveAnInterruptedUpgrade(t *testing.T) {
	dir := forkMainDatabaseCopy(t, forkBeforeV0162)
	seedForkMainRows(t, dir, forkBeforeV0162)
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
	wantForkMainRowsKept(t, db, forkBeforeV0162, before)
}

// A stop between the two steps of reshapeStandaloneReports leaves the column
// NOT NULL with NULL rows in it, which SQLite's own IS NULL no longer finds.
func TestLadoReportsReshapeSurvivesAnInterruption(t *testing.T) {
	dir := forkMainDatabaseCopy(t, forkBeforeV0162)
	seedForkMainRows(t, dir, forkBeforeV0162)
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
	wantForkMainRowsKept(t, db, forkBeforeV0162, before)
}
