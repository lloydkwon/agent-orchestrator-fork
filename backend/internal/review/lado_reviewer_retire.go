package review

// LADO fork (#101): the AO reviewer of a LADO execution worker closes once
// its passes have ended with a verdict. AO keeps one reviewer per worker for
// the next pass and closes it only when the worker ends
// (TeardownReviewerTerminal). The reviewer works in the worker's worktree, so
// on a machine whose checkout guard refuses git merge, rebase and checkout in
// a folder another Claude process holds, a reviewer left there blocks the
// worker when LADO asks it to bring its folder to the PR head or to merge its
// base. The review row keeps the reviewer's agent session id and Chat
// conversation, so the next pass relaunches the reviewer and resumes them
// (TriggerWithOptions). A closed reviewer stays closed when the daemon starts
// again (the Chat recovery, restoreRecoverableChatReviewer) and when its
// worker is restored (LadoKeepsReviewerClosed), which would otherwise launch
// it again in the worker's folder. Other sessions keep AO's behaviour.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// defaultLadoRetireGrace is how long a reviewer keeps running after the
// verdict that ended its last pass, so its submit command returns and its
// turn ends before the reviewer closes.
const defaultLadoRetireGrace = 3 * time.Second

// ladoRetireTimeout bounds one closing: the reads and the reviewers'
// teardown. A Chat host takes up to about 10 s to stop its provider.
const ladoRetireTimeout = 2 * time.Minute

// ladoRetireGrace holds the grace in nanoseconds; tests shorten it.
var ladoRetireGrace atomic.Int64

func init() { ladoRetireGrace.Store(int64(defaultLadoRetireGrace)) }

// LadoRetireReviewerAfterVerdict closes, after a short grace, the reviewers of
// workerID when it is a LADO execution worker and none of their passes is
// queued or running any more. It returns at once: a review result never waits
// on it. A failure is logged. A nil engine does nothing.
func (e *Engine) LadoRetireReviewerAfterVerdict(ctx context.Context, workerID domain.SessionID) {
	if e == nil || e.sessions == nil || workerID == "" {
		return
	}
	worker, found, err := e.sessions.GetSession(ctx, workerID)
	if err != nil {
		slog.Default().WarnContext(ctx, "LADO could not read a worker after its review verdict; its reviewer stays until the worker ends",
			"worker", workerID, "err", err)
		return
	}
	if !found || !ladoRunWorker(worker) {
		return
	}
	grace := time.Duration(ladoRetireGrace.Load())
	go e.ladoRetireLater(context.WithoutCancel(ctx), workerID, grace)
}

func (e *Engine) ladoRetireLater(ctx context.Context, workerID domain.SessionID, grace time.Duration) {
	time.Sleep(grace)
	ctx, cancel := context.WithTimeout(ctx, ladoRetireTimeout)
	defer cancel()
	closed, err := e.ladoRetireIdleReviewer(ctx, workerID)
	if err != nil {
		slog.Default().WarnContext(ctx, "LADO could not close a worker's reviewer after its review verdict; the reviewer stays in the worker's folder until the next review or the worker's end",
			"worker", workerID, "closed", closed, "err", err)
		return
	}
	if len(closed) > 0 {
		slog.Default().InfoContext(ctx, "LADO closed a worker's reviewer after its review verdict",
			"worker", workerID, "reviewers", closed)
	}
}

