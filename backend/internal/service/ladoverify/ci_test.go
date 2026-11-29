package ladoverify

// agent-orchestrator-fork#22: a head without CI checks passes required_checks
// as none_reported only in a repository that runs no CI.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

func ciRun(name, state, status string) domain.LadoCIRun {
	return domain.LadoCIRun{Name: name, State: state, Status: status}
}

func TestRequiredChecksOfAHeadWithoutChecksGoByCI(t *testing.T) {
	workflows := []string{".github/workflows/go.yml", ".github/workflows/gitleaks.yml"}
	startupFailure := ciRun("Go", domain.LadoCIRunFailed, "startup_failure")
	cases := []struct {
		name    string
		checks  []domain.PullRequestCheck
		ci      CIEvidence
		outcome domain.LadoVerifyOutcome
		code    string
	}{
		{"no CI at all", nil, CIEvidence{}, domain.LadoVerifyPass, domain.LadoCodeNoneReported},
		{"workflow files, nothing reported", nil, CIEvidence{Config: workflows}, domain.LadoVerifyConfirm, domain.LadoCodeCINotReported},
		{"only LADO's own status, workflow files", headCheckRows(domain.LadoIntegrationStatusContext, "passed"), CIEvidence{Config: workflows}, domain.LadoVerifyConfirm, domain.LadoCodeCINotReported},
		{".gitlab-ci.yml, nothing reported", nil, CIEvidence{Config: []string{gitlabCIFile}}, domain.LadoVerifyConfirm, domain.LadoCodeCINotReported},
		{"runs ended without checks, no files", nil, CIEvidence{Runs: []domain.LadoCIRun{ciRun("CodeQL", domain.LadoCIRunEnded, "success")}}, domain.LadoVerifyConfirm, domain.LadoCodeCINotReported},
		{"startup_failure", nil, CIEvidence{Config: workflows, Runs: []domain.LadoCIRun{startupFailure, ciRun("gitleaks", domain.LadoCIRunFailed, "startup_failure")}}, domain.LadoVerifyFail, domain.LadoCodeCINotStarted},
		{"startup_failure while another run runs", nil, CIEvidence{Config: workflows, Runs: []domain.LadoCIRun{startupFailure, ciRun("gitleaks", domain.LadoCIRunRunning, "queued")}}, domain.LadoVerifyFail, domain.LadoCodeCINotStarted},
		{"a GitLab pipeline failed without jobs", nil, CIEvidence{Config: []string{gitlabCIFile}, Runs: []domain.LadoCIRun{ciRun("pipeline 7", domain.LadoCIRunFailed, "failed")}}, domain.LadoVerifyFail, domain.LadoCodeCINotStarted},
		{"a run is queued", nil, CIEvidence{Config: workflows, Runs: []domain.LadoCIRun{ciRun("Go", domain.LadoCIRunRunning, "queued")}}, domain.LadoVerifyWait, domain.LadoCodeChecksPending},
		{"a cancelled run", nil, CIEvidence{Config: workflows, Runs: []domain.LadoCIRun{ciRun("Go", domain.LadoCIRunEnded, "cancelled")}}, domain.LadoVerifyConfirm, domain.LadoCodeCINotReported},
		// Evidence never changes a head with checks.
		{"checks passed", headCheckRows("build", "passed"), CIEvidence{Config: workflows, Runs: []domain.LadoCIRun{startupFailure}}, domain.LadoVerifyPass, ""},
		{"a check failed", headCheckRows("build", "failed"), CIEvidence{Config: workflows}, domain.LadoVerifyFail, domain.LadoCodeChecksFailed},
		{"a check runs", headCheckRows("build", "in_progress"), CIEvidence{Config: workflows}, domain.LadoVerifyWait, domain.LadoCodeChecksPending},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item, err := EvaluateRequiredChecksCI(nil, false, true, tc.checks, tc.ci)
			if err != nil {
				t.Fatal(err)
			}
			expectItemOutcome(t, item, domain.LadoVerifyRequiredChecks, tc.outcome, tc.code)
			details := requiredChecksDetailsOf(t, item)
			withoutChecks := NoChecksReported(false, tc.checks)
			if withoutChecks {
				if want := ciSorted(tc.ci.Config); !slices.Equal(details.CIConfig, want) {
					t.Errorf("details ciConfig = %q, want %q", details.CIConfig, want)
				}
				if len(details.CIRuns) != len(tc.ci.Runs) {
					t.Errorf("details ciRuns = %+v, want %d runs", details.CIRuns, len(tc.ci.Runs))
				}
			} else if details.CIConfig != nil || details.CIRuns != nil {
				t.Errorf("a head with checks lists CI evidence: %s", item.Details)
			}
		})
	}
}

