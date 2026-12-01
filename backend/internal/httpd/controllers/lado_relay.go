package controllers

// LADO fork: the routes an orchestrator relays a developer's instruction to a
// running worker through, and the task window reads the relays from (issue
// #49, docs/LJY-PRD/adr/0011-worker-relay.md). Like the rest of /api/v1/lado,
// they serve the loopback listener only. The daemon's ladorelay service does
// every check; the worker gate still refuses an orchestrator's own ao send.
//
// A terminal orchestrator's relay waits for the developer's confirmation
// (issue #41): the app reads it, sends it with a presence proof over the
// confirm route's body, or rejects it. Only the AO desktop app and the phone
// approval hold what signs a proof, so an orchestrator, a worker or the CLI
// cannot confirm one.

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladorelay"
)

// LadoRelayService relays developer instructions to workers.
// *ladorelay.Service implements it.
type LadoRelayService interface {
	Relay(ctx context.Context, req ladorelay.Request) (domain.LadoRelay, error)
	List(ctx context.Context, taskID domain.LadoTaskID) ([]domain.LadoRelay, error)
	Get(ctx context.Context, id domain.LadoRelayID) (domain.LadoRelay, domain.LadoTask, error)
	Confirm(ctx context.Context, req ladorelay.ConfirmRequest, presence ladorelay.Presence) (domain.LadoRelay, error)
	Reject(ctx context.Context, id domain.LadoRelayID, actor string) (domain.LadoRelay, error)
}

const (
	ladoRelaysPath     = "/api/v1/lado/relays"
	ladoTaskRelaysPath = "/api/v1/lado/tasks/{taskId}/relays"
	ladoRelayPath      = "/api/v1/lado/relays/{relayId}"
	ladoRelayConfirm   = "/api/v1/lado/relays/{relayId}/confirm"
	ladoRelayReject    = "/api/v1/lado/relays/{relayId}/reject"
	// maxLadoRelayBody fits an instruction and evidence at their limits,
	// every character escaped in JSON.
	maxLadoRelayBody = 128 << 10
)

func (c *LadoController) registerRelay(r chi.Router) {
	r.Post("/lado/relays", c.createRelay)
	r.Get("/lado/tasks/{taskId}/relays", c.listTaskRelays)
	r.Get("/lado/relays/{relayId}", c.getRelay)
	r.Post("/lado/relays/{relayId}/confirm", c.confirmRelay)
	r.Post("/lado/relays/{relayId}/reject", c.rejectRelay)
}

func (c *LadoController) createRelay(w http.ResponseWriter, r *http.Request) {
	if c.Relay == nil {
		apispec.NotImplemented(w, r, "POST", ladoRelaysPath)
		return
	}
	var req CreateLadoRelayRequest
	if !decodeLadoBody(w, r, maxLadoRelayBody, &req) {
		return
	}
	relay, err := c.Relay.Relay(r.Context(), ladorelay.Request{
		SessionID:       domain.SessionID(req.SessionID),
		Task:            req.Task,
		WorkerSessionID: domain.SessionID(req.WorkerSessionID),
		Message:         req.Message,
		Evidence:        req.Evidence,
		OutsidePlan:     req.OutsidePlan,
	})
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	// A relay that waits for the developer's confirmation is accepted, not
	// delivered yet.
	status := http.StatusCreated
	if relay.State == domain.LadoRelayAwaitingConfirmation {
		status = http.StatusAccepted
	}
	envelope.WriteJSON(w, status, ladoRelayResponse(relay))
}

func (c *LadoController) getRelay(w http.ResponseWriter, r *http.Request) {
	if c.Relay == nil {
		apispec.NotImplemented(w, r, "GET", ladoRelayPath)
		return
	}
	relay, task, err := c.Relay.Get(r.Context(), ladoRelayID(r))
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, LadoRelayDetailResponse{
		Relay:      ladoRelayResponse(relay),
		IssueRef:   string(task.IssueRef),
		IssueTitle: task.Issue.Title,
	})
}

// confirmRelay reads the raw body first: the presence proof signs its
// sha256, and the body names the worker and the instruction's sha256 the
// developer saw.
func (c *LadoController) confirmRelay(w http.ResponseWriter, r *http.Request) {
	if c.Relay == nil {
		apispec.NotImplemented(w, r, "POST", ladoRelayConfirm)
		return
	}
	body, ok := readLadoPresenceBody(w, r, maxLadoPresenceBody)
	if !ok {
		return
	}
	var req ConfirmLadoRelayRequest
	if !decodeLadoBytes(w, r, body, &req) {
		return
	}
	relay, err := c.Relay.Confirm(r.Context(), ladorelay.ConfirmRequest{
		RelayID:           ladoRelayID(r),
		WorkerSessionID:   domain.SessionID(req.WorkerSessionID),
		InstructionSHA256: req.InstructionSHA256,
	}, c.presenceCheck(r, body))
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ladoRelayResponse(relay))
}

// rejectRelay closes a waiting relay without presence: it sends nothing.
func (c *LadoController) rejectRelay(w http.ResponseWriter, r *http.Request) {
	if c.Relay == nil {
		apispec.NotImplemented(w, r, "POST", ladoRelayReject)
		return
	}
	relay, err := c.Relay.Reject(r.Context(), ladoRelayID(r), "")
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ladoRelayResponse(relay))
}

func ladoRelayID(r *http.Request) domain.LadoRelayID {
	return domain.LadoRelayID(chi.URLParam(r, "relayId"))
}

func (c *LadoController) listTaskRelays(w http.ResponseWriter, r *http.Request) {
	if c.Relay == nil {
		apispec.NotImplemented(w, r, "GET", ladoTaskRelaysPath)
		return
	}
	relays, err := c.Relay.List(r.Context(), ladoTaskID(r))
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	resp := LadoRelayListResponse{Relays: make([]LadoRelayResponse, 0, len(relays))}
	for _, relay := range relays {
		resp.Relays = append(resp.Relays, ladoRelayResponse(relay))
	}
	envelope.WriteJSON(w, http.StatusOK, resp)
}

func ladoRelayResponse(r domain.LadoRelay) LadoRelayResponse {
	reasons := r.OutsidePlanReasons
	if reasons == nil {
		reasons = []string{}
	}
	return LadoRelayResponse{
		ID:                    string(r.ID),
		TaskID:                string(r.TaskID),
		ProjectID:             string(r.ProjectID),
		OrchestratorSessionID: string(r.OrchestratorSessionID),
		WorkerSessionID:       string(r.WorkerSessionID),
		WorkerRole:            r.WorkerRole,
		PartID:                r.PartID,
		Instruction:           r.Instruction,
		Evidence:              r.Evidence,
		EvidenceMessageID:     r.EvidenceMessageID,
		EvidenceAt:            ladoOptionalUTC(r.EvidenceAt),
		BeyondEvidence:        r.BeyondEvidence,
		OutsidePlan:           r.OutsidePlan,
		OutsidePlanReasons:    reasons,
		State:                 string(r.State),
		Failure:               r.Failure,
		CreatedAt:             r.CreatedAt.UTC(),
		DeliveredAt:           ladoOptionalUTC(r.DeliveredAt),
		ConfirmBy:             ladoOptionalUTC(r.ConfirmBy),
		ConfirmedAt:           ladoOptionalUTC(r.ConfirmedAt),
		ConfirmedBy:           r.ConfirmedBy,
		ClosedAt:              ladoOptionalUTC(r.ClosedAt),
		ClosedBy:              r.ClosedBy,
	}
}
