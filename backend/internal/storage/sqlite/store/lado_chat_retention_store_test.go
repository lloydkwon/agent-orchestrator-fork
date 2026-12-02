package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/store"
)

// retentionFixture is one chat conversation with rows written straight into
// the tables, at the times the rules look at.
type retentionFixture struct {
	s            *sqlite.Store
	raw          *sql.DB
	session      domain.SessionID
	conversation string
	now          time.Time
	sequence     int64
}

func newRetentionFixture(t *testing.T) *retentionFixture {
	t.Helper()
	s, raw := openLadoAuditStore(t)
	ctx := context.Background()
	seedProject(t, s, "retention")
	rec := sampleRecord("retention")
	rec.Mode = domain.SessionModeChat
	session, err := s.CreateSession(ctx, rec)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	conversation, err := s.CreateConversation(ctx, "conversation", domain.ConversationScopeSession, "retention", session.ID, now)
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	return &retentionFixture{s: s, raw: raw, session: session.ID, conversation: conversation.ID, now: now}
}

func (f *retentionFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.raw.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func (f *retentionFixture) event(t *testing.T, method, providerID, payload string, at time.Time) int64 {
	t.Helper()
	result, err := f.raw.Exec(`INSERT INTO conversation_provider_events
		(conversation_id, session_id, provider_event_id, method, payload_json, received_at) VALUES (?, ?, ?, ?, ?, ?)`,
		f.conversation, f.session, providerID, method, payload, at)
	if err != nil {
		t.Fatalf("insert event: %v", err)
	}
	id, _ := result.LastInsertId()
	return id
}

func (f *retentionFixture) turn(t *testing.T, id, state, providerTurnID string, requested time.Time) {
	t.Helper()
	f.exec(t, `INSERT INTO conversation_turns (id, conversation_id, handled_by_session_id, provider_turn_id, state, requested_at)
		VALUES (?, ?, ?, ?, ?, ?)`, id, f.conversation, f.session, providerTurnID, state, requested)
}

type retentionActivity struct {
	id, kind, status, detail, output, text string
	at                                     time.Time
	updated                                time.Time
}

func (f *retentionFixture) activity(t *testing.T, a retentionActivity) {
	t.Helper()
	f.sequence++
	if a.status == "" {
		a.status = "completed"
	}
	if a.updated.IsZero() {
		a.updated = a.at
	}
	f.exec(t, `INSERT INTO conversation_activities (id, conversation_id, sequence, revision, kind, status, summary, detail_json,
		created_at, updated_at, command_output, streamed_text) VALUES (?, ?, ?, 3, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.id, f.conversation, f.sequence, a.kind, a.status, "summary "+a.id, a.detail, a.at, a.updated, a.output, a.text)
}

func (f *retentionFixture) boundary(t *testing.T, days int) time.Time {
	t.Helper()
	protection, err := f.s.LadoRetentionProtection(context.Background(), f.conversation)
	if err != nil {
		t.Fatalf("protection: %v", err)
	}
	return protection.Boundary(f.now, days)
}

type retentionRead func(ctx context.Context, conversationID string, after int64, boundary time.Time) (domain.LadoRetentionBatch, error)

// clean runs one pass to its end and returns the sum of what it wrote.
func (f *retentionFixture) clean(t *testing.T, read retentionRead, boundary time.Time) domain.LadoRetentionWrite {
	t.Helper()
	var sum domain.LadoRetentionWrite
	after := int64(0)
	for range 1000 {
		batch, err := read(context.Background(), f.conversation, after, boundary)
		if err != nil {
			t.Fatalf("read batch: %v", err)
		}
		written, err := f.s.WriteLadoRetentionBatch(context.Background(), batch)
		if err != nil {
			t.Fatalf("write batch: %v", err)
		}
		if written.FreedBytes != batch.Bytes || written.EventsDeleted+written.EventsCleared+written.OutputsCleared != int64(batch.Rows) {
			t.Fatalf("batch of %d rows and %d bytes wrote %+v", batch.Rows, batch.Bytes, written)
		}
		sum.EventsDeleted += written.EventsDeleted
		sum.EventsCleared += written.EventsCleared
		sum.OutputsCleared += written.OutputsCleared
		sum.FreedBytes += written.FreedBytes
		if batch.Done {
			return sum
		}
		if batch.Through <= after {
			t.Fatalf("the pass does not go on from %d", after)
		}
		after = batch.Through
	}
	t.Fatal("the pass does not end")
	return sum
}

func (f *retentionFixture) payloads(t *testing.T) map[int64]string {
	t.Helper()
	rows, err := f.raw.Query(`SELECT id, payload_json FROM conversation_provider_events`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	got := map[int64]string{}
	for rows.Next() {
		var id int64
		var payload string
		if err := rows.Scan(&id, &payload); err != nil {
			t.Fatal(err)
		}
		got[id] = payload
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

func (f *retentionFixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := f.raw.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// The rule table of the provider events: turn boundaries stay whole, an id
// that cannot come back goes with its row, any other id keeps its row, and
// nothing at the boundary or newer changes.
func TestLadoRetentionCleansProviderEvents(t *testing.T) {
	f := newRetentionFixture(t)
	const payload = `{"delta":"원문"}`
	old, boundary := f.now.AddDate(0, 0, -20), f.now.AddDate(0, 0, -14)
	want := map[int64]string{}
	keep := func(method, providerID string, at time.Time) {
		want[f.event(t, method, providerID, payload, at)] = payload
	}
	keep("turn.started", "", old)
	keep("turn.completed", "acp-host:t:1", old)
	keep("turn.completed", "acp-history:done", old)
	var deleted []int64
	for _, providerID := range []string{"", "", "acp-host:t:2"} {
		deleted = append(deleted, f.event(t, "message.delta", providerID, payload, old))
	}
	for _, providerID := range []string{"acp-history:d1", "item/agentMessage/1", "acp-hosted", "ACP-HOST:x"} {
		want[f.event(t, "message.delta", providerID, payload, old)] = `{}`
	}
	want[f.event(t, "message.delta", "acp-history:empty", `{}`, old)] = `{}`
	// A time in another zone is compared as a time, not as text.
	deleted = append(deleted, f.event(t, "message.delta", "", payload, boundary.Add(-time.Minute).In(time.FixedZone("KST", 9*3600))))
	// The conversation's order is the id's: an older event after the boundary
	// waits for the boundary to pass it.
	keep("message.delta", "", boundary)
	keep("message.delta", "acp-history:new", boundary.Add(time.Second))
	keep("message.delta", "", old)

	seq := f.count(t, `SELECT COALESCE(MAX(seq), 0) FROM change_log`)
	counted, err := f.s.LadoRetentionEventBatch(context.Background(), f.conversation, 0, f.boundary(t, 14))
	if err != nil || !counted.Done || counted.Rows != 8 {
		t.Fatalf("counted batch = %+v, %v; want 8 rows and done", counted, err)
	}
	if got := f.payloads(t); len(got) != len(want)+len(deleted) {
		t.Fatalf("counting changed the rows: %d left, want %d", len(got), len(want)+len(deleted))
	}
	written := f.clean(t, f.s.LadoRetentionEventBatch, f.boundary(t, 14))
	size := int64(len(payload))
	if want := (domain.LadoRetentionWrite{EventsDeleted: 4, EventsCleared: 4, FreedBytes: 8*size - 4*2}); written != want {
		t.Fatalf("written = %+v, want %+v", written, want)
	}
	if got := f.payloads(t); !maps.Equal(got, want) {
		t.Fatalf("payloads = %v, want %v", got, want)
	}
	if got := f.count(t, `SELECT COALESCE(MAX(seq), 0) FROM change_log`); got != seq {
		t.Errorf("change_log went from %d to %d", seq, got)
	}
	// A second pass finds nothing left to do.
	if again := f.clean(t, f.s.LadoRetentionEventBatch, f.boundary(t, 14)); again != (domain.LadoRetentionWrite{}) {
		t.Errorf("second pass wrote %+v", again)
	}
}

// The boundary stops before an open turn and before the turn last sent to the
// provider, however old they are, for both passes.
func TestLadoRetentionProtectsOpenAndLastSentTurns(t *testing.T) {
	f := newRetentionFixture(t)
	day := func(days int) time.Time { return f.now.AddDate(0, 0, -days) }
	type turn struct {
		state, provider string
		days            int
		rolledBack      bool
	}
	for name, tc := range map[string]struct {
		turns []turn
		// keptFrom is the age in days of the oldest row that stays.
		keptFrom int
	}{
		"no turn":                                {nil, 10},
		"the last sent turn is old":              {[]turn{{"completed", "p1", 80, false}, {"completed", "p2", 60, false}}, 60},
		"a failed sent turn counts":              {[]turn{{"completed", "p1", 80, false}, {"failed", "p2", 60, false}}, 60},
		"a recent turn frees older ones":         {[]turn{{"completed", "p1", 60, false}, {"interrupted", "p2", 5, false}}, 10},
		"a queued turn after it":                 {[]turn{{"completed", "p1", 60, false}, {"queued", "", 50, false}}, 60},
		"a cancelled turn after it":              {[]turn{{"completed", "p1", 60, false}, {"cancelled", "", 5, false}}, 60},
		"queued and cancelled turns after it":    {[]turn{{"completed", "p1", 60, false}, {"cancelled", "p2", 6, false}, {"queued", "p3", 5, false}}, 60},
		"an old running turn without an id":      {[]turn{{"running", "", 70, false}, {"completed", "p1", 5, false}}, 70},
		"an old queued turn":                     {[]turn{{"queued", "", 80, false}, {"completed", "p1", 5, false}}, 80},
		"a rolled back queued turn":              {[]turn{{"queued", "", 80, true}, {"completed", "p1", 5, false}}, 10},
		"a failed turn that never was sent":      {[]turn{{"completed", "p1", 60, false}, {"failed", "", 5, false}}, 60},
		"the turn last requested, not last kept": {[]turn{{"completed", "p2", 55, false}, {"completed", "p1", 70, false}}, 55},
	} {
		t.Run(name, func(t *testing.T) {
			for _, table := range []string{"conversation_provider_events", "conversation_activities", "conversation_turns"} {
				f.exec(t, `DELETE FROM `+table)
			}
			for i, turn := range tc.turns {
				id := fmt.Sprintf("turn-%d", i)
				f.turn(t, id, turn.state, turn.provider, day(turn.days))
				if turn.rolledBack {
					f.exec(t, `UPDATE conversation_turns SET rolled_back_at = ? WHERE id = ?`, f.now, id)
				}
			}
			for age := 90; age >= 5; age -= 5 {
				f.event(t, "message.delta", fmt.Sprintf("acp-host:t:%d", age), `{"delta":"x"}`, day(age))
				f.activity(t, retentionActivity{id: fmt.Sprint(age), kind: "command", detail: `{}`, output: "out", at: day(age)})
			}
			boundary := f.boundary(t, 14)
			f.clean(t, f.s.LadoRetentionEventBatch, boundary)
			f.clean(t, f.s.LadoRetentionOutputBatch, boundary)
			kept := tc.keptFrom / 5
			if got := f.count(t, `SELECT COUNT(*) FROM conversation_provider_events`); got != kept {
				t.Errorf("events left = %d, want %d", got, kept)
			}
			if got := f.count(t, `SELECT COUNT(*) FROM conversation_activities WHERE command_output <> ''`); got != kept {
				t.Errorf("outputs left = %d, want %d", got, kept)
			}
		})
	}

	// A clean goes slower only while a turn runs.
	f.exec(t, `DELETE FROM conversation_turns`)
	ctx := context.Background()
	f.turn(t, "queued", "queued", "", f.now)
	f.turn(t, "rolled-back", "running", "", f.now)
	f.exec(t, `UPDATE conversation_turns SET rolled_back_at = ? WHERE id = 'rolled-back'`, f.now)
	if busy, err := f.s.LadoRetentionBusy(ctx); err != nil || busy {
		t.Fatalf("busy = %t, %v; want idle", busy, err)
	}
	f.turn(t, "running", "running", "", f.now)
	if busy, err := f.s.LadoRetentionBusy(ctx); err != nil || !busy {
		t.Fatalf("busy = %t, %v; want busy", busy, err)
	}
	if ids, err := f.s.LadoRetentionConversations(ctx); err != nil || !slices.Equal(ids, []string{f.conversation}) {
		t.Fatalf("conversations = %v, %v", ids, err)
	}
}

// The rule table of the activity outputs: command output goes from every kind,
// streamed text only from commands, file changes and plain tool calls.
func TestLadoRetentionCleansActivityOutput(t *testing.T) {
	f := newRetentionFixture(t)
	ctx := context.Background()
	old, boundary := f.now.AddDate(0, 0, -40), f.now.AddDate(0, 0, -30)
	const plain, nested, broken = `{"command":"ls","output":"본문"}`, `{"nestedAgent":true}`, `{"command":`
	cases := []struct {
		retentionActivity
		keepOutput, keepText bool
	}{
		{retentionActivity: retentionActivity{id: "command", kind: "command", detail: plain}},
		{retentionActivity: retentionActivity{id: "file-change", kind: "file_change", detail: plain}},
		{retentionActivity: retentionActivity{id: "tool", kind: "mcp_tool", detail: plain}},
		{retentionActivity: retentionActivity{id: "failed", kind: "command", status: "failed", detail: plain}},
		{retentionActivity: retentionActivity{id: "cancelled", kind: "command", status: "cancelled", detail: plain}},
		{retentionActivity: retentionActivity{id: "recovered", kind: "command", status: "recovered", detail: plain}},
		{retentionActivity: retentionActivity{id: "nested-tool", kind: "mcp_tool", detail: nested}, keepText: true},
		{retentionActivity: retentionActivity{id: "nested-command", kind: "command", detail: nested}, keepText: true},
		{retentionActivity: retentionActivity{id: "nested-false", kind: "mcp_tool", detail: `{"nestedAgent":false}`}, keepText: true},
		{retentionActivity: retentionActivity{id: "broken", kind: "command", detail: broken}, keepText: true},
		{retentionActivity: retentionActivity{id: "no-detail", kind: "command"}, keepText: true},
		{retentionActivity: retentionActivity{id: "reasoning", kind: "reasoning", detail: plain}, keepText: true},
		{retentionActivity: retentionActivity{id: "plan", kind: "plan", detail: plain}, keepText: true},
		{retentionActivity: retentionActivity{id: "system", kind: "system", detail: plain}, keepText: true},
		{retentionActivity: retentionActivity{id: "running", kind: "command", status: "running", detail: plain}, keepOutput: true, keepText: true},
		{retentionActivity: retentionActivity{id: "pending", kind: "command", status: "pending", detail: plain}, keepOutput: true, keepText: true},
		{retentionActivity: retentionActivity{id: "updated-since", kind: "command", detail: plain, updated: boundary}, keepOutput: true, keepText: true},
		{retentionActivity: retentionActivity{id: "at-boundary", kind: "command", detail: plain, at: boundary}, keepOutput: true, keepText: true},
		{retentionActivity: retentionActivity{id: "new", kind: "command", detail: plain, at: f.now}, keepOutput: true, keepText: true},
	}
	var detailBytes int64
	for _, tc := range cases {
		if tc.at.IsZero() {
			tc.at = old
			detailBytes += int64(len(tc.detail))
		}
		tc.output, tc.text = "출력", "글"
		f.activity(t, tc.retentionActivity)
	}
	type kept struct{ summary, detail, status, revision, created, updated string }
	facts := func() map[string]kept {
		t.Helper()
		rows, err := f.raw.Query(`SELECT id, summary, detail_json, status, revision, CAST(created_at AS TEXT), CAST(updated_at AS TEXT)
			FROM conversation_activities`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		got := map[string]kept{}
		for rows.Next() {
			var id string
			var k kept
			if err := rows.Scan(&id, &k.summary, &k.detail, &k.status, &k.revision, &k.created, &k.updated); err != nil {
				t.Fatal(err)
			}
			got[id] = k
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return got
	}
	before, seq := facts(), f.count(t, `SELECT COALESCE(MAX(seq), 0) FROM change_log`)
	counted, err := f.s.LadoRetentionOutputBatch(ctx, f.conversation, 0, f.boundary(t, 30))
	if err != nil || !counted.Done || counted.DetailBytes != detailBytes {
		t.Fatalf("counted batch = %+v, %v; want done and %d detail bytes", counted, err, detailBytes)
	}
	written := f.clean(t, f.s.LadoRetentionOutputBatch, f.boundary(t, 30))
	var outputs, texts int64
	for _, tc := range cases {
		var output, text string
		var outputCut, textCut bool
		if err := f.raw.QueryRow(`SELECT command_output, command_output_truncated, streamed_text, streamed_text_truncated
			FROM conversation_activities WHERE id = ?`, tc.id).Scan(&output, &outputCut, &text, &textCut); err != nil {
			t.Fatal(err)
		}
		if (output != "") != tc.keepOutput || outputCut == tc.keepOutput {
			t.Errorf("%s: output %q, truncated %t; want kept %t", tc.id, output, outputCut, tc.keepOutput)
		}
		if (text != "") != tc.keepText || textCut == tc.keepText {
			t.Errorf("%s: streamed text %q, truncated %t; want kept %t", tc.id, text, textCut, tc.keepText)
		}
		if !tc.keepOutput {
			outputs++
		}
		if !tc.keepText {
			texts++
		}
	}
	if want := (domain.LadoRetentionWrite{OutputsCleared: outputs, FreedBytes: outputs*int64(len("출력")) + texts*int64(len("글"))}); written != want {
		t.Errorf("written = %+v, want %+v", written, want)
	}
	if got := facts(); !maps.Equal(got, before) {
		t.Errorf("summary, detail, status, revision or times changed:\n%v\n%v", before, got)
	}
	if got := f.count(t, `SELECT COALESCE(MAX(seq), 0) FROM change_log`); got != seq {
		t.Errorf("change_log went from %d to %d", seq, got)
	}
	if again := f.clean(t, f.s.LadoRetentionOutputBatch, f.boundary(t, 30)); again != (domain.LadoRetentionWrite{}) {
		t.Errorf("second pass wrote %+v", again)
	}

	// An activity that changed after its batch was read is left.
	f.exec(t, `DELETE FROM conversation_activities`)
	f.activity(t, retentionActivity{id: "raced", kind: "command", detail: plain, output: "출력", at: old})
	batch, err := f.s.LadoRetentionOutputBatch(ctx, f.conversation, 0, boundary)
	if err != nil || batch.Rows != 1 {
		t.Fatalf("batch = %+v, %v", batch, err)
	}
	f.exec(t, `UPDATE conversation_activities SET revision = revision + 1 WHERE id = 'raced'`)
	if written, err := f.s.WriteLadoRetentionBatch(ctx, batch); err != nil || written != (domain.LadoRetentionWrite{}) {
		t.Fatalf("written = %+v, %v; want nothing", written, err)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM conversation_activities WHERE command_output = '출력' AND command_output_truncated = 0`); n != 1 {
		t.Fatal("the changed activity lost its output")
	}
}

// A batch holds at most 500 rows and 8 MiB, one larger row alone, and other
// writes commit between two batches.
func TestLadoRetentionBatchLimits(t *testing.T) {
	f := newRetentionFixture(t)
	ctx := context.Background()
	old := f.now.AddDate(0, 0, -20)
	f.exec(t, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1200)
		INSERT INTO conversation_provider_events (conversation_id, session_id, method, payload_json, received_at)
		SELECT ?, ?, CASE WHEN i % 10 = 0 THEN 'turn.started' ELSE 'message.delta' END, '{"i":1}', ? FROM n`,
		f.conversation, f.session, old)
	boundary := f.boundary(t, 14)
	var sizes []int
	after := int64(0)
	for done := false; !done; {
		batch, err := f.s.LadoRetentionEventBatch(ctx, f.conversation, after, boundary)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.WriteLadoRetentionBatch(ctx, batch); err != nil {
			t.Fatal(err)
		}
		// The writer is free between batches.
		if _, err := f.s.AppendLadoAuditEvent(ctx, sampleLadoAuditEvent("between.batches")); err != nil {
			t.Fatal(err)
		}
		if left := f.count(t, `SELECT COUNT(*) FROM conversation_provider_events WHERE method = 'message.delta'`); !batch.Done && left == 0 {
			t.Fatal("the other write did not come before the end of the clean")
		}
		sizes = append(sizes, batch.Rows)
		after, done = batch.Through, batch.Done
	}
	if !slices.Equal(sizes, []int{500, 500, 80}) {
		t.Fatalf("batch rows = %v, want 500, 500, 80", sizes)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM conversation_provider_events`); n != 120 {
		t.Fatalf("turn boundaries left = %d, want 120", n)
	}

	f.exec(t, `DELETE FROM conversation_provider_events`)
	const mib = 1 << 20
	for _, size := range []int{3 * mib, 4 * mib, 3 * mib, 9 * mib, mib} {
		f.event(t, "message.delta", "", strings.Repeat("x", size), old)
	}
	var bytes []int64
	after = 0
	for done := false; !done; {
		batch, err := f.s.LadoRetentionEventBatch(ctx, f.conversation, after, boundary)
		if err != nil {
			t.Fatal(err)
		}
		bytes = append(bytes, batch.Bytes/mib)
		after, done = batch.Through, batch.Done
	}
	if !slices.Equal(bytes, []int64{7, 3, 9, 1}) {
		t.Fatalf("batch MiB = %v, want 7, 3, 9, 1", bytes)
	}

	// The weight of an activity counts the detail its update writes again.
	for i := range 3 {
		f.activity(t, retentionActivity{id: fmt.Sprint(i), kind: "command", detail: `"` + strings.Repeat("d", 5*mib) + `"`, output: "out", at: old})
	}
	batch, err := f.s.LadoRetentionOutputBatch(ctx, f.conversation, 0, boundary)
	if err != nil || batch.Rows != 1 || batch.Done || batch.Bytes != 3 {
		t.Fatalf("activity batch = %+v, %v; want one row", batch, err)
	}

	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := f.s.WriteLadoRetentionBatch(stopped, batch); !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped write = %v", err)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM conversation_activities WHERE command_output = 'out'`); n != 3 {
		t.Fatalf("a stopped write changed rows: %d left, want 3", n)
	}
}

