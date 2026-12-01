package ports

// LADO fork (#62): the merge method of a pull request LADO lets merge
// (docs/LJY-PRD/upstream-sync.ko.md). An upstream sync PR merges with a merge
// commit, so the upstream commits stay ancestors of the target branch; every
// other PR merges with a squash, as AO does.

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// SCMMergeMerge requests a merge commit from the provider: the PR's commits
// stay as they are and a new commit with two parents joins them to the
// target branch.
const SCMMergeMerge SCMMergeMethod = "merge"

// LadoMergeMethods is an optional interface of a LadoMergeGate (#62). AO's
// merge asks it how to merge only after the gate allowed the merge; a gate
// without it, or no gate, merges with a squash.
type LadoMergeMethods interface {
	// MergeMethod returns how pr merges at headSHA: SCMMergeMerge for an
	// upstream sync whose integration the developer approved, SCMMergeSquash
	// for any other PR. An error stops the merge; it is an *apierr.Error
	// when LADO refuses, which the merge route renders as it is.
	MergeMethod(ctx context.Context, pr domain.PullRequest, headSHA string) (SCMMergeMethod, error)
}
