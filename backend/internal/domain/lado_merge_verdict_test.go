package domain_test

import (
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

func TestLadoMergeVerdictOfStates(t *testing.T) {
	approved := domain.LadoExecutionIntegration{HeadApproved: true, StatusState: domain.LadoIntegrationStatusPosted}
	for _, tc := range []struct {
		name      string
		exec      domain.LadoExecution
		dbPending bool
		want      domain.LadoMergeVerdict
	}{
		{"integration pending", domain.LadoExecution{PR: verdictPR(1), Verification: passed()},
			false, domain.LadoMergeVerdict{Ready: true, State: domain.LadoTaskIntegrationPending}},
		{"integration pending with SQL left", domain.LadoExecution{PR: verdictPR(1), Verification: passed()},
			true, domain.LadoMergeVerdict{Ready: true, State: domain.LadoTaskIntegrationPending}},
		{"integrating", domain.LadoExecution{PR: verdictPR(1), Verification: passed(), Integration: approved},
			false, domain.LadoMergeVerdict{Ready: true, State: domain.LadoTaskIntegrating}},
		{"integrating with a pending status", domain.LadoExecution{PR: verdictPR(1), Verification: passed(), Integration: domain.LadoExecutionIntegration{HeadApproved: true, StatusState: domain.LadoIntegrationStatusPending}},
			false, domain.LadoMergeVerdict{Ready: true, State: domain.LadoTaskIntegrating}},
		{"integrating with SQL left", domain.LadoExecution{PR: verdictPR(1), Verification: passed(), Integration: approved},
			true, domain.LadoMergeVerdict{State: domain.LadoTaskIntegrating, Reason: domain.LadoMergeDBChangePending}},
		{"status not posted", domain.LadoExecution{PR: verdictPR(1), Verification: passed(), Integration: domain.LadoExecutionIntegration{HeadApproved: true, StatusState: domain.LadoIntegrationStatusFailed}},
			false, domain.LadoMergeVerdict{State: domain.LadoTaskIntegrating, Reason: domain.LadoIntegratingStatusNotPosted}},
		{"base overlap", domain.LadoExecution{PR: verdictPR(1), Verification: domain.LadoExecutionVerification{HeadSHA: verdictHead, Outcome: domain.LadoVerifyFail, Reason: domain.LadoCodeBaseOverlap, BaseOverlap: true}, Integration: approved},
			false, domain.LadoMergeVerdict{State: domain.LadoTaskValidating, Reason: domain.LadoCodeBaseOverlap}},
		{"checks pending", domain.LadoExecution{PR: verdictPR(1), Verification: domain.LadoExecutionVerification{HeadSHA: verdictHead, Outcome: domain.LadoVerifyWait, Reason: domain.LadoCodeChecksPending}},
			false, domain.LadoMergeVerdict{State: domain.LadoTaskValidating, Reason: domain.LadoCodeChecksPending}},
		{"verifying", domain.LadoExecution{PR: verdictPR(1)},
			false, domain.LadoMergeVerdict{State: domain.LadoTaskValidating, Reason: domain.LadoValidatingVerifying}},
		{"merge conflict", domain.LadoExecution{PR: func() domain.LadoExecutionPR {
			pr := verdictPR(1)
			pr.Mergeability = domain.MergeConflicting
			return pr
		}(), Verification: passed()},
			false, domain.LadoMergeVerdict{State: domain.LadoTaskValidating, Reason: domain.LadoValidatingMergeConflict}},
		{"resolving", domain.LadoExecution{PR: verdictPR(1), Verification: passed(), Resolve: domain.LadoExecutionResolve{State: domain.LadoResolveResolving}},
			false, domain.LadoMergeVerdict{State: domain.LadoTaskValidating, Reason: domain.LadoValidatingResolving}},
		{"pr missing", domain.LadoExecution{
			PR: verdictPR(1), PRRepos: []string{"api", "web"}, PRReposFirm: true,
			PRs: []domain.LadoExecutionTrackedPR{{PR: verdictPR(1), Repo: "api", Verification: passed()}},
		}, false, domain.LadoMergeVerdict{State: domain.LadoTaskValidating, Reason: domain.LadoValidatingPRMissing}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.exec.HasOpenPR() {
				t.Fatal("HasOpenPR = false for an execution with an open PR")
			}
			if got := domain.LadoMergeVerdictOf(tc.exec, tc.dbPending); got != tc.want {
				t.Fatalf("LadoMergeVerdictOf = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestLadoMergeVerdictNeedsEveryOpenPR(t *testing.T) {
	two := func(second domain.LadoExecutionVerification) domain.LadoExecution {
		return domain.LadoExecution{
			PR: verdictPR(1), PRRepos: []string{"api", "web"}, PRReposFirm: true,
			PRs: []domain.LadoExecutionTrackedPR{
				{PR: verdictPR(1), Repo: "api", Position: 0, Verification: passed()},
				{PR: verdictPR(2), Repo: "web", Position: 1, Verification: second},
			},
		}
	}
	if got := domain.LadoMergeVerdictOf(two(passed()), false); !got.Ready || got.State != domain.LadoTaskIntegrationPending {
		t.Fatalf("both PRs passed: %+v, want ready", got)
	}
	overlap := domain.LadoExecutionVerification{HeadSHA: verdictHead, Outcome: domain.LadoVerifyFail, Reason: domain.LadoCodeBaseOverlap, BaseOverlap: true}
	want := domain.LadoMergeVerdict{State: domain.LadoTaskValidating, Reason: domain.LadoCodeBaseOverlap}
	if got := domain.LadoMergeVerdictOf(two(overlap), false); got != want {
		t.Fatalf("one PR overlaps the base: %+v, want %+v", got, want)
	}
}

func TestLadoMergeApprovedHeads(t *testing.T) {
	approved := domain.LadoExecutionIntegration{HeadApproved: true, StatusState: domain.LadoIntegrationStatusPending}
	exec := domain.LadoExecution{PR: verdictPR(1), Verification: passed(), Integration: approved}
	if heads := exec.MergeApprovedHeads(); len(heads) != 1 || heads[0].HeadSHA != verdictHead {
		t.Fatalf("MergeApprovedHeads = %+v, want the approved head", heads)
	}
	pending := domain.LadoExecution{PR: verdictPR(1), Verification: passed()}
	if heads := pending.MergeApprovedHeads(); len(heads) != 0 {
		t.Fatalf("MergeApprovedHeads of an unapproved head = %+v, want none", heads)
	}
	merged := verdictPR(1)
	merged.Merged = true
	if (domain.LadoExecution{PR: merged}).HasOpenPR() || (domain.LadoExecution{}).HasOpenPR() {
		t.Fatal("HasOpenPR = true without an open PR")
	}
}
