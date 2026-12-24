package lifecycle

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// LADO's rules for review comments on top of upstream's PR feedback batch
// (batch.go), which owns sending, dedup and settling:
//
//   - the worker's own replies in a review thread are not relayed (#48);
//   - one PR check relays at most so many comments with their bodies, and names
//     the rest (#89);
//   - the exact AO command that closes a thread is given once per check (#85).

// Limits of the review comments one PR check relays (#89). Comments past either
// limit are named without their bodies (location, Thread ID and URL only) and
// get no nudge of their own, so their full text goes on the next observed PR
// change. The byte limit counts whole comment messages; the first comment
// always goes in even if it alone is over the limit, because bodies are never
// cut.
const (
	reviewCommentBatchMaxComments = 20
	reviewCommentBatchMaxBytes    = 24000
	// reviewCommentOmittedMaxLines caps the body-less lines listing the
	// comments that did not fit; the rest are counted as "and K more".
	reviewCommentOmittedMaxLines = 50
)

// withoutWorkerReviewReplies leaves out the worker's own replies in a review
// thread, which are stored as unresolved comments too (#48). stored is every
// persisted comment of the PR. The run list is read only when a comment would
// be relayed; when it cannot be read no comment is returned, because relaying
// the replies is worse than waiting for the next poll.
func (m *Manager) withoutWorkerReviewReplies(ctx context.Context, id domain.SessionID, prURL string, unresolved []ports.PRCommentObservation, stored []domain.PullRequestComment) ([]ports.PRCommentObservation, error) {
	lister, ok := m.store.(ReviewRunLister)
	if !ok || !anyAutoInjectReview(unresolved) {
		return unresolved, nil
	}
	runs, err := lister.ListReviewRunsBySession(ctx, id)
	if err != nil {
		return nil, errors.Errorf("list review runs for %s: %w", id, err)
	}
	replies := loadReviewReplyFilter(runs, prURL, stored)
	kept := make([]ports.PRCommentObservation, 0, len(unresolved))
	for _, comment := range unresolved {
		if !replies.isWorkerReviewReply(comment) {
			kept = append(kept, comment)
		}
	}
	return kept, nil
}

func anyAutoInjectReview(comments []ports.PRCommentObservation) bool {
	for _, c := range comments {
		if c.AutoInjectReview {
			return true
		}
	}
	return false
}

// limitReviewComments applies the batch limits to the comments still due and
// appends the notice about those left out and the thread-closing procedure to
// the last one that goes in. Nudges already sent stay as they are and do not
// count. It runs after the resolved threads were dropped, so the nudge that
// carries the procedure is one that goes out. While the session does not take
// review feedback every comment is only marked seen, so nothing is left out.
func (m *Manager) limitReviewComments(ctx context.Context, rec domain.SessionRecord, prURL string, prNumber int, nudges []pendingNudge) ([]pendingNudge, error) {
	if m.guard == nil || !rec.AutoInjectReview {
		return nudges, nil
	}
	kept := make([]pendingNudge, 0, len(nudges))
	var omitted []ports.PRCommentObservation
	last, count, size := -1, 0, 0
	for _, n := range nudges {
		if n.comment != nil {
			due, _, err := m.nudgeDue(ctx, prURL, n.key, n.sig, n.maxAttempts)
			if err != nil {
				return nil, err
			}
			if due {
				// Once one comment is left out the later ones are too, so what
				// goes in is always the first ones the store lists.
				if len(omitted) > 0 || count >= reviewCommentBatchMaxComments || (count > 0 && size+len(n.msg) > reviewCommentBatchMaxBytes) {
					omitted = append(omitted, *n.comment)
					continue
				}
				count, size, last = count+1, size+len(n.msg), len(kept)
			}
		}
		kept = append(kept, n)
	}
	if last < 0 {
		return kept, nil
	}
	// The Chat's event row reads the PR link from the message's last line, so
	// that line stays last.
	msg, link := kept[last].msg, ""
	if prURL != "" {
		line := "\nPR: " + domain.SanitizeControlChars(prURL)
		if head, ok := strings.CutSuffix(msg, line); ok {
			msg, link = head, "\n"+line
		}
	}
	if len(omitted) > 0 {
		msg += "\n\n" + strings.TrimRight(formatOmittedReviewComments(omitted), "\n")
	}
	kept[last].msg = msg + "\n\n" + reviewThreadResolveInstructions(prNumber) + link
	return kept, nil
}

// formatOmittedReviewComments names the due comments that did not fit, one
// body-less line each, so the worker can act on them without waiting:
// lifecycle runs only when the PR changes, so their full text may not come
// until after the worker's next push.
func formatOmittedReviewComments(omitted []ports.PRCommentObservation) string {
	var msg strings.Builder
	fmt.Fprintf(&msg, "%d more unresolved review comment(s) did not fit in this message. Their location, Thread ID and URL are listed below; address them too. "+
		"Do not wait for AO: it sends their full text only when the PR changes again (for example after your push).\n", len(omitted))
	for i, c := range omitted {
		if i == reviewCommentOmittedMaxLines {
			fmt.Fprintf(&msg, "and %d more on the PR\n", len(omitted)-i)
			break
		}
		location := "(general)"
		if c.File != "" {
			location = domain.SanitizeControlChars(c.File)
			if c.Line > 0 {
				location = fmt.Sprintf("%s:%d", location, c.Line)
			}
		}
		author := domain.SanitizeControlChars(c.Author)
		if strings.TrimSpace(author) == "" {
			author = "unknown reviewer"
		}
		fmt.Fprintf(&msg, "- %s (@%s)", location, author)
		if c.ThreadID != "" {
			fmt.Fprintf(&msg, " Thread ID: %s", domain.SanitizeControlChars(c.ThreadID))
		}
		if c.URL != "" {
			fmt.Fprintf(&msg, " %s", domain.SanitizeControlChars(c.URL))
		}
		msg.WriteString("\n")
	}
	return msg.String()
}

// reviewThreadResolveInstructions is the thread-closing procedure (#85):
// workers otherwise look for glab or gh, find no token, and stop with the
// thread still open, which keeps the PR from being ready to merge. It must keep
// saying to list only addressed thread IDs: the command closes every unresolved
// thread when called without IDs. prNumber 0 prints a placeholder.
func reviewThreadResolveInstructions(prNumber int) string {
	number := "<PR number>"
	if prNumber > 0 {
		number = strconv.Itoa(prNumber)
	}
	return fmt.Sprintf("After you push, resolve each thread you addressed with `ao pr resolve-comments %s <thread id...>`. "+
		"The AO daemon handles this for both GitHub and GitLab, so you do not need glab, gh or a token. "+
		"Called without IDs the command resolves every unresolved thread, so list only the thread IDs you addressed. "+
		"Do not resolve a thread you decided not to address; report why with `ao report --checkpoint --note \"<thread id>: <reason>\"`. "+
		"If the command fails (for example because AO tracks the same number in more than one repository), do not try another tool to resolve the thread; "+
		"report it with `ao report --needs-input --note \"<PR URL> <thread id...>: <error>\"`.", number)
}

// lockReviewNotices takes the lock that keeps the submit path, the sweep and a
// feedback batch from sending one session's "review done" notice twice.
// Upstream holds one lock for every session across the paste, so a pane that
// hangs stops every other session's review feedback (#80, #108).
func (m *Manager) lockReviewNotices(id domain.SessionID) func() {
	return m.react.lockKey("review-notice:" + string(id))
}
