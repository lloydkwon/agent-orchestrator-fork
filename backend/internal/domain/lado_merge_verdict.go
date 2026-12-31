package domain

// LADO fork (#115, LJY 포크 PR 274·279): whether a LADO execution's open
// PRs can merge now, as the developer reads it on sessions and in the
// ready_to_merge notification. It only lowers what PR facts say; the merge
// gate and the integration approval decide on their own. The rule follows
// this fork's merge flow (docs/LJY-PRD/adr/0015-merge-on-integration-approval.md):
// an execution is ready only while a person acts next, with the integration
// approval or with the Merge button of a head approved without merging.

import "slices"

// Reasons a verdict adds to the execution's own (LadoExecution.State). One
// held behind an earlier task carries LadoMergeReasonEarlierOverlap.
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
// or merged now, with the execution's state and reason. Earlier names the
// task it waits behind, set with LadoMergeReasonEarlierOverlap (HeldBehind).
type LadoMergeVerdict struct {
	Ready   bool              `json:"ready"`
	State   LadoTaskState     `json:"state" enum:"draft,planned,review_required,blocked,approved,queued,dispatching,running,validating,integration_pending,integrating,failed,completed,cancelled,closed_unmerged"`
	Reason  string            `json:"reason,omitempty"`
	Earlier *LadoMergeEarlier `json:"earlier,omitempty"`
}

// LadoMergeEarlier is the open PR of a task created earlier that a verdict
// waits behind: that task's issue number and the PR.
type LadoMergeEarlier struct {
	Issue    int    `json:"issue,omitempty"`
	PRNumber int    `json:"prNumber,omitempty"`
	PRURL    string `json:"prUrl,omitempty"`
}

// LadoMergeUnreadable is the verdict of a LADO session whose state could not
// be read: never ready.
func LadoMergeUnreadable() LadoMergeVerdict {
	return LadoMergeVerdict{State: LadoTaskValidating, Reason: LadoMergeStateUnreadable}
}

// AwaitsPerson reports whether a person acts next on the execution: it is
// ready, waiting for the integration approval or for the Merge button. Only
// such an execution is asked whether an earlier task comes first.
func (v LadoMergeVerdict) AwaitsPerson() bool {
	return v.Ready && (v.State == LadoTaskIntegrationPending || v.State == LadoTaskIntegrating)
}

// HeldBehind is the verdict once an earlier task's open PR changes the same
// paths: not ready, for LadoMergeReasonEarlierOverlap, naming that task and
// PR from reason.
func (v LadoMergeVerdict) HeldBehind(reason LadoMergeReason) LadoMergeVerdict {
	return LadoMergeVerdict{
		State:   v.State,
		Reason:  LadoMergeReasonEarlierOverlap,
		Earlier: &LadoMergeEarlier{Issue: reason.Issue, PRNumber: reason.PRNumber, PRURL: reason.PRURL},
	}
}

// openPRs are the execution's tracked PRs that are neither merged nor
// closed, in merge order.
func (e LadoExecution) openPRs() []LadoExecutionTrackedPR {
	return slices.DeleteFunc(e.TrackedPRs(), func(pr LadoExecutionTrackedPR) bool {
		return pr.PR.URL == "" || pr.PR.Merged || pr.PR.Closed
	})
}

// HasOpenPR reports whether the execution has a PR that is neither merged nor
// closed: only such an execution has a merge verdict.
func (e LadoExecution) HasOpenPR() bool {
	return len(e.openPRs()) > 0
}

// MergeApprovedHeads are the approved heads of an Integrating execution's
// open PRs whose pre-merge SQL decides the verdict: those LADO merges once it
// applied their SQL (LadoMergeDBChange) and those approved before merges
// were recorded (#31). Other executions and heads have none.
func (e LadoExecution) MergeApprovedHeads() []LadoExecutionPR {
	if state, _ := e.State(); state != LadoTaskIntegrating {
		return nil
	}
	var heads []LadoExecutionPR
	for _, pr := range e.openPRs() {
		merge := pr.Integration.MergeState
		if pr.PR.HeadSHA != "" && pr.Integration.HeadApproved && (merge == LadoMergeDBChange || merge == "") {
			heads = append(heads, pr.PR)
		}
	}
	return heads
}

// LadoMergeVerdictOf is the execution's verdict: ready while it waits for
// the integration approval, or is Integrating and none of its open PRs holds
// it (ladoMergeHold). The first PR in merge order that does gives the
// reason. dbPending says that an approved head (MergeApprovedHeads) still
// has pre-merge SQL to apply. Every other state is not ready, with the
// execution's own reason.
func LadoMergeVerdictOf(e LadoExecution, dbPending bool) LadoMergeVerdict {
	state, reason := e.State()
	switch state {
	case LadoTaskIntegrationPending:
		return LadoMergeVerdict{Ready: true, State: state, Reason: reason}
	case LadoTaskIntegrating:
		for _, pr := range e.openPRs() {
			_, own := e.TrackedPRState(pr)
			if hold := ladoMergeHold(own, pr.Integration.MergeState, dbPending); hold != "" {
				return LadoMergeVerdict{State: state, Reason: hold}
			}
		}
		return LadoMergeVerdict{Ready: true, State: state, Reason: reason}
	}
	return LadoMergeVerdict{State: state, Reason: reason}
}

// ladoMergeHold is why one approved open PR cannot be merged by a person
// now, "" when it can: reason is the PR's own (LadoExecution.TrackedPRState)
// and merge where LADO's merge of its head stands. A head waiting for the
// Merge button holds nothing. One LADO merges, whose merge stopped or whose
// status is not posted holds with its reason. Without a reason, a head LADO
// merges after its SQL (LadoMergeDBChange) holds as db_change_pending while
// SQL is left and as merging after; one the host already merged, its PR
// still observed open, holds as merging; and one approved before merges were
// recorded (#31) holds only while SQL is left.
func ladoMergeHold(reason string, merge LadoMergeState, dbPending bool) string {
	switch {
	case reason == LadoIntegratingMergeWaiting:
		return ""
	case reason != "":
		return reason
	case merge == LadoMergeMerged:
		return LadoIntegratingMerging
	case dbPending:
		return LadoMergeDBChangePending
	case merge == LadoMergeDBChange:
		return LadoIntegratingMerging
	}
	return ""
}

// LadoProjectExecution is an execution with the project of its task.
type LadoProjectExecution struct {
	ProjectID ProjectID
	Execution LadoExecution
}