func ciSorted(files []string) []string {
	if len(files) == 0 {
		return nil
	}
	sorted := slices.Clone(files)
	slices.Sort(sorted)
	return sorted
}

// The rules that name checks decide as before, whatever CI there is: the
// evidence is not read for them.
func TestNamedRequiredChecksIgnoreCIEvidence(t *testing.T) {
	ci := CIEvidence{Config: []string{".github/workflows/go.yml"}, Runs: []domain.LadoCIRun{ciRun("Go", domain.LadoCIRunFailed, "startup_failure")}}
	if NoChecksReported(true, nil) {
		t.Fatal("NoChecksReported with named checks")
	}
	item, err := EvaluateRequiredChecksCI([]string{"build"}, true, true, nil, ci)
	if err != nil {
		t.Fatal(err)
	}
	expectItemOutcome(t, item, domain.LadoVerifyRequiredChecks, domain.LadoVerifyWait, domain.LadoCodeChecksPending)
	if strings.Contains(string(item.Details), "ci") {
		t.Fatalf("details = %s, want no CI evidence", item.Details)
	}
}

// A record of a head without CI keeps the details, and so the hash, it had
// before LADO read CI evidence.
func TestNoneReportedKeepsItsDetails(t *testing.T) {
	for _, item := range []func() (domain.LadoVerifyItem, error){
		func() (domain.LadoVerifyItem, error) { return EvaluateRequiredChecks(nil, false, true, nil) },
		func() (domain.LadoVerifyItem, error) {
			return EvaluateRequiredChecksCI(nil, false, true, nil, CIEvidence{})
		},
	} {
		got, err := item()
		if err != nil {
			t.Fatal(err)
		}
		if want := `{"required":[],"rulesetRead":true,"checks":[]}`; string(got.Details) != want {
			t.Fatalf("details = %s, want %s", got.Details, want)
		}
	}
}

// The details list the evidence in one order, at most domain.LadoCIListMax
// of each, however the host and git listed it.
func TestCIEvidenceDetailsAreOrderedAndCapped(t *testing.T) {
	var config []string
	var runs []domain.LadoCIRun
	for i := 'l'; i >= 'a'; i-- {
		config = append(config, ".github/workflows/"+string(i)+".yml")
		runs = append(runs, ciRun(string(i), domain.LadoCIRunEnded, "success"))
	}
	item, err := EvaluateRequiredChecksCI(nil, false, true, nil, CIEvidence{Config: config, Runs: runs})
	if err != nil {
		t.Fatal(err)
	}
	details := requiredChecksDetailsOf(t, item)
	if len(details.CIConfig) != domain.LadoCIListMax || details.CIConfig[0] != ".github/workflows/a.yml" || !slices.IsSorted(details.CIConfig) {
		t.Errorf("ciConfig = %q", details.CIConfig)
	}
	if len(details.CIRuns) != domain.LadoCIListMax || details.CIRuns[0].Name != "a" {
		t.Errorf("ciRuns = %+v", details.CIRuns)
	}
	reversed := slices.Clone(runs)
	slices.Reverse(reversed)
	again, err := EvaluateRequiredChecksCI(nil, false, true, nil, CIEvidence{Config: config, Runs: reversed})
	if err != nil {
		t.Fatal(err)
	}
	if string(again.Details) != string(item.Details) {
		t.Fatalf("details depend on the read order:\n%s\n%s", item.Details, again.Details)
	}
}

