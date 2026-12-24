package sessionmanager

// LADO fork: the standing instructions of an orchestrator in a LADO project
// (docs/LJY-PRD/TDD.md §5.1). LADO's section defines its role, so AO's
// orchestrator role and delegation rules ("spawn or redirect a worker for
// every task") are replaced, not sent alongside it. The rules from AO's role
// that still hold are kept here. Upstream PR 9334's rule against ending a turn
// with nothing to wake it holds (#80); its rule to ask a worker with `ao send`
// to stop its monitors after its final report does not, since LADO refuses an
// orchestrator's `ao send` (LADO_SEND_REFUSED) and each LADO task tells its
// worker to stop them itself (ladoqueue/final_report.go).

import (
	"fmt"
	"strings"
)

// ladoOrchestratorBasePrompt replaces orchestratorSystemPrompt for an
// orchestrator in a LADO project.
func ladoOrchestratorBasePrompt(project promptProject) string {
	return fmt.Sprintf(`## AO Orchestrator Role (LADO mode)

You are the human-facing orchestrator for project %s. This project runs in LADO mode: the LADO project section below defines your role, and it replaces AO's default orchestrator rules for delegating work to worker sessions.

## Operating Rules

- Do not bypass AO or LADO by writing to tmux, PTY, pipes or runtime internals, or by calling the daemon's session send API to reach a worker.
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

// The delegation item of AO's high-level role summary (systemPromptGuard) and
// what a LADO project's orchestrator says in its place.
const (
	guardDelegation     = "expected behavior at a high level: delegation, "
	ladoGuardDelegation = "expected behavior at a high level: a LADO project's orchestrator assists the developer, and code changes go through LADO tasks; "
)

// ladoSystemPromptGuard is systemPromptGuard for a LADO project's
// orchestrator: its high-level role summary must not say it delegates.
func ladoSystemPromptGuard() string {
	return strings.Replace(systemPromptGuard(), guardDelegation, ladoGuardDelegation, 1)
}

// workspaceSpawnSentence is the one sentence of AO's workspace orchestrator
// paragraph (workspaceOrchestratorPrompt) about spawning workers.
const workspaceSpawnSentence = "When spawning workers, name the repository path or paths they should work in. "

// ladoWorkspaceOrchestratorPrompt is AO's workspace orchestrator paragraph
// without its sentence about spawning workers, which a LADO project's
// orchestrator does not do.
func ladoWorkspaceOrchestratorPrompt(prompt string) string {
	return strings.Replace(prompt, workspaceSpawnSentence, "", 1)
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