// The reads go through the existing order indexes without sorting, and the
// deletes and updates by primary key.
func TestLadoRetentionQueryPlans(t *testing.T) {
	_, raw := openLadoAuditStore(t)
	for name, tc := range map[string]struct{ query, want string }{
		"events": {store.LadoRetentionEventsSQL,
			"USING INDEX idx_conversation_provider_events_replay (conversation_id=? AND"},
		"activities": {store.LadoRetentionActivitiesSQL, "(conversation_id=? AND sequence>?)"},
		"open turns": {`SELECT requested_at FROM conversation_turns
			WHERE conversation_id = 'c' AND state IN ('queued', 'running') AND rolled_back_at IS NULL`, "(conversation_id=?"},
		"sent turns": {`SELECT requested_at FROM conversation_turns
			WHERE conversation_id = 'c' AND state NOT IN ('queued', 'cancelled') AND provider_turn_id <> ''`, "(conversation_id=?"},
		"delete": {`DELETE FROM conversation_provider_events WHERE conversation_id = 'c' AND id IN (1, 2, 3)`, ""},
		"clear":  {`UPDATE conversation_provider_events SET payload_json = '{}' WHERE conversation_id = 'c' AND id IN (1, 2, 3)`, ""},
		"output": {`UPDATE conversation_activities SET command_output = '' WHERE id = 'a' AND conversation_id = 'c' AND revision = 1`,
			"(id=?)"},
	} {
		plan := explainPlan(t, raw, tc.query)
		text := strings.Join(plan, "; ")
		if !strings.Contains(text, tc.want) || strings.Contains(text, "SCAN") || strings.Contains(text, "TEMP B-TREE") {
			t.Errorf("%s plan = %q, want %q without a scan or sort", name, text, tc.want)
		}
	}
}