// CIConfigFiles reads the files a host runs CI from, at the head and not in
// the work tree.
func TestCIConfigFilesReadTheHead(t *testing.T) {
	repo := newTestRepo(t, t0)
	ctx := context.Background()
	git := ExecGit{}
	bare := repo.git(t0, repo.dir, "rev-parse", "HEAD")
	for _, provider := range []domain.TrackerProvider{domain.TrackerProviderGitHub, domain.TrackerProviderGitLab} {
		if files, err := CIConfigFiles(ctx, git, repo.dir, bare, provider); err != nil || len(files) != 0 {
			t.Fatalf("%s files of a head without CI = %q, %v", provider, files, err)
		}
	}

	repo.write(repo.dir, ".github/workflows/go.yml", "on: pull_request\n")
	repo.write(repo.dir, ".github/workflows/gitleaks.YAML", "on: pull_request\n")
	repo.write(repo.dir, ".github/workflows/README.md", "docs\n")
	repo.write(repo.dir, ".github/workflows/reusable/build.yml", "on: workflow_call\n")
	repo.write(repo.dir, ".gitlab-ci.yml", "test:\n  script: [go test]\n")
	repo.write(repo.dir, "docs/.gitlab-ci.yml", "not the root\n")
	head := repo.commit(t0.Add(time.Minute), repo.dir, "test: CI 설정을 더한다")

	github, err := CIConfigFiles(ctx, git, repo.dir, head, domain.TrackerProviderGitHub)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".github/workflows/gitleaks.YAML", ".github/workflows/go.yml"}; !slices.Equal(ciSorted(github), want) {
		t.Errorf("GitHub files = %q, want %q", github, want)
	}
	gitlab, err := CIConfigFiles(ctx, git, repo.dir, head, domain.TrackerProviderGitLab)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(gitlab, []string{gitlabCIFile}) {
		t.Errorf("GitLab files = %q, want .gitlab-ci.yml", gitlab)
	}
	if other, err := CIConfigFiles(ctx, git, repo.dir, head, "gitea"); err != nil || other != nil {
		t.Errorf("another host's files = %q, %v", other, err)
	}
	// The earlier head still has none, whatever the work tree holds.
	if files, err := CIConfigFiles(ctx, git, repo.dir, bare, domain.TrackerProviderGitHub); err != nil || len(files) != 0 {
		t.Errorf("files of the earlier head = %q, %v", files, err)
	}
	if _, err := git.TreeFiles(ctx, repo.dir, "HEAD", githubWorkflowsDir); err == nil {
		t.Error("TreeFiles took a ref that is not a commit id")
	}
}

// The loop: a head without checks in a repository with workflow files needs
// confirming as ci_not_reported, and the task waits for the integration
// approval with it.
func TestLoopConfirmsAHeadWithoutCIResults(t *testing.T) {
	f := newVerifyFixture(t)
	exec := f.addExecution("1", verifyHead1)
	f.git.setTree(verifyHead1, ".github/workflows/go.yml", "src/login.go")

	f.tick()
	record := f.record(exec.SessionID, verifyHead1)
	item := verifyItemOf(t, record, domain.LadoVerifyRequiredChecks)
	expectItemOutcome(t, item, domain.LadoVerifyRequiredChecks, domain.LadoVerifyConfirm, domain.LadoCodeCINotReported)
	if details := requiredChecksDetailsOf(t, item); !slices.Equal(details.CIConfig, []string{".github/workflows/go.yml"}) {
		t.Errorf("ciConfig = %q", details.CIConfig)
	}
	if !slices.Contains(record.ConfirmCodes(), domain.LadoCodeCINotReported) {
		t.Errorf("ConfirmCodes = %v, want ci_not_reported acknowledged", record.ConfirmCodes())
	}
	if outcome, _ := record.Overall(); outcome != domain.LadoVerifyConfirm {
		t.Errorf("Overall = %s, want confirm", outcome)
	}

	// Once CI reports a check, the check decides.
	f.store.setCommitChecks(exec.PR.URL, verifyHead1, domain.PullRequestCheck{Name: "build-test", CommitHash: verifyHead1, Status: domain.PRCheckPassed})
	f.clock.advance(time.Minute)
	f.tick()
	item = verifyItemOf(t, f.record(exec.SessionID, verifyHead1), domain.LadoVerifyRequiredChecks)
	expectItemOutcome(t, item, domain.LadoVerifyRequiredChecks, domain.LadoVerifyPass, "")
	if strings.Contains(string(item.Details), `"ci`) {
		t.Errorf("details = %s, want no CI evidence once a check is recorded", item.Details)
	}
}

