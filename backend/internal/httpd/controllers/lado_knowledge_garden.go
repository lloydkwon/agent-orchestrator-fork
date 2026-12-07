package controllers

// LADO fork: archiving, merging, confirming and the knowledge gardener's
// routes (issue #113, docs/LJY-PRD/adr/0017-knowledge-archive-and-gardener.md).
// The session routes follow the write route: the project comes from the
// session, never from the request, and the store's refusals pass through as
// they are (LADO_KNOWLEDGE_CHANGED keeps details.currentRevision). The
// project routes are the owner's, from the app.

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoknowledge"
)

const (
	ladoKnowledgeArchiveNotePath  = "/api/v1/lado/knowledge/notes/{slug}/archive"
	ladoKnowledgeRestoreNotePath  = "/api/v1/lado/knowledge/notes/{slug}/restore"
	ladoKnowledgeConfirmNotePath  = "/api/v1/lado/knowledge/notes/{slug}/confirm"
	ladoKnowledgeMergesPath       = "/api/v1/lado/knowledge/merges"
	ladoKnowledgeGardenReportPath = "/api/v1/lado/knowledge/garden/report"
	ladoKnowledgeGardenPath       = "/api/v1/lado/projects/{projectId}/knowledge/garden"
	ladoKnowledgeGardenRunsPath   = "/api/v1/lado/projects/{projectId}/knowledge/garden/runs"
	ladoKnowledgeOwnerRestorePath = "/api/v1/lado/projects/{projectId}/knowledge/archive/{slug}/restore"
	// maxLadoKnowledgeSmallBody fits a session id, revisions, a slug and a
	// reason of 500 characters even when JSON escapes every byte.
	maxLadoKnowledgeSmallBody = 32 << 10
	// maxLadoKnowledgeGardenReportBody fits a report of
	// domain.LadoGardenReportMaxBytes (64 KiB) escaped the same way.
	maxLadoKnowledgeGardenReportBody = 512 << 10
)

func (c *LadoController) registerKnowledgeGarden(r chi.Router) {
	r.Post("/lado/knowledge/notes/{slug}/archive", c.archiveKnowledgeNote)
	r.Post("/lado/knowledge/notes/{slug}/restore", c.restoreKnowledgeNote)
	r.Post("/lado/knowledge/notes/{slug}/confirm", c.confirmKnowledgeNote)
	r.Post("/lado/knowledge/merges", c.mergeKnowledgeNotes)
	r.Post("/lado/knowledge/garden/report", c.submitKnowledgeGardenReport)
	r.Put("/lado/projects/{projectId}/knowledge/garden", c.updateKnowledgeGarden)
	r.Post("/lado/projects/{projectId}/knowledge/garden/runs", c.requestKnowledgeGardenRun)
	r.Post("/lado/projects/{projectId}/knowledge/archive/{slug}/restore", c.ownerRestoreKnowledgeNote)
}

// readLadoKnowledgeBody decodes a knowledge request of at most limit bytes.
// A body past the cap is refused with code on field, as for content just
// over its own cap.
func readLadoKnowledgeBody(w http.ResponseWriter, r *http.Request, limit int64, code, field, tooLarge string, out any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			envelope.WriteAPIError(w, r, http.StatusBadRequest, "validation", code, tooLarge, map[string]any{"field": field})
			return false
		}
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Unreadable request body", nil)
		return false
	}
	return decodeLadoBytes(w, r, body, out)
}

// writeLadoKnowledgeMissing refuses a request without a field it needs.
func writeLadoKnowledgeMissing(w http.ResponseWriter, r *http.Request, code, field, message string) {
	envelope.WriteAPIError(w, r, http.StatusBadRequest, "validation", code, message, map[string]any{"field": field})
}

// ladoKnowledgeSessionRevision checks what the archive, restore and confirm
// routes all need: a session and a revision of 1 or more.
func ladoKnowledgeSessionRevision(w http.ResponseWriter, r *http.Request, sessionID string, revision int) bool {
	if strings.TrimSpace(sessionID) == "" {
		writeLadoKnowledgeMissing(w, r, ladoknowledge.CodeInvalidNote, "sessionId", "Send sessionId, the session that changes the note.")
		return false
	}
	if revision < 1 {
		writeLadoKnowledgeMissing(w, r, ladoknowledge.CodeInvalidNote, "baseRevision", "Send baseRevision, the note's revision, 1 or more.")
		return false
	}
	return true
}

