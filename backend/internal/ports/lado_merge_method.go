package ports

// LADO fork (#62): the merge method of a pull request LADO lets merge
// (docs/LJY-PRD/upstream-sync.ko.md). An upstream sync PR merges with a merge
// commit, so the upstream commits stay ancestors of the target branch; every
// other PR merges with a squash, as AO does.

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// SCMMergeMerge, the merge commit an upstream sync uses, is upstream's own
// constant since v0.15.8 (scm_actions.go); #63 dropped the fork's copy.

// LadoMergeMethods is an optional interface of a LadoMergeGate (#62). AO's
// merge asks it how to merge only after the gate allowed the merge; a gate
// without it, or no gate, merges with the method the merge request asked for.
type LadoMergeMethods interface {
	// MergeMethod returns how pr merges at headSHA: SCMMergeMerge for an
	// upstream sync whose integration the developer approved, SCMMergeSquash
	// for any other head LADO approved, and "" for a PR LADO has no say in,
	// which merges with the requested method (#63). An error stops the merge;
	// it is an *apierr.Error when LADO refuses, which the merge route renders
	// as it is.
	MergeMethod(ctx context.Context, pr domain.PullRequest, headSHA string) (SCMMergeMethod, error)
}
