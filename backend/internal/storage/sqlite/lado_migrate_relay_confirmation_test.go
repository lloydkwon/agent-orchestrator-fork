package sqlite

import (
	"context"
	"database/sql"
	"slices"
	"testing"
)

// LADO fork: migration 0029 (issue #41). A terminal orchestrator's relay
// waits for the developer's confirmation in the app with no developer
// message, and closes as rejected or expired.

// insertLadoAwaitingRelayRow writes relay id of task "task" to worker
// "session" as awaiting the developer's confirmation.
func insertLadoAwaitingRelayRow(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	mustExec(t, db, `INSERT INTO lado_relays (id, task_id, project_id, orchestrator_session_id, worker_session_id,
			instruction, evidence, state, created_at, confirm_by)
		VALUES (?, 'task', 'p', 'orchestrator', 'session', 'go on', 'go on please', 'awaiting_confirmation', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`, id)
}

// A relay that waits keeps no developer message and moves on only with a
// confirmation or a close; a Chat orchestrator's relay still needs its
// message.
func TestLadoMigrate0029RelayConfirmationChecks(t *testing.T) {
	db := openLadoDatabase(t, 1)
	if got := appliedVersion(t, db, ladoVersionTable); got < 29 {
		t.Fatalf("%s = %d, want at least 29", ladoVersionTable, got)
	}
	if got := tableColumns(t, db, "lado_relays"); !slices.Equal(got, ladoRelayColumns) {
		t.Fatalf("lado_relays columns = %v, want %v", got, ladoRelayColumns)
	}
	for _, name := range []string{"lado_relays_by_task", "lado_relays_awaiting"} {
		var index int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, name).Scan(&index); err != nil || index != 1 {
			t.Fatalf("%s = %d, %v", name, index, err)
		}
	}
	insertLadoExecutionFixture(t, db)

	// A waiting relay refuses what it cannot be.
	insertLadoAwaitingRelayRow(t, db, "waiting")
	for name, query := range map[string]string{
		"a developer message":                         `UPDATE lado_relays SET evidence_message_id = 'msg' WHERE id = 'waiting'`,
		"a developer message time":                    `UPDATE lado_relays SET evidence_at = CURRENT_TIMESTAMP WHERE id = 'waiting'`,
		"sending without a confirmation":              `UPDATE lado_relays SET state = 'sending' WHERE id = 'waiting'`,
		"delivered without a confirmation":            `UPDATE lado_relays SET state = 'delivered', delivered_at = CURRENT_TIMESTAMP WHERE id = 'waiting'`,
		"failed without a confirmation":               `UPDATE lado_relays SET state = 'failed', failure = 'x' WHERE id = 'waiting'`,
		"no deadline":                                 `UPDATE lado_relays SET confirm_by = NULL WHERE id = 'waiting'`,
		"rejected without a close":                    `UPDATE lado_relays SET state = 'rejected' WHERE id = 'waiting'`,
		"expired without a close":                     `UPDATE lado_relays SET state = 'expired', closed_by = 'lado' WHERE id = 'waiting'`,
		"a close while waiting":                       `UPDATE lado_relays SET closed_at = CURRENT_TIMESTAMP, closed_by = 'api' WHERE id = 'waiting'`,
		"a close time without who closed it":          `UPDATE lado_relays SET state = 'rejected', closed_at = CURRENT_TIMESTAMP WHERE id = 'waiting'`,
		"a confirmation without a proof":              `UPDATE lado_relays SET state = 'sending', confirmed_at = CURRENT_TIMESTAMP, confirmed_by = 'human' WHERE id = 'waiting'`,
		"a confirmation without its actor":            `UPDATE lado_relays SET state = 'sending', confirmed_at = CURRENT_TIMESTAMP, confirm_proof_nonce = 'relay-nonce' WHERE id = 'waiting'`,
		"a proof LADO did not store":                  `UPDATE lado_relays SET state = 'sending', confirmed_at = CURRENT_TIMESTAMP, confirmed_by = 'human', confirm_proof_nonce = 'unknown' WHERE id = 'waiting'`,
		"an unknown state":                            `UPDATE lado_relays SET state = 'confirmed' WHERE id = 'waiting'`,
		"a waiting relay with a message":              `INSERT INTO lado_relays (id, task_id, project_id, orchestrator_session_id, worker_session_id, instruction, evidence, evidence_message_id, evidence_at, state, created_at, confirm_by) VALUES ('w2', 'task', 'p', 'o', 's', 'i', 'e', 'm', CURRENT_TIMESTAMP, 'awaiting_confirmation', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`,
		"a Chat orchestrator's relay waiting":         `INSERT INTO lado_relays (id, task_id, project_id, orchestrator_session_id, worker_session_id, instruction, evidence, evidence_message_id, evidence_at, state, created_at) VALUES ('w3', 'task', 'p', 'o', 's', 'i', 'e', 'm', CURRENT_TIMESTAMP, 'awaiting_confirmation', CURRENT_TIMESTAMP)`,
		"a Chat orchestrator's relay rejected":        `INSERT INTO lado_relays (id, task_id, project_id, orchestrator_session_id, worker_session_id, instruction, evidence, evidence_message_id, evidence_at, state, created_at, closed_at, closed_by) VALUES ('w4', 'task', 'p', 'o', 's', 'i', 'e', 'm', CURRENT_TIMESTAMP, 'rejected', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, 'api')`,
		"a Chat orchestrator's relay with no message": `INSERT INTO lado_relays (id, task_id, project_id, orchestrator_session_id, worker_session_id, instruction, evidence, created_at) VALUES ('w5', 'task', 'p', 'o', 's', 'i', 'e', CURRENT_TIMESTAMP)`,
	} {
		if _, err := db.Exec(query); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}

	// The developer's confirmation sends it once with the proof, which no
	// other relay can spend again.
	insertLadoPresenceProof(t, db, "relay-nonce")
	mustExec(t, db, `UPDATE lado_relays SET state = 'sending', confirmed_at = CURRENT_TIMESTAMP, confirmed_by = 'human:passkey:3f9a', confirm_proof_nonce = 'relay-nonce' WHERE id = 'waiting'`)
	mustExec(t, db, `UPDATE lado_relays SET state = 'delivered', delivered_at = CURRENT_TIMESTAMP WHERE id = 'waiting'`)
	insertLadoAwaitingRelayRow(t, db, "waiting-2")
	if _, err := db.Exec(`UPDATE lado_relays SET state = 'sending', confirmed_at = CURRENT_TIMESTAMP, confirmed_by = 'human', confirm_proof_nonce = 'relay-nonce' WHERE id = 'waiting-2'`); err == nil {
		t.Fatal("a second relay spent the same proof")
	}
	// A worker that ended before the Send fails the confirmed relay.
	insertLadoPresenceProof(t, db, "relay-nonce-2")
	mustExec(t, db, `UPDATE lado_relays SET state = 'failed', failure = 'worker ended', confirmed_at = CURRENT_TIMESTAMP, confirmed_by = 'human', confirm_proof_nonce = 'relay-nonce-2' WHERE id = 'waiting-2'`)

	// Rejection and expiry close a waiting relay with who closed it.
	insertLadoAwaitingRelayRow(t, db, "rejected")
	mustExec(t, db, `UPDATE lado_relays SET state = 'rejected', closed_at = CURRENT_TIMESTAMP, closed_by = 'api' WHERE id = 'rejected'`)
	insertLadoAwaitingRelayRow(t, db, "expired")
	mustExec(t, db, `UPDATE lado_relays SET state = 'expired', closed_at = CURRENT_TIMESTAMP, closed_by = 'lado' WHERE id = 'expired'`)

	// A Chat orchestrator's relay is as it was.
	insertLadoRelayRow(t, db, "chat")
	mustExec(t, db, `UPDATE lado_relays SET state = 'delivered', delivered_at = CURRENT_TIMESTAMP WHERE id = 'chat'`)
}

