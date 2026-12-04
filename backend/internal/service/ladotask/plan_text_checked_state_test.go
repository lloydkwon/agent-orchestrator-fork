package ladotask

import (
	"context"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoknowledge"
)

// checkedStateRule starts the rule that a current state carries the time
// the orchestrator read it (agent-orchestrator-fork#47).
const checkedStateRule = "Give the current state of a task, a PR/MR or a worker only as you read it in this turn, with the time you read it"

// LADO fork: a LADO project's orchestrator gives a current state only as it
// read it in this turn, with the time it read it, and says it could not
// check one it did not read; a notice is what happened then, not the state
// now. On the board it names the project, and a card's lane when it has no
// PR, and never writes a bare "#N" (agent-orchestrator-fork#47); the task's
// own name is agent-orchestrator-fork#84's (plan_text_task_name_test.go). The
// time sits beside the rule that leaves internal evidence out (#15) and says
// it is not such evidence.
func TestOrchestratorSectionGivesTheTimeItCheckedAState(t *testing.T) {
	ordered := []string{
		"Leave internal evidence out unless the developer asks for it:",
		checkedStateRule,
		`"통합 승인 대기 (14:05 확인)" in Korean`,
		"such as waiting for approval, merged, running or ended, and for telling the developer there is nothing for them to do.",
		"The time is part of the result, not internal evidence: give the time alone, not the commands you ran or how you checked.",
		"When you did not read a state in this turn, or the read failed, do not give the state: say you could not check it (\"확인 못 함\" in Korean), then add one line on how it can be checked",
		"Never state a current state from memory, an earlier turn or a notice's words alone.",
		"A LADO notice tells what happened when LADO sent it: pass it on as that, not as the state now.",
		"Only when a notice carries the state as of its own time, such as a status block, may you give that state, with the notice's time as the time it was checked.",
		// #47's board rule, now inside #84's one name for a task.
		"When you ask the developer to do something on the board in the AO desktop app, name the project whose board it is, and for a card with no PR yet its lane too:",
		// What a card shows, as LadoLanes.tsx draws it: the issue under the
		// title, never the PR, which only the task view shows.
		"A card shows its title and its issue as \"#N\" (\"repo#N\" in a workspace) but not its PR, which only the task view shows; a bare \"#N\" could be either,",
		"never write a bare \"#N\": write an issue as \"이슈 #N\" in Korean (\"issue #N\" in English), a pull request as \"PR #N\", and a GitLab merge request as \"MR !N\".",
		// #15's rules that follow still hold.
		"Write times in the developer's time zone",
		"Do not retell what you checked to find that out.",
	}
	for _, runDirectly := range []bool{true, false} {
		section := orchestratorSection(runDirectly)
		_, answers, ok := strings.Cut(section, orchestratorAnswersHeading)
		if !ok {
			t.Fatalf("LADO orchestrator section (runDirectly %t) lacks %q:\n%s", runDirectly, orchestratorAnswersHeading, section)
		}
		at := 0
		for _, want := range ordered {
			i := strings.Index(answers[at:], want)
			if i < 0 {
				t.Fatalf("answers (runDirectly %t) lack %q after the part before it:\n%s", runDirectly, want, answers)
			}
			at += i + len(want)
		}
		// A card does show its issue number: telling the orchestrator
		// otherwise makes it tell the developer so (PR #49 review).
		if strings.Contains(answers, "do not show issue numbers") {
			t.Fatalf("answers (runDirectly %t) say cards hide issue numbers:\n%s", runDirectly, answers)
		}
	}
}

// Only a LADO project's orchestrator gets the rule: workers and plan workers
// keep their own instructions, as with the rest of how it answers (#15).
func TestOnlyTheLadoOrchestratorGetsTheCheckedStateRule(t *testing.T) {
	pf := newPlanFixture(t)
	ctx := context.Background()
	orchestrator, worker, designer, critic := knowledgeSessions(t, pf)
	knowledge := &fakeKnowledge{index: ladoknowledge.Index{ProjectID: "demo", Dir: "/state/lado/knowledge/demo"}}
	source := PromptSource{Settings: pf.store, Sessions: pf.store, Policies: pf.store, Knowledge: knowledge}
	standing := func(kind domain.SessionKind, id domain.SessionID) string {
		t.Helper()
		got, err := source.Standing(ctx, kind, "demo", id, domain.HarnessClaudeCode)
		if err != nil {
			t.Fatalf("Standing(%s, %s): %v", kind, id, err)
		}
		return got.Text
	}
	if got := standing(domain.KindOrchestrator, orchestrator); !strings.Contains(got, checkedStateRule) {
		t.Fatalf("LADO orchestrator's instructions lack %q:\n%s", checkedStateRule, got)
	}
	for name, id := range map[string]domain.SessionID{"worker": worker, "designer": designer, "critic": critic} {
		if got := standing(domain.KindWorker, id); strings.Contains(got, checkedStateRule) || strings.Contains(got, "확인 못 함") {
			t.Fatalf("%s's instructions hold the orchestrator's checked state rule:\n%s", name, got)
		}
	}
}
