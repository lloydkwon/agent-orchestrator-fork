package chat_test

// LADO fork (agent-orchestrator-fork#93): the chat retention came from a fork
// that has not taken upstream's chat since v0.15.x. These tests hold a clean to
// the chat this fork has: upstream's turn-less provider cycles, the fork's
// provider-initiated turns, and the usage-limit auto-resume.

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/store"
)

// providerCycle is one of upstream's turn-less provider cycles as the ACP
// driver streams it outside a prompt: items of its own between the provider's
// running and idle states, and no provider event ids, as the persistent host
// numbers only a prompt's frames. A cycle without end is still running.
func providerCycle(id string, end bool) []ports.ChatEvent {
	command := ports.ChatEvent{
		Kind: ports.ChatEventActivityStarted, ProviderItemID: "command-" + id, ActivityKind: domain.ActivityKindCommand,
		ActivityStatus: domain.ActivityStatusRunning, Summary: "command", Detail: []byte(`{"command":"make test"}`),
	}
	events := []ports.ChatEvent{
		{Kind: ports.ChatEventProviderState, ThreadState: &ports.ChatThreadState{Status: domain.ThreadStatusActive}},
		command,
		{Kind: ports.ChatEventCommandOutputDelta, ProviderItemID: "command-" + id, Delta: "output of " + id},
	}
	if !end {
		return events
	}
	completed := command
	completed.Kind, completed.ActivityStatus = ports.ChatEventActivityCompleted, domain.ActivityStatusCompleted
	return append(events, completed,
		ports.ChatEvent{Kind: ports.ChatEventMessageDelta, ProviderItemID: "assistant-" + id, Delta: "note of " + id},
		ports.ChatEvent{Kind: ports.ChatEventMessageCompleted, ProviderItemID: "assistant-" + id, Text: "note of " + id},
		ports.ChatEvent{Kind: ports.ChatEventProviderState, ThreadState: &ports.ChatThreadState{Status: domain.ThreadStatusIdle}},
	)
}

// settledMessage reports whether the snapshot has a settled message of text.
func settledMessage(s store.ConversationSnapshot, text string) bool {
	for _, message := range s.Messages {
		if message.Text == text && !message.Streaming {
			return true
		}
	}
	return false
}

// providerTurn is the turn the provider names id, and whether there is one.
func snapshotProviderTurn(s store.ConversationSnapshot, id string) (domain.ConversationTurn, bool) {
	for _, turn := range s.Turns {
		if turn.ProviderTurnID == id {
			return turn, true
		}
	}
	return domain.ConversationTurn{}, false
}

// signals counts the activity signals the chat reported for event.
func (c *retainedChat) signals(event string) int {
	n := 0
	for _, signal := range c.activity.snapshot() {
		if signal.Event == event {
			n++
		}
	}
	return n
}