func (c *LadoController) archiveKnowledgeNote(w http.ResponseWriter, r *http.Request) {
	if c.Knowledge == nil {
		apispec.NotImplemented(w, r, "POST", ladoKnowledgeArchiveNotePath)
		return
	}
	var req ArchiveLadoKnowledgeNoteRequest
	if !readLadoKnowledgeBody(w, r, maxLadoKnowledgeSmallBody, ladoknowledge.CodeInvalidNote, "reason",
		"A reason is at most 500 characters.", &req) {
		return
	}
	if !ladoKnowledgeSessionRevision(w, r, req.SessionID, req.BaseRevision) {
		return
	}
	if strings.TrimSpace(req.Reason) == "" {
		writeLadoKnowledgeMissing(w, r, ladoknowledge.CodeInvalidNote, "reason", "Send reason, one paragraph on why the note is archived.")
		return
	}
	archived, err := c.Knowledge.Archive(r.Context(), ladoknowledge.ArchiveInput{
		SessionID: domain.SessionID(req.SessionID), Slug: chi.URLParam(r, "slug"),
		BaseRevision: req.BaseRevision, Reason: req.Reason, SupersededBy: req.SupersededBy,
	})
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ladoKnowledgeArchivedResponse(archived))
}

func (c *LadoController) restoreKnowledgeNote(w http.ResponseWriter, r *http.Request) {
	if c.Knowledge == nil {
		apispec.NotImplemented(w, r, "POST", ladoKnowledgeRestoreNotePath)
		return
	}
	var req LadoKnowledgeRevisionRequest
	if !readLadoKnowledgeBody(w, r, maxLadoKnowledgeSmallBody, ladoknowledge.CodeInvalidNote, "sessionId",
		"The request body is too large.", &req) {
		return
	}
	if !ladoKnowledgeSessionRevision(w, r, req.SessionID, req.BaseRevision) {
		return
	}
	entry, err := c.Knowledge.Restore(r.Context(), ladoknowledge.RestoreInput{
		SessionID: domain.SessionID(req.SessionID), Slug: chi.URLParam(r, "slug"), BaseRevision: req.BaseRevision,
	})
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ladoKnowledgeNoteResponse(entry))
}

func (c *LadoController) confirmKnowledgeNote(w http.ResponseWriter, r *http.Request) {
	if c.Knowledge == nil {
		apispec.NotImplemented(w, r, "POST", ladoKnowledgeConfirmNotePath)
		return
	}
	var req LadoKnowledgeRevisionRequest
	if !readLadoKnowledgeBody(w, r, maxLadoKnowledgeSmallBody, ladoknowledge.CodeInvalidNote, "sessionId",
		"The request body is too large.", &req) {
		return
	}
	if !ladoKnowledgeSessionRevision(w, r, req.SessionID, req.BaseRevision) {
		return
	}
	entry, err := c.Knowledge.Confirm(r.Context(), ladoknowledge.ConfirmInput{
		SessionID: domain.SessionID(req.SessionID), Slug: chi.URLParam(r, "slug"), BaseRevision: req.BaseRevision,
	})
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ladoKnowledgeNoteResponse(entry))
}

func (c *LadoController) mergeKnowledgeNotes(w http.ResponseWriter, r *http.Request) {
	if c.Knowledge == nil {
		apispec.NotImplemented(w, r, "POST", ladoKnowledgeMergesPath)
		return
	}
	var req MergeLadoKnowledgeNotesRequest
	if !readLadoKnowledgeBody(w, r, maxLadoKnowledgeNoteBody, ladoknowledge.CodeInvalidNote, "content",
		"A note is at most 64 KiB.", &req) {
		return
	}
	switch {
	case strings.TrimSpace(req.SessionID) == "":
		writeLadoKnowledgeMissing(w, r, ladoknowledge.CodeInvalidNote, "sessionId", "Send sessionId, the session that merges the notes.")
		return
	case strings.TrimSpace(req.Into) == "":
		writeLadoKnowledgeMissing(w, r, ladoknowledge.CodeInvalidNote, "into", "Send into, the slug of the note the others merge into.")
		return
	case len(req.From) == 0:
		writeLadoKnowledgeMissing(w, r, ladoknowledge.CodeInvalidNote, "from", "Send from, the notes merged and archived, each with the revision read.")
		return
	case strings.TrimSpace(req.Content) == "":
		writeLadoKnowledgeMissing(w, r, ladoknowledge.CodeInvalidNote, "content", "Send content, the whole merged note with its front matter.")
		return
	}
	from := make([]domain.LadoKnowledgeRevisionRef, 0, len(req.From))
	for _, f := range req.From {
		from = append(from, domain.LadoKnowledgeRevisionRef{Slug: f.Slug, Revision: f.Revision})
	}
	res, err := c.Knowledge.Merge(r.Context(), ladoknowledge.MergeInput{
		SessionID: domain.SessionID(req.SessionID), Into: req.Into, BaseRevision: req.BaseRevision,
		From: from, Content: []byte(req.Content),
	})
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ladoKnowledgeMergeResponse(res))
}