// The loop: CI runs of the head that ended with startup_failure fail the
// item as ci_not_started, and the task stays Validating with that reason.
func TestLoopFailsAHeadWhoseCIDidNotStart(t *testing.T) {
	f := newVerifyFixture(t)
	exec := f.addExecution("1", verifyHead1)
	f.git.setTree(verifyHead1, ".github/workflows/go.yml")
	f.host.setCIRuns(verifyHead1, ciRun("Go", domain.LadoCIRunFailed, "startup_failure"), ciRun("gitleaks", domain.LadoCIRunFailed, "startup_failure"))

	f.tick()
	record := f.record(exec.SessionID, verifyHead1)
	item := verifyItemOf(t, record, domain.LadoVerifyRequiredChecks)
	expectItemOutcome(t, item, domain.LadoVerifyRequiredChecks, domain.LadoVerifyFail, domain.LadoCodeCINotStarted)
	if outcome, reason := record.Overall(); outcome != domain.LadoVerifyFail || reason != domain.LadoCodeCINotStarted {
		t.Errorf("Overall = %s %q, want fail ci_not_started", outcome, reason)
	}
	if runs := requiredChecksDetailsOf(t, item).CIRuns; len(runs) != 2 || runs[0].Name != "Go" || runs[0].Status != "startup_failure" {
		t.Errorf("ciRuns = %+v", runs)
	}
	// CI failures reach the worker through AO's own nudges, not LADO's.
	if fixable(item) {
		t.Error("ci_not_started asks the worker for a fix")
	}

	// A rerun runs: the head waits for it.
	f.host.setCIRuns(verifyHead1, ciRun("Go", domain.LadoCIRunRunning, "in_progress"), ciRun("gitleaks", domain.LadoCIRunEnded, "success"))
	f.clock.advance(ciRunsTTL)
	f.tick()
	item = verifyItemOf(t, f.record(exec.SessionID, verifyHead1), domain.LadoVerifyRequiredChecks)
	expectItemOutcome(t, item, domain.LadoVerifyRequiredChecks, domain.LadoVerifyWait, domain.LadoCodeChecksPending)
}

// The same rule holds on GitLab, with .gitlab-ci.yml and pipelines.
func TestLoopReadsGitLabPipelines(t *testing.T) {
	f := newVerifyFixture(t)
	exec := f.addExecution("1", verifyHead1)
	f.reads.updateTask(exec.TaskID, func(task *domain.LadoTask) { task.Repo = labRepo })
	f.host.setGitLab(gitlabGuarded())
	// A GitHub workflow folder means nothing on GitLab.
	f.git.setTree(verifyHead1, ".github/workflows/go.yml")
	f.tick()
	expectItemOutcome(t, verifyItemOf(t, f.record(exec.SessionID, verifyHead1), domain.LadoVerifyRequiredChecks),
		domain.LadoVerifyRequiredChecks, domain.LadoVerifyPass, domain.LadoCodeNoneReported)

	f.git.setTree(verifyHead2, gitlabCIFile)
	f.store.update(exec.SessionID, func(e *domain.LadoExecution) { e.PR.HeadSHA = verifyHead2 })
	f.git.setHead(f.reads.worktree(exec.SessionID), verifyHead2)
	f.tick()
	expectItemOutcome(t, verifyItemOf(t, f.record(exec.SessionID, verifyHead2), domain.LadoVerifyRequiredChecks),
		domain.LadoVerifyRequiredChecks, domain.LadoVerifyConfirm, domain.LadoCodeCINotReported)

	f.host.setCIRuns(verifyHead2, ciRun("pipeline 9", domain.LadoCIRunFailed, "failed"))
	f.clock.advance(ciRunsTTL)
	f.tick()
	expectItemOutcome(t, verifyItemOf(t, f.record(exec.SessionID, verifyHead2), domain.LadoVerifyRequiredChecks),
		domain.LadoVerifyRequiredChecks, domain.LadoVerifyFail, domain.LadoCodeCINotStarted)
}

