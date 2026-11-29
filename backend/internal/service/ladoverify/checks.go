package ladoverify

// LADO fork: the required_checks and commands items (decisions d and e of
// the step 8 plan; docs/LJY-PRD/TDD.md §8.2, §8.4). A worker's report that
// it is done is a claim: these items read only what the CI checks and the
// project's check commands recorded for the PR's head, so a failing required
// check keeps the task Validating whatever the worker said (PRD gate 6).

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// EvaluateRequiredChecks computes the required_checks item of a head whose
// repository runs no CI that LADO can see: EvaluateRequiredChecksCI without
// CI evidence.
func EvaluateRequiredChecks(required []string, named, rulesetRead bool, checks []domain.PullRequestCheck) (domain.LadoVerifyItem, error) {
	return EvaluateRequiredChecksCI(required, named, rulesetRead, checks, CIEvidence{})
}

// CIEvidence is what says that the head's repository runs CI, read only
// for a head without checks while the rules name none (NoChecksReported,
// agent-orchestrator-fork#22). Config are the CI configuration files at the
// head: GitHub Actions workflows or .gitlab-ci.yml. Runs are the CI runs the
// host reports for the head, nil when it could not tell.
type CIEvidence struct {
	Config []string
	Runs   []domain.LadoCIRun
}

// NoChecksReported reports whether the item would pass as none_reported
// without CI evidence: the rules name no check and the head has none but
// lado/integration.
func NoChecksReported(named bool, checks []domain.PullRequestCheck) bool {
	return !named && !slices.ContainsFunc(checks, func(check domain.PullRequestCheck) bool {
		return !strings.EqualFold(check.Name, domain.LadoIntegrationStatusContext)
	})
}

// EvaluateRequiredChecksCI computes the required_checks item from the CI
// checks AO recorded for the head. When the base branch's rules name
// required checks (required and named, as RequiredContexts returns them),
// each name needs checks, compared without case, that passed or were
// skipped: a missing one, or one unknown, queued or in progress, waits as
// checks_pending, and a failed or cancelled one fails as checks_failed. When
// they name none, every recorded check counts the same way. A failure wins
// over a wait. rulesetRead says whether the rules were read this time;
// without a read, required comes from the last good one.
//
// A head without any check while the rules name none goes by ci
// (agent-orchestrator-fork#22): a CI run of the head that ended failing
// fails as ci_not_started, as GitHub's startup_failure; else one still
// running waits as checks_pending; else CI configuration files or runs of
// the head need confirming as ci_not_reported, since the repository runs CI
// and reported nothing; and without them the head passes as none_reported.
// The details then list the evidence, which stays out of them otherwise.
//
// lado/integration never counts and stays out of the details: LADO posts it
// after the approval. The details list the other checks by name, marking
// those the item counted as required.
func EvaluateRequiredChecksCI(required []string, named, rulesetRead bool, checks []domain.PullRequestCheck, ci CIEvidence) (domain.LadoVerifyItem, error) {
	details := domain.LadoRequiredChecksDetails{Required: required, RulesetRead: rulesetRead}
	isRequired := func(name string) bool {
		return !named || slices.ContainsFunc(required, func(r string) bool { return strings.EqualFold(r, name) })
	}
	failed, waiting := false, false
	for _, check := range checks {
		if strings.EqualFold(check.Name, domain.LadoIntegrationStatusContext) {
			continue
		}
		counted := isRequired(check.Name)
		details.Checks = append(details.Checks, domain.LadoVerifyCheck{Name: check.Name, Status: string(check.Status), Required: counted})
		if !counted {
			continue
		}
		switch requiredCheckOutcome(check.Status) {
		case domain.LadoVerifyFail:
			failed = true
		case domain.LadoVerifyWait:
			waiting = true
		}
	}
	if named {
		for _, name := range required {
			if !slices.ContainsFunc(details.Checks, func(c domain.LadoVerifyCheck) bool { return strings.EqualFold(c.Name, name) }) {
				waiting = true
			}
		}
	}
	// The record's hash covers the details: list the checks in one order
	// whatever order they were read in.
	slices.SortStableFunc(details.Checks, func(a, b domain.LadoVerifyCheck) int { return strings.Compare(a.Name, b.Name) })

	outcome, code := domain.LadoVerifyPass, ""
	switch {
	case failed:
		outcome, code = domain.LadoVerifyFail, domain.LadoCodeChecksFailed
	case waiting:
		outcome, code = domain.LadoVerifyWait, domain.LadoCodeChecksPending
	case !named && len(details.Checks) == 0:
		outcome, code = ciOutcome(ci)
		details.CIConfig, details.CIRuns = ciListed(ci)
	}
	return domain.NewLadoVerifyItem(domain.LadoVerifyRequiredChecks, outcome, code, details)
}