func (c *LadoController) submitKnowledgeGardenReport(w http.ResponseWriter, r *http.Request) {
	if c.Knowledge == nil {
		apispec.NotImplemented(w, r, "POST", ladoKnowledgeGardenReportPath)
		return
	}
	var req SubmitLadoKnowledgeGardenReportRequest
	if !readLadoKnowledgeBody(w, r, maxLadoKnowledgeGardenReportBody, ladoknowledge.CodeInvalidGarden, "content",
		"A garden report is at most 64 KiB.", &req) {
		return
	}
	if strings.TrimSpace(req.SessionID) == "" {
		writeLadoKnowledgeMissing(w, r, ladoknowledge.CodeInvalidGarden, "sessionId", "Send sessionId, the gardener session that reports.")
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		writeLadoKnowledgeMissing(w, r, ladoknowledge.CodeInvalidGarden, "content", "Send content, the report YAML.")
		return
	}
	run, err := c.Knowledge.FinishGardenRun(r.Context(), domain.SessionID(req.SessionID), []byte(req.Content))
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ladoKnowledgeGardenRunResponse(run))
}

func (c *LadoController) updateKnowledgeGarden(w http.ResponseWriter, r *http.Request) {
	if c.Knowledge == nil {
		apispec.NotImplemented(w, r, "PUT", ladoKnowledgeGardenPath)
		return
	}
	var req UpdateLadoKnowledgeGardenRequest
	if !readLadoKnowledgeBody(w, r, maxLadoKnowledgeSmallBody, ladoknowledge.CodeInvalidGarden, "settings",
		"The request body is too large.", &req) {
		return
	}
	for _, f := range []struct {
		field string
		set   bool
	}{
		{"enabled", req.Enabled != nil}, {"noteRatio", req.NoteRatio != nil}, {"staleCount", req.StaleCount != nil},
		{"indexOverflow", req.IndexOverflow != nil}, {"maxChanges", req.MaxChanges != nil}, {"minIntervalHours", req.MinIntervalHours != nil},
	} {
		if !f.set {
			writeLadoKnowledgeMissing(w, r, ladoknowledge.CodeInvalidGarden, f.field, "Send every gardener setting; "+f.field+" is missing.")
			return
		}
	}
	settings, err := c.Knowledge.SetGardenSettings(r.Context(), ladoProjectID(r), domain.LadoKnowledgeGardenSettings{
		Enabled: *req.Enabled, NoteRatio: *req.NoteRatio, StaleCount: *req.StaleCount,
		IndexOverflow: *req.IndexOverflow, MaxChanges: *req.MaxChanges, MinIntervalHours: *req.MinIntervalHours,
	})
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ladoKnowledgeGardenSettingsResponse(settings))
}

func (c *LadoController) requestKnowledgeGardenRun(w http.ResponseWriter, r *http.Request) {
	if c.Knowledge == nil {
		apispec.NotImplemented(w, r, "POST", ladoKnowledgeGardenRunsPath)
		return
	}
	run, err := c.Knowledge.RequestGardenRun(r.Context(), ladoProjectID(r), ladoknowledge.GardenTriggerManual)
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ladoKnowledgeGardenRunResponse(run))
}

func (c *LadoController) ownerRestoreKnowledgeNote(w http.ResponseWriter, r *http.Request) {
	if c.Knowledge == nil {
		apispec.NotImplemented(w, r, "POST", ladoKnowledgeOwnerRestorePath)
		return
	}
	var req RestoreLadoKnowledgeArchiveRequest
	if !readLadoKnowledgeBody(w, r, maxLadoKnowledgeSmallBody, ladoknowledge.CodeInvalidNote, "revision",
		"The request body is too large.", &req) {
		return
	}
	if req.Revision < 1 {
		writeLadoKnowledgeMissing(w, r, ladoknowledge.CodeInvalidNote, "revision", "Send revision, the revision the note was archived at.")
		return
	}
	entry, err := c.Knowledge.OwnerRestore(r.Context(), ladoProjectID(r), chi.URLParam(r, "slug"), req.Revision)
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ladoKnowledgeNoteResponse(entry))
}
