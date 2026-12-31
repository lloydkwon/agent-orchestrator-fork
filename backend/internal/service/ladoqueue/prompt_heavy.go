package ladoqueue

// The section on builds and tests that every LADO execution worker's prompt
// carries while heavy runs take turns (LJY981008 fork #257, here #118,
// docs/LJY-PRD/TDD.md §5.3): run only the tests that cover the change while
// working, the full build and every test_commands entry once before the pull
// request, and the `ao lado heavy` form that takes a turn for a heavy run
// across the computer. The number of turns comes from ladotask.RunInput,
// which the dispatcher resolves from the dispatch settings on this computer's
// cores, so the prompt functions keep their signatures.

import (
	"fmt"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladotask"
)

// workerRole is which of a task's workers a prompt is for: who runs the full
// build and the plan's test_commands depends on it.
type workerRole int

const (
	roleSingle workerRole = iota
	rolePart
	roleMerge
	roleResolve
	roleIntegration
)

// heavyParagraph is the prompt's section on builds and tests for a worker of
// role. It is empty while the turns are off (HeavyMaxRuns 0): the prompt then
// reads as it did before them.
func heavyParagraph(in ladotask.RunInput, role workerRole) string {
	if in.HeavyMaxRuns <= 0 {
		return ""
	}
	return "\n## Builds and tests on a shared computer\n\n" +
		"Several LADO workers run on this computer at once, and their builds and tests share its CPU and memory.\n\n" +
		"- While you work, run only the tests that cover what you changed: one package, one test class, the files you touched. Do not run a full build or the full test suite after every edit.\n" +
		"- " + fullRunLine(role) + "\n" +
		"- Never skip a command of the plan's `test_commands`, narrow it or split it to save time: run each one as written. " +
		"Do not copy the repository to run builds or tests side by side.\n" +
		heavyTurnText(in.HeavyMaxRuns)
}

// fullRunLine says who runs the full build and every test_commands entry,
// and when: the worker itself before it opens or pushes to the pull request,
// or the integration worker on the merged result for the workers of a part.
func fullRunLine(role workerRole) string {
	switch role {
	case rolePart:
		return "The full build and every command of the plan's `test_commands` run once on the merged result, before the pull request is opened: the integration worker runs them. Run the build and the tests that cover your part."
	case roleMerge:
		return "The full build and every command of the plan's `test_commands` run once on the merged result, before the pull request is opened: the integration worker runs them. Run the build and the tests that cover the conflicting files."
	case roleResolve:
		return "Run the full build and every command of the plan's `test_commands` once on the merged result before you push to the pull request."
	case roleIntegration:
		return "Run the full build and every command of the plan's `test_commands` once on the merged result before you open the pull request, and again only for what a later fix touches."
	case roleSingle:
	}
	return "Run the full build and every command of the plan's `test_commands` once on the whole change before you open the pull request, and again only for what a later fix touches."
}

// heavyTurnText tells the worker which runs are heavy, as ladoheavy.Heavy
// judges them, and to start each through `ao lado heavy --`, which waits for
// one of the computer's maxRuns turns: wrapping only the heavy command, a
// shell for several in one turn, a time limit inside the turn, and in the
// background, since the wait can outlast a foreground command. The hook
// refuses other forms (cli, #118).
func heavyTurnText(maxRuns int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "- Heavy runs take turns across this computer: at most %d run at once, for the workers of every task. "+
		"A heavy run is a full build, a full test run, container or integration tests that no filter such as `--tests` narrows, "+
		"and a command of the plan's `test_commands` unless it is a narrow run of one package or test or one light tool such as `tsc`. "+
		"A shard alone, as in `vitest run --shard=1/4`, is a heavy run, and each shard takes its own turn. "+
		"So is a Go command over a `...` pattern: `go test ./internal/foo/...` is heavy and `go test ./internal/foo/` is not. "+
		"Container or integration tests narrowed by a filter, as in `./gradlew containerTest --tests X`, are not heavy runs. "+
		"A `package.json` script is judged by the commands it actually runs: "+
		"`npm run typecheck` that runs only `tsc` is light, and `npm run package` that packages the whole app is heavy. "+
		"When LADO does not know those commands, the script is heavy if its name says a build or a test, or if it is one of the plan's `test_commands`. "+
		"Start each one through `ao lado heavy -- <command>`: it waits for a turn, runs the command with its input, output and exit code unchanged, and gives the turn back when the command ends. "+
		"Narrow runs need no turn.\n", maxRuns)
	b.WriteString("  - Wrap only the heavy command: `cd app && ao lado heavy -- ./gradlew build`, not `ao lado heavy -- cd app && ./gradlew build`.\n")
	b.WriteString("  - To run several commands in one turn, wrap a shell: `ao lado heavy -- sh -c 'cd app && ./gradlew build'`.\n")
	b.WriteString("  - Put a time limit inside the turn: `ao lado heavy -- timeout 600 ./gradlew test`, never `timeout 600` before `ao lado heavy`, which would count the wait. " +
		"LADO does not stop a run that hangs, and every other worker waits behind it.\n")
	b.WriteString("  - In Claude Code, run it in the background with both `run_in_background: true` and `timeout: 7200000`: the wait can be longer than a foreground command, or a background command without that timeout, may take. " +
		"While it waits it prints its place in line and what runs ahead of it. LADO does not take the wait for a stall, and moves your deadline by it. " +
		"The command hook refuses a heavy command that is not wrapped this way, or that is wrapped without both, and names the form to use.\n")
	return b.String()
}
