package pr

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// fakeLadoMergeGate records what it is asked and answers err.
type fakeLadoMergeGate struct {
	err   error
	asked []string
	// targets are the target branches it was asked about; it answers
	// targetErr for refuseTarget.
	targets      []string
	refuseTarget string
	targetErr    error
}

func (g *fakeLadoMergeGate) AuthorizeMerge(_ context.Context, pr domain.PullRequest, headSHA string) error {
	g.asked = append(g.asked, pr.URL+"@"+headSHA)
	g.targets = append(g.targets, pr.TargetBranch)
	if g.refuseTarget != "" && pr.TargetBranch == g.refuseTarget {
		return g.targetErr
	}
	return g.err
}

// countingSCMAction counts the reads of the live PR.
type countingSCMAction struct {
	*fakeSCMAction
	fetches int
}

func (c *countingSCMAction) FetchPullRequests(ctx context.Context, refs []ports.SCMPRRef) ([]ports.SCMObservation, error) {
	c.fetches++
	return c.fakeSCMAction.FetchPullRequests(ctx, refs)
}

// PRD gate 7: AO's merge asks LADO's merge gate after it checked the stored
// head and before it reads the PR from its host; a refusal stops it there.
func TestMergeAsksTheGate(t *testing.T) {
	setup := func() (domain.PullRequest, *countingSCMAction, *ActionService) {
		pr, scm := mergeableActionFixture()
		reader := &countingSCMAction{fakeSCMAction: scm}
		return pr, reader, NewActionService(ActionDeps{Store: &fakeActionStore{pr: pr, ok: true}, Reader: reader, Merger: scm})
	}
	merge := func(svc *ActionService, pr domain.PullRequest, head string) error {
		_, err := svc.Merge(context.Background(), MergeRequest{PRID: "42", PRURL: pr.URL, ExpectedHeadSHA: head})
		return err
	}

	t.Run("no gate", func(t *testing.T) {
		pr, reader, svc := setup()
		if err := merge(svc, pr, pr.HeadSHA); err != nil || reader.fetches != 1 || reader.mergeCalls != 1 {
			t.Fatalf("merge without a gate = %v after %d reads and %d merges, want one of each", err, reader.fetches, reader.mergeCalls)
		}
		svc.SetMergeGate(&fakeLadoMergeGate{err: errors.New("refused")})
		svc.SetMergeGate(nil)
		if err := merge(svc, pr, pr.HeadSHA); err != nil || reader.mergeCalls != 2 {
			t.Fatalf("merge after the gate was removed = %v, %d merges; want a second merge", err, reader.mergeCalls)
		}
	})

	t.Run("a gate that allows", func(t *testing.T) {
		pr, reader, svc := setup()
		gate := &fakeLadoMergeGate{}
		svc.SetMergeGate(gate)
		if err := merge(svc, pr, strings.ToUpper(pr.HeadSHA)); err != nil || reader.mergeCalls != 1 {
			t.Fatalf("merge = %v, %d merges; want one", err, reader.mergeCalls)
		}
		if want := pr.URL + "@" + pr.HeadSHA; len(gate.asked) != 1 || gate.asked[0] != want {
			t.Errorf("gate asked %v, want %s", gate.asked, want)
		}
	})

	t.Run("a gate that refuses", func(t *testing.T) {
		pr, reader, svc := setup()
		refusal := apierr.Conflict("LADO_INTEGRATION_APPROVAL_REQUIRED", "Approve the integration first.", map[string]any{"prUrl": pr.URL})
		gate := &fakeLadoMergeGate{err: refusal}
		svc.SetMergeGate(gate)
		if err := merge(svc, pr, pr.HeadSHA); !errors.Is(err, refusal) {
			t.Fatalf("merge = %v, want the gate's refusal", err)
		}
		if reader.fetches != 0 || reader.mergeCalls != 0 {
			t.Errorf("a refused merge read the PR %d times and merged %d times, want neither", reader.fetches, reader.mergeCalls)
		}
		// A stale head is refused before the gate is asked.
		if err := merge(svc, pr, strings.Repeat("b", 40)); !errors.Is(err, ErrPRHeadChanged) || len(gate.asked) != 1 {
			t.Errorf("stale head merge = %v after %d gate questions, want ErrPRHeadChanged without asking", err, len(gate.asked))
		}
	})
	// Review of #31: the host's base can change before AO's poller sees it.
	// The gate is asked again with the branch the PR merges into on the host,
	// and its refusal stops the merge before the SCM merger.
	t.Run("a target branch changed on the host", func(t *testing.T) {
		pr, reader, _ := setup()
		pr.TargetBranch = "main"
		svc := NewActionService(ActionDeps{Store: &fakeActionStore{pr: pr, ok: true}, Reader: reader, Merger: reader.fakeSCMAction})
		reader.observation.PR.TargetBranch = "release"
		refusal := apierr.Conflict("LADO_INTEGRATION_TARGET_CHANGED", "Review it again.", map[string]any{"currentTarget": "release"})
		gate := &fakeLadoMergeGate{refuseTarget: "release", targetErr: refusal}
		svc.SetMergeGate(gate)
		if err := merge(svc, pr, pr.HeadSHA); !errors.Is(err, refusal) {
			t.Fatalf("merge = %v, want the gate's refusal for release", err)
		}
		if want := []string{"main", "release"}; strings.Join(gate.targets, ",") != strings.Join(want, ",") || reader.mergeCalls != 0 {
			t.Errorf("gate asked about %v and %d merges ran, want %v and none", gate.targets, reader.mergeCalls, want)
		}

		// The same branch on the host asks once.
		reader.observation.PR.TargetBranch = "main"
		gate.targets = nil
		if err := merge(svc, pr, pr.HeadSHA); err != nil || len(gate.targets) != 1 || reader.mergeCalls != 1 {
			t.Errorf("merge into the stored branch = %v after asking about %v with %d merges, want one question and one merge", err, gate.targets, reader.mergeCalls)
		}
	})
}

