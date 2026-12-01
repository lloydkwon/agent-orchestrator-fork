// Package ladomerge merges approved LADO PR heads (GitHub issue #31,
// docs/LJY-PRD/adr/0015-merge-on-integration-approval.md).
//
// An integration approval records a merge with each head it approves
// (domain.LadoIntegrationMerge): queued when the developer chose to merge
// now, waiting when they chose to approve only. The loop takes the queued
// merges, a PR only once the PRs before it in the plan's order merged and
// its lado/integration status is posted, and checks first that the merge
// could go through, as the database change service does before it applies
// SQL (ADR 0013): the host still has the approved head, AO's merge gate holds
// (approval, base, order) and no merge blocker that LADO's status does not
// explain stands (domain.LadoDBChangeMergeStoppers). A merge that fails the
// check stops as blocked. Then it merges through AO's merge path, whose
// merge gate checks the approval once more. A merge the host refuses while
// only what the status explains stands in the way is tried again for
// domain.LadoMergeRetryFor; then it stops as failed. Both stops tell the
// orchestrator once and wait for the developer's Merge button, which also
// merges a head approved only (RequestMerge, with presence).
//
// A head whose pre-merge database SQL LADO applies is the database change
// service's (db_change): this loop never merges it. A daemon that stopped
// leaves queued and merging rows, which the next start takes up again from
// the check before the merge.
package ladomerge

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladodbchange"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoverify"
)

const (
	// defaultInterval is how often the loop runs without Deps.Interval.
	defaultInterval = 15 * time.Second
	// batch caps the merges one pass takes.
	batch = 50
)

// Store is what the service reads and writes in LADO's store (*store.Store).
type Store interface {
	ListLadoIntegrationMergesByState(ctx context.Context, states []domain.LadoMergeState, limit int) ([]domain.LadoIntegrationMerge, error)
	TransitionLadoIntegrationMerge(ctx context.Context, approvalID string, from []domain.LadoMergeState, to domain.LadoMergeState, attempts int, errMsg string, startedAt, at time.Time) (bool, error)
	RequestLadoIntegrationMerge(ctx context.Context, approvalID string, from []domain.LadoMergeState, proof domain.LadoPresenceProof, audit domain.LadoAuditEvent) (bool, error)
	LadoIntegrationMerge(ctx context.Context, approvalID string) (domain.LadoIntegrationMerge, bool, error)
	ListLadoIntegrationApprovals(ctx context.Context, session domain.SessionID, prURL, headSHA string) ([]domain.LadoIntegrationApproval, error)
	LadoExecution(ctx context.Context, session domain.SessionID) (domain.LadoExecution, bool, error)
	GetPR(ctx context.Context, url string) (domain.PullRequest, bool, error)
	LadoPresenceProofUsed(ctx context.Context, nonce string) (bool, error)
	LadoTask(ctx context.Context, id domain.LadoTaskID) (domain.LadoTask, bool, error)
	AddLadoOrchestratorNotice(ctx context.Context, n domain.LadoOrchestratorNotice) (bool, error)
}

// Gate runs AO's merge gate's checks of the approval, its base and the merge
// order, without the database change hold (*ladoverify.Service).
type Gate interface {
	PreflightMerge(ctx context.Context, pr domain.PullRequest, head string) error
}

// MergeChecker reads a PR's merge readiness and merges it through AO's merge
// path (the daemon's adapter over AO's PR actions).
type MergeChecker interface {
	LadoMergeReadiness(ctx context.Context, prURL string, number int, head string) (domain.LadoMergeReadiness, error)
	MergeLadoPR(ctx context.Context, prURL string, number int, head string) error
}

// LiveHeads reads a PR as its host has it now (AO's SCM reader).
type LiveHeads interface {
	LivePR(ctx context.Context, pr domain.PullRequest) (ladoverify.LivePR, error)
}

