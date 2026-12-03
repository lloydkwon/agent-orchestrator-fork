package lifecycle

// LADO fork (#80): upstream's send-time review-thread re-read
// (dropResolvedThreads, upstream PR 7583) for the review comment batch (#89).
// A batch nudge has no threadID of its own; each of its comments carries the
// ThreadID of its review thread. dropResolvedThreads calls these two from its
// due loop and its filter loop. Neither takes react.mu nor a key lock:
// nudgeDue takes react.mu itself, and the filter runs under the react.mu that
// dropResolvedThreads already holds.

import "context"

// reviewBatchRereadDue reports whether a comment of b with a review thread
// still owes a send, so the re-read is worth its provider call.
func (m *Manager) reviewBatchRereadDue(ctx context.Context, prURL string, b *reviewCommentBatch) (bool, error) {
	for _, c := range b.comments {
		if c.comment.ThreadID == "" {
			continue
		}
		due, _, err := m.nudgeDue(ctx, prURL, c.key, c.sig, b.maxAttempts)
		if err != nil || due {
			return due, err
		}
	}
	return false, nil
}

// withoutResolvedBatchComments is b without the comments whose thread is in
// resolved, and whether any comment is left to send.
func withoutResolvedBatchComments(b reviewCommentBatch, resolved map[string]bool) (reviewCommentBatch, bool) {
	kept := make([]reviewCommentNudge, 0, len(b.comments))
	for _, c := range b.comments {
		if c.comment.ThreadID == "" || !resolved[c.comment.ThreadID] {
			kept = append(kept, c)
		}
	}
	return reviewCommentBatch{comments: kept, maxAttempts: b.maxAttempts, message: b.message}, len(kept) > 0
}
