package cli

// LADO fork (docs/LJY-PRD/TDD.md §5.13; issue #257 in the LJY981008 fork, #118
// here): the command hook guard for heavy runs. A LADO execution worker whose
// session is in the heavy-run turns (AO_LADO_HEAVY set) must run each heavy
// build or test through `ao lado heavy --`, in the background with the longest
// timeout, so at most the policy's number of them run at once on this computer.
// The hook refuses a heavy command that does not, and says which form to use;
// it never waits itself, since a hook has 30 seconds and holds no process that
// could keep a turn.
//
// The guard reads the shell line as the push guard does (ladoShellSplit) and
// looks at each command: a heavy one (ladoheavy.Heavy) passes only with
// `ao lado heavy --` right before it, or inside `ao lado heavy -- sh -c '…'`.
// A line it cannot read, an unreadable policy file and turns that are off all
// pass with no output: a wrong refusal would stop a worker's tests.
//
// The guard follows the folder each command runs in (the payload's cwd, then
// cd and pushd) and judges a package.json script by its content first
// (lado_heavy_scripts.go); what that cannot decide goes to the name rule and
// the plan.

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ladoheavy"
)

// ladoHeavyTimeoutMS is the Bash tool timeout a wrapped run needs, two hours:
// the wait for a turn counts in it, and a background command without one stops
// after Claude Code's default of 30 minutes. Claude Code cuts it down to
// ladoHeavyTimeoutLimitEnv when that is lower.
const ladoHeavyTimeoutMS = 7200000

// ladoHeavyTimeoutLimitEnv is Claude Code's setting for the longest timeout its
// Bash tool takes.
const ladoHeavyTimeoutLimitEnv = "BASH_MAX_TIMEOUT_MS"

// ladoHeavyRecommendedForm is the form every refusal shows.
const ladoHeavyRecommendedForm = "cd app && ao lado heavy -- ./gradlew build"

// ladoHeavyGuardPayloadDecision reads a hook payload and returns why its
// command must run in a turn, or "" to let it through.
func ladoHeavyGuardPayloadDecision(payload []byte) string {
	planJSON, inTurns := os.LookupEnv(domain.LadoHeavyEnv)
	if !inTurns || os.Getenv(domain.LadoHeavyTurnEnv) != "" {
		return ""
	}
	var p struct {
		ToolName  string `json:"tool_name"`
		Cwd       string `json:"cwd"`
		ToolInput struct {
			Command         string `json:"command"`
			RunInBackground bool   `json:"run_in_background"`
			Timeout         *int64 `json:"timeout"`
		} `json:"tool_input"`
	}
	if json.Unmarshal(normalizeHookPayload(payload), &p) != nil || !slices.Contains(ladoPushGuardTools, p.ToolName) {
		return ""
	}
	dataDir, err := ladoHeavyDataDir()
	if err != nil {
		return ""
	}
	policy, err := ladoheavy.ReadPolicy(dataDir)
	if err != nil || policy.MaxRuns <= 0 {
		return ""
	}
	cwd := strings.TrimSpace(p.Cwd)
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	g := ladoHeavyGuard{plan: ladoHeavyPlanCommands(planJSON), scripts: newLadoScriptJudge()}
	if !g.walk(p.ToolInput.Command, false, nil, 0, cwd) {
		return ""
	}
	return g.reason(policy.MaxRuns, p.ToolInput.RunInBackground, p.ToolInput.Timeout)
}

// ladoHeavyPlanCommands reads AO_LADO_HEAVY, the plan's test_commands, into
// the commands ladoheavy.Heavy compares with, those of a line a shell gets
// (`sh -c '…'`) as the guard walks them. A value it cannot read gives none, so
// only the known tools count.
func ladoHeavyPlanCommands(planJSON string) [][]string {
	var lines []string
	if json.Unmarshal([]byte(planJSON), &lines) != nil {
		return nil
	}
	var out [][]string
	for _, line := range lines {
		out = append(out, ladoHeavyLineCommands(line, 0)...)
	}
	return out
}

func ladoHeavyLineCommands(line string, depth int) [][]string {
	parsed, ok := ladoShellSplit(line)
	if !ok || depth > ladoMaxCommandDepth {
		return nil
	}
	var out [][]string
	for _, words := range parsed.commands {
		words = ladoStripCommandPrefix(words)
		if len(words) == 0 || slices.Contains(ladoShellControlWords, words[0]) {
			continue
		}
		if inner, ok := ladoInnerShellLine(words); ok {
			out = append(out, ladoHeavyLineCommands(inner, depth+1)...)
			continue
		}
		out = append(out, words)
	}
	return out
}

// ladoShellControlWords open or close a shell loop or branch. ladoShellSplit
// gives them as commands of their own; one from the plan would make every
// loop that ends in `done` heavy.
var ladoShellControlWords = []string{"for", "select", "case", "esac", "done", "fi"}

// ladoHeavyGuard collects what one shell line does wrong.
type ladoHeavyGuard struct {
	plan [][]string
	// scripts judges package.json scripts by their content.
	scripts *ladoScriptJudge
	// unwrapped is the first heavy command outside a turn.
	unwrapped string
	// wrapped is set when the line runs a command through ao lado heavy.
	wrapped bool
	// timeoutOutside is the form to suggest when `timeout` comes before
	// the wrapper, so the wait for a turn counts in its limit.
	timeoutOutside string
}

