package ladoqueue

// The final report of each LADO worker task (#80). Upstream PR 9334 gave AO's
// worker role a "Background Work and Monitoring" section
// (session_manager/prompt.go): report when the task is done, tell the human
// when no orchestrator is attached, and stop the task's monitors after the
// final report. From upstream v0.16.3 the role also ends the turn once the
// pull request is open and starts no CI watcher unless asked (#114). A LADO
// worker gets that role too, but its task differs: LADO reads
// `ao report --done` whether or not an orchestrator is attached (a part is
// merged on that report), a passing CI sends the worker no message, so one
// that ends its turn to wait for CI without a Monitor never reports, and
// part, merge and resolve workers have no CI of their own to wait for. These
// rules are each task's own and more specific than the role's section, which
// stays as upstream wrote it.
const (
	// finalReportWithPullRequest ends the task of a worker that opens the
	// task's pull requests: a task worker and an integration worker.
	finalReportWithPullRequest = "Your final report is `ao report --done`, whether or not an orchestrator is attached to this project: LADO reads it. " +
		"Send it once every pull request is open and the evidence file is written. " +
		"You may watch the pull request's CI with a Monitor or a background command before you send it, but do not end a turn to wait for CI without one: a passing CI sends you no message. " +
		"When a check fails or review comments arrive after your report, you get a message: fix, push, write the evidence again and report done again. " +
		"After your final report, stop the monitors and background tasks you started for this task; that does not end your session."

	// finalReportWithoutPullRequest ends the task of a part worker and a merge
	// worker, which commit on a branch LADO merges.
	finalReportWithoutPullRequest = "This work has no pull request and no CI of its own: do not wait for CI, and report with `ao report --done` right after you commit, whether or not an orchestrator is attached. " +
		"Stop the monitors and background tasks you started before you report done."

	// finalReportAfterPush ends the task of a resolve worker, which pushes to
	// a pull request another worker opened.
	finalReportAfterPush = "Report done as soon as the push went through, whether or not an orchestrator is attached; do not wait for CI: " +
		"LADO checks the new head and its CI and messages you when a check fails. " +
		"Stop the monitors and background tasks you started for this task once you report done."
)
