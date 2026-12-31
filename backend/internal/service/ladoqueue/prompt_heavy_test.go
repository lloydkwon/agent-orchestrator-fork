package ladoqueue

import (
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladotask"
)

const heavyHeading = "\n## Builds and tests on a shared computer\n\n"

// heavyPrompts are the prompts of the five kinds of execution worker for in,
// by role.
func heavyPrompts(in ladotask.RunInput) map[string]string {
	task := domain.LadoTask{ID: "task-1", IssueRef: "github:acme/app#12", Issue: domain.LadoObservedIssue{Title: "Take turns"}, Repo: domain.TrackerRepo{Provider: domain.TrackerProviderGitHub, Native: "acme/app"}}
	part := domain.LadoTaskPart{PartID: "store", Title: "Store", Steps: []int{1}, AffectedPaths: []string{"backend/**"}, Branch: "b/store", MergeTipSHA: "abc"}
	parts := []domain.LadoTaskPart{part}
	run := domain.LadoPartRun{Branch: "b/root", HeadSHA: "def", BaseBranch: "main"}
	c := domain.LadoResolveCandidate{PRSourceBranch: "feature"}
	c.Execution.PR.URL = "https://github.com/acme/app/pull/3"
	c.Execution.PR.Mergeability = domain.MergeConflicting
	repo := resolveRepo{task: task, remote: "origin", baseBranch: "main"}
	return map[string]string{
		"single":      workerPrompt(task, in, "main", false, nil),
		"part":        partPrompt(task, in, part, parts, "b/store", nil),
		"merge":       mergePrompt(task, in, part, "b/merge", "", part.MergeTipSHA),
		"resolve":     resolvePrompt(task, in, nil, c, repo, "lado/resolve", "abc", "def"),
		"integration": integrationPrompt(task, in, nil, run, parts, nil, nil),
	}
}

// LJY981008 fork #257, here #118: while heavy runs take turns, every
// execution worker hears to run only the tests that cover its change while it
// works, who runs every test_commands entry once and when, by role, and the
// turn form the command hook asks for.
func TestLadoHeavyParagraphInEveryWorkerPrompt(t *testing.T) {
	in := mrRunInput(mrPlanText)
	in.HeavyMaxRuns = 2
	fullRun := map[string]string{
		"single":      "Run the full build and every command of the plan's `test_commands` once on the whole change before you open the pull request",
		"integration": "Run the full build and every command of the plan's `test_commands` once on the merged result before you open the pull request",
		"part":        "The full build and every command of the plan's `test_commands` run once on the merged result, before the pull request is opened: the integration worker runs them. Run the build and the tests that cover your part.",
		"merge":       "The full build and every command of the plan's `test_commands` run once on the merged result, before the pull request is opened: the integration worker runs them. Run the build and the tests that cover the conflicting files.",
		"resolve":     "Run the full build and every command of the plan's `test_commands` once on the merged result before you push to the pull request.",
	}
	prompts := heavyPrompts(in)
	if len(prompts) != len(fullRun) {
		t.Fatalf("prompts %d, want %d", len(prompts), len(fullRun))
	}
	for role, prompt := range prompts {
		wantAll(t, role, prompt, []string{
			heavyHeading,
			"- While you work, run only the tests that cover what you changed",
			fullRun[role],
			"- Never skip a command of the plan's `test_commands`, narrow it or split it to save time: run each one as written.",
			"Heavy runs take turns across this computer: at most 2 run at once",
			"container or integration tests that no filter such as `--tests` narrows",
			"unless it is a narrow run of one package or test or one light tool such as `tsc`",
			"A shard alone, as in `vitest run --shard=1/4`, is a heavy run",
			"`go test ./internal/foo/...` is heavy and `go test ./internal/foo/` is not",
			"Start each one through `ao lado heavy -- <command>`",
			"`cd app && ao lado heavy -- ./gradlew build`, not `ao lado heavy -- cd app && ./gradlew build`",
			"`ao lado heavy -- sh -c 'cd app && ./gradlew build'`",
			"`ao lado heavy -- timeout 600 ./gradlew test`",
			"both `run_in_background: true` and `timeout: 7200000`",
			"LADO does not take the wait for a stall, and moves your deadline by it.",
		}, []string{"CPU cores"})
		if strings.Count(prompt, heavyHeading) != 1 {
			t.Errorf("%s: the prompt holds the section %d times, want once", role, strings.Count(prompt, heavyHeading))
		}
		if strings.Index(prompt, heavyHeading) < strings.Index(prompt, "## Approved plan") {
			t.Errorf("%s: the builds and tests section comes before the plan", role)
		}
		for otherRole, other := range fullRun {
			if otherRole != role && strings.Contains(prompt, other) {
				t.Errorf("%s prompt holds the %s full run line", role, otherRole)
			}
		}
	}
}

// With the turns off, a prompt reads as it did before them: the section goes
// as a whole, and nothing else of the prompt changes.
func TestLadoHeavyParagraphOff(t *testing.T) {
	off := heavyPrompts(mrRunInput(mrPlanText))
	in := mrRunInput(mrPlanText)
	in.HeavyMaxRuns = 1
	for role, prompt := range heavyPrompts(in) {
		wantAll(t, role+" with the turns off", off[role], nil, []string{
			strings.TrimSpace(heavyHeading), "ao lado heavy", "Heavy runs take turns", "run_in_background",
		})
		before, section, ok := strings.Cut(prompt, heavyHeading)
		if !ok {
			t.Errorf("%s: the prompt lacks the section while the turns are on", role)
			continue
		}
		rest := ""
		if at := strings.Index(section, "\n## "); at >= 0 {
			rest = section[at:]
		}
		if before+rest != off[role] {
			t.Errorf("%s: the turns change the prompt outside their section", role)
		}
	}
}
