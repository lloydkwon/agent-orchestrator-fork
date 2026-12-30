package ladoverify

// LADO fork, #120: the required checks of a merge (docs/LJY-PRD/TDD.md §7.2).
// AO's merge reads CI as one summary of every check of the head, so a check
// the base branch's rules do not require stops the merge of a head whose
// verification, which counts only the required checks, let it be approved.
// For such a head the merge gate answers one question: did every required
// check pass? It judges with the verification's own functions
// (RequiredContexts, EvaluateRequiredChecksCI) over the checks the host
// reports now, and says yes only for a GitHub PR of LADO with an approval of
// that head, into the branch it merges into now, that LADO has not revoked.
// Every other answer is no, and AO's merge goes by the summary as before.

import (
	"context"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

var _ ports.LadoRequiredChecks = (*Service)(nil)

// RequiredChecksPassed implements ports.LadoRequiredChecks. The rules come
// from the cache the verification reads (protectionTTL), and a read that
// failed is read once more. Rules LADO still cannot read answer false
// without an error: the merge keeps its blockers, and the head's protection
// item says why (protection_unknown). Checks of one name must all pass. A
// read of LADO's records that fails returns the merge gate's failure.
func (s *Service) RequiredChecksPassed(ctx context.Context, pr domain.PullRequest, headSHA string, checks []domain.PullRequestCheck) (bool, error) {
	head := strings.ToLower(strings.TrimSpace(headSHA))
	if head == "" || !strings.EqualFold(strings.TrimSpace(pr.Provider), string(domain.TrackerProviderGitHub)) {
		return false, nil
	}
	isLado, approvals, err := s.ladoPRApprovals(ctx, pr, head)
	switch {
	case err != nil:
		return false, s.mergeGateFailed(pr, head, err)
	case !isLado:
		return false, nil
	}
	approval, ok := domain.LadoApprovalFor(approvals, pr.TargetBranch)
	if !ok {
		return false, nil
	}
	in, err := s.approvedInputs(ctx, pr, head, approval)
	if err != nil {
		return false, s.mergeGateFailed(pr, head, err)
	}
	read := s.protection.Read(ctx, in.repo, in.target, false)
	if read.Err != nil {
		read = s.protection.Read(ctx, in.repo, in.target, true)
	}
	if read.Err != nil {
		s.deps.Log.Warn("LADO could not read the base branch's rules, so the merge counts every check of the head",
			"pr", pr.URL, "head", head, "branch", in.target, "err", redactedErrorLine(read.Err))
		return false, nil //nolint:nilerr // Unread rules keep the merge's blockers; an error would hide them.
	}
	required, named := RequiredContexts(read.Rules)
	if !named {
		return false, nil
	}
	item, err := EvaluateRequiredChecksCI(required, true, true, checks, CIEvidence{})
	if err != nil {
		return false, s.mergeGateFailed(pr, head, err)
	}
	if item.Outcome != domain.LadoVerifyPass {
		return false, nil
	}
	if details, _, err := (domain.LadoVerification{Items: []domain.LadoVerifyItem{item}}).RequiredChecks(); err == nil {
		if failed, running := details.OptionalChecks(); len(failed)+len(running) > 0 {
			s.deps.Log.Info("LADO lets an approved head merge past checks its base branch does not require",
				"pr", pr.URL, "head", head, "branch", in.target, "failed", failed, "running", running)
		}
	}
	return true, nil
}
