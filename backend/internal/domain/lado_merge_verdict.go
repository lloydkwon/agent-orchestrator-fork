package domain

// LADO fork (#115, LJY 포크 PR 274·279): whether a LADO execution's open
// PRs can merge now, as the developer reads it on sessions and in the
// ready_to_merge notification. It only lowers what PR facts say; the merge
// gate and the integration approval decide on their own.

// Reasons a verdict adds to the execution's own (LadoExecution.State).
const (
	// LadoMergeDBChangePending means an approved head still has pre-merge
	// SQL LADO has not applied.
	LadoMergeDBChangePending = "db_change_pending"
	// LadoMergeStateUnreadable means the LADO state could not be read.
	LadoMergeStateUnreadable = "merge_state_unreadable"
)

// DisplayMergeOnHold is the session phrase shown in place of Mergeable or
// Approved while its LADO execution cannot merge yet.
const DisplayMergeOnHold DisplayStatus = "Merge on hold"

// LadoMergeVerdict says whether a LADO execution's open PRs can be approved
// or merged now, with the execution's state and reason.
type LadoMergeVerdict struct {
	Ready  bool          `json:"ready"`
	State  LadoTaskState `json:"state" enum:"draft,planned,review_required,blocked,approved,queued,dispatching,running,validating,integration_pending,integrating,failed,completed,cancelled,closed_unmerged"`
	Reason string        `json:"reason,omitempty"`
}

// LadoMergeUnreadable is the verdict of a LADO session whose state could not
// be read: never ready.
func LadoMergeUnreadable() LadoMergeVerdict {
	return LadoMergeVerdict{State: LadoTaskValidating, Reason: LadoMergeStateUnreadable}
}

// HasOpenPR reports whether the execution has a PR that is neither merged nor
// closed: only such an execution has a merge verdict.
func (e LadoExecution) HasOpenPR() bool {
	for _, pr := range e.TrackedPRs() {
		if pr.PR.URL != "" && !pr.PR.Merged && !pr.PR.Closed {
			return true
		}
	}
	return false
}

// MergeApprovedHeads are the open PRs whose approved heads decide the verdict
// once the execution is Integrating without a reason: their pre-merge SQL
// must be applied before it is ready. Other executions have none.
func (e LadoExecution) MergeApprovedHeads() []LadoExecutionPR {
	if state, reason := e.State(); state != LadoTaskIntegrating || reason != "" {
		return nil
	}
	var heads []LadoExecutionPR
	for _, pr := range e.TrackedPRs() {
		if pr.PR.URL != "" && pr.PR.HeadSHA != "" && !pr.PR.Merged && !pr.PR.Closed && pr.Integration.HeadApproved {
			heads = append(heads, pr.PR)
		}
	}
	return heads
}

// LadoMergeVerdictOf is the execution's verdict: ready while it waits for
// the integration approval, or is Integrating without a reason and
// dbPending is false. dbPending says that an approved head
// (MergeApprovedHeads) still has pre-merge SQL to apply.
func LadoMergeVerdictOf(e LadoExecution, dbPending bool) LadoMergeVerdict {
	state, reason := e.State()
	verdict := LadoMergeVerdict{State: state, Reason: reason}
	switch {
	case state == LadoTaskIntegrationPending:
		verdict.Ready = true
	case state == LadoTaskIntegrating && reason == "" && dbPending:
		verdict.Reason = LadoMergeDBChangePending
	case state == LadoTaskIntegrating && reason == "":
		verdict.Ready = true
	}
	return verdict
}

// LadoProjectExecution is an execution with the project of its task.
type LadoProjectExecution struct {
	ProjectID ProjectID
	Execution LadoExecution
}