// fakeLadoCIWaiver is a merge gate that allows and also waives a missing
// pipeline as told.
type fakeLadoCIWaiver struct {
	fakeLadoMergeGate
	waives    bool
	waiveErr  error
	waiveAsks []string
}

func (w *fakeLadoCIWaiver) WaivesMissingPipeline(_ context.Context, pr domain.PullRequest, headSHA string) (bool, error) {
	w.waiveAsks = append(w.waiveAsks, pr.URL+"@"+headSHA+"->"+pr.TargetBranch)
	return w.waives, w.waiveErr
}

// #21: a GitLab head no pipeline runs for reads CI unknown. AO merges it
// only when that is the one blocker and the installed gate waives the
// missing pipeline; otherwise the refusal names the blockers.
func TestMergeWaivesAMissingPipelineOnlyThroughTheGate(t *testing.T) {
	setup := func(mutate func(*fakeSCMAction)) (domain.PullRequest, *fakeSCMAction, *ActionService) {
		pr, scm := mergeableActionFixture()
		pr.URL, pr.Provider, pr.Host, pr.TargetBranch = "https://gitlab.example.com/acme/widgets/-/merge_requests/42", "gitlab", "gitlab.example.com", "main"
		scm.observation.PR.URL, scm.observation.PR.TargetBranch = pr.URL, "main"
		scm.observation.CI = ports.SCMCIObservation{Summary: string(domain.CIUnknown), HeadSHA: pr.HeadSHA, NoPipeline: true}
		if mutate != nil {
			mutate(scm)
		}
		return pr, scm, NewActionService(ActionDeps{Store: &fakeActionStore{pr: pr, ok: true}, Reader: scm, Merger: scm})
	}
	merge := func(svc *ActionService, pr domain.PullRequest) error {
		_, err := svc.Merge(context.Background(), MergeRequest{PRID: "42", PRURL: pr.URL, ExpectedHeadSHA: pr.HeadSHA})
		return err
	}
	blockedBy := func(t *testing.T, err error, want ...string) {
		t.Helper()
		var blocked *MergeBlockedError
		if !errors.Is(err, ErrPRPreconditions) || !errors.As(err, &blocked) {
			t.Fatalf("merge = %v, want a MergeBlockedError", err)
		}
		if strings.Join(blocked.Blockers, ",") != strings.Join(want, ",") {
			t.Errorf("blockers = %v, want %v", blocked.Blockers, want)
		}
	}

	t.Run("a waiver that waives", func(t *testing.T) {
		pr, scm, svc := setup(func(scm *fakeSCMAction) { scm.observation.PR.TargetBranch = "release" })
		gate := &fakeLadoCIWaiver{waives: true}
		svc.SetMergeGate(gate)
		if err := merge(svc, pr); err != nil || scm.mergeCalls != 1 {
			t.Fatalf("merge = %v with %d merges, want one merge", err, scm.mergeCalls)
		}
		// The waiver is asked about the branch the PR merges into on the host.
		if want := pr.URL + "@" + pr.HeadSHA + "->release"; len(gate.waiveAsks) != 1 || gate.waiveAsks[0] != want {
			t.Errorf("waiver asked %v, want %s", gate.waiveAsks, want)
		}
	})

	t.Run("a waiver that does not waive", func(t *testing.T) {
		pr, scm, svc := setup(nil)
		gate := &fakeLadoCIWaiver{}
		svc.SetMergeGate(gate)
		blockedBy(t, merge(svc, pr), domain.MergeBlockerCINoPipeline)
		if scm.mergeCalls != 0 || len(gate.waiveAsks) != 1 {
			t.Errorf("%d merges after %d waiver questions, want none after one", scm.mergeCalls, len(gate.waiveAsks))
		}
	})

	t.Run("no gate", func(t *testing.T) {
		pr, scm, svc := setup(nil)
		blockedBy(t, merge(svc, pr), domain.MergeBlockerCINoPipeline)
		if scm.mergeCalls != 0 {
			t.Errorf("%d merges, want none", scm.mergeCalls)
		}
	})

	t.Run("a gate that is no waiver", func(t *testing.T) {
		pr, scm, svc := setup(nil)
		svc.SetMergeGate(&fakeLadoMergeGate{})
		blockedBy(t, merge(svc, pr), domain.MergeBlockerCINoPipeline)
		if scm.mergeCalls != 0 {
			t.Errorf("%d merges, want none", scm.mergeCalls)
		}
	})

	t.Run("a waiver that cannot read", func(t *testing.T) {
		pr, scm, svc := setup(nil)
		failed := apierr.Internal("LADO_MERGE_GATE_FAILED", "LADO could not check.")
		svc.SetMergeGate(&fakeLadoCIWaiver{waives: true, waiveErr: failed})
		if err := merge(svc, pr); !errors.Is(err, failed) || scm.mergeCalls != 0 {
			t.Fatalf("merge = %v with %d merges, want the waiver's error and none", err, scm.mergeCalls)
		}
	})

	t.Run("another blocker as well", func(t *testing.T) {
		pr, scm, svc := setup(func(scm *fakeSCMAction) {
			scm.observation.Mergeability = ports.SCMMergeabilityObservation{State: string(domain.MergeBlocked)}
		})
		gate := &fakeLadoCIWaiver{waives: true}
		svc.SetMergeGate(gate)
		blockedBy(t, merge(svc, pr), domain.MergeBlockerCINoPipeline, domain.MergeBlockerNotMergeable)
		if scm.mergeCalls != 0 || len(gate.waiveAsks) != 0 {
			t.Errorf("%d merges after %d waiver questions, want neither", scm.mergeCalls, len(gate.waiveAsks))
		}
	})

	t.Run("CI passing", func(t *testing.T) {
		pr, scm, svc := setup(func(scm *fakeSCMAction) {
			scm.observation.CI.Summary, scm.observation.CI.NoPipeline = string(domain.CIPassing), false
		})
		gate := &fakeLadoCIWaiver{}
		svc.SetMergeGate(gate)
		if err := merge(svc, pr); err != nil || scm.mergeCalls != 1 || len(gate.waiveAsks) != 0 {
			t.Fatalf("merge = %v with %d merges after %d waiver questions, want one merge and none", err, scm.mergeCalls, len(gate.waiveAsks))
		}
	})

	t.Run("CI unknown with a pipeline", func(t *testing.T) {
		pr, scm, svc := setup(func(scm *fakeSCMAction) { scm.observation.CI.NoPipeline = false })
		gate := &fakeLadoCIWaiver{waives: true}
		svc.SetMergeGate(gate)
		blockedBy(t, merge(svc, pr), domain.MergeBlockerCIUnknown)
		if scm.mergeCalls != 0 || len(gate.waiveAsks) != 0 {
			t.Errorf("%d merges after %d waiver questions, want neither", scm.mergeCalls, len(gate.waiveAsks))
		}
	})
}

