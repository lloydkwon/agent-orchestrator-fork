package domain_test

import (
	"reflect"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

const verdictHead = "1111111111111111111111111111111111111111"

func verdictPR(n int) domain.LadoExecutionPR {
	return domain.LadoExecutionPR{URL: "https://github.com/acme/demo/pull/" + string(rune('0'+n)), Number: n, HeadSHA: verdictHead, TargetBranch: "main", Mergeability: domain.MergeMergeable}
}

func passed() domain.LadoExecutionVerification {
	return domain.LadoExecutionVerification{HeadSHA: verdictHead, Outcome: domain.LadoVerifyPass}
}

func approvedAs(merge domain.LadoMergeState) domain.LadoExecutionIntegration {
	return domain.LadoExecutionIntegration{HeadApproved: true, StatusState: domain.LadoIntegrationStatusPosted, MergeState: merge}
}

func onePR(verification domain.LadoExecutionVerification, integration domain.LadoExecutionIntegration) domain.LadoExecution {
	return domain.LadoExecution{PR: verdictPR(1), Verification: verification, Integration: integration}
}

func twoPRs(first, second domain.LadoExecutionTrackedPR) domain.LadoExecution {
	first.Repo, first.Position = "api", 0
	second.Repo, second.Position = "web", 1
	return domain.LadoExecution{
		PR: first.PR, PRRepos: []string{"api", "web"}, PRReposFirm: true,
		PRs: []domain.LadoExecutionTrackedPR{first, second},
	}
}

func trackedPR(n int, integration domain.LadoExecutionIntegration) domain.LadoExecutionTrackedPR {
	return domain.LadoExecutionTrackedPR{PR: verdictPR(n), Verification: passed(), Integration: integration}
}

func TestLadoMergeVerdictOfStates(t *testing.T) {
	unapproved := domain.LadoExecutionIntegration{}
	checksFailed := domain.LadoExecutionVerification{HeadSHA: verdictHead, Outcome: domain.LadoVerifyFail, Reason: domain.LadoCodeChecksFailed}
	baseOverlap := domain.LadoExecutionVerification{HeadSHA: verdictHead, Outcome: domain.LadoVerifyFail, Reason: domain.LadoCodeBaseOverlap, BaseOverlap: true}
	statusFailed := approvedAs(domain.LadoMergeQueued)
	statusFailed.StatusState = domain.LadoIntegrationStatusFailed
	merged, closed := verdictPR(1), verdictPR(1)
	merged.Merged, closed.Closed = true, true
	mergedTracked := trackedPR(1, domain.LadoExecutionIntegration{MergedHeadApproved: true, MergeState: domain.LadoMergeMerged})
	mergedTracked.PR.Merged = true

	integrating := func(ready bool, reason string) domain.LadoMergeVerdict {
		return domain.LadoMergeVerdict{Ready: ready, State: domain.LadoTaskIntegrating, Reason: reason}
	}
	for _, tc := range []struct {
		name      string
		exec      domain.LadoExecution
		dbPending bool
		want      domain.LadoMergeVerdict
	}{
		{"validating, checks failed", onePR(checksFailed, unapproved),
			false, domain.LadoMergeVerdict{State: domain.LadoTaskValidating, Reason: domain.LadoCodeChecksFailed}},
		{"validating, base overlap under an approved head", onePR(baseOverlap, approvedAs(domain.LadoMergeWaiting)),
			false, domain.LadoMergeVerdict{State: domain.LadoTaskValidating, Reason: domain.LadoCodeBaseOverlap}},
		{"validating, pr missing", domain.LadoExecution{
			PR: verdictPR(1), PRRepos: []string{"api", "web"}, PRReposFirm: true,
			PRs: []domain.LadoExecutionTrackedPR{{PR: verdictPR(1), Repo: "api", Verification: passed()}},
		}, false, domain.LadoMergeVerdict{State: domain.LadoTaskValidating, Reason: domain.LadoValidatingPRMissing}},
		{"integration pending", onePR(passed(), unapproved),
			false, domain.LadoMergeVerdict{Ready: true, State: domain.LadoTaskIntegrationPending}},
		{"integration pending, SQL left", onePR(passed(), unapproved),
			true, domain.LadoMergeVerdict{Ready: true, State: domain.LadoTaskIntegrationPending}},
		{"integrating, merge waiting", onePR(passed(), approvedAs(domain.LadoMergeWaiting)),
			false, integrating(true, domain.LadoIntegratingMergeWaiting)},
		{"integrating, merging", onePR(passed(), approvedAs(domain.LadoMergeQueued)),
			false, integrating(false, domain.LadoIntegratingMerging)},
		{"integrating, merge blocked", onePR(passed(), approvedAs(domain.LadoMergeBlocked)),
			false, integrating(false, domain.LadoIntegratingMergeBlocked)},
		{"integrating, merge failed", onePR(passed(), approvedAs(domain.LadoMergeFailed)),
			false, integrating(false, domain.LadoIntegratingMergeFailed)},
		{"integrating, status not posted", onePR(passed(), statusFailed),
			false, integrating(false, domain.LadoIntegratingStatusNotPosted)},
		{"integrating, db change with SQL left", onePR(passed(), approvedAs(domain.LadoMergeDBChange)),
			true, integrating(false, domain.LadoMergeDBChangePending)},
		{"integrating, db change with its SQL applied", onePR(passed(), approvedAs(domain.LadoMergeDBChange)),
			false, integrating(false, domain.LadoIntegratingMerging)},
		{"integrating, host merged and PR still open", onePR(passed(), approvedAs(domain.LadoMergeMerged)),
			false, integrating(false, domain.LadoIntegratingMerging)},
		{"integrating, approval without a merge record", onePR(passed(), approvedAs("")),
			false, integrating(true, "")},
		{"integrating, approval without a merge record, SQL left", onePR(passed(), approvedAs("")),
			true, integrating(false, domain.LadoMergeDBChangePending)},
		{"integrating, two PRs, one waiting and one blocked", twoPRs(trackedPR(1, approvedAs(domain.LadoMergeWaiting)), trackedPR(2, approvedAs(domain.LadoMergeBlocked))),
			false, integrating(false, domain.LadoIntegratingMergeBlocked)},
		{"integrating, two PRs, one merged and one waiting", twoPRs(mergedTracked, trackedPR(2, approvedAs(domain.LadoMergeWaiting))),
			false, integrating(true, domain.LadoIntegratingMergeWaiting)},
		{"running", domain.LadoExecution{},
			false, domain.LadoMergeVerdict{State: domain.LadoTaskRunning}},
		{"failed", domain.LadoExecution{SessionTerminated: true},
			false, domain.LadoMergeVerdict{State: domain.LadoTaskFailed, Reason: domain.LadoFailedEndedWithoutPR}},
		{"completed", domain.LadoExecution{PR: merged},
			false, domain.LadoMergeVerdict{State: domain.LadoTaskCompleted}},
		{"closed unmerged", domain.LadoExecution{PR: closed},
			false, domain.LadoMergeVerdict{State: domain.LadoTaskClosedUnmerged}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := domain.LadoMergeVerdictOf(tc.exec, tc.dbPending)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("LadoMergeVerdictOf = %+v, want %+v", got, tc.want)
			}
			if got.AwaitsPerson() != tc.want.Ready {
				t.Fatalf("AwaitsPerson = %v for %+v", got.AwaitsPerson(), got)
			}
		})
	}
}