func explainPlan(t *testing.T, raw *sql.DB, query string) []string {
	t.Helper()
	rows, err := raw.Query(`EXPLAIN QUERY PLAN `+query, make([]any, strings.Count(query, "?"))...)
	if err != nil {
		t.Fatalf("explain %s: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return plan
}

// Settings, the compaction request and the last results are stored with their
// audit events, and none of them disturbs another.
func TestLadoChatRetentionSettingsAndRuns(t *testing.T) {
	s, raw := openLadoAuditStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	event := func(action string, at time.Time) domain.LadoAuditEvent {
		return domain.LadoAuditEvent{At: at, Actor: "human", Action: action, SubjectKind: "chat_retention", SubjectID: "chat",
			Payload: json.RawMessage(`{}`)}
	}
	audits := func(action string) int {
		t.Helper()
		var n int
		if err := raw.QueryRow(`SELECT COUNT(*) FROM lado_audit_events WHERE action = ?`, action).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	read := func() domain.LadoChatRetention {
		t.Helper()
		got, err := s.LadoChatRetention(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	if got := read(); got != domain.DefaultLadoChatRetention() {
		t.Fatalf("settings before any save = %+v", got)
	}
	if taken, err := s.TakeLadoCompactRequest(ctx, event("compact.cancelled", at)); err != nil || taken {
		t.Fatalf("take without a request = %t, %v", taken, err)
	}
	if err := s.RequestLadoCompact(ctx, event("compact.requested", at)); err != nil {
		t.Fatal(err)
	}
	got := read()
	if got.CompactRequestedAt == nil || !got.CompactRequestedAt.Equal(at) || got.Enabled || got.EventDays != 14 || got.OutputDays != 30 {
		t.Fatalf("settings after the request = %+v", got)
	}

	later := at.Add(time.Hour)
	stored, err := s.SetLadoChatRetention(ctx, domain.LadoChatRetention{Enabled: true, EventDays: 7, OutputDays: 60}, event("settings.changed", later))
	if err != nil {
		t.Fatal(err)
	}
	got = read()
	if !got.Enabled || got.EventDays != 7 || got.OutputDays != 60 || !got.UpdatedAt.Equal(later) ||
		got.CompactRequestedAt == nil || !got.CompactRequestedAt.Equal(at) {
		t.Fatalf("settings after the save = %+v", got)
	}
	if stored.Enabled != got.Enabled || stored.CompactRequestedAt == nil || !stored.UpdatedAt.Equal(got.UpdatedAt) {
		t.Fatalf("stored = %+v, want %+v", stored, got)
	}
	if err := s.RequestLadoCompact(ctx, event("compact.requested", later)); err != nil {
		t.Fatal(err)
	}
	if got = read(); !got.Enabled || got.EventDays != 7 || !got.CompactRequestedAt.Equal(later) {
		t.Fatalf("settings after a second request = %+v", got)
	}
	if _, err := s.SetLadoChatRetention(ctx, domain.LadoChatRetention{EventDays: 6, OutputDays: 30}, event("settings.changed", later)); !errors.Is(err, domain.ErrLadoChatRetentionInvalid) {
		t.Fatalf("save out of range = %v", err)
	}
	if _, err := s.SetLadoChatRetention(ctx, domain.DefaultLadoChatRetention(), domain.LadoAuditEvent{Action: "settings.changed"}); err == nil {
		t.Fatal("a save without a time was accepted")
	}
	if got = read(); !got.Enabled || got.EventDays != 7 {
		t.Fatalf("a refused save changed the settings: %+v", got)
	}

	for i, want := range []bool{true, false} {
		if taken, err := s.TakeLadoCompactRequest(ctx, event("compact.taken", later)); err != nil || taken != want {
			t.Fatalf("take %d = %t, %v; want %t", i, taken, err, want)
		}
	}
	if got = read(); got.CompactRequestedAt != nil || !got.Enabled {
		t.Fatalf("settings after the take = %+v", got)
	}

	if runs, err := s.LadoRetentionRuns(ctx); err != nil || len(runs) != 0 {
		t.Fatalf("runs before any = %v, %v", runs, err)
	}
	clean := domain.LadoRetentionRun{Kind: domain.LadoRetentionRunClean, StartedBy: domain.LadoRetentionStartedAuto,
		Outcome: domain.LadoRetentionLimited, StartedAt: at, FinishedAt: later, EventsDeleted: 1, EventsCleared: 2,
		OutputsCleared: 3, FreedBytes: 4, DBBytesBefore: 5, DBBytesAfter: 6}
	compact := domain.LadoRetentionRun{Kind: domain.LadoRetentionRunCompact, StartedBy: domain.LadoRetentionStartedStartup,
		Outcome: domain.LadoRetentionRefused, Reason: domain.LadoCompactReasonDiskLow, StartedAt: at, FinishedAt: at}
	if err := s.SaveLadoRetentionRun(ctx, clean, nil); err != nil {
		t.Fatal(err)
	}
	audit := event("compact.finished", later)
	if err := s.SaveLadoRetentionRun(ctx, compact, &audit); err != nil {
		t.Fatal(err)
	}
	clean.StartedBy, clean.Outcome, clean.EventsDeleted = domain.LadoRetentionStartedManual, domain.LadoRetentionCompleted, 10
	audit = event("run.finished", later)
	if err := s.SaveLadoRetentionRun(ctx, clean, &audit); err != nil {
		t.Fatal(err)
	}
	runs, err := s.LadoRetentionRuns(ctx)
	want := map[domain.LadoRetentionRunKind]domain.LadoRetentionRun{clean.Kind: clean, compact.Kind: compact}
	if err != nil || !maps.Equal(runs, want) {
		t.Fatalf("runs = %+v, %v; want %+v", runs, err, want)
	}
	if err := s.SaveLadoRetentionRun(ctx, domain.LadoRetentionRun{Kind: "measure"}, nil); err == nil {
		t.Fatal("a run of another kind was accepted")
	}

	for action, n := range map[string]int{"compact.cancelled": 0, "compact.requested": 2, "settings.changed": 1, "compact.taken": 1,
		"compact.finished": 1, "run.finished": 1} {
		if got := audits(action); got != n {
			t.Errorf("audit events %s = %d, want %d", action, got, n)
		}
	}
	if broken, err := s.VerifyLadoAuditChain(ctx); err != nil || broken != 0 {
		t.Fatalf("VerifyLadoAuditChain = %d, %v", broken, err)
	}
}
