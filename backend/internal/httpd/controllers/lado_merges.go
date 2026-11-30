package controllers

// LADO fork: the Merge button of an approved head (GitHub issue #31,
// docs/LJY-PRD/adr/0015-merge-on-integration-approval.md). It reads the raw
// body first, because its presence proof signs the body's sha256.

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
)

// LadoMergeService is LADO's merge of approved heads as the controller sees
// it (*ladomerge.Service).
type LadoMergeService interface {
	RequestMerge(ctx context.Context, req domain.LadoMergeRequest, presence func(action, subject string) (domain.LadoPresenceProof, error)) (domain.LadoIntegrationMerge, error)
}

const ladoIntegrationMergePath = "/api/v1/lado/executions/{sessionId}/integration-merge"

// registerMerges mounts the Merge button's route.
func (c *LadoController) registerMerges(r chi.Router) {
	r.Post("/lado/executions/{sessionId}/integration-merge", c.mergeIntegration)
}

func (c *LadoController) mergeIntegration(w http.ResponseWriter, r *http.Request) {
	if c.Merges == nil {
		apispec.NotImplemented(w, r, "POST", ladoIntegrationMergePath)
		return
	}
	body, ok := readLadoPresenceBody(w, r, maxLadoPresenceBody)
	if !ok {
		return
	}
	var req MergeLadoIntegrationRequest
	if !decodeLadoBytes(w, r, body, &req) {
		return
	}
	in := domain.LadoMergeRequest{SessionID: ladoSessionID(r), PRURL: req.PRURL, HeadSHA: req.HeadSHA, DryRun: req.DryRun}
	var presence func(action, subject string) (domain.LadoPresenceProof, error)
	// A check alone needs no confirmation, so it never checks one.
	if !req.DryRun {
		presence = c.presenceCheck(r, body)
	}
	m, err := c.Merges.RequestMerge(r.Context(), in, presence)
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	status := http.StatusAccepted
	if req.DryRun {
		status = http.StatusOK
	}
	envelope.WriteJSON(w, status, ladoIntegrationMergeResponse(&m))
}
