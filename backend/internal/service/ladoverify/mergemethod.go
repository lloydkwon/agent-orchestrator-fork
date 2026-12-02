package ladoverify

// LADO fork (#62): how AO merges a PR the merge gate let through
// (docs/LJY-PRD/upstream-sync.ko.md). An upstream sync whose integration the
// developer approved merges with a merge commit, so the upstream commits stay
// ancestors of the target branch and the next sync does not solve the same
// conflicts again; every other PR merges with a squash, as before.
//
// The method comes from the approved head's stored record: its
// commit_messages item holds the judgement the developer saw and the
// approval signed (domain.LadoVerification.UpstreamSync). LADO judges
// nothing again here and reads no network. When the record is missing, or
// its commit_messages item has not been computed, git alone looks at the
// head: a head without a first-parent merge that takes in commits the
// target lacks (upstreamCandidates) is no sync and merges with a squash, so
// an ordinary PR gets no new refusal; a head with one might be a sync, and a
// squash would lose the upstream history, so the merge is refused.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

var _ ports.LadoMergeMethods = (*Service)(nil)

// errMergeMethodUnknown is why the merge of a head LADO cannot tell is
// refused: it has a candidate sync merge and no computed record says
// whether it is one.
var errMergeMethodUnknown = errors.New("the head has a first-parent merge of commits the target lacks, and no computed commit_messages item of its record says whether it is an upstream sync")

// MergeMethod implements ports.LadoMergeMethods. A PR that is not LADO's
// gets no answer (""): AO merges it with the method the person picked (#63,
// upstream v0.15.8 offers squash, merge and rebase). A LADO PR without an
// approval into the branch it merges into merges with a squash: the merge
// gate decided it. An approved head merges with a merge commit when its
// stored record holds an upstream sync, with a squash when it holds none. A read that fails, and a head that may be a sync whose record does
// not say, refuse the merge with LADO_MERGE_GATE_FAILED.
func (s *Service) MergeMethod(ctx context.Context, pr domain.PullRequest, headSHA string) (ports.SCMMergeMethod, error) {
	head := strings.ToLower(strings.TrimSpace(headSHA))
	isLado, approvals, err := s.ladoPRApprovals(ctx, pr, head)
	switch {
	case err != nil:
		return "", s.mergeGateFailed(pr, head, err)
	case !isLado:
		return "", nil
	}
	approval, ok := domain.LadoApprovalFor(approvals, pr.TargetBranch)
	if !ok {
		return ports.SCMMergeSquash, nil
	}
	sync, decided, err := s.mergeMethodOfRecord(ctx, approval, head)
	switch {
	case err != nil:
		return "", s.mergeGateFailed(pr, head, err)
	case decided && sync:
		return ports.SCMMergeMerge, nil
	case decided:
		return ports.SCMMergeSquash, nil
	}
	candidates, err := s.mergeMethodCandidates(ctx, pr, head, approval)
	switch {
	case err != nil:
		return "", s.mergeGateFailed(pr, head, err)
	case len(candidates) > 0:
		return "", s.mergeGateFailed(pr, head, fmt.Errorf("%w: merge %s", errMergeMethodUnknown, candidates[0].commit))
	}
	return ports.SCMMergeSquash, nil
}

// mergeMethodOfRecord reads the approved head's stored record. decided says
// its commit_messages item was computed, and sync that the item holds an
// upstream sync. A missing record, one without the item and an item that
// waits decide nothing.
func (s *Service) mergeMethodOfRecord(ctx context.Context, approval domain.LadoIntegrationApproval, head string) (sync, decided bool, err error) {
	record, found, err := s.deps.Store.GetLadoVerification(ctx, approval.ExecutionSessionID, head)
	if err != nil || !found {
		return false, false, err
	}
	computed := slices.ContainsFunc(record.Items, func(item domain.LadoVerifyItem) bool {
		return item.Kind == domain.LadoVerifyCommitMessages && item.Outcome != domain.LadoVerifyWait
	})
	if !computed {
		return false, false, nil
	}
	_, sync, err = record.UpstreamSync()
	if err != nil {
		return false, false, err
	}
	return sync, true, nil
}

// mergeMethodCandidates returns the candidate sync merges of the approved
// head (upstreamCandidates), read with git alone: the inputs are those of
// the PR and head the approval holds for, into its branch, whatever PR the
// execution's session has now, as approvedBaseHolds reads them.
func (s *Service) mergeMethodCandidates(ctx context.Context, pr domain.PullRequest, head string, approval domain.LadoIntegrationApproval) ([]upstreamCandidate, error) {
	exec, ok, err := s.deps.Store.LadoExecution(ctx, approval.ExecutionSessionID)
	switch {
	case err != nil:
		return nil, err
	case !ok:
		return nil, fmt.Errorf("execution %s not found", approval.ExecutionSessionID)
	}
	exec.PR.URL, exec.PR.HeadSHA, exec.PR.Merged, exec.PR.Closed = cmp.Or(approval.PRURL, pr.URL), head, false, false
	exec.PR.TargetBranch = cmp.Or(approval.TargetBranch, pr.TargetBranch, exec.PR.TargetBranch)
	if pr.Number != 0 {
		exec.PR.Number = pr.Number
	}
	in, err := s.headInputs(ctx, exec, false)
	if err != nil {
		return nil, err
	}
	base, err := s.mergeBase(ctx, in)
	if err != nil {
		return nil, fmt.Errorf("read the merge-base of head %s: %w", head, err)
	}
	return s.upstreamCandidates(ctx, in.dir, base, in.head, "refs/remotes/"+in.baseRemote+"/"+in.target)
}
