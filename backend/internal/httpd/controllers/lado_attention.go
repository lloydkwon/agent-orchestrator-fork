package controllers

// LADO fork: a project's attention lists (agent-orchestrator-fork#46), what
// `ao lado todo` prints and the orchestrator reads before it tells the
// developer that something waits, runs or merged.

import (
	"context"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
)

// LadoAttentionService computes a project's attention lists
// (*ladoattention.Service).
type LadoAttentionService interface {
	Project(ctx context.Context, projectID domain.ProjectID) (domain.LadoAttention, error)
}

const ladoAttentionPath = "/api/v1/lado/projects/{projectId}/attention"

func (c *LadoController) registerAttention(r chi.Router) {
	r.Get("/lado/projects/{projectId}/attention", c.getProjectAttention)
}

func (c *LadoController) getProjectAttention(w http.ResponseWriter, r *http.Request) {
	if c.Attention == nil {
		apispec.NotImplemented(w, r, http.MethodGet, ladoAttentionPath)
		return
	}
	att, err := c.Attention.Project(r.Context(), ladoProjectID(r))
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ladoAttentionResponse(att, time.Local))
}

// ladoAttentionResponse is the lists as the API sends them, the status line's
// time in loc.
func ladoAttentionResponse(att domain.LadoAttention, loc *time.Location) LadoAttentionResponse {
	return LadoAttentionResponse{
		ProjectID:  string(att.ProjectID),
		ComputedAt: att.ComputedAt.UTC(),
		Archived:   att.Archived,
		LadoMode:   att.LadoMode,
		Human:      ladoAttentionItems(att.Human),
		InProgress: ladoAttentionItems(att.InProgress),
		Recent:     ladoAttentionItems(att.Recent),
		Lanes: LadoAttentionLanesResponse{
			Plan:       att.Lanes[domain.LadoLanePlan],
			PlanReview: att.Lanes[domain.LadoLanePlanReview],
			Queued:     att.Lanes[domain.LadoLaneQueued],
			Board:      att.Lanes[domain.LadoLaneBoard],
		},
		StatusLine: att.StatusLine(loc),
	}
}

func ladoAttentionItems(items []domain.LadoAttentionItem) []LadoAttentionItemResponse {
	out := make([]LadoAttentionItemResponse, 0, len(items))
	for _, item := range items {
		out = append(out, ladoAttentionItem(item))
	}
	return out
}

func ladoAttentionItem(item domain.LadoAttentionItem) LadoAttentionItemResponse {
	prs := make([]LadoAttentionPRResponse, 0, len(item.PRs))
	for _, pr := range item.PRs {
		prs = append(prs, LadoAttentionPRResponse{Number: pr.Number, URL: pr.URL})
	}
	resp := LadoAttentionItemResponse{
		Kind:   string(item.Kind),
		Label:  item.Kind.Label(),
		TaskID: string(item.TaskID),
		Issue: LadoAttentionIssueResponse{
			Ref: string(item.IssueRef), Number: item.IssueNumber, Title: item.Title, URL: item.IssueURL,
		},
		PRs:            prs,
		State:          string(item.State),
		Reason:         item.Reason,
		ReasonText:     item.ReasonText(),
		Action:         string(item.Action()),
		ActionText:     item.Action().Text(),
		Lane:           string(item.Lane),
		SessionID:      string(item.SessionID),
		RelayID:        string(item.RelayID),
		RevisionNumber: item.RevisionNumber,
		NoCIResult:     item.NoCIResult,
	}
	if !item.Since.IsZero() {
		since := item.Since.UTC()
		resp.Since = &since
	}
	if !item.ConfirmBy.IsZero() {
		confirmBy := item.ConfirmBy.UTC()
		resp.ConfirmBy = &confirmBy
	}
	if item.Parts.Total > 0 {
		resp.Parts = &LadoTaskPartsSummaryResponse{Total: item.Parts.Total, Merged: item.Parts.Merged}
	}
	return resp
}