// #21: the live read's blockers add a CI result of another head and a
// partial review listing to the shared readiness rule, and name a missing
// pipeline only while CI is unknown.
func TestMergeBlockers(t *testing.T) {
	_, ready := mergeableActionFixture()
	cases := []struct {
		name   string
		mutate func(*ports.SCMObservation, *ports.SCMReviewObservation)
		want   []string
	}{
		{"ready", func(*ports.SCMObservation, *ports.SCMReviewObservation) {}, nil},
		{"CI of another head", func(o *ports.SCMObservation, _ *ports.SCMReviewObservation) { o.CI.HeadSHA = strings.Repeat("b", 40) }, []string{domain.MergeBlockerHeadMismatch}},
		{"no head", func(o *ports.SCMObservation, _ *ports.SCMReviewObservation) { o.PR.HeadSHA, o.CI.HeadSHA = "", "" }, []string{domain.MergeBlockerHeadMismatch}},
		{"partial review", func(_ *ports.SCMObservation, r *ports.SCMReviewObservation) { r.Partial = true }, []string{domain.MergeBlockerReviewPartial}},
		{"no pipeline", func(o *ports.SCMObservation, _ *ports.SCMReviewObservation) { o.CI.Summary, o.CI.NoPipeline = "", true }, []string{domain.MergeBlockerCINoPipeline}},
		{"no pipeline flag with CI pending", func(o *ports.SCMObservation, _ *ports.SCMReviewObservation) {
			o.CI.Summary, o.CI.NoPipeline = string(domain.CIPending), true
		}, []string{domain.MergeBlockerCIPending}},
		{"changes requested and unresolved", func(_ *ports.SCMObservation, r *ports.SCMReviewObservation) {
			r.Decision = string(domain.ReviewChangesRequest)
			r.Threads = []ports.SCMReviewThreadObservation{{ID: "t1", Comments: []ports.SCMReviewCommentObservation{{ID: "c1"}}}}
		}, []string{domain.MergeBlockerChangesRequested, domain.MergeBlockerUnresolvedComments}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o, review := ready.observation, ready.review
			c.mutate(&o, &review)
			if got := mergeBlockers(o, review, false); strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Errorf("mergeBlockers = %v, want %v", got, c.want)
			}
		})
	}
}

