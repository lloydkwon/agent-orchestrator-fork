package ladomerge

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladodbchange"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladopresence"
)

// requestable are the merge states the developer's Merge button may queue:
// a head approved only, and a merge LADO stopped.
var requestable = []domain.LadoMergeState{domain.LadoMergeWaiting, domain.LadoMergeBlocked, domain.LadoMergeFailed}

// RequestMerge queues the merge of an approved head the developer's Merge
// button asked for: a head approved only, or one whose merge LADO stopped.
// It runs the check before the merge first, and refuses without asking for
// presence when the check fails. A dry run returns after the check. The
// loop merges a queued head on its next pass.
func (s *Service) RequestMerge(ctx context.Context, req domain.LadoMergeRequest, presence func(action, subject string) (domain.LadoPresenceProof, error)) (domain.LadoIntegrationMerge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	none := domain.LadoIntegrationMerge{}
	head := strings.ToLower(strings.TrimSpace(req.HeadSHA))
	if err := validRequest(req, head); err != nil {
		return none, err
	}
	exec, ok, err := s.deps.Store.LadoExecution(ctx, req.SessionID)
	switch {
	case err != nil:
		s.deps.Log.Error("LADO could not read an execution", "session", req.SessionID, "err", err)
		return none, loadFailed()
	case !ok:
		return none, apierr.NotFound("LADO_EXECUTION_NOT_FOUND", "This session is not a LADO execution")
	}
	tracked := exec.TrackedPRs()
	at := slices.IndexFunc(tracked, func(pr domain.LadoExecutionTrackedPR) bool { return pr.PR.URL == req.PRURL })
	if at < 0 {
		return none, apierr.NotFound("LADO_MERGE_NOT_FOUND", "The execution tracks no such pull request")
	}
	pr, found, err := s.deps.Store.GetPR(ctx, req.PRURL)
	switch {
	case err != nil:
		s.deps.Log.Error("LADO could not read a pull request", "pr", req.PRURL, "err", err)
		return none, loadFailed()
	case !found:
		return none, apierr.NotFound("LADO_MERGE_NOT_FOUND", "AO does not know the pull request")
	case pr.Merged:
		return none, notRequestable(domain.LadoMergeMerged, "The pull request merged already.")
	case pr.Closed:
		return none, apierr.Conflict("LADO_MERGE_PREFLIGHT_BLOCKED", "LADO did not merge the pull request: it is closed.",
			map[string]any{"reasons": []string{domain.MergeBlockerClosed}})
	case !strings.EqualFold(tracked[at].PR.HeadSHA, head):
		return none, apierr.Conflict("LADO_MERGE_HEAD_CHANGED", "The pull request has another head now. Approve it again.",
			map[string]any{"headSha": strings.ToLower(tracked[at].PR.HeadSHA)})
	}
	m, err := s.requestableMerge(ctx, req.SessionID, req.PRURL, head)
	if err != nil {
		return none, err
	}
	if blockers := domain.LadoMergeBlockers(exec, req.PRURL); len(blockers) > 0 {
		return none, apierr.Conflict("LADO_INTEGRATION_MERGE_ORDER", "The pull requests before this one in the plan's order merge first.",
			map[string]any{"prUrl": req.PRURL, "waitingFor": blockerURLs(blockers)})
	}
	merged, reasons, err := s.preflight(ctx, pr, head)
	switch {
	case err != nil:
		s.deps.Log.Warn("LADO could not check a pull request before merging it", "pr", req.PRURL, "err", oneLine(err.Error()))
		return none, apierr.Unavailable("LADO_MERGE_PREFLIGHT_UNAVAILABLE", "LADO could not check the pull request on its host. Try again shortly.")
	case merged:
		if _, err := s.transition(ctx, m, requestable, domain.LadoMergeMerged, "", time.Time{}); err != nil {
			s.deps.Log.Warn("LADO could not record a merge the host made", "pr", req.PRURL, "err", err)
		}
		return none, notRequestable(domain.LadoMergeMerged, "The pull request merged already.")
	case len(reasons) > 0:
		return none, apierr.Conflict("LADO_MERGE_PREFLIGHT_BLOCKED", "LADO did not merge the pull request: "+strings.Join(reasons, ", ")+".",
			map[string]any{"reasons": reasons})
	}
	if req.DryRun {
		return m, nil
	}

	proof, err := s.presence(ctx, presence, domain.LadoIntegrationMergeSubject(req.SessionID, head))
	if err != nil {
		return none, err
	}
	now := s.now()
	payload, _ := json.Marshal(map[string]any{
		"approval": m.ApprovalID, "pr": m.PRURL, "head": m.HeadSHA, "mode": m.Mode, "from": m.State,
		"proof": proof.Nonce, "dev": proof.Dev,
	})
	audit := domain.LadoAuditEvent{
		At: now, Actor: proof.Actor(), Action: domain.LadoAuditIntegrationMergeRequested, SubjectKind: "execution",
		SubjectID: string(req.SessionID), Payload: payload,
	}
	moved, err := s.deps.Store.RequestLadoIntegrationMerge(ctx, m.ApprovalID, requestable, proof, audit)
	switch {
	case errors.Is(err, domain.ErrLadoPresenceReplayed):
		return none, ladopresence.Replayed()
	case err != nil:
		s.deps.Log.Error("LADO could not queue a merge", "approval", m.ApprovalID, "err", err)
		return none, apierr.Internal("LADO_MERGE_REQUEST_FAILED", "Failed to queue the merge")
	case !moved:
		latest, _, _ := s.deps.Store.LadoIntegrationMerge(ctx, m.ApprovalID)
		return none, notRequestable(latest.State, "LADO's merge of this head changed meanwhile.")
	}
	s.Kick()
	m.State, m.Error, m.UpdatedAt, m.RequestedBy, m.ProofNonce = domain.LadoMergeQueued, "", now, audit.Actor, proof.Nonce
	return m, nil
}