// ciOutcome is what CI evidence says of a head without checks: a run that
// ended failing fails, else a running one waits, else any evidence needs
// confirming, and none passes.
func ciOutcome(ci CIEvidence) (domain.LadoVerifyOutcome, string) {
	inState := func(state string) bool {
		return slices.ContainsFunc(ci.Runs, func(run domain.LadoCIRun) bool { return run.State == state })
	}
	switch {
	case inState(domain.LadoCIRunFailed):
		return domain.LadoVerifyFail, domain.LadoCodeCINotStarted
	case inState(domain.LadoCIRunRunning):
		return domain.LadoVerifyWait, domain.LadoCodeChecksPending
	case len(ci.Config) > 0 || len(ci.Runs) > 0:
		return domain.LadoVerifyConfirm, domain.LadoCodeCINotReported
	default:
		return domain.LadoVerifyPass, domain.LadoCodeNoneReported
	}
}

// ciListed are the CI configuration files in path order and the runs by
// name, state and status, the first domain.LadoCIListMax of each, nil when
// there are none: the record's hash covers them, whatever order they were
// read in.
func ciListed(ci CIEvidence) ([]string, []domain.LadoCIRun) {
	var config []string
	if len(ci.Config) > 0 {
		config = slices.Clone(ci.Config)
		slices.Sort(config)
		config = slices.Compact(config)
		config = config[:min(len(config), domain.LadoCIListMax)]
	}
	var runs []domain.LadoCIRun
	if len(ci.Runs) > 0 {
		runs = slices.Clone(ci.Runs)
		slices.SortFunc(runs, func(a, b domain.LadoCIRun) int {
			return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.State, b.State), strings.Compare(a.Status, b.Status))
		})
		runs = runs[:min(len(runs), domain.LadoCIListMax)]
	}
	return config, runs
}

// requiredCheckOutcome is what one CI check's status says: passed or
// skipped passes, failed or cancelled fails, and unknown, queued or in
// progress waits.
func requiredCheckOutcome(status domain.PRCheckStatus) domain.LadoVerifyOutcome {
	switch status {
	case domain.PRCheckPassed, domain.PRCheckSkipped:
		return domain.LadoVerifyPass
	case domain.PRCheckFailed, domain.PRCheckCancelled:
		return domain.LadoVerifyFail
	default:
		return domain.LadoVerifyWait
	}
}

// CommandsInput is what the commands item reads.
type CommandsInput struct {
	// Commands are the project's check commands, in order.
	Commands []domain.LadoCheckCommand
	// Runs are the check runs of this head, in start order.
	Runs []domain.LadoCheckRun
	// RequiredNamed says whether the base branch's rules name required
	// checks (RequiredContexts).
	RequiredNamed bool
	// WorktreeCode is WorktreeCheck's answer: empty when the next command
	// can run in the execution's worktree, else worktree_missing,
	// worktree_not_at_head, worktree_dirty or worktree_changed.
	WorktreeCode string
	// Dirty and DirtyCount are WorktreeCheck's paths for worktree_dirty:
	// the first domain.LadoDirtyFilesMax and how many there are.
	Dirty      []string
	DirtyCount int
}