// Deps wires a Service. Without Gate, MergeChecker or LiveHeads a merge
// stops as blocked: LADO cannot check or merge pull requests.
type Deps struct {
	Store        Store
	Gate         Gate
	MergeChecker MergeChecker
	LiveHeads    LiveHeads
	// Clock stamps records; nil uses time.Now.
	Clock func() time.Time
	Log   *slog.Logger
	// Interval is how often the loop runs; zero uses 15 seconds.
	Interval time.Duration
}

// Service is LADO's merge loop and the developer's Merge button.
type Service struct {
	deps Deps
	kick chan struct{}
	wg   sync.WaitGroup
	// mu serializes a pass and a button's request, so a merge is never
	// asked twice at once.
	mu sync.Mutex
}

// New returns a Service.
func New(deps Deps) *Service {
	if deps.Clock == nil {
		deps.Clock = time.Now
	}
	if deps.Log == nil {
		deps.Log = slog.New(slog.DiscardHandler)
	}
	return &Service{deps: deps, kick: make(chan struct{}, 1)}
}

func (s *Service) now() time.Time { return s.deps.Clock().UTC() }

// Kick wakes the loop for a pass now.
func (s *Service) Kick() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Start runs the loop until ctx ends: a pass every Deps.Interval (15
// seconds) or when kicked.
func (s *Service) Start(ctx context.Context) {
	interval := s.deps.Interval
	if interval <= 0 {
		interval = defaultInterval
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			if err := s.Tick(ctx); err != nil && ctx.Err() == nil {
				s.deps.Log.Warn("LADO merge pass failed", "err", oneLine(err.Error()))
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			case <-s.kick:
			}
		}
	}()
}

// Wait waits for the loop Start began to end.
func (s *Service) Wait() { s.wg.Wait() }

// Tick is one pass of the loop: each queued or merging merge as far as it
// goes now.
func (s *Service) Tick(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	merges, err := s.deps.Store.ListLadoIntegrationMergesByState(ctx, []domain.LadoMergeState{domain.LadoMergeQueued, domain.LadoMergeMerging}, batch)
	if err != nil {
		return fmt.Errorf("list the merges: %w", err)
	}
	var problems []error
	for _, m := range merges {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var err error
		switch m.State {
		case domain.LadoMergeQueued:
			err = s.startMerge(ctx, m)
		case domain.LadoMergeMerging:
			err = s.merge(ctx, m)
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			problems = append(problems, fmt.Errorf("merge of approval %s: %w", m.ApprovalID, err))
		}
	}
	return errors.Join(problems...)
}

