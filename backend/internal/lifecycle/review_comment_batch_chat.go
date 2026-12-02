package lifecycle

// LADO fork (#63): a review comment batch (#89) reaches a Chat session the way
// upstream's per-comment feedback does (sendChatReviewFeedbackLocked): under a
// stable client message id, a queued relay is an attempt and not a delivery,
// and only a relay whose turn never started goes again within the attempt
// cap. Each comment remembers the id of the batch that carried it, in the PR's
// persisted dedup state, so another observation or a restart settles it
// without a second paste.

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

// reviewBatchChat is the Chat delivery store when id is a Chat session.
func (m *Manager) reviewBatchChat(ctx context.Context, id domain.SessionID) (reviewNoticeChatStore, bool, error) {
	chat, ok := m.store.(reviewNoticeChatStore)
	if !ok {
		return nil, false, nil
	}
	rec, found, err := m.store.GetSession(ctx, id)
	if err != nil || !found {
		return nil, false, err
	}
	return chat, domain.NormalizeSessionMode(rec.Mode) == domain.SessionModeChat, nil
}

// reviewBatchTurnDelivered reads a relayed turn as chatReviewFeedbackState
// does: one that started, or reached a state only a started turn reaches.
func reviewBatchTurnDelivered(turn domain.TurnState, started bool) bool {
	return started || turn == domain.TurnStateRunning || turn == domain.TurnStateCompleted ||
		turn == domain.TurnStateRecovered || turn == domain.TurnStateCancelled
}

// settleReviewBatchCommentLocked reads the turn of the batch that last carried
// c at its current signature. A delivered batch marks c seen and reports
// changed; inFlight says the batch still waits in the Chat queue. A batch that
// never started, or one that carried an older signature, leaves c due again.
// Caller holds react.mu.
func (m *Manager) settleReviewBatchCommentLocked(ctx context.Context, chat reviewNoticeChatStore, id domain.SessionID, c reviewCommentNudge) (inFlight, changed bool, err error) {
	key := reviewBatchChatKey(c.key)
	clientID, sig, ok := strings.Cut(m.react.seen[key], "\x00")
	if !ok || sig != c.sig {
		return false, false, nil
	}
	turn, _, started, found, err := chat.ReviewNoticeChatDelivery(ctx, id, clientID)
	if err != nil || !found {
		return false, false, err
	}
	if reviewBatchTurnDelivered(turn, started) {
		m.react.seen[c.key] = c.sig
		delete(m.react.seen, key)
		return false, true, nil
	}
	return turn == domain.TurnStateQueued, false, nil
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

// rememberReviewBatchLocked records that the batch clientID carried comments,
// and settles the ones whose turn already started. Caller holds react.mu.
func (m *Manager) rememberReviewBatchLocked(ctx context.Context, chat reviewNoticeChatStore, id domain.SessionID, clientID string, comments []reviewCommentNudge) error {
	for _, c := range comments {
		m.react.seen[reviewBatchChatKey(c.key)] = clientID + "\x00" + c.sig
	}
	for _, c := range comments {
		if _, _, err := m.settleReviewBatchCommentLocked(ctx, chat, id, c); err != nil {
			return err
		}
	}
	return nil
}
