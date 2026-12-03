package lifecycle

// LADO fork (#80): the pieces of sendReviewCommentBatch (#89) that follow
// upstream's sendOnce lock shape (upstream PR 7583). The batch holds one lock
// for its PR (reviewBatchLockKey) across check, send and record, and takes
// react.mu only while it reads or writes the dedup maps. The pane write and the
// Chat delivery reads happen without react.mu, so a batch wedged on one
// session does not hold up any other session's nudge. A batch's comment keys
// ("comment:…" and "comment-chat:…") are touched only on this path, so the
// PR's lock serializes them. Take that lock before react.mu, never under it.

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// reviewBatchTarget is where one batch goes: the session, its PR, and the
// Chat delivery store when the session is a Chat session.
type reviewBatchTarget struct {
	id    domain.SessionID
	prURL string
	chat  reviewNoticeChatStore // nil unless the session is a Chat session
}

// reviewBatchLockKey is the react.lockKey key of prURL's batch.
func reviewBatchLockKey(prURL string) string {
	return "comment-batch:" + prURL
}

// loadPRSignatures merges prURL's persisted dedup state into memory once per
// process, as nudgeDue does.
func (m *Manager) loadPRSignatures(ctx context.Context, prURL string) error {
	m.react.mu.Lock()
	defer m.react.mu.Unlock()
	if prURL == "" || m.react.loaded[prURL] {
		return nil
	}
	if err := m.loadPRSignaturesLocked(ctx, prURL); err != nil {
		return err
	}
	m.react.loaded[prURL] = true
	return nil
}

// dueReviewBatchCommentsLocked is the comments of b that still owe a send: not
// in flight in a Chat queue, not sent at their signature, and within the
// attempt budget. Caller holds react.mu.
func (m *Manager) dueReviewBatchCommentsLocked(b reviewCommentBatch, inFlight map[string]bool) []reviewCommentNudge {
	due := make([]reviewCommentNudge, 0, len(b.comments))
	for _, c := range b.comments {
		if inFlight[c.key] || m.react.seen[c.key] == c.sig {
			continue
		}
		if b.maxAttempts > 0 && m.react.attempts[c.key] >= b.maxAttempts {
			continue
		}
		due = append(due, c)
	}
	return due
}

// recordReviewBatchSend records a batch the guard sent: Send → in-memory
// mutation → durable persist, as in sendOnce. Only the comments whose bodies
// went in (sent) are recorded. A Chat relay is an attempt until its turn
// starts; that turn is read before react.mu is taken.
func (m *Manager) recordReviewBatchSend(ctx context.Context, t reviewBatchTarget, clientID string, sent []reviewCommentNudge) error {
	var turn reviewBatchTurn
	var readErr error
	if t.chat != nil {
		turn, readErr = readReviewBatchTurn(ctx, t, clientID)
	}
	m.react.mu.Lock()
	defer m.react.mu.Unlock()
	for _, c := range sent {
		if t.chat == nil {
			m.react.seen[c.key] = c.sig
		}
		m.react.attempts[c.key]++
	}
	if t.chat != nil {
		m.rememberReviewBatchLocked(clientID, sent, turn.delivered && readErr == nil)
	}
	if t.prURL != "" {
		if err := m.persistPRSignaturesLocked(ctx, t.prURL); err != nil {
			return err
		}
	}
	return readErr
}

// reviewCommentsOf is the comments of nudges, nil when there are none.
func reviewCommentsOf(nudges []reviewCommentNudge) []ports.PRCommentObservation {
	if len(nudges) == 0 {
		return nil
	}
	out := make([]ports.PRCommentObservation, 0, len(nudges))
	for _, c := range nudges {
		out = append(out, c.comment)
	}
	return out
}
