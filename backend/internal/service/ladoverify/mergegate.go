package ladoverify

// LADO fork: the merge gate (decision n of the step 8 plan;
// docs/LJY-PRD/TDD.md §7.2). AO's merge route, behind the desktop's and the
// mobile app's Merge buttons, asks it before it reads the PR from its host.
// The PR of a LADO execution merges only at a head whose integration the
// developer approved, into the branch it was approved into; the PR of
// another session of a project in LADO mode has no such approval and does
// not merge through AO. Other PRs merge as before.

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

var _ ports.LadoMergeGate = (*Service)(nil)

// AuthorizeMerge implements ports.LadoMergeGate. A PR is LADO's when its
// session is an execution or when any LADO record, a verification or an
// integration approval, names its URL: a PR claimed into another session
// stays LADO's (S7 of #15). Such a PR merges only with an approval of that
// PR at headSHA into the branch it merges into now: an approval into another
// branch refuses with LADO_INTEGRATION_TARGET_CHANGED (S5). Without any LADO
// record, a PR of a session of a project in LADO mode refuses too. A read
// that fails refuses the merge.
//
// #53: before it lets an approved head merge, the gate fetches the target
// and, when the remote target moved since the approval, computes the head's
// record again (no check command starts). A record that turned base_overlap
// revokes the approval and refuses with LADO_INTEGRATION_REVOKED; a fetch or
// computation that fails refuses with LADO_MERGE_GATE_FAILED.
//
// #64: an approval LADO withdrew because a sibling PR's base moved
// (domain.LadoIntegrationSiblingRevoked) counts as none
// (LADO_INTEGRATION_APPROVAL_REQUIRED): the task's PRs are approved again
// together. An approved PR of an execution whose plan orders its
// repositories merges only once the PRs of the repositories before its own
// merged; until then the gate refuses with LADO_INTEGRATION_MERGE_ORDER.
//
// #97: last, an approved head whose record still has pre-merge SQL LADO did
// not apply refuses with LADO_DB_CHANGE_PENDING, naming the files: LADO
// applies them and then merges the PR itself.
func (s *Service) AuthorizeMerge(ctx context.Context, pr domain.PullRequest, headSHA string) error {
	head := strings.ToLower(strings.TrimSpace(headSHA))
	approval, ok, err := s.authorizeApproved(ctx, pr, head)
	if err != nil || !ok {
		return err
	}
	return s.dbChangesApplied(ctx, pr, head, approval)
}

// PreflightMerge asks the merge gate what AuthorizeMerge asks except the
// database changes (#97): the approval of pr at headSHA into its target,
// that the approval still holds for the remote target (#53), and the merge
// order of the execution's PRs (#64). The database change service asks it
// before it applies any SQL, so SQL never runs for a PR that could not merge
// for these reasons. It refuses as AuthorizeMerge does.
func (s *Service) PreflightMerge(ctx context.Context, pr domain.PullRequest, headSHA string) error {
	head := strings.ToLower(strings.TrimSpace(headSHA))
	_, _, err := s.authorizeApproved(ctx, pr, head)
	return err
}

// authorizeApproved is AuthorizeMerge without the database changes: it
// returns the approval pr merges with at head, which is lower case, false
// for a PR that is not LADO's and merges as before.
func (s *Service) authorizeApproved(ctx context.Context, pr domain.PullRequest, head string) (domain.LadoIntegrationApproval, bool, error) {
	none := domain.LadoIntegrationApproval{}
	isLado, approvals, err := s.ladoPRApprovals(ctx, pr, head)
	if err != nil {
		return none, false, s.mergeGateFailed(pr, head, err)
	}
	if !isLado {
		inLado, err := s.inLadoProject(ctx, pr.SessionID)
		switch {
		case err != nil:
			return none, false, s.mergeGateFailed(pr, head, err)
		case inLado:
			return none, false, approvalRequired(pr, head)
		}
		return none, false, nil
	}
	if approval, ok := domain.LadoApprovalFor(approvals, pr.TargetBranch); ok {
		if err := s.approvedBaseHolds(ctx, pr, head, approval); err != nil {
			return none, false, err
		}
		if err := s.mergeOrderHolds(ctx, pr, head, approval); err != nil {
			return none, false, err
		}
		return approval, true, nil
	}
	// A revoked approval does not count; one into this target says why,
	// unless LADO withdrew it for a sibling PR's base: that one is approved
	// again with its siblings.
	revoked := slices.ContainsFunc(approvals, func(a domain.LadoIntegrationApproval) bool {
		return a.Revoked() && !a.Renewable() && (a.TargetBranch == "" || strings.EqualFold(a.TargetBranch, pr.TargetBranch))
	})
	approvals = slices.DeleteFunc(approvals, domain.LadoIntegrationApproval.Revoked)
	switch {
	case revoked:
		return none, false, integrationRevoked()
	case len(approvals) > 0:
		return none, false, targetChanged(pr, head, approvals[len(approvals)-1].TargetBranch)
	}
	return none, false, approvalRequired(pr, head)
}

