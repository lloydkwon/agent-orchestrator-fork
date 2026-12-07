package chat_test

// LADO fork: the chat retention (issue #110) together with the chat service
// and the real store. The rules of what goes are tested in storage/sqlite/store
// and service/ladoretention; these tests say that a chat does not notice.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	chatsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/chat"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoretention"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladousage"
	usagesvc "github.com/aoagents/agent-orchestrator/backend/internal/service/usage"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/store"
)

// retainedChat is a chat whose days pass at once, and a way to clean it.
type retainedChat struct {
	*harness
	raw *sql.DB
	dir string
	ids atomic.Int64
}

func newRetainedChat(t *testing.T) *retainedChat {
	t.Helper()
	st := openStore(t)
	project, found, err := st.GetProject(context.Background(), string(testProject))
	if err != nil || !found {
		t.Fatalf("project: found=%t, %v", found, err)
	}
	raw, err := sql.Open("sqlite", "file:"+filepath.Join(project.Path, "ao.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	return &retainedChat{
		harness: &harness{st: st, activity: &recordingActivity{}, clock: time.Date(2026, 8, 2, 10, 0, 0, 0, time.UTC)},
		raw:     raw, dir: project.Path,
	}
}

func (c *retainedChat) days(n int) { c.advance(time.Duration(n) * 24 * time.Hour) }

// open starts a chat service, as a daemon's start does, with its controller on
// the provider that driver answers with.
func (c *retainedChat) open(t *testing.T, driver fakeDriver, providerConversationID string) {
	t.Helper()
	svc := chatsvc.New(chatsvc.Options{
		Store: c.st, Reader: fullSnapshotReader(c.st), PageReader: boundedSnapshotReader(c.st), Sessions: c.st,
		Drivers: fakeRegistry{driver: driver}, Activity: c.activity, Log: slog.New(slog.DiscardHandler),
		NewID: func() string { return fmt.Sprintf("retained-%d", c.ids.Add(1)) }, Now: c.now,
	})
	t.Cleanup(func() { svc.StopAll(context.Background()) })
	ctrl, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: providerConversationID,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	c.svc, c.ctrl = svc, ctrl
	record, found, err := c.st.GetSession(context.Background(), testSession)
	if err != nil || !found {
		t.Fatalf("session: found=%t, %v", found, err)
	}
	record.Metadata.ProviderConversationID = "thread-1"
	record.Metadata.ControllerGeneration = ctrl.Generation()
	if err := c.st.UpdateSession(context.Background(), record); err != nil {
		t.Fatal(err)
	}
}

// retention is the clean on the chat's clock.
func (c *retainedChat) retention(t *testing.T) *ladoretention.Service {
	t.Helper()
	svc := ladoretention.New(ladoretention.Deps{
		Store: c.st, DataDir: c.dir, FreeDisk: func(string) (uint64, error) { return 1 << 40, nil },
		Clock: c.now, Log: slog.New(slog.DiscardHandler),
	})
	ctx, cancel := context.WithCancel(context.Background())
	svc.Start(ctx)
	t.Cleanup(func() {
		cancel()
		svc.Wait()
	})
	return svc
}

// clean does the developer's clean to its end.
func (c *retainedChat) clean(t *testing.T) domain.LadoRetentionRun {
	t.Helper()
	svc := c.retention(t)
	view, err := svc.Clean(context.Background(), true)
	for deadline := time.Now().Add(20 * time.Second); err == nil && view.Job != nil; view, err = svc.View(context.Background()) {
		if time.Now().After(deadline) {
			t.Fatal("the clean does not end")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("clean: %v", err)
	}
	if view.LastClean == nil || view.LastClean.Outcome != domain.LadoRetentionCompleted {
		t.Fatalf("clean = %+v", view.LastClean)
	}
	return *view.LastClean
}

func (c *retainedChat) snapshot(t *testing.T) store.ConversationSnapshot {
	t.Helper()
	snapshot, err := c.st.LoadConversationSnapshot(context.Background(), c.ctrl.ConversationID())
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

// events counts the archived provider events by their payload: kept, emptied.
func (c *retainedChat) events(t *testing.T, idPrefix string) (kept, emptied int) {
	t.Helper()
	events, err := c.st.ProviderEventsSince(context.Background(), c.ctrl.ConversationID(), 0, 100_000)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		switch {
		case !strings.HasPrefix(event.ProviderEventID, idPrefix):
		case event.PayloadJson == `{}`:
			emptied++
		default:
			kept++
		}
	}
	return kept, emptied
}

// turnEvents is one turn as a provider streams it, with every kind of stored
// output: 16 events whose ids are prefix and a number, 15 without end.
func turnEvents(prefix, turn string, end bool) []ports.ChatEvent {
	item := func(name string) string { return turn + "-" + name }
	started := func(name string, kind domain.ActivityKind, detail string) ports.ChatEvent {
		return ports.ChatEvent{
			Kind: ports.ChatEventActivityStarted, ProviderItemID: item(name), ActivityKind: kind,
			ActivityStatus: domain.ActivityStatusRunning, Summary: name, Detail: []byte(detail),
		}
	}
	completed := func(event ports.ChatEvent) ports.ChatEvent {
		event.Kind, event.ActivityStatus = ports.ChatEventActivityCompleted, domain.ActivityStatusCompleted
		return event
	}
	command := started("command", domain.ActivityKindCommand, `{"command":"git status"}`)
	tool := started("tool", domain.ActivityKindMCPTool, `{"tool":"read"}`)
	nested := started("nested", domain.ActivityKindMCPTool, `{"nestedAgent":true}`)
	reasoning := started("reasoning", domain.ActivityKindReasoning, `{}`)
	events := []ports.ChatEvent{
		{Kind: ports.ChatEventTurnStarted},
		command,
		{Kind: ports.ChatEventCommandOutputDelta, ProviderItemID: item("command"), Delta: "output of " + turn},
		completed(command),
		tool,
		{Kind: ports.ChatEventActivityText, ProviderItemID: item("tool"), Delta: "progress of " + turn},
		completed(tool),
		nested,
		{Kind: ports.ChatEventActivityText, ProviderItemID: item("nested"), Delta: "nested answer of " + turn},
		completed(nested),
		reasoning,
		{Kind: ports.ChatEventReasoningDelta, ProviderItemID: item("reasoning"), Delta: "thought of " + turn},
		completed(reasoning),
		{Kind: ports.ChatEventMessageDelta, ProviderItemID: item("answer"), Delta: "answer of " + turn},
		{Kind: ports.ChatEventMessageCompleted, ProviderItemID: item("answer"), Text: "answer of " + turn},
	}
	if end {
		events = append(events, ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, TurnState: domain.TurnStateCompleted})
	}
	for i := range events {
		events[i].ProviderTurnID = turn
		events[i].ProviderEventID = fmt.Sprintf("%s%d", prefix, i)
	}
	return events
}

// send sends a message and streams its turn, and returns the turn once it is
// on the timeline.
func (c *retainedChat) send(t *testing.T, conv *fakeConversation, prefix, text string, end bool) domain.ConversationTurn {
	t.Helper()
	turn, err := c.svc.Send(context.Background(), testSession, ports.ChatUserMessage{Text: text, Origin: domain.MessageOriginHuman})
	if err != nil {
		t.Fatalf("Send %q: %v", text, err)
	}
	conv.emit(turnEvents(prefix, turn.ProviderTurnID, end)...)
	c.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		for _, candidate := range s.Turns {
			if candidate.ID == turn.ID && end {
				return candidate.State == domain.TurnStateCompleted
			}
		}
		for _, message := range s.Messages {
			if !end && message.Text == "answer of "+turn.ProviderTurnID && !message.Streaming {
				return true
			}
		}
		return false
	})
	return turn
}

