package pr

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// #97: LADO reads whether AO's merge could go through before it applies a
// PR's pre-merge SQL: the blockers Merge reads, the mergeability and
// whether the PR merged, without the gate or the merger.
func TestLadoMergeReadiness(t *testing.T) {
	setup := func(change func(*fakeSCMAction)) (domain.PullRequest, *countingSCMAction, *fakeLadoMergeGate, *ActionService) {
		pr, scm := mergeableActionFixture()
		if change != nil {
			change(scm)
		}
		reader := &countingSCMAction{fakeSCMAction: scm}
		svc := NewActionService(ActionDeps{Store: &fakeActionStore{pr: pr, ok: true}, Reader: reader, Merger: scm})
		gate := &fakeLadoMergeGate{err: errors.New("the gate is not asked")}
		svc.SetMergeGate(gate)
		return pr, reader, gate, svc
	}
	ctx := context.Background()

	t.Run("mergeable", func(t *testing.T) {
		pr, reader, gate, svc := setup(nil)
		got, err := svc.LadoMergeReadiness(ctx, pr.URL, pr.Number, strings.ToUpper(pr.HeadSHA))
		if err != nil {
			t.Fatalf("readiness = %v", err)
		}
		if len(got.Blockers) != 0 || got.Mergeability != domain.MergeMergeable || got.Merged {
			t.Errorf("readiness = %+v, want mergeable without blockers", got)
		}
		if reader.fetches != 1 || reader.mergeCalls != 0 || len(gate.asked) != 0 {
			t.Errorf("%d reads, %d merges, gate asked %v; want one read only", reader.fetches, reader.mergeCalls, gate.asked)
		}
		if got := domain.LadoDBChangeMergeStoppers(got); len(got) != 0 {
			t.Errorf("stoppers = %v, want none", got)
		}
	})

	t.Run("number 0 takes the stored one, head empty any", func(t *testing.T) {
		pr, _, _, svc := setup(nil)
		if _, err := svc.LadoMergeReadiness(ctx, pr.URL, 0, ""); err != nil {
			t.Errorf("readiness = %v", err)
		}
	})

	t.Run("unresolved comments and a conflict", func(t *testing.T) {
		pr, _, _, svc := setup(func(scm *fakeSCMAction) {
			scm.observation.Mergeability = ports.SCMMergeabilityObservation{State: string(domain.MergeConflicting), Conflict: true}
			scm.review = ports.SCMReviewObservation{Threads: []ports.SCMReviewThreadObservation{{
				ID: "thread-1", Comments: []ports.SCMReviewCommentObservation{{ID: "c1", Body: "fix this"}},
			}}}
		})
		got, err := svc.LadoMergeReadiness(ctx, pr.URL, pr.Number, pr.HeadSHA)
		if err != nil {
			t.Fatalf("readiness = %v", err)
		}
		if got.Mergeability != domain.MergeConflicting || !slices.Contains(got.Blockers, domain.MergeBlockerUnresolvedComments) ||
			!slices.Contains(got.Blockers, domain.MergeBlockerNotMergeable) {
			t.Errorf("readiness = %+v, want conflicting with unresolved comments", got)
		}
		stoppers := domain.LadoDBChangeMergeStoppers(got)
		if !slices.Contains(stoppers, domain.MergeBlockerUnresolvedComments) || !slices.Contains(stoppers, domain.MergeBlockerNotMergeable) {
			t.Errorf("stoppers = %v, want both", stoppers)
		}
	})

	t.Run("blocked only by the missing status", func(t *testing.T) {
		pr, _, _, svc := setup(func(scm *fakeSCMAction) {
			scm.observation.Mergeability = ports.SCMMergeabilityObservation{State: string(domain.MergeBlocked)}
			scm.observation.CI.Summary = string(domain.CIPending)
		})
		got, err := svc.LadoMergeReadiness(ctx, pr.URL, pr.Number, pr.HeadSHA)
		if err != nil {
			t.Fatalf("readiness = %v", err)
		}
		if len(got.Blockers) == 0 || got.Mergeability != domain.MergeBlocked {
			t.Errorf("readiness = %+v, want blocked", got)
		}
		if stoppers := domain.LadoDBChangeMergeStoppers(got); len(stoppers) != 0 {
			t.Errorf("stoppers = %v, want none: lado/integration is what blocks", stoppers)
		}
	})

	// GitHub reports mergeStateStatus BLOCKED and reviewDecision
	// REVIEW_REQUIRED while a required approval is missing; AO's blockers
	// hold only not_mergeable, which the missing status also causes, so the
	// review decision has to stop the SQL itself.
	t.Run("a review the host requires", func(t *testing.T) {
		pr, _, _, svc := setup(func(scm *fakeSCMAction) {
			scm.observation.Mergeability = ports.SCMMergeabilityObservation{State: string(domain.MergeBlocked)}
			scm.review = ports.SCMReviewObservation{Decision: string(domain.ReviewRequired)}
		})
		got, err := svc.LadoMergeReadiness(ctx, pr.URL, pr.Number, pr.HeadSHA)
		if err != nil {
			t.Fatalf("readiness = %v", err)
		}
		if got.Review != domain.ReviewRequired || got.Mergeability != domain.MergeBlocked {
			t.Errorf("readiness = %+v, want a required review on a blocked PR", got)
		}
		if stoppers := domain.LadoDBChangeMergeStoppers(got); !slices.Equal(stoppers, []string{domain.LadoDBChangeStopperReviewRequired}) {
			t.Errorf("stoppers = %v, want review_required", stoppers)
		}
	})

	t.Run("the observation's decision when the review read has none", func(t *testing.T) {
		pr, _, _, svc := setup(func(scm *fakeSCMAction) {
			scm.observation.Review = ports.SCMReviewObservation{Decision: string(domain.ReviewRequired)}
		})
		got, err := svc.LadoMergeReadiness(ctx, pr.URL, pr.Number, pr.HeadSHA)
		if err != nil || got.Review != domain.ReviewRequired {
			t.Errorf("readiness = %+v, %v; want review_required", got, err)
		}
	})

	t.Run("merged", func(t *testing.T) {
		pr, _, _, svc := setup(func(scm *fakeSCMAction) { scm.observation.PR.Merged = true })
		got, err := svc.LadoMergeReadiness(ctx, pr.URL, pr.Number, pr.HeadSHA)
		if err != nil || !got.Merged || !slices.Contains(got.Blockers, domain.MergeBlockerMerged) {
			t.Errorf("readiness = %+v, %v; want merged", got, err)
		}
	})

	t.Run("another head", func(t *testing.T) {
		pr, _, _, svc := setup(func(scm *fakeSCMAction) {
			scm.observation.PR.HeadSHA = strings.Repeat("b", 40)
			scm.observation.CI.HeadSHA = strings.Repeat("b", 40)
		})
		if _, err := svc.LadoMergeReadiness(ctx, pr.URL, pr.Number, pr.HeadSHA); !errors.Is(err, ErrPRHeadChanged) {
			t.Errorf("readiness of an old head = %v, want ErrPRHeadChanged", err)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		pr, _, _, svc := setup(nil)
		if _, err := svc.LadoMergeReadiness(ctx, pr.URL, pr.Number+1, pr.HeadSHA); !errors.Is(err, ErrPRNotFound) {
			t.Errorf("another number = %v, want ErrPRNotFound", err)
		}
		if _, err := svc.LadoMergeReadiness(ctx, "", pr.Number, pr.HeadSHA); !errors.Is(err, ErrInvalidPR) {
			t.Errorf("no URL = %v, want ErrInvalidPR", err)
		}
		if _, err := svc.LadoMergeReadiness(ctx, pr.URL, pr.Number, "main"); !errors.Is(err, ErrInvalidPR) {
			t.Errorf("a head that is no SHA = %v, want ErrInvalidPR", err)
		}
		missing := NewActionService(ActionDeps{Store: &fakeActionStore{}, Reader: &fakeSCMAction{}})
		if _, err := missing.LadoMergeReadiness(ctx, pr.URL, pr.Number, pr.HeadSHA); !errors.Is(err, ErrPRNotFound) {
			t.Errorf("an unknown PR = %v, want ErrPRNotFound", err)
		}
	})
}

// #120: the preflight asks the gate whether the required checks passed, about
// the head the host reports when its caller names none. A yes lifts the
// failing summary and the unstable PR from the blockers, so LADO's SQL and
// merge go on, while the mergeability it returns stays the host's.
func TestLadoMergeReadinessMergeRequiredChecks(t *testing.T) {
	setup := func(passed bool, change func(*fakeSCMAction)) (domain.PullRequest, *fakeLadoRequiredChecks, *ActionService) {
		pr, scm := mergeableActionFixture()
		pr.TargetBranch, scm.observation.PR.TargetBranch = "main", "main"
		scm.observation.CI.Summary = string(domain.CIFailing)
		scm.observation.Mergeability = ports.SCMMergeabilityObservation{State: string(domain.MergeUnstable)}
		if change != nil {
			change(scm)
		}
		svc := NewActionService(ActionDeps{Store: &fakeActionStore{pr: pr, ok: true}, Reader: scm, Merger: scm})
		gate := &fakeLadoRequiredChecks{passed: passed}
		svc.SetMergeGate(gate)
		return pr, gate, svc
	}
	ctx := context.Background()

	t.Run("passed keeps the host's mergeability", func(t *testing.T) {
		pr, gate, svc := setup(true, nil)
		got, err := svc.LadoMergeReadiness(ctx, pr.URL, pr.Number, pr.HeadSHA)
		if err != nil {
			t.Fatalf("readiness = %v", err)
		}
		if len(got.Blockers) != 0 || got.Mergeability != domain.MergeUnstable {
			t.Errorf("readiness = %+v, want no blockers on a PR the host calls unstable", got)
		}
		if stoppers := domain.LadoDBChangeMergeStoppers(got); len(stoppers) != 0 {
			t.Errorf("stoppers = %v, want none", stoppers)
		}
		if want := []string{pr.URL + "@" + pr.HeadSHA + "->main"}; !slices.Equal(gate.asks, want) || len(gate.asked) != 0 {
			t.Errorf("gate asked %v about the required checks and %v to authorize, want %v and nothing", gate.asks, gate.asked, want)
		}
	})

	t.Run("not passed stops LADO's SQL", func(t *testing.T) {
		pr, _, svc := setup(false, nil)
		got, err := svc.LadoMergeReadiness(ctx, pr.URL, pr.Number, pr.HeadSHA)
		if err != nil {
			t.Fatalf("readiness = %v", err)
		}
		if want := []string{domain.MergeBlockerCIFailing, domain.MergeBlockerNotMergeable}; !slices.Equal(got.Blockers, want) {
			t.Errorf("blockers = %v, want %v", got.Blockers, want)
		}
		if stoppers := domain.LadoDBChangeMergeStoppers(got); !slices.Equal(stoppers, []string{domain.MergeBlockerCIFailing}) {
			t.Errorf("stoppers = %v, want ci_failing", stoppers)
		}
	})

	t.Run("no head asks about the host's", func(t *testing.T) {
		pr, gate, svc := setup(true, nil)
		got, err := svc.LadoMergeReadiness(ctx, pr.URL, 0, "")
		if err != nil || len(got.Blockers) != 0 {
			t.Fatalf("readiness = %+v, %v; want no blockers", got, err)
		}
		if want := []string{pr.URL + "@" + pr.HeadSHA + "->main"}; !slices.Equal(gate.asks, want) {
			t.Errorf("gate asked %v, want %v", gate.asks, want)
		}
	})

	t.Run("a host that reports no head is not asked", func(t *testing.T) {
		pr, gate, svc := setup(true, func(scm *fakeSCMAction) { scm.observation.PR.HeadSHA, scm.observation.CI.HeadSHA = "", "" })
		got, err := svc.LadoMergeReadiness(ctx, pr.URL, 0, "")
		if err != nil || len(gate.asks) != 0 {
			t.Fatalf("readiness = %v after %d questions, want none", err, len(gate.asks))
		}
		if want := []string{domain.MergeBlockerCIFailing, domain.MergeBlockerNotMergeable, domain.MergeBlockerHeadMismatch}; !slices.Equal(got.Blockers, want) {
			t.Errorf("blockers = %v, want %v", got.Blockers, want)
		}
	})
}
