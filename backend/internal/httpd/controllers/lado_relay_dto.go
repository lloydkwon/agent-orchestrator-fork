package controllers

// LADO fork: DTOs of relaying a developer's instruction to a running worker
// (issue #49) and of the developer's confirmation of a terminal
// orchestrator's relay (issue #41). Times are RFC 3339.

import "time"

// LadoRelayIDParam names a relay in the path.
type LadoRelayIDParam struct {
	RelayID string `path:"relayId" description:"LADO relay id (lado-relay-…)."`
}

// CreateLadoRelayRequest asks LADO to relay a developer's instruction to a
// running worker of a task.
type CreateLadoRelayRequest struct {
	SessionID       string `json:"sessionId" description:"The orchestrator asking (AO_SESSION_ID); it must be a live orchestrator of a project in LADO mode. A Chat orchestrator's relay is delivered at once; a terminal orchestrator's waits until the developer sends it in the AO app or on the phone."`
	Task            string `json:"task" description:"The task: its id (lado-task-…), an issue number (#49 or 49) or a canonical issue id of the orchestrator's project."`
	WorkerSessionID string `json:"workerSessionId,omitempty" description:"The worker to relay to, an execution of the task; omitted picks the task's one live worker."`
	Message         string `json:"message" description:"The instruction the worker receives; best the developer's own words."`
	Evidence        string `json:"evidence" description:"The developer's sentence the instruction rests on, quoted as the developer typed it in the orchestrator's conversation. LADO matches it against a Chat orchestrator's conversation; a terminal orchestrator's quote is shown to the developer as it is."`
	OutsidePlan     bool   `json:"outsidePlan,omitempty" description:"The orchestrator marks the instruction as leaving the approved plan (a new step or another path)."`
}

// LadoRelayResponse is one relay of a developer's instruction to a worker.
type LadoRelayResponse struct {
	ID                    string     `json:"id"`
	TaskID                string     `json:"taskId"`
	ProjectID             string     `json:"projectId"`
	OrchestratorSessionID string     `json:"orchestratorSessionId" description:"The orchestrator that asked for the relay."`
	WorkerSessionID       string     `json:"workerSessionId" description:"The execution worker it is for."`
	WorkerRole            string     `json:"workerRole,omitempty" enum:"part,merge,integration" description:"What the worker does in a task split into parts; omitted for a task's one worker."`
	PartID                string     `json:"partId,omitempty" description:"The part of a part or merge worker."`
	Instruction           string     `json:"instruction" description:"What the worker is told."`
	Evidence              string     `json:"evidence" description:"The developer's sentence the instruction rests on, as the orchestrator quoted it."`
	EvidenceMessageID     string     `json:"evidenceMessageId" description:"The developer's message of the orchestrator's conversation that contains the evidence; empty for a terminal orchestrator's relay, which the developer confirms instead."`
	EvidenceAt            *time.Time `json:"evidenceAt,omitempty" description:"When the developer wrote that message; omitted for a terminal orchestrator's relay."`
	BeyondEvidence        bool       `json:"beyondEvidence" description:"The instruction is not part of the developer's message; the worker was told to judge by the developer's words."`
	OutsidePlan           bool       `json:"outsidePlan" description:"The instruction may leave the approved plan; outsidePlanReasons say why."`
	OutsidePlanReasons    []string   `json:"outsidePlanReasons"`
	State                 string     `json:"state" enum:"sending,delivered,failed,awaiting_confirmation,rejected,expired" description:"awaiting_confirmation: a terminal orchestrator's relay waits until the developer sends it in the AO app or on the phone; rejected: the developer rejected it; expired: nobody confirmed it before confirmBy."`
	Failure               string     `json:"failure,omitempty" description:"Why a failed relay was not delivered."`
	CreatedAt             time.Time  `json:"createdAt"`
	DeliveredAt           *time.Time `json:"deliveredAt,omitempty"`
	ConfirmBy             *time.Time `json:"confirmBy,omitempty" description:"Until when the developer can send a relay that needs a confirmation; omitted for a Chat orchestrator's relay."`
	ConfirmedAt           *time.Time `json:"confirmedAt,omitempty" description:"When the developer sent it in the app."`
	ConfirmedBy           string     `json:"confirmedBy,omitempty" description:"Who confirmed it: the presence proof's actor (human, human:passkey:<fingerprint>)."`
	ClosedAt              *time.Time `json:"closedAt,omitempty" description:"When a relay was rejected or expired."`
	ClosedBy              string     `json:"closedBy,omitempty" description:"Who rejected it (api for the desktop app, human:passkey:<fingerprint> for the phone), or lado when it expired."`
}

// LadoRelayDetailResponse is one relay with its task's issue, what the
// confirmation window shows.
type LadoRelayDetailResponse struct {
	Relay      LadoRelayResponse `json:"relay"`
	IssueRef   string            `json:"issueRef" description:"The task's canonical issue id."`
	IssueTitle string            `json:"issueTitle" description:"The issue's title as LADO last read it."`
}

// ConfirmLadoRelayRequest is the developer's Send of a relay that waits for
// a confirmation. The presence proof signs this body, so it covers the
// worker and the instruction as the developer saw them.
type ConfirmLadoRelayRequest struct {
	WorkerSessionID   string `json:"workerSessionId" description:"The worker the confirmation window showed."`
	InstructionSHA256 string `json:"instructionSha256" description:"The sha256 (lowercase hex) of the instruction's UTF-8 bytes as the window showed it."`
}

// LadoRelayListResponse is a task's relays, newest first.
type LadoRelayListResponse struct {
	Relays []LadoRelayResponse `json:"relays"`
}