// startMerge checks a queued merge and, once its turn came and the check
// passes, asks AO to merge.
func (s *Service) startMerge(ctx context.Context, m domain.LadoIntegrationMerge) error {
	queued := []domain.LadoMergeState{domain.LadoMergeQueued}
	exec, ok, err := s.deps.Store.LadoExecution(ctx, m.ExecutionSessionID)
	switch {
	case err != nil:
		return fmt.Errorf("read execution %s: %w", m.ExecutionSessionID, err)
	case !ok:
		return s.block(ctx, m, exec, []string{"the execution is gone"})
	}
	approval, held, err := s.approvalOf(ctx, m)
	switch {
	case err != nil:
		return err
	case !held:
		// LADO withdrew the approval meanwhile: it no longer merges.
		return s.block(ctx, m, exec, []string{"LADO_INTEGRATION_REVOKED"})
	case approval.StatusState == domain.LadoIntegrationStatusPending || approval.StatusState == domain.LadoIntegrationStatusFailed:
		// The host requires the status: merge once the loop posted it.
		return s.waitTurn(ctx, m)
	}
	pr, found, err := s.deps.Store.GetPR(ctx, m.PRURL)
	switch {
	case err != nil:
		return fmt.Errorf("read pull request %s: %w", m.PRURL, err)
	case !found:
		return s.block(ctx, m, exec, []string{"AO no longer knows the pull request"})
	case pr.Merged:
		_, err := s.transition(ctx, m, queued, domain.LadoMergeMerged, "", time.Time{})
		return err
	}
	if len(domain.LadoMergeBlockers(exec, m.PRURL)) > 0 {
		// The PRs before it in the plan's order merge first.
		return s.waitTurn(ctx, m)
	}
	merged, reasons, err := s.preflight(ctx, pr, m.HeadSHA)
	switch {
	case err != nil && m.Error == "":
		// LadoMergePreflightGiveUp counts from the first check that could
		// not read, not from the approval: a head waiting for its status
		// or its turn did not check yet. The error marks that moment.
		s.deps.Log.Info("LADO could not check a pull request before merging it; it tries again", "pr", m.PRURL, "err", oneLine(err.Error()))
		_, err := s.transition(ctx, m, queued, domain.LadoMergeQueued, unreadReason(err), time.Time{})
		return err
	case err != nil && s.now().Sub(m.UpdatedAt) < domain.LadoMergePreflightGiveUp:
		s.deps.Log.Info("LADO could not check a pull request before merging it; it tries again", "pr", m.PRURL, "err", oneLine(err.Error()))
		return nil
	case err != nil:
		reasons = []string{oneLine(err.Error())}
	case merged:
		_, err := s.transition(ctx, m, queued, domain.LadoMergeMerged, "", time.Time{})
		return err
	}
	if len(reasons) > 0 {
		return s.block(ctx, m, exec, reasons)
	}
	now := s.now()
	moved, err := s.transition(ctx, m, queued, domain.LadoMergeMerging, "", now)
	if err != nil || !moved {
		return err
	}
	m.State, m.StartedAt, m.UpdatedAt = domain.LadoMergeMerging, now, now
	return s.merge(ctx, m)
}

// waitTurn leaves a queued merge waiting for its status or its turn. A
// check that could not read before it waited no longer counts: the next
// one that cannot read starts LadoMergePreflightGiveUp again.
func (s *Service) waitTurn(ctx context.Context, m domain.LadoIntegrationMerge) error {
	if m.Error == "" {
		return nil
	}
	_, err := s.transition(ctx, m, []domain.LadoMergeState{domain.LadoMergeQueued}, domain.LadoMergeQueued, "", time.Time{})
	return err
}

// unreadReason is the error a queued merge keeps while its check cannot
// read the host, never empty: it marks when the reads began to fail.
func unreadReason(err error) string {
	if reason := oneLine(err.Error()); reason != "" {
		return reason
	}
	return "LADO could not check the pull request before merging it"
}

// approvalOf returns the approval of m when it still holds.
func (s *Service) approvalOf(ctx context.Context, m domain.LadoIntegrationMerge) (domain.LadoIntegrationApproval, bool, error) {
	approvals, err := s.deps.Store.ListLadoIntegrationApprovals(ctx, m.ExecutionSessionID, m.PRURL, m.HeadSHA)
	if err != nil {
		return domain.LadoIntegrationApproval{}, false, fmt.Errorf("read the approvals of %s: %w", m.PRURL, err)
	}
	for _, approval := range approvals {
		if approval.ID == m.ApprovalID {
			return approval, !approval.Revoked(), nil
		}
	}
	return domain.LadoIntegrationApproval{}, false, nil
}

// preflight checks that the approved head could merge now: merged when the
// host merged it already, else the reasons it could not, none when it can.
// An error is a read that failed.
func (s *Service) preflight(ctx context.Context, pr domain.PullRequest, head string) (bool, []string, error) {
	if s.deps.LiveHeads == nil || s.deps.Gate == nil || s.deps.MergeChecker == nil {
		return false, []string{"LADO cannot check pull requests on their host now"}, nil
	}
	live, err := s.deps.LiveHeads.LivePR(ctx, pr)
	if err != nil {
		return false, nil, fmt.Errorf("read the pull request from its host: %w", err)
	}
	switch {
	case live.Merged:
		return true, nil, nil
	case live.Closed:
		return false, []string{domain.MergeBlockerClosed}, nil
	case !strings.EqualFold(live.HeadSHA, head):
		return false, []string{"head_changed"}, nil
	}
	if err := s.deps.Gate.PreflightMerge(ctx, pr, head); err != nil {
		if code, refused := gateRefusal(err); refused {
			return false, []string{code}, nil
		}
		return false, nil, fmt.Errorf("check AO's merge gate: %w", err)
	}
	readiness, err := s.deps.MergeChecker.LadoMergeReadiness(ctx, pr.URL, pr.Number, head)
	if err != nil {
		return false, nil, fmt.Errorf("read the pull request's merge readiness: %w", err)
	}
	if readiness.Merged {
		return true, nil, nil
	}
	return false, domain.LadoDBChangeMergeStoppers(readiness), nil
}

