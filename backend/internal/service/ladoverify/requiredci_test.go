package ladoverify

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// mergeChecksRules are base branch rules that require build and Test, and
// lado/integration, which LADO posts itself.
func mergeChecksRules() ports.LadoBranchRules {
	return protectionRules(protectionAllTypes, "build", domain.LadoIntegrationStatusContext, "Test")
}

// approvedGitHubPR adds an execution at head whose integration into main is
// approved, and returns its PR as AO's merge hands it to the gate.
func approvedGitHubPR(f *verifyFixture, key, head string) domain.PullRequest {
	f.t.Helper()
	exec := f.addExecution(key, head)
	f.store.addApproval(domain.LadoIntegrationApproval{ID: "approval-" + key, ExecutionSessionID: exec.SessionID, PRURL: exec.PR.URL, HeadSHA: head, TargetBranch: "main"})
	return domain.PullRequest{URL: exec.PR.URL, SessionID: exec.SessionID, Number: exec.PR.Number, HeadSHA: head, TargetBranch: "main", Provider: "github"}
}

// gateLogLines decodes what a JSON log handler wrote, one record a line.
func gateLogLines(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		lines = append(lines, record)
	}
	return lines
}

// #120: for a GitHub head LADO approved, the gate says whether every check
// the base branch's rules require passed among the checks the host reports
// now. Checks the rules do not require, and lado/integration, do not count;
// a required name needs checks, and all of them must pass.
func TestMergeRequiredChecksPassed(t *testing.T) {
	var logs bytes.Buffer
	f := newVerifyFixture(t, func(deps *Deps) { deps.Log = slog.New(slog.NewJSONHandler(&logs, nil)) })
	f.host.setRules(mergeChecksRules(), nil)
	pr := approvedGitHubPR(f, "1", verifyHead1)

	cases := []struct {
		name   string
		checks []domain.PullRequestCheck
		want   bool
	}{
		{"required passed, checks that are not required failed", headCheckRows("build", "passed", "Test", "passed", "npm audit", "failed", "live-feeds", "failed"), true},
		{"required passed, a check that is not required was cancelled", headCheckRows("build", "passed", "Test", "passed", "docs", "cancelled"), true},
		{"required passed, a check that is not required still runs", headCheckRows("build", "passed", "test", "skipped", "slow", "in_progress"), true},
		{"required passed, a check that is not required is queued", headCheckRows("BUILD", "passed", "Test", "passed", "slow", "queued"), true},
		{"only the required checks, all passed", headCheckRows("build", "passed", "Test", "passed"), true},
		{"two checks of a required name both passed", headCheckRows("build", "passed", "build", "passed", "Test", "passed", "lint", "failed"), true},
		{"lado/integration failed", headCheckRows("build", "passed", "Test", "passed", "lado/integration", "failed"), true},
		{"lado/integration is pending", headCheckRows("build", "passed", "Test", "passed", "LADO/Integration", "queued"), true},
		{"a required check failed", headCheckRows("build", "failed", "Test", "passed", "lint", "passed"), false},
		{"a required check was cancelled", headCheckRows("build", "passed", "Test", "cancelled"), false},
		{"a required check still runs", headCheckRows("build", "in_progress", "Test", "passed", "lint", "failed"), false},
		{"a required check is queued", headCheckRows("build", "passed", "Test", "queued"), false},
		{"a required check is unknown", headCheckRows("build", "passed", "Test", "unknown"), false},
		{"a required name has no check", headCheckRows("build", "passed", "lint", "failed"), false},
		{"no check at all", nil, false},
		{"one of two checks of a required name was cancelled", headCheckRows("build", "passed", "build", "cancelled", "Test", "passed"), false},
		{"one of two checks of a required name failed, names without case", headCheckRows("Build", "failed", "build", "passed", "Test", "passed"), false},
		{"one of two checks of a required name still runs", headCheckRows("build", "passed", "Test", "passed", "Test", "in_progress"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := f.svc.RequiredChecksPassed(f.ctx, pr, verifyHead1, tc.checks)
			if err != nil || got != tc.want {
				t.Fatalf("RequiredChecksPassed = %v, %v; want %v", got, err, tc.want)
			}
		})
	}

	// The head in capitals, and a PR claimed into another session that the
	// approval still names, are the approved head.
	passing := headCheckRows("build", "passed", "Test", "passed", "lint", "failed")
	if got, err := f.svc.RequiredChecksPassed(f.ctx, pr, strings.ToUpper(verifyHead1), passing); err != nil || !got {
		t.Errorf("the head in capitals = %v, %v", got, err)
	}
	claimed := pr
	claimed.SessionID = "outside-1"
	if got, err := f.svc.RequiredChecksPassed(f.ctx, claimed, verifyHead1, passing); err != nil || !got {
		t.Errorf("a PR claimed into another session = %v, %v", got, err)
	}

	// The rules were read once, of the branch the head was approved into:
	// the other answers came from the cache the verification reads.
	if reads := f.host.branchReads(); !reflect.DeepEqual(reads, []string{"acme/demo@main"}) {
		t.Errorf("rule reads = %q, want one of acme/demo@main", reads)
	}

	// Each yes past a check that is not required names the checks; a yes
	// without one, and a no, log nothing.
	var named [][2][]any
	for _, line := range gateLogLines(t, &logs) {
		if line["level"] != "INFO" {
			t.Errorf("unexpected log %v", line)
			continue
		}
		failed, _ := line["failed"].([]any)
		running, _ := line["running"].([]any)
		named = append(named, [2][]any{failed, running})
	}
	want := [][2][]any{
		{{"live-feeds", "npm audit"}, nil},
		{{"docs"}, nil},
		{nil, {"slow"}},
		{nil, {"slow"}},
		{{"lint"}, nil},
		{{"lint"}, nil},
		{{"lint"}, nil},
	}
	if !reflect.DeepEqual(named, want) {
		t.Errorf("logged checks = %v, want %v", named, want)
	}
}

