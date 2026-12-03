package lifecycle

// LADO fork (#63): a review comment batch (#89) reaches a Chat session the way
// upstream's per-comment feedback does (sendChatReviewFeedback): under a
// stable client message id, a queued relay is an attempt and not a delivery,
// and only a relay whose turn never started goes again within the attempt
// cap. Each comment remembers the id of the batch that carried it, in the PR's
// persisted dedup state, so another observation or a restart settles it
// without a second paste.
//
// LADO fork (#80): as in upstream's sendChatReviewFeedback, the Chat delivery
// store is read outside react.mu and what it said is applied under it. The
// PR's batch key lock (sendReviewCommentBatch) keeps the remembered batches
// from changing in between.

import (
	"context"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// reviewBatchChatKey is where a comment's in-flight batch is remembered:
// "comment-chat:<url>:<id>", which persists with the PR as its comment key
// does and never reads as one ("comment:").
func reviewBatchChatKey(commentKey string) string {
	return "comment-chat" + strings.TrimPrefix(commentKey, "comment")
}

// reviewBatchTargetOf is where a batch for id's PR prURL goes: chat is set
// when id is a Chat session and the store can read Chat deliveries.
func (m *Manager) reviewBatchTargetOf(ctx context.Context, id domain.SessionID, prURL string) (reviewBatchTarget, error) {
	t := reviewBatchTarget{id: id, prURL: prURL}
	chat, ok := m.store.(reviewNoticeChatStore)
	if !ok {
		return t, nil
	}
	rec, found, err := m.store.GetSession(ctx, id)
	if err != nil || !found {
		return t, err
	}
	if domain.NormalizeSessionMode(rec.Mode) == domain.SessionModeChat {
		t.chat = chat
	}
	return t, nil
}

// reviewBatchTurnDelivered reads a relayed turn as chatReviewFeedbackState
// does: one that started, or reached a state only a started turn reaches.
func reviewBatchTurnDelivered(turn domain.TurnState, started bool) bool {
	return started || turn == domain.TurnStateRunning || turn == domain.TurnStateCompleted ||
		turn == domain.TurnStateRecovered || turn == domain.TurnStateCancelled
}

// reviewBatchTurn is what the Chat delivery store says of one batch relay.
type reviewBatchTurn struct {
	delivered bool // its turn started
	queued    bool // it still waits in the Chat queue
}

// readReviewBatchTurn reads the turn of the batch relayed as clientID. Call it
// without react.mu.
func readReviewBatchTurn(ctx context.Context, t reviewBatchTarget, clientID string) (reviewBatchTurn, error) {
	turn, _, started, found, err := t.chat.ReviewNoticeChatDelivery(ctx, t.id, clientID)
	if err != nil || !found {
		return reviewBatchTurn{}, err
	}
	if reviewBatchTurnDelivered(turn, started) {
		return reviewBatchTurn{delivered: true}, nil
	}
	return reviewBatchTurn{queued: turn == domain.TurnStateQueued}, nil
}

// reviewBatchCarrierLocked is the client id of the batch that last carried c
// at its current signature. Caller holds react.mu.
func (m *Manager) reviewBatchCarrierLocked(c reviewCommentNudge) (string, bool) {
	clientID, sig, ok := strings.Cut(m.react.seen[reviewBatchChatKey(c.key)], "\x00")
	if !ok || sig != c.sig {
		return "", false
	}
	return clientID, true
}

// markReviewBatchDeliveredLocked marks c seen at its signature once the batch
// that carried it started. Caller holds react.mu.
func (m *Manager) markReviewBatchDeliveredLocked(c reviewCommentNudge) {
	m.react.seen[c.key] = c.sig
	delete(m.react.seen, reviewBatchChatKey(c.key))
}

// settleReviewBatchComments reads the turn of the batch that last carried each
// comment at its current signature. A delivered batch marks the comment seen,
// and settled says one did; inFlight names the comments whose batch still
// waits in the Chat queue. A batch that never started, or one that carried an
// older signature, leaves the comment due again. Call it without react.mu,
// holding the PR's batch key lock.
func (m *Manager) settleReviewBatchComments(ctx context.Context, t reviewBatchTarget, comments []reviewCommentNudge) (inFlight map[string]bool, settled bool, err error) {
	carriers := make(map[string]string, len(comments))
	m.react.mu.Lock()
	for _, c := range comments {
		if clientID, ok := m.reviewBatchCarrierLocked(c); ok {
			carriers[c.key] = clientID
		}
	}
	m.react.mu.Unlock()
	turns := make(map[string]reviewBatchTurn, len(carriers))
	for _, c := range comments {
		clientID, ok := carriers[c.key]
		if _, read := turns[clientID]; !ok || read {
			continue
		}
		if turns[clientID], err = readReviewBatchTurn(ctx, t, clientID); err != nil {
			return nil, false, err
		}
	}
	inFlight = map[string]bool{}
	m.react.mu.Lock()
	defer m.react.mu.Unlock()
	for _, c := range comments {
		clientID, ok := carriers[c.key]
		if !ok {
			continue
		}
		switch turn := turns[clientID]; {
		case turn.delivered:
			m.markReviewBatchDeliveredLocked(c)
			settled = true
		case turn.queued:
			inFlight[c.key] = true
		}
	}
	return inFlight, settled, nil
}

// reviewBatchClientID is the client message id of one batch send: the PR, the
// comments at their signatures, and the highest attempt among them, so a
// retry of the same comments is a new message.
func reviewBatchClientID(prURL string, comments []reviewCommentNudge, attempts map[string]int) string {
	parts := make([]string, 0, len(comments))
	highest := 0
	for _, c := range comments {
		parts = append(parts, c.key+"\x00"+c.sig)
		highest = max(highest, attempts[c.key])
	}
	return reviewFeedbackClientID("comment-batch:"+prURL, strings.Join(parts, "\x01"), highest)
}

// rememberReviewBatchLocked records that the batch clientID carried comments:
// as seen when its turn already started (delivered, read before react.mu was
// taken), else as in flight under clientID. Caller holds react.mu.
func (m *Manager) rememberReviewBatchLocked(clientID string, comments []reviewCommentNudge, delivered bool) {
	for _, c := range comments {
		if delivered {
			m.markReviewBatchDeliveredLocked(c)
			continue
		}
		m.react.seen[reviewBatchChatKey(c.key)] = clientID + "\x00" + c.sig
	}
}