// walk reads command; inTurn is set inside a wrapper's sh -c, timeout holds
// the words of a timeout that runs around it, and dir is the folder the line
// starts in ("" when unknown). It reports false when the line cannot be read.
func (g *ladoHeavyGuard) walk(command string, inTurn bool, timeout []string, depth int, dir string) bool {
	if depth > ladoMaxCommandDepth {
		return false
	}
	parsed, ok := ladoShellSplit(command)
	if !ok {
		return false
	}
	subshell, start := ladoHasSubshell(command), dir
	for _, words := range parsed.commands {
		turn, timeoutWords, cmdDir := inTurn, timeout, dir
		for {
			stripped := ladoStripShellPrefix(words)
			prefix := words[:len(words)-len(stripped)]
			if i := slices.Index(prefix, "timeout"); i >= 0 {
				timeoutWords = prefix[i:]
			}
			if ladoPrefixChangesDir(prefix) {
				cmdDir = ""
			}
			words = stripped
			inner, isWrapper := ladoHeavyWrapperInner(words)
			if !isWrapper {
				break
			}
			if len(inner) > 0 && (inner[0] == "-h" || inner[0] == "--help") {
				words = nil
				break
			}
			if !turn {
				g.wrapped = true
				if len(timeoutWords) > 0 && g.timeoutOutside == "" {
					g.timeoutOutside = ladoHeavyCommandText(append(append([]string{"ao", "lado", "heavy", "--"}, timeoutWords...), inner...))
				}
			}
			turn = true
			words = inner
		}
		if len(words) == 0 {
			continue
		}
		switch ladoProgram(words[0]) {
		case "cd", "pushd":
			dir = ladoHeavyChangeDir(dir, words[1:], subshell)
			continue
		case "popd":
			dir = ""
			continue
		}
		if inner, ok := ladoInnerShellLine(words); ok {
			if !g.walk(inner, turn, timeoutWords, depth+1, cmdDir) {
				return false
			}
			continue
		}
		if !turn && g.unwrapped == "" && g.heavy(words, cmdDir) {
			g.unwrapped = ladoHeavyCommandText(words)
		}
	}
	// A substitution runs before the command it is in, outside that
	// command's turn; inside a wrapped script it is still in the script's
	// turn.
	nestedDir := ""
	if dir == start {
		nestedDir = dir
	}
	for _, nested := range parsed.nested {
		if !g.walk(nested, inTurn, nil, depth+1, nestedDir) {
			return false
		}
	}
	return true
}

// heavy judges one command outside a turn run in dir: by the content of the
// package.json script it runs when that decides, else by the name rule and
// the plan.
func (g *ladoHeavyGuard) heavy(words []string, dir string) bool {
	if g.scripts != nil {
		switch g.scripts.command(words, dir) {
		case ladoheavy.VerdictHeavy:
			return true
		case ladoheavy.VerdictLight:
			return false
		case ladoheavy.VerdictUnknown:
		}
	}
	return ladoheavy.Heavy(words, g.plan)
}

// ladoHeavyCommandText shows a command in a refusal, cut short.
func ladoHeavyCommandText(words []string) string {
	const maxRunes = 200
	text := []rune(strings.Join(words, " "))
	if len(text) > maxRunes {
		return string(text[:maxRunes]) + "…"
	}
	return string(text)
}

// reason is why the line is refused, or "" when it may run.
func (g *ladoHeavyGuard) reason(maxRuns int, background bool, timeout *int64) string {
	runs := "1 heavy build or test runs"
	if maxRuns != 1 {
		runs = fmt.Sprintf("%d heavy builds or tests run", maxRuns)
	}
	bgForm := fmt.Sprintf("run_in_background: true and timeout: %d", ladoHeavyTimeoutMS)
	switch {
	case g.unwrapped != "":
		return fmt.Sprintf("`%s` is a heavy build or test, and at most %s at once on this computer. "+
			"Run it in a turn: put `ao lado heavy --` right before the heavy command only, as in `%s`, "+
			"or wrap a whole script as `ao lado heavy -- sh -c '…'`. "+
			"`ao lado heavy -- cd app && ./gradlew build` does not work: the wrapper ends at `&&`. "+
			"Run it with %s, since the wait for a turn can pass a foreground command's limit, and read its output when it ends. "+
			"A narrow run, such as one package's or one test file's tests, needs no turn.",
			g.unwrapped, runs, ladoHeavyRecommendedForm, bgForm)
	case g.timeoutOutside != "":
		return fmt.Sprintf("A `timeout` before `ao lado heavy` counts the wait for a turn in its limit. Put it inside the wrapper: `%s`.",
			g.timeoutOutside)
	case g.wrapped && !background:
		return fmt.Sprintf("`ao lado heavy` may wait for a turn longer than a foreground command may run. Run it with %s, "+
			"then read its output when it ends (form: `%s`).", bgForm, ladoHeavyRecommendedForm)
	case g.wrapped && (timeout == nil || *timeout < ladoHeavyTimeoutMS):
		limit := "a background command's default timeout"
		if timeout != nil {
			limit = fmt.Sprintf("timeout: %d", *timeout)
		}
		return fmt.Sprintf("`ao lado heavy` may wait for a turn longer than %s. Run it with %s. "+
			"If the tool says it cut that timeout, %s in Claude Code's settings is below %d: "+
			"tell the developer to raise it, or to turn heavy-run turns off in Orchestrator's Settings › Runs.",
			limit, bgForm, ladoHeavyTimeoutLimitEnv, ladoHeavyTimeoutMS)
	}
	return ""
}