// #120: the answer is yes only for a GitHub PR of LADO with an approval of
// that head, into the branch it merges into now, that is not revoked. For
// any other PR the gate says no before it reads any rules.
func TestMergeRequiredChecksNeedAnApprovedGitHubHead(t *testing.T) {
	f := newVerifyFixture(t)
	f.host.setRules(mergeChecksRules(), nil)
	passing := headCheckRows("build", "passed", "Test", "passed", "lint", "failed")
	exec := f.addExecution("1", verifyHead1)
	pr := domain.PullRequest{URL: exec.PR.URL, SessionID: exec.SessionID, Number: 1, HeadSHA: verifyHead1, TargetBranch: "main", Provider: "github"}
	refused := func(what string, pr domain.PullRequest, head string) {
		t.Helper()
		got, err := f.svc.RequiredChecksPassed(f.ctx, pr, head, passing)
		if err != nil || got {
			t.Errorf("%s: RequiredChecksPassed = %v, %v; want false", what, got, err)
		}
	}

	refused("no approval", pr, verifyHead1)
	f.store.addApproval(domain.LadoIntegrationApproval{ID: "approval-head2", ExecutionSessionID: exec.SessionID, PRURL: exec.PR.URL, HeadSHA: verifyHead2, TargetBranch: "main"})
	refused("an approval of another head", pr, verifyHead1)

	revokedExec := f.addExecution("2", verifyHead2)
	revokedPR := domain.PullRequest{URL: revokedExec.PR.URL, SessionID: revokedExec.SessionID, Number: 2, HeadSHA: verifyHead2, TargetBranch: "main", Provider: "github"}
	f.store.addApproval(domain.LadoIntegrationApproval{ID: "approval-revoked", ExecutionSessionID: revokedExec.SessionID, PRURL: revokedExec.PR.URL, HeadSHA: verifyHead2, TargetBranch: "main", RevokedAt: t0, RevokedReason: domain.LadoCodeBaseOverlap})
	refused("a revoked approval", revokedPR, verifyHead2)

	f.store.addApproval(domain.LadoIntegrationApproval{ID: "approval-head1", ExecutionSessionID: exec.SessionID, PRURL: exec.PR.URL, HeadSHA: verifyHead1, TargetBranch: "main"})
	release := pr
	release.TargetBranch = "release"
	refused("an approval into another branch", release, verifyHead1)
	refused("another head than the approved one", pr, verifyHead3)
	// A call without a head rides no approval, not even one stored without
	// a head.
	f.store.addApproval(domain.LadoIntegrationApproval{ID: "approval-headless", ExecutionSessionID: exec.SessionID, PRURL: exec.PR.URL, TargetBranch: "main"})
	refused("no head", pr, " ")
	gitlab := pr
	gitlab.Provider = "gitlab"
	refused("a GitLab PR", gitlab, verifyHead1)
	unknown := pr
	unknown.Provider = ""
	refused("a PR without a provider", unknown, verifyHead1)
	other := pr
	other.URL, other.SessionID = "https://github.com/acme/demo/pull/9", "outside-1"
	refused("a PR LADO does not track", other, verifyHead1)

	if reads := f.host.branchReads(); len(reads) != 0 {
		t.Fatalf("rule reads = %q, want none for a PR without an approved GitHub head", reads)
	}

	// The same checks pass for the approved head into its branch.
	if got, err := f.svc.RequiredChecksPassed(f.ctx, pr, verifyHead1, passing); err != nil || !got {
		t.Fatalf("the approved head = %v, %v; want true", got, err)
	}
	if reads := f.host.branchReads(); !reflect.DeepEqual(reads, []string{"acme/demo@main"}) {
		t.Errorf("rule reads = %q, want one of acme/demo@main", reads)
	}
}