// cleaned is what a snapshot looks like after a clean up to boundary.
func cleaned(snapshot store.ConversationSnapshot, boundary time.Time) store.ConversationSnapshot {
	activities := append([]domain.ConversationActivity(nil), snapshot.Activities...)
	for i, a := range activities {
		if !a.CreatedAt.Before(boundary) {
			continue
		}
		if a.CommandOutput != "" {
			activities[i].CommandOutput, activities[i].CommandOutputTruncated = "", true
		}
		if a.StreamedText != "" && a.Kind != domain.ActivityKindReasoning && a.Summary != "nested" {
			activities[i].StreamedText, activities[i].StreamedTextTruncated = "", true
		}
	}
	snapshot.Activities = activities
	return snapshot
}

// The screen of the active branch, the turn that proves a sign-in, LADO's
// activity facts and its usage view are the same after a clean; the running
// turn, the turns after it and their output are untouched and go on.
func TestLadoRetentionKeepsWhatAChatShows(t *testing.T) {
	ctx := context.Background()
	c := newRetainedChat(t)
	first, fresh := newFakeConversation(), newFakeConversation()
	fresh.providerConversationID, fresh.turnSeq = "thread-fresh", 100
	starts := 0
	c.open(t, fakeDriver{conv: first, start: func(ports.ChatStartConfig) (ports.ChatConversation, error) {
		if starts++; starts > 1 {
			return fresh, nil
		}
		return first, nil
	}}, "")
	task := c.seedUsage(t)

	c.send(t, first, "acp-host:a:", "before the clear", true)
	c.days(1)
	if result, err := c.svc.ClearContext(ctx, testSession); err != nil || !result.Cleared {
		t.Fatalf("ClearContext = %+v, %v", result, err)
	}
	c.send(t, fresh, "acp-host:b:", "after the clear", true)
	fresh.emit(ports.ChatEvent{Kind: ports.ChatEventUsage, ProviderEventID: "acp-host:b:usage", Usage: &ports.ChatUsage{
		InputTokens: 10, OutputTokens: 5, TotalTokens: 15, ContextUsed: 1200, ContextWindow: 200_000, ContextKnown: true, TotalsKnown: true,
	}})
	c.days(1)
	done := c.send(t, fresh, "acp-host:c:", "the last completed one", true)
	c.days(1)
	running := c.send(t, fresh, "acp-host:d:", "still running", false)
	boundary := c.now()
	queued, err := c.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: "waits", Origin: domain.MessageOriginHuman})
	if err != nil {
		t.Fatal(err)
	}
	c.days(90)

	before := c.snapshot(t)
	facts, usage, verified := c.facts(t), c.usage(t, task), c.verifiedTurn(t)
	if len(facts) < 8 || usage.Sessions[0].ContextUsed != 1200 || verified != done.ID {
		t.Fatalf("before: %d facts, usage %+v, verified turn %q, want %q", len(facts), usage.Sessions, verified, done.ID)
	}
	run := c.clean(t)
	// Of each old turn's 16 events the two boundaries stay.
	if run.EventsDeleted != 3*14+1 || run.EventsCleared != 0 || run.OutputsCleared != 3*2 {
		t.Fatalf("clean = %+v", run)
	}
	after := c.snapshot(t)
	if want := cleaned(before, boundary); !reflect.DeepEqual(after, want) {
		t.Fatalf("the screen changed:\n%+v\nwant\n%+v", after, want)
	}
	if got := c.facts(t); !reflect.DeepEqual(got, facts) {
		t.Errorf("activity facts = %+v, want %+v", got, facts)
	}
	if got := c.usage(t, task); !reflect.DeepEqual(got, usage) {
		t.Errorf("usage = %+v, want %+v", got, usage)
	}
	if got := c.verifiedTurn(t); got != verified {
		t.Errorf("verified turn = %q, want %q", got, verified)
	}
	if kept, emptied := c.events(t, "acp-host:d:"); kept != 15 || emptied != 0 {
		t.Errorf("events of the running turn: %d kept, %d emptied", kept, emptied)
	}

	// The running turn ends and the queued one starts as if nothing happened.
	fresh.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnCompleted, ProviderEventID: "acp-host:d:end",
		ProviderTurnID: running.ProviderTurnID, TurnState: domain.TurnStateCompleted,
	})
	c.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		states := map[string]domain.TurnState{}
		for _, turn := range s.Turns {
			states[turn.ID] = turn.State
		}
		return states[running.ID] == domain.TurnStateCompleted && states[queued.ID] == domain.TurnStateRunning
	})
}

