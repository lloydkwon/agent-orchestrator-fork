package review

import (
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/claudecode"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

const (
	testGitLabMR1 = "https://gitlab.example.com/a/b/c/-/merge_requests/1"
	testGitLabMR2 = "https://gitlab.example.com/a/b/c/-/merge_requests/2"
)

func TestGitLabOnlyQueuePromptsUseSubmitComments(t *testing.T) {
	for name, spec := range map[string]LaunchSpec{
		"single": {WorkerID: "mer-1", PRURL: testGitLabMR1, TargetSHA: "sha1", RunID: "run-1"},
		"queue": {
			WorkerID: "mer-1", PRURL: testGitLabMR2, TargetSHA: "sha2", RunID: "run-2", ReviewIndex: 1,
			ReviewQueue: []ports.ReviewTask{
				{RunID: "run-1", PRURL: testGitLabMR1, TargetSHA: "sha1"},
				{RunID: "run-2", PRURL: testGitLabMR2, TargetSHA: "sha2"},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			prompt, system := reviewTexts(spec)
			for _, text := range []string{prompt, system} {
				if strings.Contains(text, "gh api") || strings.Contains(text, "gh pr review") {
					t.Fatalf("GitLab prompt must not tell the reviewer to post with gh:\n%s", text)
				}
			}
			for _, want := range []string{
				"Do not post anything on GitLab yourself",
				`"comments": [ { "path": "<file>", "line": <n>, "body": "<finding>" } ]`,
				"ao review submit --session mer-1 --reviews -",
				"The worker receives only these comments, never the summary",
				"Omit \"comments\" only when nothing needs to change.",
				"do not use a heredoc",
				testGitLabMR1,
			} {
				if !strings.Contains(prompt, want) {
					t.Fatalf("GitLab prompt missing %q:\n%s", want, prompt)
				}
			}
			if strings.Contains(prompt, "githubReviewId") {
				t.Fatalf("GitLab prompt must not ask for a GitHub review id:\n%s", prompt)
			}
			if !strings.Contains(system, "AO posts the comments of your `ao review submit` on the merge request") {
				t.Fatalf("GitLab system prompt must say AO posts the comments:\n%s", system)
			}
			if strings.Contains(system, "Post your review as a comment on the pull request") {
				t.Fatalf("GitLab system prompt still tells the reviewer to post:\n%s", system)
			}
		})
	}
}

func TestGitHubQueuePromptIsUnchangedByGitLabSupport(t *testing.T) {
	prompt, system := reviewTexts(LaunchSpec{WorkerID: "mer-1", PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", RunID: "run-1"})
	if system != reviewSystemPrompt() {
		t.Fatalf("GitHub system prompt changed:\n%s", system)
	}
	for _, want := range []string{
		"gh api --method POST repos/{owner}/{repo}/pulls/{number}/reviews --input - --jq '.id'",
		// Upstream v0.15.8 records a GitHub review with flags (#63).
		"ao review submit --session mer-1 --run <run-id> --verdict <approved|changes_requested> --review-id <id-from-step-1> --body -",
		"* 1. https://github.com/o/r/pull/1 (head commit sha1, run run-1)\n",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("GitHub prompt missing %q:\n%s", want, prompt)
		}
	}
	for _, unwanted := range []string{"GitLab", "merge request", gitLabQueueNote} {
		if strings.Contains(prompt, unwanted) || strings.Contains(system, unwanted) {
			t.Fatalf("GitHub prompt mentions %q:\n%s\n%s", unwanted, prompt, system)
		}
	}
}

func TestMixedQueuePromptMarksEachGitLabMergeRequest(t *testing.T) {
	spec := LaunchSpec{
		WorkerID: "mer-1", PRURL: testGitLabMR1, TargetSHA: "sha2", RunID: "run-2", ReviewIndex: 1,
		ReviewQueue: []ports.ReviewTask{
			{RunID: "run-1", PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1"},
			{RunID: "run-2", PRURL: testGitLabMR1, TargetSHA: "sha2"},
		},
	}
	prompt, system := reviewTexts(spec)
	for _, want := range []string{
		"* 1. https://github.com/o/r/pull/1 (head commit sha1, run run-1)\n",
		"* 2. " + testGitLabMR1 + " (head commit sha2, run run-2)" + gitLabQueueNote + "\n",
		"gh api --method POST repos/{owner}/{repo}/pulls/{number}/reviews",
		"Step 1 is for GitHub pull requests only",
		`"comments": [ { "path": "<file>", "line": <n>, "body": "<finding>" } ]`,
		`{ "runId": "<github-run-id>", "verdict": "<approved|changes_requested>", "githubReviewId": "<id-from-step-1-or-empty>", "body": "<your full review markdown>" }`,
		`{ "runId": "<gitlab-run-id>", "verdict": "<approved|changes_requested>", "body": "<your full review markdown>", "comments": [`,
		"| ao review submit --session mer-1 --reviews -",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("mixed prompt missing %q:\n%s", want, prompt)
		}
	}
	if !strings.Contains(system, "For GitHub pull requests, post your review") || !strings.Contains(system, "For GitLab merge requests, do not post on GitLab yourself") {
		t.Fatalf("mixed system prompt must cover both providers:\n%s", system)
	}
}

// LADO fork (#104): GitLab 지시문이 시키는 제출 명령을 Claude 리뷰어 권한 판정에
// 그대로 넣는다. 지시문 틀이나 판정 한쪽만 바뀌어 다시 어긋나면 이 시험이 깨진다.
func TestGitLabSubmitCommandsPassTheReviewerPolicy(t *testing.T) {
	cases := map[string]struct {
		spec  LaunchSpec
		mixed bool
	}{
		"gitlab single": {spec: LaunchSpec{WorkerID: "mer-1", PRURL: testGitLabMR1, TargetSHA: "sha1", RunID: "run-1"}},
		"gitlab queue": {spec: LaunchSpec{
			WorkerID: "mer-1", PRURL: testGitLabMR2, TargetSHA: "sha2", RunID: "run-2", ReviewIndex: 1,
			ReviewQueue: []ports.ReviewTask{
				{RunID: "run-1", PRURL: testGitLabMR1, TargetSHA: "sha1"},
				{RunID: "run-2", PRURL: testGitLabMR2, TargetSHA: "sha2"},
			},
		}},
		"mixed queue": {mixed: true, spec: LaunchSpec{
			WorkerID: "mer-1", PRURL: testGitLabMR1, TargetSHA: "sha2", RunID: "run-2", ReviewIndex: 1,
			ReviewQueue: []ports.ReviewTask{
				{RunID: "run-1", PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1"},
				{RunID: "run-2", PRURL: testGitLabMR1, TargetSHA: "sha2"},
			},
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			prompt, _ := reviewTexts(tc.spec)
			worker := string(tc.spec.WorkerID)

			submit := onlyPromptLine(t, prompt, "| ao review submit --session ")
			if !claudecode.ReviewerSubmitCommandAllowed(submit, worker) {
				t.Fatalf("reviewer policy denies the prompt's submit command:\n%s", submit)
			}
			// 리뷰 글의 작은따옴표는 지시문대로 셸 이스케이프해 넣는다.
			escaped := strings.ReplaceAll(submit, "<your full review markdown>", `it'\''s fine`)
			if escaped == submit {
				t.Fatalf("submit command has no review body placeholder:\n%s", submit)
			}
			if !claudecode.ReviewerSubmitCommandAllowed(escaped, worker) {
				t.Fatalf("reviewer policy denies the submit command with an escaped apostrophe:\n%s", escaped)
			}
			if claudecode.ReviewerSubmitCommandAllowed(submit, "mer-2") {
				t.Fatalf("reviewer policy allows the submit command for another worker:\n%s", submit)
			}

			if !tc.mixed {
				return
			}
			post := onlyPromptLine(t, prompt, "| gh api --method POST")
			post = strings.ReplaceAll(post, "{owner}/{repo}/pulls/{number}", "acme/app/pulls/12")
			if !claudecode.ReviewerSubmitCommandAllowed(post, worker) {
				t.Fatalf("reviewer policy denies the prompt's GitHub review POST:\n%s", post)
			}
		})
	}
}

// onlyPromptLine returns the one prompt line containing marker, trimmed the
// way the reviewer runs it.
func onlyPromptLine(t *testing.T, prompt, marker string) string {
	t.Helper()
	var found []string
	for _, line := range strings.Split(prompt, "\n") {
		if strings.Contains(line, marker) {
			found = append(found, strings.TrimSpace(line))
		}
	}
	if len(found) != 1 {
		t.Fatalf("prompt has %d lines containing %q, want 1:\n%s", len(found), marker, prompt)
	}
	return found[0]
}