// fakeLadoMergeMethods is a merge gate that also names the merge method
// (#62), and records what it is asked.
type fakeLadoMergeMethods struct {
	fakeLadoMergeGate
	method     ports.SCMMergeMethod
	methodErr  error
	methodAsks []string
}

func (g *fakeLadoMergeMethods) MergeMethod(_ context.Context, pr domain.PullRequest, headSHA string) (ports.SCMMergeMethod, error) {
	g.methodAsks = append(g.methodAsks, pr.URL+"@"+headSHA+"->"+pr.TargetBranch)
	return g.method, g.methodErr
}

// #62: AO's merge asks the gate how to merge only after the gate, the head
// check and the live read let the merge through, and merges the way the gate
// names: a merge commit for an upstream sync LADO approved. A gate without
// the interface, no gate, and a gate with no answer merge with the requested
// method (#63, a squash when none was asked); a gate that cannot tell stops
// the merge.
func TestMergeAsksTheGateForTheMethod(t *testing.T) {
	setup := func() (domain.PullRequest, *fakeSCMAction, *ActionService) {
		pr, scm := mergeableActionFixture()
		pr.TargetBranch, scm.observation.PR.TargetBranch = "main", "main"
		return pr, scm, NewActionService(ActionDeps{Store: &fakeActionStore{pr: pr, ok: true}, Reader: scm, Merger: scm})
	}
	merge := func(svc *ActionService, pr domain.PullRequest) (MergeResult, error) {
		return svc.Merge(context.Background(), MergeRequest{PRID: "42", PRURL: pr.URL, ExpectedHeadSHA: pr.HeadSHA})
	}
	mergeRebase := func(svc *ActionService, pr domain.PullRequest) (MergeResult, error) {
		return svc.Merge(context.Background(), MergeRequest{PRID: "42", PRURL: pr.URL, ExpectedHeadSHA: pr.HeadSHA, Method: "rebase"})
	}
	mergedWith := func(t *testing.T, result MergeResult, err error, scm *fakeSCMAction, want ports.SCMMergeMethod) {
		t.Helper()
		if err != nil || scm.mergeCalls != 1 {
			t.Fatalf("merge = %v with %d merges, want one", err, scm.mergeCalls)
		}
		if scm.request.Method != want || result.Method != string(want) {
			t.Errorf("merged with %q, result %q; want %q", scm.request.Method, result.Method, want)
		}
		if scm.request.ExpectedHeadSHA != strings.ToLower(scm.observation.PR.HeadSHA) {
			t.Errorf("merge request head = %s, want %s", scm.request.ExpectedHeadSHA, scm.observation.PR.HeadSHA)
		}
	}

	t.Run("a gate that names a merge commit", func(t *testing.T) {
		pr, scm, svc := setup()
		gate := &fakeLadoMergeMethods{method: ports.SCMMergeMerge}
		svc.SetMergeGate(gate)
		result, err := merge(svc, pr)
		mergedWith(t, result, err, scm, ports.SCMMergeMerge)
		if want := pr.URL + "@" + pr.HeadSHA + "->main"; len(gate.methodAsks) != 1 || gate.methodAsks[0] != want {
			t.Errorf("method asked %v, want %s", gate.methodAsks, want)
		}
		if len(gate.asked) != 1 {
			t.Errorf("gate asked %v, want once", gate.asked)
		}
	})

	t.Run("asked about the branch on the host", func(t *testing.T) {
		pr, scm, svc := setup()
		scm.observation.PR.TargetBranch = "release"
		gate := &fakeLadoMergeMethods{method: ports.SCMMergeMerge}
		svc.SetMergeGate(gate)
		result, err := merge(svc, pr)
		mergedWith(t, result, err, scm, ports.SCMMergeMerge)
		if want := pr.URL + "@" + pr.HeadSHA + "->release"; len(gate.methodAsks) != 1 || gate.methodAsks[0] != want {
			t.Errorf("method asked %v, want %s", gate.methodAsks, want)
		}
	})

	t.Run("a gate that names a squash", func(t *testing.T) {
		pr, scm, svc := setup()
		svc.SetMergeGate(&fakeLadoMergeMethods{method: ports.SCMMergeSquash})
		result, err := merge(svc, pr)
		mergedWith(t, result, err, scm, ports.SCMMergeSquash)
	})

	t.Run("a gate that names a squash over a requested rebase", func(t *testing.T) {
		pr, scm, svc := setup()
		svc.SetMergeGate(&fakeLadoMergeMethods{method: ports.SCMMergeSquash})
		result, err := mergeRebase(svc, pr)
		mergedWith(t, result, err, scm, ports.SCMMergeSquash)
	})

	t.Run("a gate without the methods", func(t *testing.T) {
		pr, scm, svc := setup()
		svc.SetMergeGate(&fakeLadoMergeGate{})
		result, err := merge(svc, pr)
		mergedWith(t, result, err, scm, ports.SCMMergeSquash)
	})

	t.Run("a gate without the methods keeps the requested rebase", func(t *testing.T) {
		pr, scm, svc := setup()
		svc.SetMergeGate(&fakeLadoMergeGate{})
		result, err := mergeRebase(svc, pr)
		mergedWith(t, result, err, scm, ports.SCMMergeRebase)
	})

	t.Run("a gate with no answer keeps the requested rebase", func(t *testing.T) {
		pr, scm, svc := setup()
		gate := &fakeLadoMergeMethods{}
		svc.SetMergeGate(gate)
		result, err := mergeRebase(svc, pr)
		mergedWith(t, result, err, scm, ports.SCMMergeRebase)
		if len(gate.methodAsks) != 1 {
			t.Errorf("method asked %v, want once", gate.methodAsks)
		}
	})

	t.Run("no gate", func(t *testing.T) {
		pr, scm, svc := setup()
		result, err := merge(svc, pr)
		mergedWith(t, result, err, scm, ports.SCMMergeSquash)
	})

	t.Run("no gate keeps the requested rebase", func(t *testing.T) {
		pr, scm, svc := setup()
		result, err := mergeRebase(svc, pr)
		mergedWith(t, result, err, scm, ports.SCMMergeRebase)
	})

	t.Run("a method that fails", func(t *testing.T) {
		pr, scm, svc := setup()
		failed := apierr.Internal("LADO_MERGE_GATE_FAILED", "LADO could not check.")
		svc.SetMergeGate(&fakeLadoMergeMethods{method: ports.SCMMergeSquash, methodErr: failed})
		if _, err := merge(svc, pr); !errors.Is(err, failed) || scm.mergeCalls != 0 {
			t.Fatalf("merge = %v with %d merges, want the gate's error and none", err, scm.mergeCalls)
		}
	})

	// The gates before it decide first: the method is never asked of a
	// merge they stop.
	t.Run("a gate that refuses", func(t *testing.T) {
		pr, scm, svc := setup()
		refusal := apierr.Conflict("LADO_INTEGRATION_APPROVAL_REQUIRED", "Approve the integration first.", nil)
		gate := &fakeLadoMergeMethods{fakeLadoMergeGate: fakeLadoMergeGate{err: refusal}, method: ports.SCMMergeMerge}
		svc.SetMergeGate(gate)
		if _, err := merge(svc, pr); !errors.Is(err, refusal) {
			t.Fatalf("merge = %v, want the gate's refusal", err)
		}
		if len(gate.methodAsks) != 0 || scm.mergeCalls != 0 {
			t.Errorf("method asked %v and %d merges ran, want neither", gate.methodAsks, scm.mergeCalls)
		}
	})

	t.Run("a target the gate refuses on the host", func(t *testing.T) {
		pr, scm, svc := setup()
		scm.observation.PR.TargetBranch = "release"
		refusal := apierr.Conflict("LADO_INTEGRATION_TARGET_CHANGED", "Review it again.", nil)
		gate := &fakeLadoMergeMethods{fakeLadoMergeGate: fakeLadoMergeGate{refuseTarget: "release", targetErr: refusal}, method: ports.SCMMergeMerge}
		svc.SetMergeGate(gate)
		if _, err := merge(svc, pr); !errors.Is(err, refusal) {
			t.Fatalf("merge = %v, want the gate's refusal for release", err)
		}
		if len(gate.methodAsks) != 0 || scm.mergeCalls != 0 {
			t.Errorf("method asked %v and %d merges ran, want neither", gate.methodAsks, scm.mergeCalls)
		}
	})

	t.Run("a head that changed on the host", func(t *testing.T) {
		pr, scm, svc := setup()
		scm.observation.PR.HeadSHA = strings.Repeat("b", 40)
		gate := &fakeLadoMergeMethods{method: ports.SCMMergeMerge}
		svc.SetMergeGate(gate)
		if _, err := merge(svc, pr); !errors.Is(err, ErrPRHeadChanged) {
			t.Fatalf("merge = %v, want ErrPRHeadChanged", err)
		}
		if len(gate.methodAsks) != 0 || scm.mergeCalls != 0 {
			t.Errorf("method asked %v and %d merges ran, want neither", gate.methodAsks, scm.mergeCalls)
		}
	})

	t.Run("a blocker on the host", func(t *testing.T) {
		pr, scm, svc := setup()
		scm.observation.Mergeability = ports.SCMMergeabilityObservation{State: string(domain.MergeBlocked)}
		gate := &fakeLadoMergeMethods{method: ports.SCMMergeMerge}
		svc.SetMergeGate(gate)
		var blocked *MergeBlockedError
		if _, err := merge(svc, pr); !errors.As(err, &blocked) {
			t.Fatalf("merge = %v, want a MergeBlockedError", err)
		}
		if len(gate.methodAsks) != 0 || scm.mergeCalls != 0 {
			t.Errorf("method asked %v and %d merges ran, want neither", gate.methodAsks, scm.mergeCalls)
		}
	})
}