// gateRefusal reports the code of a refusal of LADO's merge gate: an
// *apierr.Error that is not a failed read.
func gateRefusal(err error) (string, bool) {
	var api *apierr.Error
	if errors.As(err, &api) && api.Kind != apierr.KindInternal && api.Kind != apierr.KindUnavailable && strings.HasPrefix(api.Code, "LADO_") {
		return api.Code, true
	}
	return "", false
}

// merge asks AO to merge a merging head. A refusal is read again: a PR
// merged meanwhile is merged, a refusal of LADO's merge gate stops it as
// blocked, one that only lacks what LADO's status explains is tried again
// until LadoMergeRetryFor after the merge started, and anything else stops
// it as failed.
func (s *Service) merge(ctx context.Context, m domain.LadoIntegrationMerge) error {
	merging := []domain.LadoMergeState{domain.LadoMergeMerging}
	exec, _, err := s.deps.Store.LadoExecution(ctx, m.ExecutionSessionID)
	if err != nil {
		return fmt.Errorf("read execution %s: %w", m.ExecutionSessionID, err)
	}
	if s.deps.MergeChecker == nil {
		return s.fail(ctx, m, exec, "LADO cannot merge pull requests now")
	}
	pr, found, err := s.deps.Store.GetPR(ctx, m.PRURL)
	switch {
	case err != nil:
		return fmt.Errorf("read pull request %s: %w", m.PRURL, err)
	case !found:
		return s.fail(ctx, m, exec, "AO no longer knows the pull request")
	case pr.Merged:
		_, err := s.transition(ctx, m, merging, domain.LadoMergeMerged, "", time.Time{})
		return err
	}
	mergeErr := s.deps.MergeChecker.MergeLadoPR(ctx, m.PRURL, pr.Number, m.HeadSHA)
	if mergeErr == nil {
		s.deps.Log.Info("LADO merged an approved pull request", "pr", m.PRURL, "head", m.HeadSHA)
		_, err := s.transition(ctx, m, merging, domain.LadoMergeMerged, "", time.Time{})
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	readiness, readErr := s.deps.MergeChecker.LadoMergeReadiness(ctx, m.PRURL, pr.Number, m.HeadSHA)
	if readErr == nil && readiness.Merged {
		_, err := s.transition(ctx, m, merging, domain.LadoMergeMerged, "", time.Time{})
		return err
	}
	if code, refused := gateRefusal(mergeErr); refused {
		return s.block(ctx, m, exec, []string{code})
	}
	reason := oneLine(mergeErr.Error())
	var stoppers []string
	if readErr == nil {
		stoppers = domain.LadoDBChangeMergeStoppers(readiness)
	}
	if len(stoppers) == 0 && s.now().Sub(m.StartedAt) < domain.LadoMergeRetryFor {
		s.deps.Log.Info("LADO's merge of an approved pull request was refused; it tries again", "pr", m.PRURL, "err", reason)
		_, err := s.deps.Store.TransitionLadoIntegrationMerge(ctx, m.ApprovalID, merging, domain.LadoMergeMerging, m.Attempts+1, reason, time.Time{}, s.now())
		return err
	}
	if len(stoppers) > 0 {
		reason += " (" + strings.Join(stoppers, ", ") + ")"
	}
	return s.fail(ctx, m, exec, reason)
}

// block stops a queued or merging head before the merge and tells the
// orchestrator once.
func (s *Service) block(ctx context.Context, m domain.LadoIntegrationMerge, exec domain.LadoExecution, reasons []string) error {
	moved, err := s.transition(ctx, m, []domain.LadoMergeState{domain.LadoMergeQueued, domain.LadoMergeMerging}, domain.LadoMergeBlocked, strings.Join(reasons, ", "), time.Time{})
	if err == nil && moved {
		s.deps.Log.Warn("LADO did not merge an approved pull request: the check before the merge failed", "pr", m.PRURL, "reasons", reasons)
		s.notice(ctx, m, exec, "merge_blocked", domain.LadoNoticeMergeBlocked(s.issueOf(ctx, exec.TaskID), m.PRURL, reasons))
	}
	return err
}

// fail stops a merging head the host kept refusing and tells the
// orchestrator once.
func (s *Service) fail(ctx context.Context, m domain.LadoIntegrationMerge, exec domain.LadoExecution, reason string) error {
	moved, err := s.transition(ctx, m, []domain.LadoMergeState{domain.LadoMergeMerging}, domain.LadoMergeFailed, reason, time.Time{})
	if err == nil && moved {
		s.deps.Log.Warn("LADO could not merge an approved pull request", "pr", m.PRURL, "reason", reason)
		s.notice(ctx, m, exec, "merge_failed", domain.LadoNoticeMergeFailed(s.issueOf(ctx, exec.TaskID), m.PRURL, shortReason(reason)))
	}
	return err
}

// transition moves m to to, false when it was no longer in from.
func (s *Service) transition(ctx context.Context, m domain.LadoIntegrationMerge, from []domain.LadoMergeState, to domain.LadoMergeState, reason string, startedAt time.Time) (bool, error) {
	moved, err := s.deps.Store.TransitionLadoIntegrationMerge(context.WithoutCancel(ctx), m.ApprovalID, from, to, m.Attempts, oneLine(reason), startedAt, s.now())
	if err != nil {
		return false, fmt.Errorf("move the merge of approval %s to %s: %w", m.ApprovalID, to, err)
	}
	return moved, nil
}

// notice tells the project's orchestrator of a merge, once per key and
// moment.
func (s *Service) notice(ctx context.Context, m domain.LadoIntegrationMerge, exec domain.LadoExecution, kind, text string) {
	task, ok, err := s.deps.Store.LadoTask(ctx, exec.TaskID)
	if err != nil || !ok {
		s.deps.Log.Warn("LADO could not find the project to tell of a merge", "pr", m.PRURL, "err", err)
		return
	}
	now := s.now()
	key := fmt.Sprintf("%s:%s:%d", kind, m.ApprovalID, now.UnixMilli())
	if _, err := s.deps.Store.AddLadoOrchestratorNotice(context.WithoutCancel(ctx), domain.LadoOrchestratorNotice{
		ProjectID: task.ProjectID, Key: key, Text: text, OccurredAt: now, CreatedAt: now,
	}); err != nil {
		s.deps.Log.Warn("LADO could not tell the orchestrator of a merge", "pr", m.PRURL, "key", key, "err", err)
	}
}

// issueOf is the issue number of a task, 0 when it has none.
func (s *Service) issueOf(ctx context.Context, id domain.LadoTaskID) int {
	task, ok, err := s.deps.Store.LadoTask(ctx, id)
	if err != nil || !ok {
		return 0
	}
	ref, err := domain.ParseLadoIssueRef(task.IssueRef)
	if err != nil {
		return 0
	}
	return domain.LadoIssueNumber(ref)
}

// oneLine is a reason on one line, without secrets LADO knows the shape
// of: a host's refusal can quote a URL with a token.
func oneLine(s string) string { return ladodbchange.RedactLine(s, nil) }

// shortReason cuts a reason for a notice line.
func shortReason(reason string) string {
	const limit = 120
	if r := []rune(reason); len(r) > limit {
		return string(r[:limit-1]) + "…"
	}
	return reason
}
