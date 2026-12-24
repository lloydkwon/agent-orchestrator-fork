package ladogate

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

// AuthorizeTransfer refuses to move a session off this computer when LADO
// started it, or when its project is in LADO mode (#108): the task, its plan,
// rule snapshot and verification stay in this computer's store, so the moved
// session would run without them. A session that does not exist is left to AO.
func (g *Gate) AuthorizeTransfer(ctx context.Context, target domain.SessionID) error {
	rec, found, err := g.sessions.GetSession(ctx, target)
	if err != nil {
		return errors.Errorf("LADO gate: read session %s: %w", target, err)
	}
	if !found {
		return nil
	}
	refused := domain.IsLadoWorkerClientRequestID(rec.ClientRequestID)
	if !refused && rec.ProjectID != "" {
		if refused, err = g.ladoMode(ctx, rec.ProjectID); err != nil {
			return err
		}
	}
	if !refused {
		return nil
	}
	return apierr.Conflict("LADO_SESSION_NOT_MOVABLE",
		"This session belongs to LADO work on this computer: it cannot move to another one, because its task, plan and rules stay here.",
		map[string]any{"sessionId": string(target)})
}

// AuthorizeProjectTransfer refuses to move the sessions of a project in LADO
// mode, for the reason AuthorizeTransfer gives.
func (g *Gate) AuthorizeProjectTransfer(ctx context.Context, projectID domain.ProjectID) error {
	on, err := g.ladoMode(ctx, projectID)
	if err != nil || !on {
		return err
	}
	return apierr.Conflict("LADO_SESSION_NOT_MOVABLE",
		"This project is in LADO mode: its sessions cannot move to another computer, because their tasks, plans and rules stay here.",
		map[string]any{"projectId": string(projectID)})
}