// An admin merge skips AO's own guard and the queue, never LADO's gate: it is
// asked about the stored PR, the branch on the host and the method (#108).
func TestAdminMergeAsksTheGate(t *testing.T) {
	refusal := apierr.Conflict("LADO_INTEGRATION_APPROVAL_REQUIRED", "Approve the integration first.", nil)
	for _, tc := range []struct {
		name       string
		gate       fakeLadoMergeGate
		wantErr    error
		wantMerges int
	}{
		{name: "refused for the stored PR", gate: fakeLadoMergeGate{err: refusal}, wantErr: refusal},
		{name: "refused for the branch on the host", gate: fakeLadoMergeGate{refuseTarget: "release", targetErr: refusal}, wantErr: refusal},
		{name: "allowed with LADO's method", wantMerges: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pr, scm, queue := queueFixture()
			pr.TargetBranch, scm.observation.PR.TargetBranch = "main", "release"
			svc := queueService(pr, scm, queue, nil)
			svc.SetMergeGate(&fakeLadoMergeMethods{fakeLadoMergeGate: tc.gate, method: ports.SCMMergeMerge})
			_, err := svc.Merge(context.Background(), MergeRequest{PRID: "42", PRURL: pr.URL, ExpectedHeadSHA: pr.HeadSHA, Admin: true})
			if !errors.Is(err, tc.wantErr) || scm.mergeCalls != tc.wantMerges || len(queue.enqueued) != 0 {
				t.Fatalf("admin merge = %v with %d merges and %d enqueues, want %v and %d merges", err, scm.mergeCalls, len(queue.enqueued), tc.wantErr, tc.wantMerges)
			}
			if tc.wantMerges > 0 && scm.request.Method != ports.SCMMergeMerge {
				t.Fatalf("admin merge used %q, want LADO's merge commit", scm.request.Method)
			}
		})
	}
}

