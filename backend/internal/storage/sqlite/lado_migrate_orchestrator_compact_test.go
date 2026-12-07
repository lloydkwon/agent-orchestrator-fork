package sqlite

import (
	"context"
	"database/sql"
	"slices"
	"testing"
)

// 0030 adds orchestrator_compact_window (issue #86): NULL for rows stored
// before it, so they keep following compact_window, in compact_window's range,
// and its down migration removes it and keeps the rows' other values.
func TestLadoMigrate0030AddsOrchestratorCompactWindow(t *testing.T) {
	ctx := context.Background()
	db := openLadoDatabase(t, 1)
	if got, want := appliedVersion(t, db, ladoVersionTable), latestLadoMigration(t); got != want || got < 30 {
		t.Fatalf("%s = %d, want %d", ladoVersionTable, got, want)
	}
	provider := ladoMigrationProvider(t, db)
	if _, err := provider.DownTo(ctx, 29); err != nil {
		t.Fatalf("down to 0029: %v", err)
	}
	if slices.Contains(tableColumns(t, db, "lado_watch_settings"), "orchestrator_compact_window") {
		t.Fatal("lado_watch_settings.orchestrator_compact_window survived the 0030 down migration")
	}
	mustExec(t, db, `INSERT INTO lado_watch_settings (project_id, compact_window, await_minutes, updated_at)
		VALUES ('p', 400000, 0, CURRENT_TIMESTAMP)`)

	// Up to 0030 only, so the Down below undoes 0030 and not a later migration.
	if _, err := provider.UpTo(ctx, 30); err != nil {
		t.Fatalf("up from 0029: %v", err)
	}
	var orchestrator sql.NullInt64
	var window, await int
	if err := db.QueryRow(`SELECT orchestrator_compact_window, compact_window, await_minutes FROM lado_watch_settings WHERE project_id = 'p'`).
		Scan(&orchestrator, &window, &await); err != nil {
		t.Fatal(err)
	}
	if orchestrator.Valid || window != 400000 || await != 0 {
		t.Fatalf("stored row = orchestrator %v, compact %d, await %d; want NULL and the row kept", orchestrator, window, await)
	}
	for _, ok := range []string{"NULL", "100000", "1000000"} {
		mustExec(t, db, `UPDATE lado_watch_settings SET orchestrator_compact_window = `+ok+` WHERE project_id = 'p'`)
	}
	for _, bad := range []string{"99999", "1000001"} {
		if _, err := db.Exec(`UPDATE lado_watch_settings SET orchestrator_compact_window = ` + bad + ` WHERE project_id = 'p'`); err == nil {
			t.Fatalf("orchestrator_compact_window %s was accepted", bad)
		}
	}

	// Down again keeps the row and its other values.
	mustExec(t, db, `UPDATE lado_watch_settings SET orchestrator_compact_window = 600000 WHERE project_id = 'p'`)
	if _, err := provider.Down(ctx); err != nil {
		t.Fatalf("down from 0030: %v", err)
	}
	if err := db.QueryRow(`SELECT compact_window FROM lado_watch_settings WHERE project_id = 'p'`).Scan(&window); err != nil || window != 400000 {
		t.Fatalf("compact_window after the down migration = %d, %v; want 400000", window, err)
	}
}