// requestableMerge returns the merge of the approval of head that still
// holds, when the Merge button may queue it.
func (s *Service) requestableMerge(ctx context.Context, session domain.SessionID, prURL, head string) (domain.LadoIntegrationMerge, error) {
	approvals, err := s.deps.Store.ListLadoIntegrationApprovals(ctx, session, prURL, head)
	if err != nil {
		s.deps.Log.Error("LADO could not read the approvals of a pull request", "pr", prURL, "err", err)
		return domain.LadoIntegrationMerge{}, loadFailed()
	}
	var held *domain.LadoIntegrationApproval
	for i := range approvals {
		if !approvals[i].Revoked() && strings.EqualFold(approvals[i].HeadSHA, head) {
			held = &approvals[i]
		}
	}
	switch {
	case held == nil:
		return domain.LadoIntegrationMerge{}, apierr.Conflict("LADO_INTEGRATION_NOT_APPROVED",
			"The developer has not approved this head's integration.", map[string]any{"headSha": head})
	case held.Merge == nil:
		return domain.LadoIntegrationMerge{}, notRequestable("", "LADO keeps no merge for this approval.")
	case !held.Merge.State.Requestable():
		return domain.LadoIntegrationMerge{}, notRequestable(held.Merge.State, "LADO merges this head itself, or merged it.")
	}
	return *held.Merge, nil
}

// presence checks the request's human-presence proof for the merge of a
// head.
func (s *Service) presence(ctx context.Context, presence func(action, subject string) (domain.LadoPresenceProof, error), subject string) (domain.LadoPresenceProof, error) {
	if presence == nil {
		return domain.LadoPresenceProof{}, apierr.Forbidden("LADO_PRESENCE_REQUIRED",
			"Merge in the AO desktop app or on your phone. It asks you to confirm, then sends the request itself.")
	}
	proof, err := presence(domain.LadoPresenceIntegrationMerge, subject)
	if err != nil {
		return domain.LadoPresenceProof{}, err
	}
	used, err := s.deps.Store.LadoPresenceProofUsed(ctx, proof.Nonce)
	switch {
	case err != nil:
		s.deps.Log.Error("LADO could not read a presence proof", "err", err)
		return domain.LadoPresenceProof{}, apierr.Internal("LADO_MERGE_REQUEST_FAILED", "Failed to check the confirmation")
	case used:
		return domain.LadoPresenceProof{}, ladopresence.Replayed()
	}
	return proof, nil
}

// validRequest checks the fields of a merge request.
func validRequest(req domain.LadoMergeRequest, head string) error {
	var problems []map[string]string
	if strings.TrimSpace(string(req.SessionID)) == "" {
		problems = append(problems, map[string]string{"field": "sessionId", "reason": "required"})
	}
	if strings.TrimSpace(req.PRURL) == "" {
		problems = append(problems, map[string]string{"field": "prUrl", "reason": "required"})
	}
	if !ladodbchange.IsObjectID(head) {
		problems = append(problems, map[string]string{"field": "headSha", "reason": "invalid"})
	}
	if len(problems) > 0 {
		return apierr.Invalid("LADO_MERGE_INVALID", "The merge request is incomplete.", map[string]any{"problems": problems})
	}
	return nil
}

// notRequestable is the refusal of a merge the Merge button may not queue.
func notRequestable(state domain.LadoMergeState, msg string) error {
	return apierr.Conflict("LADO_MERGE_NOT_REQUESTABLE", msg, map[string]any{"mergeState": string(state)})
}

func loadFailed() error {
	return apierr.Internal("LADO_MERGE_LOAD_FAILED", "Failed to load the pull request's merge")
}

// blockerURLs are the URLs of the PRs a PR waits for.
func blockerURLs(blockers []domain.LadoExecutionTrackedPR) []string {
	urls := make([]string, len(blockers))
	for i, pr := range blockers {
		urls[i] = pr.PR.URL
	}
	return urls
}
