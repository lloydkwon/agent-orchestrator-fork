package cli

// LADO fork (#113): the hook decision of a LADO knowledge gardener. A
// gardener is a read-only session like a plan worker, marked with both
// domain.LadoPlanWorkerEnv and domain.LadoKnowledgeGardenerEnv: it reads the
// code with Read, Grep, Glob and git's read commands, and changes only LADO's
// knowledge notes, through the knowledge commands in the exact grammar of
// domain.LadoKnowledgeCommandHeads. It never submits a plan.

import (
	"encoding/json"
	"os"
	"slices"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// ladoGardenerDenyMessage is what a refused gardener reads.
var ladoGardenerDenyMessage = "LADO knowledge gardener: you are read-only and nobody can approve a prompt. " +
	"Allowed: Read, Grep, Glob, LS and TodoWrite; git log, show, diff, status, ls-files and ls-tree, " +
	"optionally piped into head, tail, wc or grep; and these knowledge commands, each as one command in exactly this form " +
	"(flags in this order, a here-document with a single-quoted delimiter that comes once, as the last line):\n" +
	ladoGardenerCommandForms() +
	"Redirections such as 2>&1, command lists, substitutions and globs are refused, and so is everything else, " +
	"ao lado plan submit included."

// ladoGardenerCommandForms lists every knowledge command's form, one a line.
func ladoGardenerCommandForms() string {
	var b strings.Builder
	for _, head := range domain.LadoKnowledgeCommandHeads() {
		b.WriteString("  ")
		b.WriteString(domain.LadoKnowledgeCommandUsage(head.Command))
		b.WriteString("\n")
	}
	return b.String()
}

// ladoGardenerTools are the tools a gardener uses without a check: they read,
// or keep its own to-do list.
var ladoGardenerTools = []string{"Read", "Grep", "Glob", "LS", "TodoWrite"}

// ladoGardenerSession reports whether the hook runs for a knowledge gardener.
func ladoGardenerSession() bool {
	return os.Getenv(domain.LadoKnowledgeGardenerEnv) == "1"
}

// ladoGardenerToolDecision decides one tool call of a gardener. It reports
// whether to allow it.
func ladoGardenerToolDecision(payload []byte) bool {
	var p struct {
		ToolName  string `json:"tool_name"`
		ToolInput struct {
			Command string `json:"command"`
		} `json:"tool_input"`
	}
	if json.Unmarshal(payload, &p) != nil {
		return false
	}
	if slices.Contains(ladoGardenerTools, p.ToolName) {
		return true
	}
	return p.ToolName == "Bash" && ladoGardenerCommand(p.ToolInput.Command)
}

// ladoGardenerCommand reports whether a Bash command is one a gardener may
// run: a knowledge command in domain's grammar, or a read-only git command
// optionally piped into a filter.
func ladoGardenerCommand(command string) bool {
	// A carriage return is refused before trimming: the shell would not end
	// a here-document at "EOF\r", nor read "5\r" as a revision.
	if strings.ContainsRune(command, '\r') {
		return false
	}
	command = strings.TrimSpace(command)
	for _, cmd := range domain.LadoKnowledgeCommands {
		// A one-line command matches its whole pattern, anchored at both
		// ends; a here-document's delimiter comes once, last.
		if ok, _ := domain.LadoKnowledgeCommandMatches(cmd, command); ok {
			return true
		}
	}
	segments, ok := shellPipeline(command)
	if !ok || len(segments) == 0 {
		return false
	}
	if len(segments[0]) == 0 || segments[0][0] != "git" || !ladoPlanReadCommand(segments[0]) {
		return false
	}
	for _, filter := range segments[1:] {
		if len(filter) == 0 || !slices.Contains(ladoPlanFilters, filter[0]) {
			return false
		}
	}
	return true
}