// ladoRetireIdleReviewer closes the reviewers of workerID under the worker's
// lock when ladoReviewerRetirable allows it and returns the handles it
// closed. Like TeardownReviewerTerminal it ends each reviewer and clears its
// handle, and keeps the review rows, their agent session ids and the runs as
// they are. It ends a reviewer the way the run lifecycle force-stops one
// (forceStop): a terminal reviewer's whole process tree, tools in sessions of
// their own included, and a Chat reviewer's host, each confirmed gone, since
// tearing down the terminal alone can leave an agent process behind in the
// worker's folder. A reviewer whose stop fails or is not confirmed keeps its
// handle, so the next trigger or the worker's end still finds it. An archived
// reviewer was already stopped by its archive and is left alone.
func (e *Engine) ladoRetireIdleReviewer(ctx context.Context, workerID domain.SessionID) ([]string, error) {
	if err := e.waitForChatRecovery(ctx); err != nil {
		return nil, err
	}
	unlock := e.lockWorker(workerID)
	defer unlock()
	worker, found, err := e.sessions.GetSession(ctx, workerID)
	if err != nil {
		return nil, fmt.Errorf("read the worker: %w", err)
	}
	if !found || !ladoRunWorker(worker) {
		return nil, nil
	}
	runs, err := e.store.ListReviewRunsBySession(ctx, workerID)
	if err != nil {
		return nil, fmt.Errorf("list the review runs: %w", err)
	}
	if !ladoReviewerRetirable(runs) {
		return nil, nil
	}
	reviews, err := e.store.ListReviewsBySession(ctx, workerID)
	if err != nil {
		return nil, fmt.Errorf("list the reviewers: %w", err)
	}
	var closed []string
	var errs []error
	for _, review := range reviews {
		if review.ReviewerHandleID == "" || review.IsArchived {
			continue
		}
		stopped, err := e.forceStop(ctx, review)
		if err != nil {
			errs = append(errs, fmt.Errorf("close reviewer %s: %w", review.Harness, err))
			continue
		}
		if !stopped {
			errs = append(errs, fmt.Errorf("close reviewer %s: its processes were not confirmed gone", review.Harness))
			continue
		}
		if err := e.store.ClearReviewerHandleByHarness(ctx, workerID, review.Harness); err != nil {
			errs = append(errs, fmt.Errorf("clear the handle of reviewer %s: %w", review.Harness, err))
			continue
		}
		closed = append(closed, review.ReviewerHandleID)
	}
	return closed, errors.Join(errs...)
}

// LadoKeepsReviewerClosed reports whether the restore of workerID's session
// should leave its reviewers closed: workerID is a LADO execution worker and
// every reviewer it has was closed after its verdict, with no pass asked for
// since. Restoring a worker relaunches its reviewer (restoreReviewerLocked),
// which would bring a closed reviewer back into the worker's folder until its
// next verdict; the next pass launches it anyway. A person's own restore of
// the reviewer (the reviewer's Resume) does not ask this.
func (e *Engine) LadoKeepsReviewerClosed(ctx context.Context, workerID domain.SessionID) (bool, error) {
	if e == nil || e.sessions == nil || workerID == "" {
		return false, nil
	}
	if err := e.waitForChatRecovery(ctx); err != nil {
		return false, err
	}
	unlock := e.lockWorker(workerID)
	defer unlock()
	worker, found, err := e.sessions.GetSession(ctx, workerID)
	if err != nil {
		return false, fmt.Errorf("read the worker: %w", err)
	}
	if !found || !ladoRunWorker(worker) {
		return false, nil
	}
	runs, err := e.store.ListReviewRunsBySession(ctx, workerID)
	if err != nil {
		return false, fmt.Errorf("list the review runs: %w", err)
	}
	reviews, err := e.store.ListReviewsBySession(ctx, workerID)
	if err != nil {
		return false, fmt.Errorf("list the reviewers: %w", err)
	}
	closed := 0
	for _, review := range reviews {
		if review.IsArchived {
			continue
		}
		if !ladoRetiredReviewer(worker, review, runs) {
			return false, nil
		}
		closed++
	}
	return closed > 0, nil
}

// ladoRetiredReviewer reports whether review is a reviewer of a LADO
// execution worker that was closed after its verdict and that no pass has
// needed since: it has no handle, and the worker's passes allow it to stay
// closed. Restoring it would bring it back into the worker's folder; the next
// pass launches it again with its agent session and Chat conversation.
func ladoRetiredReviewer(worker domain.SessionRecord, review domain.Review, runs []domain.ReviewRun) bool {
	return review.ReviewerHandleID == "" && ladoRunWorker(worker) && ladoReviewerRetirable(runs)
}

// ladoRunWorker reports whether worker is a worker LADO runs: a single
// worker, a part, a merge, a conflict resolve or the integration worker.
func ladoRunWorker(worker domain.SessionRecord) bool {
	return domain.IsLadoRunClientRequestID(worker.ClientRequestID)
}

// ladoReviewerRetirable reports whether a worker's reviewers may close: none
// of their passes is queued or running, and the newest pass ended with a
// recorded verdict. The passes one trigger starts share their creation time,
// so the newest is that batch; one of them with a verdict is enough, as the
// rest ended too.
func ladoReviewerRetirable(runs []domain.ReviewRun) bool {
	var newest time.Time
	for _, run := range runs {
		if run.Status.IsActive() {
			return false
		}
		if run.CreatedAt.After(newest) {
			newest = run.CreatedAt
		}
	}
	for _, run := range runs {
		if run.CreatedAt.Equal(newest) && run.Status == domain.ReviewRunCompleted && run.Verdict.Valid() {
			return true
		}
	}
	return false
}
