package controllers

// LADO fork: DTOs of a project's attention lists (agent-orchestrator-fork#46):
// what LADO work needs from the developer now, what runs and what completed
// lately. Times are RFC 3339.

import "time"

// LadoAttentionResponse is a project's attention lists as of computedAt.
type LadoAttentionResponse struct {
	ProjectID  string    `json:"projectId"`
	ComputedAt time.Time `json:"computedAt" description:"When LADO computed the lists; tell the developer the state as of this time."`
	Archived   bool      `json:"archived" description:"The project is archived: it has no LADO work and the lists are empty."`
	LadoMode   bool      `json:"ladoMode" description:"The project runs in LADO mode. With it off the app shows no lanes, but the lists still tell what LADO's tasks wait for."`
	// Human, InProgress and Recent are sorted by kind, in the order of the
	// kind enum, then the oldest first.
	Human      []LadoAttentionItemResponse `json:"human" description:"What waits for the developer now."`
	InProgress []LadoAttentionItemResponse `json:"inProgress" description:"What LADO or a worker does now: plans being written or waiting for a plan worker slot, approved tasks waiting to start, runs, verification and integration."`
	Recent     []LadoAttentionItemResponse `json:"recent" description:"Work that completed (merged) within the last 24 hours."`
	Lanes      LadoAttentionLanesResponse  `json:"lanes"`
	StatusLine string                      `json:"statusLine" description:"The one line LADO puts after each delivery of its notices to the project's orchestrator, as of computedAt in the daemon's time zone."`
}

// LadoAttentionLanesResponse counts a project's tasks in each lane of the
// desktop app's board.
type LadoAttentionLanesResponse struct {
	Plan       int `json:"plan" description:"Drafts: no plan requested yet, a failed plan request, or an issue closed before any run."`
	PlanReview int `json:"planReview" description:"From the plan request until its approval, approved tasks that need review or are blocked, and failed runs."`
	Queued     int `json:"queued" description:"Approved tasks LADO starts next, and tasks whose parts run before their integration worker starts."`
	Board      int `json:"board" description:"Tasks whose worker started; their session cards stand for them. It counts every such task the project keeps, finished ones too, so it can exceed the session cards the board shows."`
}

// LadoAttentionItemResponse is one entry of the attention lists.
type LadoAttentionItemResponse struct {
	Kind       string                     `json:"kind" enum:"plan_approval,approve_again,plan_invalid,plan_failed,integration_approval,merge,worker_input,relay_confirmation,conflict,blocked,failed,plan_writing,plan_waiting,queued,dispatching,running,validating,integrating,completed" description:"What the item is about. The developer's: plan_approval (a plan revision waits for its approval), approve_again (the approval no longer holds, see reason; issue_edited needs a new plan), plan_invalid, plan_failed, integration_approval (an open PR's head waits for its integration approval), merge (approved only, or LADO's merge stopped: the Merge button), worker_input (a worker waits for the developer's decision or input), relay_confirmation (an orchestrator's instruction to a worker waits for the developer's Send), conflict, blocked, failed. In progress: plan_writing, plan_waiting (the plan worker has not started: it waits for a slot, see reason, or, without a reason, LADO has not taken the request yet), queued, dispatching, running, validating, integrating. Recent: completed."`
	Label      string                     `json:"label" description:"The kind in Korean, as the notices say it."`
	TaskID     string                     `json:"taskId"`
	Issue      LadoAttentionIssueResponse `json:"issue"`
	PRs        []LadoAttentionPRResponse  `json:"prs" description:"The run's open pull requests the item is about, in merge order; the merged ones for completed work; empty before a PR."`
	State      string                     `json:"state" description:"The task's state, as the task routes send it."`
	Reason     string                     `json:"reason,omitempty" description:"The task's stateReason; for plan_writing the plan worker's phase, for plan_waiting why it waits."`
	ReasonText string                     `json:"reasonText,omitempty" description:"The reason in Korean."`
	Since      *time.Time                 `json:"since,omitempty" description:"When the item reached its state, as far as LADO records it; omitted when LADO keeps no time for it."`
	Action     string                     `json:"action,omitempty" enum:"approve_plan,approve_again,request_plan,review_task,approve_integration,merge,answer_worker,confirm_relay,resolve_conflict" description:"What the developer does in the app; omitted for work in progress and recent work."`
	ActionText string                     `json:"actionText,omitempty" description:"The action in Korean."`
	Lane       string                     `json:"lane,omitempty" enum:"plan,plan_review,queued,board" description:"The lane of the desktop app's board that shows the task; board when its session card stands for it."`
	SessionID  string                     `json:"sessionId,omitempty" description:"The worker session the item is about: the one waiting for the developer, the one a relay waits to reach, the plan worker, or the run's."`
	RelayID    string                     `json:"relayId,omitempty" description:"The relay that waits for the developer's confirmation."`
	ConfirmBy  *time.Time                 `json:"confirmBy,omitempty" description:"When the relay that waits for the developer's confirmation expires; omitted for other items."`
	// RevisionNumber is the plan revision a plan item is about.
	RevisionNumber int                           `json:"revisionNumber,omitempty" description:"The plan revision a plan item is about."`
	Parts          *LadoTaskPartsSummaryResponse `json:"parts,omitempty" description:"How many parts the running task has and how many merged."`
	NoCIResult     bool                          `json:"noCiResult,omitempty" description:"An open PR waits for its integration approval with no CI result though its repository runs CI."`
}

// LadoAttentionIssueResponse is the issue an attention item is about.
type LadoAttentionIssueResponse struct {
	Ref    string `json:"ref" description:"The task's canonical issue id."`
	Number int    `json:"number,omitempty" description:"The issue or merge request number; omitted for a task without one."`
	Title  string `json:"title"`
	URL    string `json:"url,omitempty"`
}

// LadoAttentionPRResponse is a pull request an attention item names.
type LadoAttentionPRResponse struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}