// A waiting relay also publishes a lado_relay change naming itself, its task
// and its project; a Chat orchestrator's relay does not.
func TestLadoMigrate0029AwaitingRelayPublishes(t *testing.T) {
	db := openLadoDatabase(t, 1)
	mustExec(t, db, `INSERT INTO projects (id, path, registered_at) VALUES ('p', '/p', CURRENT_TIMESTAMP)`)
	insertLadoExecutionFixture(t, db)
	if !triggerExists(t, db, "lado_cdc_relays_awaiting_insert") {
		t.Fatal("trigger lado_cdc_relays_awaiting_insert is missing")
	}
	relayChanges := func() []string {
		t.Helper()
		rows, err := db.Query(`SELECT payload FROM change_log
			WHERE project_id = 'p' AND session_id IS NULL AND event_type = 'session_updated'
			  AND json_extract(payload, '$.kind') = 'lado_relay' ORDER BY seq`)
		if err != nil {
			t.Fatalf("read change_log: %v", err)
		}
		defer func() { _ = rows.Close() }()
		var payloads []string
		for rows.Next() {
			var payload string
			if err := rows.Scan(&payload); err != nil {
				t.Fatal(err)
			}
			payloads = append(payloads, payload)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("read change_log: %v", err)
		}
		return payloads
	}

	insertLadoRelayRow(t, db, "chat")
	if got := relayChanges(); len(got) != 0 {
		t.Fatalf("a Chat orchestrator's relay published %v", got)
	}
	insertLadoAwaitingRelayRow(t, db, "waiting")
	want := []string{`{"kind":"lado_relay","relayId":"waiting","taskId":"task","op":"awaiting","projectId":"p"}`}
	if got := relayChanges(); !slices.Equal(got, want) {
		t.Fatalf("lado_relay changes = %v, want %v", got, want)
	}
	// Closing it publishes only the task's change, as before.
	mustExec(t, db, `UPDATE lado_relays SET state = 'rejected', closed_at = CURRENT_TIMESTAMP, closed_by = 'api' WHERE id = 'waiting'`)
	if got := relayChanges(); len(got) != 1 {
		t.Fatalf("lado_relay changes after the close = %v", got)
	}
}