// #120: rules that name no required check answer no, since the summary AO's
// merge reads already counts every check. Rules LADO cannot read answer no
// without an error, whatever the last read that worked said; a failed read
// in the cache is read again, so the gate judges once the host answers.
func TestMergeRequiredChecksRulesUnnamedOrUnread(t *testing.T) {
	passing := headCheckRows("build", "passed", "Test", "passed", "lint", "failed")

	t.Run("the rules name no check", func(t *testing.T) {
		f := newVerifyFixture(t)
		f.host.setRules(protectionRules(protectionAllTypes, domain.LadoIntegrationStatusContext), nil)
		pr := approvedGitHubPR(f, "1", verifyHead1)
		for _, checks := range [][]domain.PullRequestCheck{passing, headCheckRows("build", "passed"), nil} {
			if got, err := f.svc.RequiredChecksPassed(f.ctx, pr, verifyHead1, checks); err != nil || got {
				t.Errorf("RequiredChecksPassed(%v) = %v, %v; want false", checks, got, err)
			}
		}
		if reads := f.host.branchReads(); len(reads) != 1 {
			t.Errorf("rule reads = %q, want one", reads)
		}
	})

	t.Run("the rules cannot be read", func(t *testing.T) {
		var logs bytes.Buffer
		f := newVerifyFixture(t, func(deps *Deps) { deps.Log = slog.New(slog.NewJSONHandler(&logs, nil)) })
		pr := approvedGitHubPR(f, "1", verifyHead1)
		ask := func(what string, want bool, wantReads int) {
			t.Helper()
			got, err := f.svc.RequiredChecksPassed(f.ctx, pr, verifyHead1, passing)
			if err != nil || got != want {
				t.Fatalf("%s: RequiredChecksPassed = %v, %v; want %v", what, got, err, want)
			}
			if reads := f.host.branchReads(); len(reads) != wantReads {
				t.Fatalf("%s: rule reads = %d, want %d", what, len(reads), wantReads)
			}
		}

		// The first read works and is cached.
		f.host.setRules(mergeChecksRules(), nil)
		ask("rules read", true, 1)
		ask("rules from the cache", true, 1)

		// Past the cache's age the host fails: the gate reads once more and
		// says no, although the last rules it read would let the head pass.
		unread := &ports.LadoHTTPError{Status: 500, Message: "Server Error"}
		f.host.setRules(ports.LadoBranchRules{}, unread)
		f.clock.advance(protectionTTL + time.Minute)
		ask("the host fails", false, 3)
		// The failed read is cached: each ask reads once more.
		ask("the failure is cached", false, 4)
		warned := 0
		for _, line := range gateLogLines(t, &logs) {
			if line["level"] == "WARN" && line["branch"] == "main" && line["pr"] == pr.URL {
				warned++
			}
		}
		if warned != 2 {
			t.Errorf("warnings of unread rules = %d, want one for each ask\n%s", warned, logs.String())
		}

		// The host answers again: the cached failure is read past, and the
		// good read is cached.
		f.host.setRules(mergeChecksRules(), nil)
		ask("the host answers again", true, 5)
		ask("the good read is cached", true, 5)
	})
}

