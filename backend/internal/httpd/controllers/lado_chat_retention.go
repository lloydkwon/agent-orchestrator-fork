package controllers

// LADO fork: how long AO keeps the parts of chats that only pile up, cleaning
// them, and making the database file smaller (issue #110). Every route answers
// with the whole state. What deletes, and what holds up the next start, needs
// confirm in the body; the service refuses it without.

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoretention"
)

// LadoChatRetentionService is the chat retention. *ladoretention.Service
// implements it.
type LadoChatRetentionService interface {
	View(ctx context.Context) (ladoretention.View, error)
	SetSettings(ctx context.Context, change ladoretention.SettingsChange) (ladoretention.View, error)
	Count(ctx context.Context) (ladoretention.View, error)
	Clean(ctx context.Context, confirm bool) (ladoretention.View, error)
	Stop(ctx context.Context) (ladoretention.View, error)
	RequestCompact(ctx context.Context, confirm bool) (ladoretention.View, error)
	CancelCompact(ctx context.Context) (ladoretention.View, error)
}

const ladoChatRetentionPath = "/api/v1/lado/chat-retention"

func (c *LadoController) registerChatRetention(r chi.Router) {
	r.Get("/lado/chat-retention", c.getChatRetention)
	r.Put("/lado/chat-retention", c.putChatRetention)
	r.Post("/lado/chat-retention/count", c.countChatRetention)
	r.Post("/lado/chat-retention/clean", c.cleanChatRetention)
	r.Post("/lado/chat-retention/stop", c.stopChatRetention)
	r.Post("/lado/chat-retention/compact", c.requestChatRetentionCompact)
	r.Delete("/lado/chat-retention/compact", c.cancelChatRetentionCompact)
}

func (c *LadoController) getChatRetention(w http.ResponseWriter, r *http.Request) {
	c.chatRetention(w, r, "", http.StatusOK, func() (ladoretention.View, error) {
		return c.ChatRetention.View(r.Context())
	})
}

func (c *LadoController) putChatRetention(w http.ResponseWriter, r *http.Request) {
	if c.ChatRetention == nil {
		apispec.NotImplemented(w, r, http.MethodPut, ladoChatRetentionPath)
		return
	}
	var req UpdateLadoChatRetentionRequest
	if !decodeLadoBody(w, r, maxLadoSmallBody, &req) {
		return
	}
	c.chatRetention(w, r, "", http.StatusOK, func() (ladoretention.View, error) {
		return c.ChatRetention.SetSettings(r.Context(), ladoretention.SettingsChange{
			Enabled: req.Enabled, EventDays: req.EventDays, OutputDays: req.OutputDays, Confirm: req.Confirm,
		})
	})
}

func (c *LadoController) countChatRetention(w http.ResponseWriter, r *http.Request) {
	c.chatRetention(w, r, "/count", http.StatusAccepted, func() (ladoretention.View, error) {
		return c.ChatRetention.Count(r.Context())
	})
}

func (c *LadoController) cleanChatRetention(w http.ResponseWriter, r *http.Request) {
	c.confirmedChatRetention(w, r, "/clean", http.StatusAccepted, func(confirm bool) (ladoretention.View, error) {
		return c.ChatRetention.Clean(r.Context(), confirm)
	})
}

func (c *LadoController) stopChatRetention(w http.ResponseWriter, r *http.Request) {
	c.chatRetention(w, r, "/stop", http.StatusOK, func() (ladoretention.View, error) {
		return c.ChatRetention.Stop(r.Context())
	})
}

func (c *LadoController) requestChatRetentionCompact(w http.ResponseWriter, r *http.Request) {
	c.confirmedChatRetention(w, r, "/compact", http.StatusOK, func(confirm bool) (ladoretention.View, error) {
		return c.ChatRetention.RequestCompact(r.Context(), confirm)
	})
}

func (c *LadoController) cancelChatRetentionCompact(w http.ResponseWriter, r *http.Request) {
	c.chatRetention(w, r, "/compact", http.StatusOK, func() (ladoretention.View, error) {
		return c.ChatRetention.CancelCompact(r.Context())
	})
}

// confirmedChatRetention reads a ConfirmLadoChatRetentionRequest and answers
// with the state after do.
func (c *LadoController) confirmedChatRetention(w http.ResponseWriter, r *http.Request, path string, status int, do func(confirm bool) (ladoretention.View, error)) {
	if c.ChatRetention == nil {
		apispec.NotImplemented(w, r, r.Method, ladoChatRetentionPath+path)
		return
	}
	var req ConfirmLadoChatRetentionRequest
	if !decodeLadoBody(w, r, maxLadoSmallBody, &req) {
		return
	}
	c.chatRetention(w, r, path, status, func() (ladoretention.View, error) { return do(req.Confirm) })
}

// chatRetention answers with the state after do.
func (c *LadoController) chatRetention(w http.ResponseWriter, r *http.Request, path string, status int, do func() (ladoretention.View, error)) {
	if c.ChatRetention == nil {
		apispec.NotImplemented(w, r, r.Method, ladoChatRetentionPath+path)
		return
	}
	view, err := do()
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, status, ladoChatRetentionResponse(view))
}
