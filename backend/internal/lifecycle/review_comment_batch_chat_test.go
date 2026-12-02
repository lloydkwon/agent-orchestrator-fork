package lifecycle

import (
	"context"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// messageRelay is a chatRelay that also keeps each message's text.
type messageRelay struct {
	*chatRelay
	msgs []string
}

func (r *messageRelay) Send(ctx context.Context, id domain.SessionID, msg string) error {
	r.msgs = append(r.msgs, msg)
	return r.chatRelay.Send(ctx, id, msg)
}

// LADO fork (#63): in a Chat session a review comment batch (#89) waits as
// upstream's per-comment feedback does. A comment whose batch is still queued
// is not pasted again, a comment that arrives meanwhile goes on its own, and
// once the turns start nothing goes again, after a restart either.
func TestReviewCommentBatchInChatWaitsForItsQueuedTurn(t *testing.T) {
	_, st, relay, _ := newChatNoticeManager(t, domain.TurnStateQueued)
	st.runs = nil
	messages := &messageRelay{chatRelay: relay}
	m := New(st, messages)
	comments := changesRequestedComments()
	observation := ports.PRObservation{Fetched: true, URL: donePR}

	st.comments[donePR] = comments[:1]
	if err := m.ApplyPRObservation(ctx, "w-1", observation); err != nil {
		t.Fatal(err)
	}
	if len(relay.ids) != 1 || !strings.Contains(messages.msgs[0], "nil check") {
		t.Fatalf("first batch = %v %q, want one carrying the first comment", relay.ids, messages.msgs)
	}

	// The second comment arrives while the first batch waits in the queue.
	st.comments[donePR] = comments
	if err := m.ApplyPRObservation(ctx, "w-1", observation); err != nil {
		t.Fatal(err)
	}
	if len(relay.ids) != 2 || relay.ids[1] == relay.ids[0] {
		t.Fatalf("batch ids = %v, want a second, distinct one", relay.ids)
	}
	if second := messages.msgs[1]; !strings.Contains(second, "missing test") || strings.Contains(second, "nil check") {
		t.Fatalf("second batch = %q, want the new comment alone", second)
	}

	// Both turns start; neither comment goes again, after a restart either.
	st.turns[relay.ids[0]] = domain.TurnStateCompleted
	st.turns[relay.ids[1]] = domain.TurnStateRunning
	if err := m.ApplyPRObservation(ctx, "w-1", observation); err != nil {
		t.Fatal(err)
	}
	if err := New(st, messages).ApplyPRObservation(ctx, "w-1", observation); err != nil {
		t.Fatal(err)
	}
	if len(relay.ids) != 2 {
		t.Fatalf("batch ids after the turns started = %v, want no more", relay.ids)
	}
}

// A terminal session's batch is delivered once pasted, as before (#89).
func TestReviewCommentBatchInATerminalIsDeliveredOncePasted(t *testing.T) {
	_, st, relay, _ := newChatNoticeManager(t, domain.TurnStateQueued)
	st.runs = nil
	rec := st.sessions["w-1"]
	rec.Mode = domain.SessionModeTUI
	st.sessions["w-1"] = rec
	m := New(st, relay)
	st.comments[donePR] = changesRequestedComments()
	observation := ports.PRObservation{Fetched: true, URL: donePR}
	for range 2 {
		if err := m.ApplyPRObservation(ctx, "w-1", observation); err != nil {
			t.Fatal(err)
		}
	}
	if len(relay.ids) != 1 || relay.ids[0] != "" {
		t.Fatalf("terminal batch ids = %q, want one paste without a client message id", relay.ids)
	}
}