// #120: a read of LADO's own records that fails refuses the merge with the
// gate's failure, as the merge gate does, and reads no rules.
func TestMergeRequiredChecksReadsThatFail(t *testing.T) {
	passing := headCheckRows("build", "passed", "Test", "passed", "lint", "failed")
	failed := func(t *testing.T, got bool, err error) {
		t.Helper()
		if got {
			t.Error("a failed read let the checks pass")
		}
		if e := requireAPIError(t, err, apierr.KindInternal, "LADO_MERGE_GATE_FAILED"); strings.Contains(e.Message, "database") {
			t.Errorf("the refusal tells the read error: %q", e.Message)
		}
	}

	// The reads that say whether the PR is LADO's and approved.
	f := newVerifyFixture(t)
	f.host.setRules(mergeChecksRules(), nil)
	pr := approvedGitHubPR(f, "1", verifyHead1)
	for _, fail := range []string{"execution", "naming", "approval"} {
		svc := New(Deps{Store: failingGateStore{verifyStore: f.store, fail: fail}, Sessions: f.reads, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
		got, err := svc.RequiredChecksPassed(context.Background(), pr, verifyHead1, passing)
		failed(t, got, err)
	}

	// The reads that find the approved head's repository and branch.
	t.Run("the project's settings", func(t *testing.T) {
		f := newVerifyFixture(t, func(deps *Deps) {
			deps.Store = failingGateStore{verifyStore: deps.Store.(*verifyStore), fail: "settings"}
		})
		f.host.setRules(mergeChecksRules(), nil)
		got, err := f.svc.RequiredChecksPassed(f.ctx, approvedGitHubPR(f, "1", verifyHead1), verifyHead1, passing)
		failed(t, got, err)
		if reads := f.host.branchReads(); len(reads) != 0 {
			t.Errorf("rule reads = %q, want none", reads)
		}
	})
	t.Run("the task", func(t *testing.T) {
		f := newVerifyFixture(t)
		f.host.setRules(mergeChecksRules(), nil)
		pr := approvedGitHubPR(f, "1", verifyHead1)
		f.reads.deleteTask("task-1")
		got, err := f.svc.RequiredChecksPassed(f.ctx, pr, verifyHead1, passing)
		failed(t, got, err)
		if reads := f.host.branchReads(); len(reads) != 0 {
			t.Errorf("rule reads = %q, want none", reads)
		}
	})
}

// #120 leaves the verification of a GitLab head as it was, and this pins it:
// GitLab's rules name no check, so the required_checks item counts every job
// of the head. One failed job fails it as checks_failed, a job GitLab lets
// fail (allow_failure) too: the stored checks do not say which job that is.
// AO's merge reads such a merge request as passing, so the two disagree
// only in the direction that stops the head before its approval.
func TestMergeRequiredChecksVerificationCountsEveryGitLabJob(t *testing.T) {
	required, named := RequiredContexts(ports.LadoBranchRules{GitLab: &ports.LadoGitLabProtection{Protected: true}})
	if named || len(required) != 0 {
		t.Fatalf("RequiredContexts of GitLab rules = %q, %v; want none", required, named)
	}
	cases := []struct {
		name    string
		checks  []domain.PullRequestCheck
		outcome domain.LadoVerifyOutcome
		code    string
	}{
		{"every job passed", headCheckRows("build", "passed", "test", "passed"), domain.LadoVerifyPass, ""},
		{"only a job that may fail failed", headCheckRows("build", "passed", "test", "passed", "audit (allow_failure)", "failed"), domain.LadoVerifyFail, domain.LadoCodeChecksFailed},
		{"a job that must pass failed", headCheckRows("build", "failed", "test", "passed"), domain.LadoVerifyFail, domain.LadoCodeChecksFailed},
		{"a job still runs", headCheckRows("build", "passed", "test", "in_progress"), domain.LadoVerifyWait, domain.LadoCodeChecksPending},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item, err := EvaluateRequiredChecksCI(required, named, true, tc.checks, CIEvidence{})
			if err != nil {
				t.Fatal(err)
			}
			expectItemOutcome(t, item, domain.LadoVerifyRequiredChecks, tc.outcome, tc.code)
			// Every job counts, so none reads as a check that is not required.
			if failed, running := requiredChecksDetailsOf(t, item).OptionalChecks(); len(failed)+len(running) != 0 {
				t.Errorf("optional checks = %q, %q; want none", failed, running)
			}
		})
	}
}