// EvaluateCommands computes the commands item. Without commands it passes as
// none_configured when the rules name required checks, and needs confirming
// as no_tests otherwise: nothing would test the head.
//
// Each command is judged by its newest run of the head, matched by name and
// text, so a run of a command whose text changed since does not count: a
// passed run passes, a running one waits as commands_running, a timed-out
// one fails as command_timed_out, and a failed one or one that could not
// start fails as commands_failed. A command without a run, or whose newest
// run was cancelled, runs next: it waits as commands_running while the
// worktree is ready, else as worktree_not_at_head, worktree_dirty or
// worktree_changed, and fails as worktree_missing without a worktree. A
// failure wins over a wait; the first command in order names the code. The
// details list each command with the hash of its text and its newest run,
// and for worktree_dirty the paths that keep the worktree from being clean.
func EvaluateCommands(in CommandsInput) (domain.LadoVerifyItem, error) {
	switch in.WorktreeCode {
	case "", domain.LadoCodeWorktreeMissing, domain.LadoCodeWorktreeNotAtHead, domain.LadoCodeWorktreeDirty, domain.LadoCodeWorktreeChanged:
	default:
		return domain.LadoVerifyItem{}, fmt.Errorf("evaluate the check commands: unknown worktree code %q", in.WorktreeCode)
	}
	if len(in.Commands) == 0 {
		if in.RequiredNamed {
			return domain.NewLadoVerifyItem(domain.LadoVerifyCommands, domain.LadoVerifyPass, domain.LadoCodeNoneConfigured, domain.LadoCommandsDetails{})
		}
		return domain.NewLadoVerifyItem(domain.LadoVerifyCommands, domain.LadoVerifyConfirm, domain.LadoCodeNoTests, domain.LadoCommandsDetails{})
	}
	var details domain.LadoCommandsDetails
	if in.WorktreeCode == domain.LadoCodeWorktreeDirty {
		details.Dirty = slices.Clone(in.Dirty[:min(len(in.Dirty), domain.LadoDirtyFilesMax)])
		details.DirtyCount = max(in.DirtyCount, len(in.Dirty))
	}
	failCode, waitCode := "", ""
	for _, command := range in.Commands {
		entry := domain.LadoVerifyCommandRun{Name: command.Name, CommandSHA256: domain.LadoCheckCommandSHA256(command.Command)}
		run, ran := newestCheckRun(in.Runs, command)
		if ran {
			entry.CheckRunID, entry.Status, entry.ExitCode = run.ID, string(run.Status), run.ExitCode
			if !run.FinishedAt.IsZero() {
				entry.DurationMS = max(run.FinishedAt.Sub(run.StartedAt).Milliseconds(), 0)
			}
		}
		details.Runs = append(details.Runs, entry)
		outcome, code, err := commandOutcome(run, ran, in.WorktreeCode)
		if err != nil {
			return domain.LadoVerifyItem{}, fmt.Errorf("evaluate the check commands: %w", err)
		}
		switch {
		case outcome == domain.LadoVerifyFail && failCode == "":
			failCode = code
		case outcome == domain.LadoVerifyWait && waitCode == "":
			waitCode = code
		}
	}
	switch {
	case failCode != "":
		return domain.NewLadoVerifyItem(domain.LadoVerifyCommands, domain.LadoVerifyFail, failCode, details)
	case waitCode != "":
		return domain.NewLadoVerifyItem(domain.LadoVerifyCommands, domain.LadoVerifyWait, waitCode, details)
	default:
		return domain.NewLadoVerifyItem(domain.LadoVerifyCommands, domain.LadoVerifyPass, "", details)
	}
}

// CommandsToRun returns the commands the head still needs a run of, in
// order: those without a run of their name and text and those whose newest
// such run was cancelled, as EvaluateCommands counts them.
func CommandsToRun(commands []domain.LadoCheckCommand, runs []domain.LadoCheckRun) []domain.LadoCheckCommand {
	var due []domain.LadoCheckCommand
	for _, command := range commands {
		if run, ran := newestCheckRun(runs, command); !ran || run.Status == domain.LadoCheckRunCancelled {
			due = append(due, command)
		}
	}
	return due
}

// newestCheckRun returns the run of command, by its name and text, that
// started last; of runs that started at the same time, the later one in the
// list. A run of the same name with other text is another command's.
func newestCheckRun(runs []domain.LadoCheckRun, command domain.LadoCheckCommand) (domain.LadoCheckRun, bool) {
	var newest domain.LadoCheckRun
	found := false
	for _, run := range runs {
		if run.Name == command.Name && run.Command == command.Command && (!found || !run.StartedAt.Before(newest.StartedAt)) {
			newest, found = run, true
		}
	}
	return newest, found
}

// commandOutcome is what one command's newest run says, ran false when it
// has none.
func commandOutcome(run domain.LadoCheckRun, ran bool, worktreeCode string) (domain.LadoVerifyOutcome, string, error) {
	if !ran || run.Status == domain.LadoCheckRunCancelled {
		// The command runs next, once the worktree is ready.
		switch worktreeCode {
		case domain.LadoCodeWorktreeMissing:
			return domain.LadoVerifyFail, worktreeCode, nil
		case domain.LadoCodeWorktreeNotAtHead, domain.LadoCodeWorktreeDirty, domain.LadoCodeWorktreeChanged:
			return domain.LadoVerifyWait, worktreeCode, nil
		}
		return domain.LadoVerifyWait, domain.LadoCodeCommandsRunning, nil
	}
	switch run.Status {
	case domain.LadoCheckRunPassed:
		return domain.LadoVerifyPass, "", nil
	case domain.LadoCheckRunRunning:
		return domain.LadoVerifyWait, domain.LadoCodeCommandsRunning, nil
	case domain.LadoCheckRunTimedOut:
		return domain.LadoVerifyFail, domain.LadoCodeCommandTimedOut, nil
	case domain.LadoCheckRunFailed, domain.LadoCheckRunError:
		return domain.LadoVerifyFail, domain.LadoCodeCommandsFailed, nil
	}
	return "", "", fmt.Errorf("check run %s has status %q", run.ID, run.Status)
}