func TestLadoMergeVerdictUnreadableAndHeldBehind(t *testing.T) {
	unreadable := domain.LadoMergeUnreadable()
	if want := (domain.LadoMergeVerdict{State: domain.LadoTaskValidating, Reason: domain.LadoMergeStateUnreadable}); !reflect.DeepEqual(unreadable, want) {
		t.Fatalf("LadoMergeUnreadable = %+v, want %+v", unreadable, want)
	}
	if (domain.LadoMergeVerdict{Ready: true, State: domain.LadoTaskRunning}).AwaitsPerson() {
		t.Fatal("AwaitsPerson = true outside the integration states")
	}

	ready := domain.LadoMergeVerdictOf(onePR(passed(), approvedAs(domain.LadoMergeWaiting)), false)
	earlier := "https://github.com/acme/demo/pull/9"
	held := ready.HeldBehind(domain.LadoMergeReason{Code: domain.LadoMergeReasonEarlierOverlap, TaskID: "lado-task-earlier", Issue: 41, PRURL: earlier, PRNumber: 9, Paths: []string{"a.go"}})
	want := domain.LadoMergeVerdict{
		State: domain.LadoTaskIntegrating, Reason: domain.LadoMergeReasonEarlierOverlap,
		Earlier: &domain.LadoMergeEarlier{Issue: 41, PRNumber: 9, PRURL: earlier},
	}
	if !reflect.DeepEqual(held, want) {
		t.Fatalf("HeldBehind = %+v (earlier %+v), want %+v", held, held.Earlier, want)
	}
	if held.AwaitsPerson() {
		t.Fatal("AwaitsPerson = true for a verdict held behind an earlier task")
	}
	if !ready.Ready || ready.Earlier != nil {
		t.Fatalf("HeldBehind changed its receiver: %+v", ready)
	}
}

func TestLadoMergeVerdictApprovedHeads(t *testing.T) {
	for _, merge := range append(domain.LadoMergeStates(), "") {
		heads := onePR(passed(), approvedAs(merge)).MergeApprovedHeads()
		if want := merge == domain.LadoMergeDBChange || merge == ""; (len(heads) == 1) != want {
			t.Fatalf("MergeApprovedHeads with merge state %q = %+v, want a head: %v", merge, heads, want)
		}
	}
	both := twoPRs(trackedPR(1, approvedAs(domain.LadoMergeWaiting)), trackedPR(2, approvedAs(domain.LadoMergeDBChange)))
	if heads := both.MergeApprovedHeads(); len(heads) != 1 || heads[0].Number != 2 {
		t.Fatalf("MergeApprovedHeads beside a waiting PR = %+v, want the db_change head", heads)
	}
	if heads := onePR(passed(), domain.LadoExecutionIntegration{}).MergeApprovedHeads(); len(heads) != 0 {
		t.Fatalf("MergeApprovedHeads of an unapproved head = %+v, want none", heads)
	}
	overlap := domain.LadoExecutionVerification{HeadSHA: verdictHead, Outcome: domain.LadoVerifyFail, Reason: domain.LadoCodeBaseOverlap, BaseOverlap: true}
	if heads := onePR(overlap, approvedAs(domain.LadoMergeDBChange)).MergeApprovedHeads(); len(heads) != 0 {
		t.Fatalf("MergeApprovedHeads of a Validating execution = %+v, want none", heads)
	}

	merged := verdictPR(1)
	merged.Merged = true
	if !onePR(passed(), domain.LadoExecutionIntegration{}).HasOpenPR() {
		t.Fatal("HasOpenPR = false for an execution with an open PR")
	}
	if (domain.LadoExecution{PR: merged}).HasOpenPR() || (domain.LadoExecution{}).HasOpenPR() {
		t.Fatal("HasOpenPR = true without an open PR")
	}
}
