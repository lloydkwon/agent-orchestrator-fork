package sessionmanager

// LADO fork: the standing instructions of an orchestrator in a LADO project
// (docs/LJY-PRD/TDD.md §5.1), and what a worker LADO started leaves out. LADO's section defines its role, so AO's
// orchestrator role and delegation rules ("spawn or redirect a worker for
// every task") are replaced, not sent alongside it. The rules from AO's role
// that still hold are kept here. Upstream PR 9334's rule against ending a turn
// with nothing to wake it holds (#80); its rule to ask a worker with `ao send`
// to stop its monitors after its final report does not, since LADO refuses an
// orchestrator's `ao send` (LADO_SEND_REFUSED) and each LADO task tells its
// worker to stop them itself (ladoqueue/final_report.go).

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// ladoOrchestratorBasePrompt replaces orchestratorSystemPrompt for an
// orchestrator in a LADO project.
func ladoOrchestratorBasePrompt(project promptProject) string {
	return fmt.Sprintf(`## AO Orchestrator Role (LADO mode)

You are the human-facing orchestrator for project %s. This project runs in LADO mode: the LADO project section below defines your role, and it replaces AO's default orchestrator rules for delegating work to worker sessions.

## Operating Rules

- Do not bypass AO or LADO by writing to PTY, pipes or runtime internals, or by calling the daemon's session send API to reach a worker.
- Do not use the agent runtime's built-in subagent or task-delegation tools for implementation work.
- Never claim a PR into the orchestrator session.
- Never end a turn promising to check on something later unless something will bring it back to you: a LADO notice, a worker's report, or a monitor or background task you started that is still running.

## Core Commands

- `+"`ao status`"+` - inspect project, session, PR, and review state.
- `+"`ao session ls --project %s`"+` - list sessions for this project.
- `+"`ao session get <worker-session-id>`"+` - inspect a worker session's details.
- `+"`ao review ls <worker-session-id>`"+` - inspect a worker's review state and verdicts.
- `+"`ao review trigger <worker-session-id>`"+` - when the developer asks for it, start AO's native reviewer on a worker's PR heads.

## Reviews

- An AO review approval is internal. It is not a GitHub approval and does not satisfy required or independent-account reviews or branch protection; report what is still required instead of working around it.

%s

%s`, projectName(project), project.ID, ladoOrchestratorLinksSection(project), projectContextSection(project))
}

// orchestratorLinksHeading heads the in-app link rules of AO's orchestrator
// role.
const orchestratorLinksHeading = "## In-App Session Links"

// ladoOrchestratorLinksSection is the in-app link rules, taken from AO's
// orchestrator role as it stands so both teach the same links. A heading
// upstream renames gives "", which lado_prompt_test.go fails on.
func ladoOrchestratorLinksSection(project promptProject) string {
	for _, section := range promptSections(orchestratorSystemPrompt(project)) {
		if heading, _, _ := strings.Cut(section, "\n"); heading == orchestratorLinksHeading {
			return strings.TrimSpace(section)
		}
	}
	return ""
}

// ladoPromptEdit is a piece of AO's standing text LADO rewrites. strings.Replace
// says nothing when AO's text no longer has it, so the edits stand in one list
// that TestLadoPromptReplacementsMatchAOText holds against AO's prompt.
type ladoPromptEdit struct{ aoText, ladoText string }

func (e ladoPromptEdit) apply(prompt string) string {
	return strings.Replace(prompt, e.aoText, e.ladoText, 1)
}

var (
	// ladoGuardEdit is the delegation item of AO's high-level role summary
	// (systemPromptGuard): a LADO project's orchestrator does not delegate.
	ladoGuardEdit = ladoPromptEdit{
		aoText:   "expected behavior at a high level: delegation, ",
		ladoText: "expected behavior at a high level: a LADO project's orchestrator assists the developer, and code changes go through LADO tasks; ",
	}
	// ladoWorkspaceEdit is the one sentence of AO's workspace orchestrator
	// paragraph (workspaceOrchestratorPrompt) about spawning workers.
	ladoWorkspaceEdit = ladoPromptEdit{aoText: "When spawning workers, name the repository path or paths they should work in. "}

	ladoOrchestratorEdits = []ladoPromptEdit{ladoGuardEdit, ladoWorkspaceEdit}
)

// ladoWorkerOmits are the sections of AO's worker role a session LADO started
// does not get (#108): LADO's gate refuses it subagents and sessions of its
// own, and an approved run does not change the rules of the next one.
var ladoWorkerOmits = []string{"## Subagents", "## Project Instructions"}

// ladoWorkerEdits are the rules of AO's worker role a session LADO started
// does not get (#114). Upstream v0.16.3 lets a worker admin-merge on request;
// a LADO worker's pull request merges only through LADO's integration
// approval, and LADO's merge gate refuses any other merge of it.
var ladoWorkerEdits = []ladoPromptEdit{
	{aoText: "- If the human explicitly requests an admin merge and your rules allow it, verify their conditions and use `ao pr merge --admin` as described in commands/pr.md. It checks the signed-in account's access for that PR. Report any refusal and stop.\n"},
}

// ladoSystemPromptGuard is systemPromptGuard for a LADO project's
// orchestrator: its high-level role summary must not say it delegates.
func ladoSystemPromptGuard() string {
	return ladoGuardEdit.apply(systemPromptGuard())
}

// ladoWorkspaceOrchestratorPrompt is AO's workspace orchestrator paragraph
// without its sentence about spawning workers, which a LADO project's
// orchestrator does not do.
func ladoWorkspaceOrchestratorPrompt(prompt string) string {
	return ladoWorkspaceEdit.apply(prompt)
}

// ladoWorkerRole is role, the sections of AO's worker role, without
// ladoWorkerOmits and ladoWorkerEdits.
func ladoWorkerRole(role []string) []string {
	text := strings.Join(role, "\n\n")
	for _, edit := range ladoWorkerEdits {
		text = edit.apply(text)
	}
	kept := make([]string, 0, len(role))
	for _, section := range promptSections(text) {
		if heading, _, _ := strings.Cut(section, "\n"); !slices.Contains(ladoWorkerOmits, heading) {
			kept = append(kept, strings.TrimSpace(section))
		}
	}
	return kept
}

// startedByLado reports whether LADO started session id.
func (m *Manager) startedByLado(ctx context.Context, id domain.SessionID) bool {
	rec, err := m.getRecord(ctx, id)
	return err == nil && domain.IsLadoWorkerClientRequestID(rec.ClientRequestID)
}

// promptSections splits text before each "## " heading line that is not
// inside a ``` code fence. The first piece is whatever comes before the first
// heading; joining the pieces gives text back.
func promptSections(text string) []string {
	var sections []string
	var current strings.Builder
	fenced := false
	for _, line := range strings.SplitAfter(text, "\n") {
		if strings.HasPrefix(line, "```") {
			fenced = !fenced
		}
		if !fenced && strings.HasPrefix(line, "## ") && current.Len() > 0 {
			sections = append(sections, current.String())
			current.Reset()
		}
		current.WriteString(line)
	}
	if current.Len() > 0 {
		sections = append(sections, current.String())
	}
	return sections
}