// dbChangesApplied refuses the merge of an approved head while pre-merge
// SQL of its stored record is not applied (#97). Without the database
// change service, or for a record without a db_changes item, it lets the
// merge go on. A read that fails refuses the merge.
func (s *Service) dbChangesApplied(ctx context.Context, pr domain.PullRequest, head string, approval domain.LadoIntegrationApproval) error {
	pending, err := s.dbChangesPending(ctx, approval, head)
	if err != nil {
		return s.mergeGateFailed(pr, head, err)
	}
	if len(pending) == 0 {
		return nil
	}
	return dbChangePending(cmp.Or(approval.PRURL, pr.URL), head, pending)
}

// dbChangePending refuses a head whose pre-merge SQL LADO did not apply yet.
func dbChangePending(prURL, head string, files []domain.LadoDBChangeFileRef) error {
	return apierr.Conflict("LADO_DB_CHANGE_PENDING",
		"This pull request adds production database SQL that LADO has not applied yet. LADO applies it after the integration approval and then merges the pull request.",
		map[string]any{"prUrl": prURL, "headSha": head, "files": files})
}

// ladoPRApprovals reports whether pr is LADO's, its session an execution or
// any LADO record naming its URL, and, when it is, the integration
// approvals of pr at head that count for it: those of the executions it
// belongs to. The merge gate and the missing pipeline waiver (ciwaiver.go)
// share it so they agree on which PR is LADO's. head is lower case.
func (s *Service) ladoPRApprovals(ctx context.Context, pr domain.PullRequest, head string) (bool, []domain.LadoIntegrationApproval, error) {
	_, isExecution, err := s.deps.Store.LadoExecution(ctx, pr.SessionID)
	if err != nil {
		return false, nil, err
	}
	naming, err := s.deps.Store.LadoSessionsNamingPR(ctx, pr.URL)
	if err != nil {
		return false, nil, err
	}
	if !isExecution && len(naming) == 0 {
		return false, nil, nil
	}
	approvals, err := s.deps.Store.ListLadoIntegrationApprovalsForPR(ctx, pr.URL, head)
	if err != nil {
		return true, nil, err
	}
	// Only the approvals of the executions the PR belongs to count.
	approvals = slices.DeleteFunc(approvals, func(a domain.LadoIntegrationApproval) bool {
		return a.ExecutionSessionID != pr.SessionID && !slices.Contains(naming, a.ExecutionSessionID)
	})
	return true, approvals, nil
}

// approvedBaseHolds checks that the approval still holds for the remote
// target as it is now: it fetches the target, and when its commit is not the
// one the approval was given against, computes the head's record again and
// revokes the approval if the record turned base_overlap.
func (s *Service) approvedBaseHolds(ctx context.Context, pr domain.PullRequest, head string, approval domain.LadoIntegrationApproval) error {
	in, err := s.approvedInputs(ctx, pr, head, approval)
	if err != nil {
		return s.mergeGateFailed(pr, head, err)
	}
	exec := in.exec
	if err := s.fetchBranch(ctx, in.dir, in.baseRemote, in.target); err != nil {
		return s.mergeGateFailed(pr, head, fmt.Errorf("fetch the target branch: %s", redactedErrorLine(err)))
	}
	s.fetchDue(fetchKey(in.dir, in.baseRemote, in.target), true)
	tip, err := s.remoteTip(ctx, in)
	switch {
	case err != nil:
		return s.mergeGateFailed(pr, head, err)
	case strings.EqualFold(tip, approval.BaseTipSHA):
		return nil
	}
	record, err := s.verifyHead(ctx, exec, verifyOptions{})
	if err != nil {
		return s.mergeGateFailed(pr, head, err)
	}
	// The PR merges now, so it is open: the gate does not ask its host
	// whether it merged (#75).
	revoked, err := s.revokeOverlapped(ctx, exec, record, nil)
	if err != nil {
		return s.mergeGateFailed(pr, head, err)
	}
	if baseOverlapped(record) || slices.ContainsFunc(revoked, func(a domain.LadoIntegrationApproval) bool { return a.ID == approval.ID }) {
		return integrationRevoked()
	}
	return nil
}

