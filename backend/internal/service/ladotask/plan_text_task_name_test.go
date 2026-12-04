package ladotask

import (
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// taskNameRule starts the rule that the orchestrator calls a task by one name
// (agent-orchestrator-fork#84).
const taskNameRule = "Call a task by one name, and use that same name for it all through an answer:"

// answerItem is the top-level item of answers that holds want, with its
// sub-items: from its "- " to the next top-level item or the end.
func answerItem(t *testing.T, answers, want string) string {
	t.Helper()
	at := strings.Index(answers, want)
	if at < 0 {
		t.Fatalf("answers lack %q:\n%s", want, answers)
	}
	start := strings.LastIndex(answers[:at], "\n- ") + 1
	end := len(answers)
	if next := strings.Index(answers[at:], "\n- "); next >= 0 {
		end = at + next
	}
	return answers[start:end]
}

// LADO fork (agent-orchestrator-fork#84): the orchestrator calls a task by one
// name, its title with its issue and its PRs in parentheses, and keeps that
// name all through an answer, instead of making the issue and the PR two
// subjects that read as two pieces of work. One item holds the name, its
// forms, the bad and the good example, and #47's board rule.
func TestOrchestratorSectionCallsATaskByOneName(t *testing.T) {
	ordered := []string{
		taskNameRule,
		`its title, then its issue and its PRs in parentheses, "<제목> (이슈 #N · PR #M)" in Korean, "<title> (issue #N · PR #M)" in English.`,
		`Put its state after the name: "<제목> (이슈 #N · PR #M): 통합 승인 대기 (14:05 확인)"`,
		// The forms for a task without a PR or an issue, with several PRs
		// and on GitLab.
		`With no PR yet, "<제목> (이슈 #N)"`,
		`with no issue, "<제목> (PR #M)"`,
		`with several PRs, "<제목> (이슈 #N · PR #M, PR #K)"`,
		`on GitLab, a merge request is "MR !M": "<제목> (이슈 #N · MR !M)".`,
		// Not two subjects for one task: the bad example, then the good one.
		"do not make the issue number and the PR number separate subjects, which reads as two pieces of work.",
		`Not "이슈 #3 은 구현을 마쳐 PR #5 가 통합 승인을 기다린다", but "<제목> (이슈 #3 · PR #5): 통합 승인 대기".`,
		"Once you have named a task, call it by that name again; do not shorten it to one of its numbers.",
		// LADO's notices and status line keep their own form; the
		// orchestrator renames the task when it passes one on.
		`LADO's notices and the "` + domain.LadoStatusPrefix + `" line write a task their own way, such as "이슈 #41 (PR #42)": when you pass one on, call the task by its name`,
		"take its whole title from `ao lado todo --json` when the notice leaves it out or cuts it short.",
		// #47's board rule stays.
		"name the project whose board it is, and for a card with no PR yet its lane too:",
		`"agent-orchestrator-fork 칸반에서 <제목> (이슈 #82 · PR #83)의 통합을 승인해 주세요".`,
		"never write a bare \"#N\"",
	}
	for _, runDirectly := range []bool{true, false} {
		section := orchestratorSection(runDirectly)
		_, answers, ok := strings.Cut(section, orchestratorAnswersHeading)
		if !ok {
			t.Fatalf("LADO orchestrator section (runDirectly %t) lacks %q:\n%s", runDirectly, orchestratorAnswersHeading, section)
		}
		item := answerItem(t, answers, taskNameRule)
		at := 0
		for _, want := range ordered {
			i := strings.Index(item[at:], want)
			if i < 0 {
				t.Fatalf("the task name item (runDirectly %t) lacks %q after the part before it:\n%s", runDirectly, want, item)
			}
			at += i + len(want)
		}
		// #47's way of naming a card by its project, PR number and title is
		// gone: the task's one name takes its place.
		for _, old := range []string{"Name a card", "its PR number and its title", "its lane and its title"} {
			if strings.Contains(section, old) {
				t.Fatalf("LADO orchestrator section (runDirectly %t) still holds %q:\n%s", runDirectly, old, section)
			}
		}
	}
}
