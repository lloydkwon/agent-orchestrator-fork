package sqlite

import (
	"context"
	"slices"
	"testing"
)

// 0032 adds max_heavy_runs, automatic (-1) for settings stored before it,
// takes -1 to 8 only, and its down migration removes it.
func TestLadoMigrate0032AddsMaxHeavyRunsAuto(t *testing.T) {
	ctx := context.Background()
	db := openLadoDatabase(t, 1)
	if got, want := appliedVersion(t, db, ladoVersionTable), latestLadoMigration(t); got != want || got < 32 {
		t.Fatalf("%s = %d, want %d", ladoVersionTable, got, want)
	}
	provider := ladoMigrationProvider(t, db)
	if _, err := provider.DownTo(ctx, 31); err != nil {
		t.Fatalf("down to 0031: %v", err)
	}
	if slices.Contains(tableColumns(t, db, "lado_dispatch_settings"), "max_heavy_runs") {
		t.Fatal("lado_dispatch_settings.max_heavy_runs survived the 0032 down migration")
	}
	mustExec(t, db, `INSERT INTO lado_dispatch_settings (id, max_concurrent, max_run_minutes, hold_on_memory_tight, updated_at, restore_on_start)
		VALUES (1, 5, 1440, 1, CURRENT_TIMESTAMP, 0)`)

	if err := upLadoTrack(ctx, db, provider); err != nil {
		t.Fatalf("up from 0031: %v", err)
	}
	var heavy, tasks, minutes, restore int
	if err := db.QueryRow(`SELECT max_heavy_runs, max_concurrent, max_run_minutes, restore_on_start FROM lado_dispatch_settings WHERE id = 1`).Scan(&heavy, &tasks, &minutes, &restore); err != nil {
		t.Fatal(err)
	}
	if heavy != -1 || tasks != 5 || minutes != 1440 || restore != 0 {
		t.Fatalf("stored row = max_heavy_runs %d, max_concurrent %d, max_run_minutes %d, restore_on_start %d; want automatic heavy runs and the rest kept", heavy, tasks, minutes, restore)
	}
	for _, refused := range []int{9, -2} {
		if _, err := db.Exec(`UPDATE lado_dispatch_settings SET max_heavy_runs = ? WHERE id = 1`, refused); err == nil {
			t.Fatalf("max_heavy_runs %d was accepted", refused)
		}
	}
	for _, accepted := range []int{-1, 0, 8} {
		mustExec(t, db, `UPDATE lado_dispatch_settings SET max_heavy_runs = ? WHERE id = 1`, accepted)
	}
}