// LADO asks the host for a head's CI runs once per ciRunsTTL, only for a
// head without checks, and keeps the last good read when one fails.
func TestHeadCIRunsAreKeptAndReadOnlyWhenNeeded(t *testing.T) {
	f := newVerifyFixture(t)
	exec := f.addExecution("1", verifyHead1)
	f.git.setTree(verifyHead1, ".github/workflows/go.yml")
	f.host.setCIRuns(verifyHead1, ciRun("Go", domain.LadoCIRunFailed, "startup_failure"))

	f.tick()
	f.clock.advance(ciRunsTTL / 2)
	f.tick()
	if n := f.host.ciReadCount(); n != 1 {
		t.Fatalf("CI runs read %d times within the TTL, want 1", n)
	}

	// A failed read keeps the runs of the last good one.
	f.host.setCIErr(&ports.LadoHTTPError{Status: 502, Message: "bad gateway"})
	f.clock.advance(ciRunsTTL)
	f.tick()
	if n := f.host.ciReadCount(); n != 2 {
		t.Fatalf("CI runs read %d times after the TTL, want 2", n)
	}
	expectItemOutcome(t, verifyItemOf(t, f.record(exec.SessionID, verifyHead1), domain.LadoVerifyRequiredChecks),
		domain.LadoVerifyRequiredChecks, domain.LadoVerifyFail, domain.LadoCodeCINotStarted)

	// The last good read stands no longer than ciRunsKeep: then the files
	// decide again.
	f.clock.advance(ciRunsKeep)
	f.tick()
	expectItemOutcome(t, verifyItemOf(t, f.record(exec.SessionID, verifyHead1), domain.LadoVerifyRequiredChecks),
		domain.LadoVerifyRequiredChecks, domain.LadoVerifyConfirm, domain.LadoCodeCINotReported)

	// A head with checks needs no read.
	f.store.setCommitChecks(exec.PR.URL, verifyHead1, domain.PullRequestCheck{Name: "build-test", CommitHash: verifyHead1, Status: domain.PRCheckPassed})
	reads := f.host.ciReadCount()
	f.clock.advance(ciRunsTTL)
	f.tick()
	if n := f.host.ciReadCount(); n != reads {
		t.Fatalf("CI runs read %d times for a head with checks, want still %d", n, reads)
	}
}

// Without any good read, a host that cannot tell leaves the files to decide:
// workflow files need confirming, and none pass as before.
func TestUnreadCIRunsFallBackToTheFiles(t *testing.T) {
	for _, err := range []error{ports.ErrLadoUnsupported, errors.New("dial tcp: i/o timeout")} {
		f := newVerifyFixture(t)
		f.host.setCIErr(err)
		exec := f.addExecution("1", verifyHead1)
		f.tick()
		expectItemOutcome(t, verifyItemOf(t, f.record(exec.SessionID, verifyHead1), domain.LadoVerifyRequiredChecks),
			domain.LadoVerifyRequiredChecks, domain.LadoVerifyPass, domain.LadoCodeNoneReported)

		f.git.setTree(verifyHead1, ".github/workflows/go.yml")
		f.clock.advance(ciRunsTTL)
		f.tick()
		expectItemOutcome(t, verifyItemOf(t, f.record(exec.SessionID, verifyHead1), domain.LadoVerifyRequiredChecks),
			domain.LadoVerifyRequiredChecks, domain.LadoVerifyConfirm, domain.LadoCodeCINotReported)
	}
}

// A head the repository lacks cannot show its CI files: the item waits as
// head_unavailable rather than pass.
func TestCIEvidenceOfAMissingHeadWaits(t *testing.T) {
	f := newVerifyFixture(t)
	exec := f.addExecution("1", verifyHead1)
	f.git.mu.Lock()
	f.git.missing = map[string]bool{verifyHead1: true}
	f.git.mu.Unlock()
	f.tick()
	expectItemOutcome(t, verifyItemOf(t, f.record(exec.SessionID, verifyHead1), domain.LadoVerifyRequiredChecks),
		domain.LadoVerifyRequiredChecks, domain.LadoVerifyWait, domain.LadoCodeHeadUnavailable)
}