// approvedInputs reads the inputs of the PR and head the approval holds for,
// into its branch, whatever PR the execution's session has now: its
// repository and the branch it merges into are those the head was verified
// for. approvedBaseHolds and the required checks of a merge (requiredci.go)
// share it.
func (s *Service) approvedInputs(ctx context.Context, pr domain.PullRequest, head string, approval domain.LadoIntegrationApproval) (headInputs, error) {
	exec, ok, err := s.deps.Store.LadoExecution(ctx, approval.ExecutionSessionID)
	switch {
	case err != nil:
		return headInputs{}, err
	case !ok:
		return headInputs{}, fmt.Errorf("execution %s not found", approval.ExecutionSessionID)
	}
	exec.PR.URL, exec.PR.HeadSHA, exec.PR.Merged, exec.PR.Closed = approval.PRURL, head, false, false
	exec.PR.TargetBranch = cmp.Or(approval.TargetBranch, pr.TargetBranch, exec.PR.TargetBranch)
	if pr.Number != 0 {
		exec.PR.Number = pr.Number
	}
	return s.headInputs(ctx, exec, false)
}

// mergeOrderHolds refuses the merge of an approved PR while a PR the
// approval's execution tracks in a repository before the PR's own, in the
// plan's repos order, has not merged (domain.LadoMergeBlockers).
func (s *Service) mergeOrderHolds(ctx context.Context, pr domain.PullRequest, head string, approval domain.LadoIntegrationApproval) error {
	exec, ok, err := s.deps.Store.LadoExecution(ctx, approval.ExecutionSessionID)
	switch {
	case err != nil:
		return s.mergeGateFailed(pr, head, err)
	case !ok:
		return s.mergeGateFailed(pr, head, fmt.Errorf("execution %s not found", approval.ExecutionSessionID))
	}
	blockers := domain.LadoMergeBlockers(exec, cmp.Or(approval.PRURL, pr.URL))
	if len(blockers) == 0 {
		return nil
	}
	waiting := make([]string, 0, len(blockers))
	for _, blocker := range blockers {
		waiting = append(waiting, blocker.PR.URL)
	}
	return apierr.Conflict("LADO_INTEGRATION_MERGE_ORDER",
		"The task's plan merges its pull requests in order: merge the ones it waits for first.",
		map[string]any{"prUrl": pr.URL, "waitingFor": waiting})
}

// inLadoProject reports whether the session belongs to a project in LADO
// mode. A session AO keeps no record of belongs to no project.
func (s *Service) inLadoProject(ctx context.Context, id domain.SessionID) (bool, error) {
	session, ok, err := s.deps.Sessions.GetSession(ctx, id)
	if err != nil || !ok || session.ProjectID == "" {
		return false, err
	}
	settings, err := s.deps.Store.LadoProjectSettings(ctx, session.ProjectID)
	if err != nil {
		return false, err
	}
	return settings.LadoMode, nil
}

func approvalRequired(pr domain.PullRequest, head string) error {
	return apierr.Conflict("LADO_INTEGRATION_APPROVAL_REQUIRED",
		"This pull request is in a LADO project: it merges only at a head whose integration you approved in the AO desktop app.",
		map[string]any{"prUrl": pr.URL, "headSha": head, "sessionId": string(pr.SessionID)})
}

// targetChanged refuses a PR that merges into another branch than approved,
// the branch an approval holds for or, before the approval, the branch the
// record was verified for, as after its base was changed on the host.
func targetChanged(pr domain.PullRequest, head, approved string) error {
	return apierr.Conflict("LADO_INTEGRATION_TARGET_CHANGED",
		"The pull request now merges into another branch. Review it again in the AO desktop app, then approve its integration.",
		map[string]any{"prUrl": pr.URL, "headSha": head, "sessionId": string(pr.SessionID), "approvedTarget": approved, "currentTarget": pr.TargetBranch})
}

func (s *Service) mergeGateFailed(pr domain.PullRequest, head string, err error) error {
	s.deps.Log.Error("LADO could not check a merge against its integration approvals; it refuses the merge", "pr", pr.URL, "head", head, "err", err)
	return apierr.Internal("LADO_MERGE_GATE_FAILED", "LADO could not check this pull request's integration approval, so it did not merge.")
}