// Upstream's provider cycles and the fork's provider-initiated turns run
// without a prompt from AO, and outside a prompt the provider events have no
// id. A clean empties their output as any other, so the summaries stay; a
// cycle still running is untouched, settles as its own rows afterwards and
// reports the chat idle again.
func TestLadoRetentionKeepsProviderCycles(t *testing.T) {
	c := newRetainedChat(t)
	conv := newFakeConversation()
	c.open(t, fakeDriver{conv: conv}, "")

	c.send(t, conv, "acp-host:a:", "asked", true)
	c.days(1)
	conv.emit(providerCycle("old", true)...)
	c.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return settledMessage(s, "note of old") })
	c.days(1)
	own := ports.ProviderInitiatedTurnPrefix + "cycle-1"
	ownEvents := turnEvents("", own, true)
	for i := range ownEvents {
		ownEvents[i].ProviderEventID = ""
	}
	conv.emit(ownEvents...)
	c.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		turn, ok := snapshotProviderTurn(s, own)
		return ok && turn.State == domain.TurnStateCompleted
	})
	c.days(1)
	last := c.send(t, conv, "acp-host:b:", "asked again", true)
	c.days(1)
	conv.emit(providerCycle("running", false)...)
	c.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return activityByItem(s, "command-running").CommandOutput == "output of running"
	})
	c.days(90)

	before := c.snapshot(t)
	if _, ok := snapshotProviderTurn(before, own); !ok || len(before.Turns) != 3 {
		t.Fatalf("before: %d turns, want the provider's own among 3", len(before.Turns))
	}
	idles := c.signals("chat.provider.idle")
	run := c.clean(t)
	// The last turn sent, "asked again", bounds the clean. Before it, each of
	// the two turns keeps its two boundaries of 16 events and its command and
	// tool output goes; the old cycle's 7 events and its command output go.
	if run.EventsDeleted != 2*14+7 || run.EventsCleared != 0 || run.OutputsCleared != 2*2+1 {
		t.Fatalf("clean = %+v", run)
	}
	after := c.snapshot(t)
	if want := cleaned(before, last.RequestedAt); !reflect.DeepEqual(after, want) {
		t.Fatalf("the screen changed:\n%+v\nwant\n%+v", after, want)
	}
	old := activityByItem(after, "command-old")
	if old.Summary != "command" || old.CommandOutput != "" || !old.CommandOutputTruncated {
		t.Fatalf("old cycle command = %+v, want its summary without output", old)
	}

	// The running cycle ends, and the next one is a cycle of its own.
	conv.emit(providerCycle("running", true)[3:]...)
	conv.emit(providerCycle("next", true)...)
	settled := c.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return settledMessage(s, "note of running") && settledMessage(s, "note of next") &&
			activityByItem(s, "command-next").Status == domain.ActivityStatusCompleted
	})
	running := activityByItem(settled, "command-running")
	if running.Status != domain.ActivityStatusCompleted || running.CommandOutput != "output of running" || running.TurnID != "" {
		t.Fatalf("the running cycle's command = %+v", running)
	}
	deadline := time.Now().Add(5 * time.Second)
	for c.signals("chat.provider.idle") < idles+2 {
		if time.Now().After(deadline) {
			t.Fatalf("%d idle reports after the clean, want 2", c.signals("chat.provider.idle")-idles)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// retainedUsageLimit is the provider's text for the limit, as it sends it.
const retainedUsageLimit = "You've hit your usage limit. Try again later."

// A turn that hit the usage limit, with the developer's consent to resume it,
// is the last turn sent to the provider, so a clean keeps its events and
// output, however long the limit lasted. Older turns are cleaned, and the
// resume sends the same prompt once.
func TestLadoRetentionKeepsAUsageLimitAutoResume(t *testing.T) {
	ctx := context.Background()
	c := newRetainedChat(t)
	conv := newFakeConversation()
	c.open(t, fakeDriver{conv: conv}, "")
	c.conv = conv

	c.send(t, conv, "acp-host:a:", "earlier", true)
	c.days(1)
	source, err := c.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: "finish this task", Origin: domain.MessageOriginHuman})
	if err != nil {
		t.Fatal(err)
	}
	reset := c.now().Add(time.Hour)
	conv.emit(turnEvents("acp-host:l:", source.ProviderTurnID, false)...)
	conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnCompleted, ProviderEventID: "acp-host:l:end", ProviderTurnID: source.ProviderTurnID,
		TurnState: domain.TurnStateFailed, Err: errors.New(retainedUsageLimit), UsageLimitResetsAt: reset,
	})
	failed, _ := turnByID(failedTurnSnapshot(t, c.harness, source.ID), source.ID)
	if failed.UsageLimit == nil || failed.UsageLimit.ResetsAt == nil || !failed.UsageLimit.ResetsAt.Equal(reset) {
		t.Fatalf("usage limit = %+v, want a reset at %s", failed.UsageLimit, reset)
	}
	if err := c.svc.SetTurnAutoResume(ctx, testSession, source.ID, true); err != nil {
		t.Fatal(err)
	}
	// Past both periods: 14 days of events, 30 of output.
	c.days(40)

	before := c.snapshot(t)
	run := c.clean(t)
	if run.EventsDeleted != 14 || run.EventsCleared != 0 || run.OutputsCleared != 2 {
		t.Fatalf("clean = %+v", run)
	}
	if kept, emptied := c.events(t, "acp-host:l:"); kept != 16 || emptied != 0 {
		t.Fatalf("events of the limited turn: %d kept, %d emptied", kept, emptied)
	}
	after := c.snapshot(t)
	if want := cleaned(before, source.RequestedAt); !reflect.DeepEqual(after, want) {
		t.Fatalf("the screen changed:\n%+v\nwant\n%+v", after, want)
	}
	if limited, _ := turnByID(after, source.ID); limited.UsageLimit == nil || !limited.UsageLimit.AutoResume {
		t.Fatalf("limited turn after the clean = %+v, want the consent kept", limited)
	}

	for range 2 {
		if err := c.svc.ResumeUsageLimitedTurns(ctx); err != nil {
			t.Fatal(err)
		}
	}
	sent := conv.sentMessages()
	if len(sent) != 3 || sent[2].Text != "finish this task" {
		t.Fatalf("provider received %+v, want one resume of the limited prompt", sent)
	}
	resumed, err := c.st.TurnByID(ctx, source.ID)
	if err != nil || resumed.UsageLimit == nil || resumed.UsageLimit.AutoResume || resumed.UsageLimit.ResumeError != "" {
		t.Fatalf("source = %+v, %v, want consumed consent", resumed, err)
	}
}
