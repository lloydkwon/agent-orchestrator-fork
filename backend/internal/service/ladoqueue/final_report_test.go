package ladoqueue

import (
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// Each LADO worker task ends with its own final-report rule (#80): upstream's
// "Background Work and Monitoring" section (upstream PR 9334) reports to the
// human when no orchestrator is attached and lets a worker end its turn to
// wait for CI, while LADO reads `ao report --done` either way, a passing CI
// sends no message, and part, merge and resolve workers have no CI to wait for.
func TestWorkerPromptsEndWithTheirTasksFinalReport(t *testing.T) {
	task := domain.LadoTask{ID: "task-1", IssueRef: "github:acme/app#12", Issue: domain.LadoObservedIssue{Title: "Watch workers"}, Repo: domain.TrackerRepo{Provider: domain.TrackerProviderGitHub, Native: "acme/app"}}
	in := mrRunInput(mrPlanText)
	part := domain.LadoTaskPart{PartID: "store", Title: "Store", Steps: []int{1}, AffectedPaths: []string{"backend/**"}, Branch: "b/store", MergeTipSHA: "abc"}
	run := domain.LadoPartRun{Branch: "b/root", HeadSHA: "def", BaseBranch: "main"}
	c := domain.LadoResolveCandidate{PRSourceBranch: "feature"}
	c.Execution.PR.URL = "https://github.com/acme/app/pull/3"
	c.Execution.PR.Mergeability = domain.MergeConflicting
	repo := resolveRepo{task: task, remote: "origin", baseBranch: "main"}

	withPR := []string{
		"Your final report is `ao report --done`, whether or not an orchestrator is attached to this project: LADO reads it.",
		"Send it once every pull request is open and the evidence file is written.",
		"do not end a turn to wait for CI without one: a passing CI sends you no message.",
		"fix, push, write the evidence again and report done again.",
		"After your final report, stop the monitors and background tasks you started for this task",
	}
	withoutPR := []string{
		"This work has no pull request and no CI of its own: do not wait for CI, and report with `ao report --done` right after you commit, whether or not an orchestrator is attached.",
		"Stop the monitors and background tasks you started before you report done.",
	}
	afterPush := []string{
		"Report done as soon as the push went through, whether or not an orchestrator is attached; do not wait for CI:",
		"LADO checks the new head and its CI and messages you when a check fails.",
		"Stop the monitors and background tasks you started for this task once you report done.",
	}
	for _, tc := range []struct {
		name   string
		prompt string
		want   []string
		absent []string
		// after is the text the rule follows.
		after string
	}{
		{"task", workerPrompt(task, in, "main", false, nil), withPR, append(withoutPR, afterPush...), evidenceForm},
		{"integration", integrationPrompt(task, in, nil, run, []domain.LadoTaskPart{part}, nil, nil), withPR, append(withoutPR, afterPush...), evidenceForm},
		{"part", partPrompt(task, in, part, []domain.LadoTaskPart{part}, "b/store", nil), withoutPR, append(withPR, afterPush...), "LADO reads that report; your session then ends.\n"},
		{"merge", mergePrompt(task, in, part, "b/merge", "", part.MergeTipSHA), withoutPR, append(withPR, afterPush...), "LADO then moves the integration branch to your commit.\n"},
		{"resolve", resolvePrompt(task, in, nil, c, repo, "lado/resolve", "abc", "def"), afterPush, append(withPR, withoutPR...), "LADO then reads the pull request's branch to confirm it.\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantAll(t, tc.name, tc.prompt, tc.want, tc.absent)
			at := strings.Index(tc.prompt, tc.after)
			rule := strings.Index(tc.prompt, tc.want[0])
			if at < 0 || rule < at+len(tc.after) {
				t.Errorf("%s prompt: the final-report rule must follow %q", tc.name, tc.after)
			}
		})
	}
}