// fakeLadoRequiredChecks is a merge gate that allows and also answers whether
// the required checks passed (#120), recording what it is asked.
type fakeLadoRequiredChecks struct {
	fakeLadoMergeGate
	passed bool
	err    error
	asks   []string
	checks [][]domain.PullRequestCheck
}

func (g *fakeLadoRequiredChecks) RequiredChecksPassed(_ context.Context, pr domain.PullRequest, headSHA string, checks []domain.PullRequestCheck) (bool, error) {
	g.asks = append(g.asks, pr.URL+"@"+headSHA+"->"+pr.TargetBranch)
	g.checks = append(g.checks, checks)
	return g.passed, g.err
}

// #120: AO's merge and LADO's merge preflight ask the gate through one
// function, so one observation gives both the same blockers in the same
// order. Only a gate that says every required check passed lifts a failing or
// pending CI summary and an unstable PR; every other blocker stands.
func TestMergeRequiredChecksGiveTheMergeAndThePreflightOneAnswer(t *testing.T) {
	const (
		requiredChecksGate = ""
		plainGate          = "a gate without the required checks"
		noGate             = "no gate"
	)
	gateFailed := apierr.Internal("LADO_MERGE_GATE_FAILED", "LADO could not check.")
	summary := func(state domain.CIState) func(*ports.SCMObservation) {
		return func(o *ports.SCMObservation) {
			o.CI.Summary = string(state)
			o.CI.Checks = []ports.SCMCheckObservation{{Name: "build-test", Status: "passed"}, {Name: "live-feeds", Status: "failed"}}
		}
	}
	mergeability := func(state domain.Mergeability) func(*ports.SCMObservation) {
		return func(o *ports.SCMObservation) { o.Mergeability = ports.SCMMergeabilityObservation{State: string(state)} }
	}
	observed := func(changes ...func(*ports.SCMObservation)) func(*ports.SCMObservation, *ports.SCMReviewObservation) {
		return func(o *ports.SCMObservation, _ *ports.SCMReviewObservation) {
			for _, change := range changes {
				change(o)
			}
		}
	}
	failing, pending, unknown := summary(domain.CIFailing), summary(domain.CIPending), summary(domain.CIUnknown)
	unstable := mergeability(domain.MergeUnstable)

	cases := []struct {
		name    string
		gate    string
		passed  bool
		gateErr error
		gitlab  bool
		observe func(*ports.SCMObservation, *ports.SCMReviewObservation)
		want    []string
		// asks is how often each place asks the gate about the required checks.
		asks int
	}{
		{name: "passed: a failing summary and an unstable PR", passed: true, observe: observed(failing, unstable), asks: 1},
		{name: "passed: a pending summary", passed: true, observe: observed(pending), asks: 1},
		{name: "passed: an unstable PR whose summary passes", passed: true, observe: observed(unstable), asks: 1},
		{name: "not passed: a failing summary and an unstable PR", observe: observed(failing, unstable), asks: 1,
			want: []string{domain.MergeBlockerCIFailing, domain.MergeBlockerNotMergeable}},
		{name: "not passed: a pending summary", observe: observed(pending), asks: 1, want: []string{domain.MergeBlockerCIPending}},
		{name: "passed: a blocked PR", passed: true, observe: observed(failing, mergeability(domain.MergeBlocked)), asks: 1,
			want: []string{domain.MergeBlockerNotMergeable}},
		{name: "passed: a conflicting PR", passed: true, observe: observed(failing, mergeability(domain.MergeConflicting)), asks: 1,
			want: []string{domain.MergeBlockerNotMergeable}},
		{name: "passed: a mergeability the host does not know", passed: true, observe: observed(failing, mergeability(domain.MergeUnknown)), asks: 1,
			want: []string{domain.MergeBlockerNotMergeable}},
		{name: "a gate that cannot read", passed: true, gateErr: gateFailed, observe: observed(failing, unstable), asks: 1},
		{name: "passed: a draft", passed: true, observe: observed(failing, func(o *ports.SCMObservation) { o.PR.Draft = true }), asks: 1,
			want: []string{domain.MergeBlockerDraft}},
		{name: "passed: changes requested", passed: true, asks: 1, want: []string{domain.MergeBlockerChangesRequested},
			observe: func(o *ports.SCMObservation, r *ports.SCMReviewObservation) {
				failing(o)
				r.Decision = string(domain.ReviewChangesRequest)
			}},
		{name: "passed: an unresolved comment", passed: true, asks: 1, want: []string{domain.MergeBlockerUnresolvedComments},
			observe: func(o *ports.SCMObservation, r *ports.SCMReviewObservation) {
				failing(o)
				r.Threads = []ports.SCMReviewThreadObservation{{ID: "t1", Comments: []ports.SCMReviewCommentObservation{{ID: "c1"}}}}
			}},
		{name: "CI of another head", passed: true, observe: observed(failing, func(o *ports.SCMObservation) { o.CI.HeadSHA = strings.Repeat("b", 40) }),
			want: []string{domain.MergeBlockerCIFailing, domain.MergeBlockerHeadMismatch}},
		{name: "a partial check listing", passed: true, observe: observed(failing, func(o *ports.SCMObservation) { o.CI.Partial = true }),
			want: []string{domain.MergeBlockerCIFailing}},
		{name: "an unknown summary", passed: true, observe: observed(unknown), want: []string{domain.MergeBlockerCIUnknown}},
		{name: "passed: an unknown summary on an unstable PR", passed: true, observe: observed(unknown, unstable), asks: 1,
			want: []string{domain.MergeBlockerCIUnknown}},
		{name: "no pipeline", passed: true, observe: observed(func(o *ports.SCMObservation) { o.CI.Summary, o.CI.NoPipeline = string(domain.CIUnknown), true }),
			want: []string{domain.MergeBlockerCINoPipeline}},
		{name: "a merged PR", passed: true, observe: observed(failing, func(o *ports.SCMObservation) { o.PR.Merged = true }),
			want: []string{domain.MergeBlockerMerged, domain.MergeBlockerCIFailing}},
		{name: "a closed PR", passed: true, observe: observed(failing, func(o *ports.SCMObservation) { o.PR.Closed = true }),
			want: []string{domain.MergeBlockerClosed, domain.MergeBlockerCIFailing}},
		{name: noGate, gate: noGate, observe: observed(failing, unstable),
			want: []string{domain.MergeBlockerCIFailing, domain.MergeBlockerNotMergeable}},
		{name: plainGate, gate: plainGate, observe: observed(failing, unstable),
			want: []string{domain.MergeBlockerCIFailing, domain.MergeBlockerNotMergeable}},
		{name: "a passing summary on a mergeable PR", passed: true, observe: observed()},
		// GitLab's summary is the pipeline's, which passes when only jobs with
		// allow_failure failed; the failed job is still among the checks.
		{name: "GitLab: only an allow_failure job failed", passed: true, gitlab: true, observe: observed(func(o *ports.SCMObservation) {
			o.CI.Checks = []ports.SCMCheckObservation{{Name: "build", Status: "passed"}, {Name: "lint", Status: "failed"}}
		})},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			pr, scm := mergeableActionFixture()
			if c.gitlab {
				pr.URL, pr.Provider, pr.Host = "https://gitlab.example.com/acme/widgets/-/merge_requests/42", "gitlab", "gitlab.example.com"
				scm.observation.PR.URL = pr.URL
			}
			pr.TargetBranch, scm.observation.PR.TargetBranch = "main", "main"
			c.observe(&scm.observation, &scm.review)
			svc := NewActionService(ActionDeps{Store: &fakeActionStore{pr: pr, ok: true}, Reader: scm, Merger: scm})
			gate := &fakeLadoRequiredChecks{passed: c.passed, err: c.gateErr}
			switch c.gate {
			case requiredChecksGate:
				svc.SetMergeGate(gate)
			case plainGate:
				svc.SetMergeGate(&fakeLadoMergeGate{})
			}

			readiness, preflightErr := svc.LadoMergeReadiness(ctx, pr.URL, pr.Number, pr.HeadSHA)
			preflightAsks := len(gate.asks)
			_, mergeErr := svc.Merge(ctx, MergeRequest{PRID: "42", PRURL: pr.URL, ExpectedHeadSHA: pr.HeadSHA})
			if mergeAsks := len(gate.asks) - preflightAsks; preflightAsks != c.asks || mergeAsks != c.asks {
				t.Errorf("the preflight asked the gate %d times and the merge %d times, want %d each", preflightAsks, mergeAsks, c.asks)
			}
			for _, ask := range gate.asks {
				if want := pr.URL + "@" + pr.HeadSHA + "->main"; ask != want {
					t.Errorf("gate asked %q, want %q", ask, want)
				}
			}
			if c.gateErr != nil {
				if !errors.Is(preflightErr, c.gateErr) || !errors.Is(mergeErr, c.gateErr) || scm.mergeCalls != 0 {
					t.Fatalf("preflight = %v, merge = %v with %d merges; want the gate's error from both and no merge", preflightErr, mergeErr, scm.mergeCalls)
				}
				return
			}
			if preflightErr != nil {
				t.Fatalf("preflight = %v", preflightErr)
			}
			var refused []string
			var blocked *MergeBlockedError
			switch {
			case errors.As(mergeErr, &blocked):
				refused = blocked.Blockers
			case mergeErr != nil:
				t.Fatalf("merge = %v, want a merge or a MergeBlockedError", mergeErr)
			}
			if !slices.Equal(readiness.Blockers, c.want) || !slices.Equal(refused, c.want) {
				t.Errorf("preflight blockers = %v, merge blockers = %v; want both %v", readiness.Blockers, refused, c.want)
			}
			wantMerges := 0
			if len(c.want) == 0 {
				wantMerges = 1
			}
			if scm.mergeCalls != wantMerges {
				t.Errorf("%d merges, want %d", scm.mergeCalls, wantMerges)
			}
		})
	}
}