// A live reconnect can replay the turn last sent to the provider. Its events
// are there after a clean, however old, so nothing is projected twice.
func TestLadoRetentionThenLiveReconnect(t *testing.T) {
	c := newRetainedChat(t)
	first := newFakeConversation()
	c.open(t, fakeDriver{conv: &terminatingConversation{fakeConversation: first}}, "")
	c.send(t, first, "acp-host:t:a", "first", true)
	c.days(1)
	last := c.send(t, first, "acp-host:t:b", "last", true)
	c.svc.StopAll(context.Background())
	c.days(90)
	before := c.snapshot(t)
	if run := c.clean(t); run.EventsDeleted != 14 || run.OutputsCleared != 2 {
		t.Fatalf("clean = %+v", run)
	}

	second := newFakeConversation()
	c.open(t, fakeDriver{conv: &liveReconnectedConversation{&nativeHistoryConversation{fakeConversation: second}}}, "thread-1")
	second.emit(turnEvents("acp-host:t:b", last.ProviderTurnID, true)...)
	second.emit(ports.ChatEvent{
		Kind: ports.ChatEventControllerState, ProviderEventID: "acp-host:t:ready", ControllerState: ports.ChatControllerReady,
	})
	c.awaitEvent(t, "acp-host:t:ready")
	after := c.snapshot(t)
	want := cleaned(before, last.RequestedAt)
	if !reflect.DeepEqual(after.Messages, want.Messages) || !reflect.DeepEqual(after.Activities, want.Activities) ||
		!reflect.DeepEqual(after.Turns, want.Turns) {
		t.Fatalf("the replay changed the screen:\n%+v\nwant\n%+v", after, want)
	}
	// The chat goes on with a new turn.
	second.turnSeq = 500
	c.send(t, second, "acp-host:u:", "goes on", true)
	if got := c.snapshot(t); len(got.Messages) != len(after.Messages)+2 || len(got.Activities) != len(after.Activities)+4 {
		t.Fatalf("after the new turn: %d messages, %d activities", len(got.Messages), len(got.Activities))
	}
}

