package pr

// LADO fork: AO's merge asks LADO's merge gate before it reads the PR from
// its host, and again when the host's target branch differs from the stored
// one (docs/LJY-PRD/TDD.md §7.2), so the desktop's and the mobile app's Merge
// buttons merge a LADO execution's PR only at a head the developer approved,
// into the branch it was approved into. Last, it asks the gate how to merge
// (#62): an upstream sync LADO approved merges with a merge commit, every
// other LADO PR with a squash, and a PR the gate has no say on with the
// method its caller asked for (#63: upstream's merge takes squash, merge or
// rebase). Before the merge and LADO's merge preflight list what stops a PR,
// they ask the gate whether every check its base branch requires passed
// (#120): a head LADO approved is not held back by a check no rule requires.

import (
	"cmp"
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

// requiredCI returns the observation whose blockers AO's merge and LADO's
// merge preflight list (#120). The host's CI summary counts every check of
// the head, and GitHub calls a PR unstable for a check no rule requires. When
// the summary fails or is pending, or the PR is unstable, it asks the
// installed gate, as a ports.LadoRequiredChecks, whether every required check
// passed among the checks the host reports, for tracked at headSHA (the
// host's head when "") into the branch it merges into on the host. Only a yes
// changes the copy it returns: a failing or pending summary passes and an
// unstable PR is mergeable. A no, no gate, a gate without the interface, a PR
// that merged or closed, CI of another head and a partial check listing
// return fresh as it is; so do an unknown summary and a blocked, conflicting
// or unknown mergeability. The gate's error is returned as it is.
func (m *ladoMergeGate) requiredCI(ctx context.Context, tracked domain.PullRequest, fresh ports.SCMObservation, headSHA string) (ports.SCMObservation, error) {
	gate := m.gate.Load()
	if gate == nil {
		return fresh, nil
	}
	required, ok := (*gate).(ports.LadoRequiredChecks)
	if !ok {
		return fresh, nil
	}
	if fresh.PR.Merged || fresh.PR.Closed || fresh.PR.HeadSHA == "" || fresh.CI.HeadSHA != fresh.PR.HeadSHA || fresh.CI.Partial {
		return fresh, nil
	}
	summary := domain.CIState(fresh.CI.Summary)
	summaryStops := summary == domain.CIFailing || summary == domain.CIPending
	unstable := domain.Mergeability(fresh.Mergeability.State) == domain.MergeUnstable
	if !summaryStops && !unstable {
		return fresh, nil
	}
	if target := strings.TrimSpace(fresh.PR.TargetBranch); target != "" {
		tracked.TargetBranch = target
	}
	checks := make([]domain.PullRequestCheck, 0, len(fresh.CI.Checks))
	for _, check := range fresh.CI.Checks {
		checks = append(checks, domain.PullRequestCheck{Name: check.Name, Status: domain.PRCheckStatus(check.Status)})
	}
	passed, err := required.RequiredChecksPassed(ctx, tracked, cmp.Or(headSHA, fresh.PR.HeadSHA), checks)
	if err != nil || !passed {
		return fresh, err
	}
	judged := fresh
	if summaryStops {
		judged.CI.Summary = string(domain.CIPassing)
	}
	if unstable {
		judged.Mergeability.State = string(domain.MergeMergeable)
	}
	return judged, nil
}

// method returns how pr merges at headSHA (#62), asked once the merge passed
// every gate and the live read: a gate that is a ports.LadoMergeMethods
// answers for pr as it merges into the branch it has on the host. No gate, one
// without the interface, and a gate with no answer ("") leave the requested
// method, which upstream v0.15.8 lets the person pick (#63). The gate's error
// is returned as it is, and AO does not merge.
func (m *ladoMergeGate) method(ctx context.Context, tracked domain.PullRequest, fresh ports.SCMPRObservation, headSHA string, requested ports.SCMMergeMethod) (ports.SCMMergeMethod, error) {
	gate := m.gate.Load()
	if gate == nil {
		return requested, nil
	}
	methods, ok := (*gate).(ports.LadoMergeMethods)
	if !ok {
		return requested, nil
	}
	if target := strings.TrimSpace(fresh.TargetBranch); target != "" {
		tracked.TargetBranch = target
	}
	method, err := methods.MergeMethod(ctx, tracked, headSHA)
	if err != nil || method != "" {
		return method, err
	}
	return requested, nil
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