// 0029 keeps every relay 0014 recorded, and its down migration keeps the
// Chat orchestrator's relays and drops those that waited for a confirmation.
func TestLadoMigrate0029KeepsRelays(t *testing.T) {
	ctx := context.Background()
	db := openLadoDatabase(t, 1)
	insertLadoExecutionFixture(t, db)
	provider := ladoMigrationProvider(t, db)
	if _, err := provider.DownTo(ctx, 28); err != nil {
		t.Fatalf("down to 0028: %v", err)
	}
	insertLadoRelayRow(t, db, "sending")
	insertLadoRelayRow(t, db, "delivered")
	mustExec(t, db, `UPDATE lado_relays SET state = 'delivered', delivered_at = '2026-11-30 01:02:03', beyond_evidence = 1,
		outside_plan = 1, outside_plan_reasons_json = '["x"]', worker_role = 'part', part_id = 'docs' WHERE id = 'delivered'`)
	insertLadoRelayRow(t, db, "failed")
	mustExec(t, db, `UPDATE lado_relays SET state = 'failed', failure = 'agent exited' WHERE id = 'failed'`)
	before := ladoRelayRows(t, db)

	if err := upLadoTrack(ctx, db, provider); err != nil {
		t.Fatalf("up to 0029: %v", err)
	}
	if got := ladoRelayRows(t, db); !slices.Equal(got, before) {
		t.Fatalf("relays after 0029 = %v,\nwant %v", got, before)
	}
	var fresh int
	if err := db.QueryRow(`SELECT COUNT(*) FROM lado_relays WHERE confirm_by IS NULL AND confirmed_at IS NULL AND confirmed_by = ''
		AND confirm_proof_nonce IS NULL AND closed_at IS NULL AND closed_by = ''`).Scan(&fresh); err != nil || fresh != 3 {
		t.Fatalf("relays with empty confirmation columns = %d, %v; want 3", fresh, err)
	}

	insertLadoAwaitingRelayRow(t, db, "waiting")
	if _, err := provider.DownTo(ctx, 28); err != nil {
		t.Fatalf("down to 0028 again: %v", err)
	}
	if got := ladoRelayRows(t, db); !slices.Equal(got, before) {
		t.Fatalf("relays after the down migration = %v,\nwant %v", got, before)
	}
	if err := upLadoTrack(ctx, db, provider); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if got := tableColumns(t, db, "lado_relays"); !slices.Equal(got, ladoRelayColumns) {
		t.Fatalf("lado_relays columns after the round trip = %v", got)
	}
}

// ladoRelayRows are lado_relays' 0014 columns of every row, by id.
func ladoRelayRows(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT json_array(id, task_id, project_id, orchestrator_session_id, worker_session_id, worker_role, part_id,
		instruction, evidence, evidence_message_id, evidence_at, beyond_evidence, outside_plan, outside_plan_reasons_json,
		state, failure, created_at, delivered_at) FROM lado_relays ORDER BY id`)
	if err != nil {
		t.Fatalf("read relays: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var row string
		if err := rows.Scan(&row); err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