// A cold reconnect reads the provider's whole history again. What a clean
// emptied or deleted is not projected a second time: not a turn that came from
// a history, nor one AO watched live and the history names in another way.
func TestLadoRetentionThenColdReconnect(t *testing.T) {
	for _, prefix := range []string{"acp-history:", "codex-history:thread-1:"} {
		t.Run(prefix, func(t *testing.T) {
			c := newRetainedChat(t)
			history := func(turn, text, idPrefix string) []ports.ChatEvent {
				events := turnEvents(idPrefix, turn, true)
				user := ports.ChatEvent{
					Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: idPrefix + "user", ProviderTurnID: turn,
					ProviderItemID: turn + "-user", ClientMessageID: idPrefix + "user", Text: text,
				}
				// A history has the settled items only.
				settled := []ports.ChatEvent{events[0], user}
				for _, event := range events[1:] {
					switch event.Kind {
					case ports.ChatEventActivityCompleted, ports.ChatEventMessageCompleted, ports.ChatEventTurnCompleted:
						settled = append(settled, event)
					}
				}
				return settled
			}
			imported := history("native-1", "asked elsewhere", prefix+"one:")
			first := &nativeHistoryConversation{fakeConversation: newFakeConversation(), events: imported}
			c.open(t, fakeDriver{conv: first}, "thread-1")
			c.days(1)
			live := c.send(t, first.fakeConversation, "acp-host:t:", "asked here", true)
			c.days(1)
			c.send(t, first.fakeConversation, "acp-host:u:", "asked last", true)
			c.svc.StopAll(context.Background())
			c.days(90)
			before := c.snapshot(t)
			if len(before.Turns) != 3 || len(before.Messages) != 6 || len(before.Activities) != 12 {
				t.Fatalf("before: %d turns, %d messages, %d activities", len(before.Turns), len(before.Messages), len(before.Activities))
			}
			// The import's items are emptied and their rows stay.
			run := c.clean(t)
			if run.EventsDeleted != 14 || run.EventsCleared != int64(len(imported)-2) || run.OutputsCleared != 2 {
				t.Fatalf("clean = %+v", run)
			}
			if kept, emptied := c.events(t, prefix); kept != 2 || emptied != len(imported)-2 {
				t.Fatalf("imported events: %d kept, %d emptied", kept, emptied)
			}

			for reconnect := range 2 {
				again := append(history("native-1", "asked elsewhere", prefix+"one:"), history(live.ProviderTurnID, "asked here", prefix+"two:")...)
				cold := &nativeHistoryConversation{fakeConversation: newFakeConversation(), events: again}
				c.open(t, fakeDriver{conv: cold}, "thread-1")
				if cold.historyReads() == 0 {
					t.Fatal("the cold reconnect read no history")
				}
				after := c.snapshot(t)
				if !reflect.DeepEqual(texts(after), texts(before)) || len(after.Turns) != len(before.Turns) {
					t.Fatalf("reconnect %d changed the screen:\n%v\nwant\n%v", reconnect+1, texts(after), texts(before))
				}
				c.svc.StopAll(context.Background())
			}
		})
	}
}

