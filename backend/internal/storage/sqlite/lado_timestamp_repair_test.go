package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	sqlitestore "github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/store"
)

// LADO fork (#63): upstream v0.15.8 repairs legacy timestamps in every table's
// TIMESTAMP-like columns, LADO's included (timestamp_repair.go). The audit log
// is append-only behind a hash chain and refuses any UPDATE, so a legacy value
// there would stop the repair pass. LADO writes UTC times, which the repair
// leaves alone (docs/LJY-PRD/TDD.md §4.1).

// ladoRepairTime is a time in a zone other than UTC, as a caller may pass it.
var ladoRepairTime = time.Date(2026, 12, 2, 9, 30, 15, 123456789, time.FixedZone("KST", 9*60*60))

func openLadoRepairStore(t *testing.T) (*sql.DB, *sqlitestore.Store) {
	t.Helper()
	db := openLadoDatabase(t, 1)
	return db, sqlitestore.NewStore(db, db)
}

func ladoRepairEvent(i int) domain.LadoAuditEvent {
	return domain.LadoAuditEvent{
		At:          ladoRepairTime.Add(time.Duration(i) * time.Minute),
		Actor:       "developer",
		Action:      "lado.test",
		SubjectKind: "project",
		SubjectID:   fmt.Sprintf("proj-%d", i),
		Payload:     json.RawMessage(`{"n":` + fmt.Sprint(i) + `}`),
	}
}

// ladoLegacyTimestampRows counts, per LADO table and column, the rows the
// repair would rewrite.
func ladoLegacyTimestampRows(t *testing.T, db *sql.DB) map[string]int {
	t.Helper()
	columns, err := timestampColumns(context.Background(), db)
	if err != nil {
		t.Fatalf("timestamp columns: %v", err)
	}
	counts := map[string]int{}
	for _, c := range columns {
		if !strings.HasPrefix(c.table, "lado_") {
			continue
		}
		var n int
		query := "SELECT count(*) FROM " + quoteIdentifier(c.table) + " WHERE " + legacyTimestampPredicate(c.column)
		if err := db.QueryRow(query).Scan(&n); err != nil {
			t.Fatalf("count legacy %s.%s: %v", c.table, c.column, err)
		}
		counts[c.table+"."+c.column] = n
	}
	return counts
}