// #120: the gate is asked about the branch the PR merges into on the host and
// the checks the host reports, in the shape the SCM observer stores them. An
// admin merge skips AO's guard, so it does not ask.
func TestMergeRequiredChecksAsksAboutTheHostsBranchAndChecks(t *testing.T) {
	setup := func() (domain.PullRequest, *fakeSCMAction, *fakeLadoRequiredChecks, *ActionService) {
		pr, scm := mergeableActionFixture()
		pr.TargetBranch, scm.observation.PR.TargetBranch = "main", "release"
		scm.observation.CI.Summary = string(domain.CIFailing)
		scm.observation.CI.Checks = []ports.SCMCheckObservation{
			{Name: "build-test", Status: "passed", Conclusion: "success", URL: "https://ci.example.com/1", ProviderID: "1"},
			{Name: "live-feeds", Status: "failed", Conclusion: "failure", LogTail: "404"},
		}
		scm.observation.Mergeability = ports.SCMMergeabilityObservation{State: string(domain.MergeUnstable)}
		svc := NewActionService(ActionDeps{Store: &fakeActionStore{pr: pr, ok: true}, Reader: scm, Merger: scm})
		gate := &fakeLadoRequiredChecks{passed: true}
		svc.SetMergeGate(gate)
		return pr, scm, gate, svc
	}

	t.Run("the merge", func(t *testing.T) {
		pr, scm, gate, svc := setup()
		if _, err := svc.Merge(context.Background(), MergeRequest{PRID: "42", PRURL: pr.URL, ExpectedHeadSHA: strings.ToUpper(pr.HeadSHA)}); err != nil || scm.mergeCalls != 1 {
			t.Fatalf("merge = %v with %d merges, want one", err, scm.mergeCalls)
		}
		if want := []string{pr.URL + "@" + pr.HeadSHA + "->release"}; !slices.Equal(gate.asks, want) {
			t.Errorf("gate asked %v, want %v", gate.asks, want)
		}
		want := []domain.PullRequestCheck{{Name: "build-test", Status: domain.PRCheckPassed}, {Name: "live-feeds", Status: domain.PRCheckFailed}}
		if len(gate.checks) != 1 || !slices.Equal(gate.checks[0], want) {
			t.Errorf("gate was given the checks %+v, want %+v", gate.checks, want)
		}
	})

	t.Run("an admin merge", func(t *testing.T) {
		pr, scm, gate, svc := setup()
		gate.passed = false
		_, err := svc.Merge(context.Background(), MergeRequest{PRID: "42", PRURL: pr.URL, ExpectedHeadSHA: pr.HeadSHA, Admin: true})
		if err != nil || scm.mergeCalls != 1 || len(gate.asks) != 0 {
			t.Fatalf("admin merge = %v with %d merges after %d questions about the required checks, want one merge and none", err, scm.mergeCalls, len(gate.asks))
		}
	})
}