// A chat's events commit while a clean of many rows goes on.
func TestLadoRetentionLetsAChatWrite(t *testing.T) {
	c := newRetainedChat(t)
	conv := newFakeConversation()
	c.open(t, fakeDriver{conv: conv}, "")
	if _, err := c.raw.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 4000)
		INSERT INTO conversation_provider_events (conversation_id, session_id, method, payload_json, received_at)
		SELECT ?, ?, 'message.delta', hex(randomblob(500)), ? FROM n`,
		c.ctrl.ConversationID(), string(testSession), c.now()); err != nil {
		t.Fatal(err)
	}
	c.days(90)
	turn, err := c.svc.Send(context.Background(), testSession, ports.ChatUserMessage{Text: "now", Origin: domain.MessageOriginHuman})
	if err != nil {
		t.Fatal(err)
	}
	svc := c.retention(t)
	if _, err := svc.Clean(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	conv.emit(turnEvents("acp-host:t:", turn.ProviderTurnID, true)...)
	c.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateCompleted
	})
	view, err := svc.View(context.Background())
	if err != nil || view.Job == nil || view.Job.Written.EventsDeleted >= 4000 {
		t.Fatalf("the whole turn did not commit before the clean ended: %+v, %v", view.Job, err)
	}
	for deadline := time.Now().Add(20 * time.Second); view.Job != nil; time.Sleep(10 * time.Millisecond) {
		if view, err = svc.View(context.Background()); err != nil || time.Now().After(deadline) {
			t.Fatalf("the clean does not end: %+v, %v", view.Job, err)
		}
	}
	if view.LastClean.EventsDeleted != 4000 {
		t.Fatalf("clean = %+v", view.LastClean)
	}
	if kept, _ := c.events(t, "acp-host:t:"); kept != 16 {
		t.Fatalf("%d of the new turn's 16 events are left", kept)
	}
}

// texts is what a reader sees of a snapshot, without the cleaned output.
func texts(s store.ConversationSnapshot) []string {
	var out []string
	for _, message := range s.Messages {
		out = append(out, string(message.Role)+": "+message.Text)
	}
	for _, a := range s.Activities {
		out = append(out, fmt.Sprintf("%s %s %s %s", a.Kind, a.Status, a.Summary, a.Detail))
	}
	return out
}

// awaitEvent waits until the projector reached the event.
func (c *retainedChat) awaitEvent(t *testing.T, id string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if kept, _ := c.events(t, id); kept == 1 {
			return
		}
	}
	t.Fatalf("event %s was not projected", id)
}

func (c *retainedChat) facts(t *testing.T) []domain.LadoActivityFact {
	t.Helper()
	facts, err := c.st.LadoSessionActivityFacts(context.Background(), testSession)
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

// verifiedTurn is the turn that proves the provider's sign-in, read as the
// chat does.
func (c *retainedChat) verifiedTurn(t *testing.T) string {
	t.Helper()
	turn, err := gen.New(c.raw).SelectVerifiedAuthenticationTurn(context.Background(), gen.SelectVerifiedAuthenticationTurnParams{
		ConversationID: c.ctrl.ConversationID(), Generation: "", ProviderTurnID: "", AfterAt: sql.NullTime{Time: time.Unix(0, 0).UTC(), Valid: true},
	})
	if err != nil {
		t.Fatalf("verified turn: %v", err)
	}
	return turn.ID
}

func (c *retainedChat) usage(t *testing.T, task domain.LadoTaskID) ladousage.TaskUsage {
	t.Helper()
	usage, err := ladousage.New(ladousage.Deps{
		Store: c.st, Usage: usagesvc.NewLadoSessionUsageReader(c.st), Log: slog.New(slog.DiscardHandler),
	}).TaskUsage(context.Background(), task)
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if len(usage.Sessions) != 1 || usage.Sessions[0].SessionID != testSession {
		t.Fatalf("usage sessions = %+v", usage.Sessions)
	}
	// The task is in progress, so these two run with the clock.
	usage.EndedAt, usage.Elapsed = time.Time{}, 0
	return usage
}

// seedUsage links the chat's session to a LADO task as its worker.
func (c *retainedChat) seedUsage(t *testing.T) domain.LadoTaskID {
	t.Helper()
	ctx, at := context.Background(), c.now()
	check := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	_, err := c.st.SetLadoMode(ctx, testProject, true, at)
	check("LADO mode", err)
	repo, err := domain.LadoTrackerRepoFromOrigin("https://github.com/acme/demo.git")
	check("origin", err)
	issue := strings.Repeat("1", 64)
	task, err := c.st.CreateLadoTask(ctx, domain.LadoTask{
		ID: "lado-task-1", ProjectID: testProject, Repo: repo,
		IssueRef:  domain.LadoIssueRef(domain.TrackerID{Provider: repo.Provider, Native: repo.Native + "#12"}),
		CreatedAt: at, UpdatedAt: at,
		Issue: domain.LadoObservedIssue{Title: "Add login", State: domain.IssueOpen, SnapshotSHA256: issue, ObservedAt: at},
	})
	check("task", err)
	_, err = c.st.CreateLadoPlanRequest(ctx, domain.LadoPlanRequest{
		ID: "req-1", TaskID: task.ID, SessionID: testSession, IssueSnapshotSHA256: issue, RequestedAt: at,
	})
	check("plan request", err)
	rev, _, err := c.st.PinLadoPlanRevision(ctx, domain.LadoPlanRevision{
		ID: "lado-plan-1", TaskID: task.ID, RequestID: "req-1", SessionID: testSession, Path: domain.LadoPlanPath(task.ID),
		ArtifactVersion: 1, Source: "agent", SHA256: strings.Repeat("2", 64), BaseRef: "main", IssueSnapshotSHA256: issue, CreatedAt: at,
	})
	check("plan", err)
	policy, err := json.Marshal(map[string]string{"permissionCeiling": "auto"})
	check("policy", err)
	_, _, err = c.st.ApproveLadoPlan(ctx,
		domain.LadoPlanApproval{ID: "approval-1", RevisionID: rev.ID, TaskID: task.ID, SHA256: rev.SHA256, ApprovedAt: at},
		domain.LadoPresenceProof{Nonce: "AAAAAAAAAAAAAAAAAAAAAA", Action: domain.LadoPresencePlanApprove, SubjectID: string(rev.ID), ExpiresAt: at.Add(time.Minute), UsedAt: at},
		domain.LadoAuditEvent{At: at, Actor: "human", Action: "plan.approved", SubjectKind: "plan_revision", SubjectID: string(rev.ID), Payload: []byte("{}")},
		&domain.LadoPolicySnapshot{ID: "lado-snapshot-1", SHA256: strings.Repeat("3", 64), Content: policy},
		&domain.LadoQueueEntry{ID: "lado-queue-1"})
	check("approval", err)
	claimed, err := c.st.ClaimLadoQueueEntries(ctx, at, at.Add(time.Hour), 1, nil, func() string { return "lease-1" })
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim = %+v, %v", claimed, err)
	}
	check("execution", c.st.LinkLadoExecution(ctx, claimed[0].ID, claimed[0].LeaseToken, domain.LadoExecution{SessionID: testSession, StartedAt: at}))
	return task.ID
}
