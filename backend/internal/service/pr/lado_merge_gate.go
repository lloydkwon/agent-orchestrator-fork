package pr

// LADO fork: AO's merge asks LADO's merge gate before it reads the PR from
// its host, and again when the host's target branch differs from the stored
// one (docs/LJY-PRD/TDD.md §7.2), so the desktop's and the mobile app's Merge
// buttons merge a LADO execution's PR only at a head the developer approved,
// into the branch it was approved into. Last, it asks the gate how to merge
// (#62): an upstream sync LADO approved merges with a merge commit, every
// other PR with a squash.

import (
	"context"
	"strings"
	"sync/atomic"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// ladoMergeGate holds the gate the daemon installs once it built the service.
type ladoMergeGate struct {
	gate atomic.Pointer[ports.LadoMergeGate]
}

// SetMergeGate installs LADO's merge gate. The daemon calls it before serving
// requests; nil keeps upstream behavior.
func (s *ActionService) SetMergeGate(gate ports.LadoMergeGate) {
	if gate == nil {
		s.ladoMerge.gate.Store(nil)
		return
	}
	s.ladoMerge.gate.Store(&gate)
}

// authorize asks the gate, when one is installed, whether pr may merge at
// headSHA. Its refusal is returned as it is.
func (m *ladoMergeGate) authorize(ctx context.Context, pr domain.PullRequest, headSHA string) error {
	gate := m.gate.Load()
	if gate == nil {
		return nil
	}
	return (*gate).AuthorizeMerge(ctx, pr, headSHA)
}

// authorizeFresh asks the gate again once the PR was read from its host,
// when its target branch there differs from the stored one: an approval
// holds for the branch it was approved into, and the host's base can change
// before AO's poller sees it (review of #31).
func (m *ladoMergeGate) authorizeFresh(ctx context.Context, tracked domain.PullRequest, fresh ports.SCMPRObservation, headSHA string) error {
	target := strings.TrimSpace(fresh.TargetBranch)
	if target == "" || target == tracked.TargetBranch {
		return nil
	}
	tracked.TargetBranch = target
	return m.authorize(ctx, tracked, headSHA)
}

// waive decides a merge the live read found blockers for (#21). It lets the
// merge go on only when the one blocker is ci_no_pipeline and the installed
// gate, as a ports.LadoCIWaiver, waives the missing pipeline of pr at
// headSHA into the branch it merges into on the host. Otherwise it returns a
// *MergeBlockedError; a waiver that cannot read returns its error.
func (m *ladoMergeGate) waive(ctx context.Context, tracked domain.PullRequest, fresh ports.SCMPRObservation, headSHA string, blockers []string) error {
	blocked := &MergeBlockedError{Blockers: blockers}
	if len(blockers) != 1 || blockers[0] != domain.MergeBlockerCINoPipeline {
		return blocked
	}
	gate := m.gate.Load()
	if gate == nil {
		return blocked
	}
	waiver, ok := (*gate).(ports.LadoCIWaiver)
	if !ok {
		return blocked
	}
	if target := strings.TrimSpace(fresh.TargetBranch); target != "" {
		tracked.TargetBranch = target
	}
	waived, err := waiver.WaivesMissingPipeline(ctx, tracked, headSHA)
	switch {
	case err != nil:
		return err
	case !waived:
		return blocked
	}
	return nil
}

// method returns how pr merges at headSHA (#62), asked once the merge passed
// every gate and the live read: a gate that is a ports.LadoMergeMethods
// answers for pr as it merges into the branch it has on the host; no gate, or
// one without the interface, merges with a squash as AO does. The gate's
// error is returned as it is, and AO does not merge.
func (m *ladoMergeGate) method(ctx context.Context, tracked domain.PullRequest, fresh ports.SCMPRObservation, headSHA string) (ports.SCMMergeMethod, error) {
	gate := m.gate.Load()
	if gate == nil {
		return ports.SCMMergeSquash, nil
	}
	methods, ok := (*gate).(ports.LadoMergeMethods)
	if !ok {
		return ports.SCMMergeSquash, nil
	}
	if target := strings.TrimSpace(fresh.TargetBranch); target != "" {
		tracked.TargetBranch = target
	}
	return methods.MergeMethod(ctx, tracked, headSHA)
}

// LadoSCMRef is the reference AO's merge reads pr through, for LADO's read of
// a PR's head from its host. It reports false when pr's repository or number
// is unknown.
func LadoSCMRef(pr domain.PullRequest) (ports.SCMPRRef, bool) {
	repo, ok := scmRepoForPR(pr)
	if !ok || pr.Number <= 0 {
		return ports.SCMPRRef{}, false
	}
	return ports.SCMPRRef{Repo: repo, Number: pr.Number, URL: pr.URL}, true
}