func ladoAuditRows(t *testing.T, db *sql.DB) string {
	t.Helper()
	rows, err := db.Query(`SELECT id, CAST(at AS TEXT), actor, action, subject_kind, subject_id, payload_json, prev_sha256 FROM lado_audit_events ORDER BY id`)
	if err != nil {
		t.Fatalf("read audit rows: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out strings.Builder
	for rows.Next() {
		var id int64
		var at, actor, action, kind, subject, payload, prev string
		if err := rows.Scan(&id, &at, &actor, &action, &kind, &subject, &payload, &prev); err != nil {
			t.Fatalf("scan audit row: %v", err)
		}
		fmt.Fprintf(&out, "%d|%s|%s|%s|%s|%s|%s|%s\n", id, at, actor, action, kind, subject, payload, prev)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read audit rows: %v", err)
	}
	return out.String()
}

func TestLadoTimestampRepairFindsNoLegacyAuditTimes(t *testing.T) {
	db, store := openLadoRepairStore(t)
	ctx := context.Background()
	for i := range 3 {
		if _, err := store.AppendLadoAuditEvent(ctx, ladoRepairEvent(i)); err != nil {
			t.Fatalf("append audit event: %v", err)
		}
	}
	counts := ladoLegacyTimestampRows(t, db)
	if _, ok := counts["lado_audit_events.at"]; !ok {
		t.Fatalf("the repair does not visit lado_audit_events.at (columns %v); this test proves nothing", counts)
	}
	if n := counts["lado_audit_events.at"]; n != 0 {
		t.Fatalf("%d audit rows hold a legacy timestamp the repair would rewrite", n)
	}
}

func TestLadoTimestampRepairKeepsLadoRowsAndTheAuditChain(t *testing.T) {
	db, store := openLadoRepairStore(t)
	ctx := context.Background()
	if _, err := store.SetLadoModeAudited(ctx, "proj-1", true, ladoRepairEvent(1)); err != nil {
		t.Fatalf("set LADO mode: %v", err)
	}
	if _, err := store.CreateLadoNewProjectSettings(ctx, "proj-2", true, 3, ladoRepairTime); err != nil {
		t.Fatalf("create project settings: %v", err)
	}
	for i := 2; i < 5; i++ {
		if _, err := store.AppendLadoAuditEvent(ctx, ladoRepairEvent(i)); err != nil {
			t.Fatalf("append audit event: %v", err)
		}
	}
	before := ladoAuditRows(t, db)
	if strings.Count(before, "\n") != 4 {
		t.Fatalf("audit rows before the repair:\n%s", before)
	}

	if _, err := runTimestampRepair(ctx, db, false); err != nil {
		t.Fatalf("timestamp repair over LADO tables: %v", err)
	}

	if after := ladoAuditRows(t, db); after != before {
		t.Fatalf("the repair changed the audit log:\nbefore\n%s\nafter\n%s", before, after)
	}
	if broken, err := store.VerifyLadoAuditChain(ctx); err != nil || broken != 0 {
		t.Fatalf("audit chain after the repair: first broken entry %d, err %v", broken, err)
	}
	for column, n := range ladoLegacyTimestampRows(t, db) {
		if n != 0 {
			t.Errorf("%s: %d legacy timestamps left after the repair", column, n)
		}
	}
	var completed, rejected int
	if err := db.QueryRow(`SELECT completed, rejected FROM timestamp_repair_progress WHERE table_name = 'lado_audit_events'`).Scan(&completed, &rejected); err != nil {
		t.Fatalf("repair progress of lado_audit_events: %v", err)
	}
	if completed != 1 || rejected != 0 {
		t.Fatalf("repair progress of lado_audit_events: completed %d rejected %d", completed, rejected)
	}
}

// LADO fork (agent-orchestrator-fork#93): the chat retention's four TIMESTAMP
// columns are repaired like every other table's. The store writes them in
// UTC, and upstream's utcTimes does so again under every generated query, so
// the repair finds nothing to rewrite there even when the caller passes a time
// in another zone, and leaves the stored times as they were.
func TestLadoTimestampRepairFindsNoLegacyChatRetentionTimes(t *testing.T) {
	db, store := openLadoRepairStore(t)
	ctx := context.Background()
	settings := domain.DefaultLadoChatRetention()
	settings.Enabled = true
	if _, err := store.SetLadoChatRetention(ctx, settings, ladoRepairEvent(1)); err != nil {
		t.Fatalf("set chat retention: %v", err)
	}
	if err := store.RequestLadoCompact(ctx, ladoRepairEvent(2)); err != nil {
		t.Fatalf("request compaction: %v", err)
	}
	for i, kind := range []domain.LadoRetentionRunKind{domain.LadoRetentionRunClean, domain.LadoRetentionRunCompact} {
		started := ladoRepairTime.Add(time.Duration(i) * time.Hour)
		run := domain.LadoRetentionRun{
			Kind: kind, StartedBy: domain.LadoRetentionStartedManual, Outcome: domain.LadoRetentionCompleted,
			StartedAt: started, FinishedAt: started.Add(time.Minute),
		}
		if err := store.SaveLadoRetentionRun(ctx, run, nil); err != nil {
			t.Fatalf("save %s run: %v", kind, err)
		}
	}
	counts := ladoLegacyTimestampRows(t, db)
	for _, column := range []string{
		"lado_chat_retention.compact_requested_at", "lado_chat_retention.updated_at",
		"lado_chat_retention_runs.started_at", "lado_chat_retention_runs.finished_at",
	} {
		n, ok := counts[column]
		if !ok {
			t.Fatalf("the repair does not visit %s (columns %v); this test proves nothing", column, counts)
		}
		if n != 0 {
			t.Errorf("%s: %d rows hold a legacy timestamp the repair would rewrite", column, n)
		}
	}

	if _, err := runTimestampRepair(ctx, db, false); err != nil {
		t.Fatalf("timestamp repair over the chat retention: %v", err)
	}
	// A request changes compact_requested_at only; updated_at is the settings'.
	stored, err := store.LadoChatRetention(ctx)
	if err != nil {
		t.Fatalf("read chat retention: %v", err)
	}
	if stored.CompactRequestedAt == nil || !stored.CompactRequestedAt.Equal(ladoRepairEvent(2).At) || !stored.UpdatedAt.Equal(ladoRepairEvent(1).At) {
		t.Fatalf("settings after the repair = %+v", stored)
	}
	runs, err := store.LadoRetentionRuns(ctx)
	if err != nil {
		t.Fatalf("read runs: %v", err)
	}
	if run := runs[domain.LadoRetentionRunCompact]; !run.StartedAt.Equal(ladoRepairTime.Add(time.Hour)) || !run.FinishedAt.Equal(ladoRepairTime.Add(time.Hour+time.Minute)) {
		t.Fatalf("compaction run after the repair = %+v", run)
	}
}
