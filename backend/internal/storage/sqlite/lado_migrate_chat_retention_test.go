package sqlite

import (
	"context"
	"slices"
	"testing"
)

// The test file keeps two top-level tests: the sqlite-race CI shards split
// this package's tests by measured time, and every migration test opens a
// whole database (knowledge note sqlite-race-shard-shift).

// ladoChatRetentionTables are 0022's tables with their columns in order.
var ladoChatRetentionTables = []struct {
	name    string
	columns []string
}{
	{"lado_chat_retention", []string{"id", "enabled", "event_days", "output_days", "compact_requested_at", "updated_at"}},
	{"lado_chat_retention_runs", []string{"kind", "started_by", "outcome", "reason", "started_at", "finished_at",
		"events_deleted", "events_cleared", "outputs_cleared", "freed_bytes", "db_bytes_before", "db_bytes_after"}},
}

// 0022 creates the two tables with their defaults and checks, and without a
// trigger or a foreign key.
func TestLadoMigrate0022ChatRetentionTables(t *testing.T) {
	db := openLadoDatabase(t, 1)
	if got, want := appliedVersion(t, db, ladoVersionTable), latestLadoMigration(t); got != want || got < 22 {
		t.Fatalf("%s = %d, want %d", ladoVersionTable, got, want)
	}
	for _, table := range ladoChatRetentionTables {
		if got := tableColumns(t, db, table.name); !slices.Equal(got, table.columns) {
			t.Errorf("%s columns = %v, want %v", table.name, got, table.columns)
		}
		if got := countRows(t, db, `SELECT COUNT(*) FROM pragma_foreign_key_list('`+table.name+`')`); got != 0 {
			t.Errorf("%s has %d foreign keys, want none", table.name, got)
		}
		if got := countRows(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND tbl_name = '`+table.name+`'`); got != 0 {
			t.Errorf("%s has %d triggers, want none", table.name, got)
		}
		if got := countRows(t, db, `SELECT COUNT(*) FROM `+table.name); got != 0 {
			t.Errorf("%s has %d rows after the migration, want none", table.name, got)
		}
	}

	mustExec(t, db, `INSERT INTO lado_chat_retention (id, updated_at) VALUES (1, CURRENT_TIMESTAMP)`)
	if got := countRows(t, db, `SELECT COUNT(*) FROM lado_chat_retention
		WHERE enabled = 0 AND event_days = 14 AND output_days = 30 AND compact_requested_at IS NULL`); got != 1 {
		t.Error("the defaults are not off, 14 and 30 days, nothing requested")
	}
	for _, set := range []string{"event_days = 7", "event_days = 365", "output_days = 7", "output_days = 365", "enabled = 1",
		"compact_requested_at = CURRENT_TIMESTAMP"} {
		mustExec(t, db, `UPDATE lado_chat_retention SET `+set)
	}
	for _, outcome := range []string{"completed", "limited", "stopped", "timed_out", "refused", "failed", "interrupted"} {
		mustExec(t, db, `INSERT OR REPLACE INTO lado_chat_retention_runs (kind, started_by, outcome, started_at, finished_at)
			VALUES ('run', 'auto', ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`, outcome)
	}
	for _, by := range []string{"auto", "manual", "startup"} {
		mustExec(t, db, `INSERT OR REPLACE INTO lado_chat_retention_runs (kind, started_by, outcome, started_at, finished_at)
			VALUES ('compact', ?, 'completed', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`, by)
	}
	for name, query := range map[string]string{
		"a second settings row": `INSERT INTO lado_chat_retention (id, updated_at) VALUES (2, CURRENT_TIMESTAMP)`,
		"another enabled":       `UPDATE lado_chat_retention SET enabled = 2`,
		"six event days":        `UPDATE lado_chat_retention SET event_days = 6`,
		"a year of events more": `UPDATE lado_chat_retention SET event_days = 366`,
		"six output days":       `UPDATE lado_chat_retention SET output_days = 6`,
		"a year of output more": `UPDATE lado_chat_retention SET output_days = 366`,
		"no settings time":      `UPDATE lado_chat_retention SET updated_at = NULL`,
		"a second run":          `INSERT INTO lado_chat_retention_runs (kind, started_by, outcome, started_at, finished_at) VALUES ('run', 'auto', 'completed', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`,
		"another kind":          `UPDATE lado_chat_retention_runs SET kind = 'measure' WHERE kind = 'run'`,
		"a null kind":           `UPDATE lado_chat_retention_runs SET kind = NULL WHERE kind = 'run'`,
		"another starter":       `UPDATE lado_chat_retention_runs SET started_by = 'cron'`,
		"another outcome":       `UPDATE lado_chat_retention_runs SET outcome = 'done'`,
		"negative bytes":        `UPDATE lado_chat_retention_runs SET freed_bytes = -1`,
		"no finish":             `UPDATE lado_chat_retention_runs SET finished_at = NULL`,
	} {
		if _, err := db.Exec(query); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// Down from 0022 drops only its tables and keeps 0021's rows; going up again
// brings them back empty.
func TestLadoMigrate0022StepsKeep0021(t *testing.T) {
	ctx := context.Background()
	db := openLadoDatabase(t, 1)
	mustExec(t, db, `INSERT INTO lado_stage_agents (project_id, stage, harness, model, updated_at)
		VALUES ('p', 'execution', 'claude-code', 'opus', CURRENT_TIMESTAMP)`)
	mustExec(t, db, `INSERT INTO lado_chat_retention (id, enabled, updated_at) VALUES (1, 1, CURRENT_TIMESTAMP)`)
	mustExec(t, db, `INSERT INTO lado_chat_retention_runs (kind, started_by, outcome, started_at, finished_at)
		VALUES ('run', 'auto', 'completed', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`)

	provider := ladoMigrationProvider(t, db)
	if _, err := provider.DownTo(ctx, 22); err != nil {
		t.Fatalf("down to 0022: %v", err)
	}
	if _, err := provider.Down(ctx); err != nil {
		t.Fatalf("down from 0022: %v", err)
	}
	if got := appliedVersion(t, db, ladoVersionTable); got != 21 {
		t.Fatalf("%s after the down migration = %d, want 21", ladoVersionTable, got)
	}
	for _, table := range ladoChatRetentionTables {
		if tableExists(t, db, table.name) {
			t.Fatalf("%s survived the 0022 down migration", table.name)
		}
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM lado_stage_agents WHERE project_id = 'p'`); got != 1 {
		t.Fatalf("0021 rows after the down migration = %d, want 1", got)
	}

	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("up to 0022: %v", err)
	}
	if got := appliedVersion(t, db, ladoVersionTable); got != 22 {
		t.Fatalf("%s after the up migration = %d, want 22", ladoVersionTable, got)
	}
	for _, table := range ladoChatRetentionTables {
		if got := tableColumns(t, db, table.name); !slices.Equal(got, table.columns) {
			t.Errorf("%s columns after the round trip = %v, want %v", table.name, got, table.columns)
		}
		if got := countRows(t, db, `SELECT COUNT(*) FROM `+table.name); got != 0 {
			t.Errorf("%s after the round trip has %d rows, want 0", table.name, got)
		}
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("up to the latest: %v", err)
	}
	if got, want := appliedVersion(t, db, ladoVersionTable), latestLadoMigration(t); got != want {
		t.Fatalf("%s = %d, want %d", ladoVersionTable, got, want)
	}
}
