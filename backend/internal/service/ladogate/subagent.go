package ladogate

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// authorizeSubagent refuses every AO subagent of a LADO project, and of a
// session LADO started whatever its project's mode is now (#108): a subagent
// runs outside the plan's rule snapshot, the read-only guard and the task's
// record. AO fills a subagent's project in from its parent only after the
// gate, so the parent's row decides, not cfg.ProjectID. A parent that does
// not exist is left to AO, which refuses it. The Claude Code agent tool does
// not come through here.
func (g *Gate) authorizeSubagent(ctx context.Context, cfg ports.SpawnConfig) error {
	parent, found, err := g.sessions.GetSession(ctx, cfg.ParentSessionID)
	if err != nil {
		return errors.Errorf("LADO gate: read parent session %s: %w", cfg.ParentSessionID, err)
	}
	if !found {
		return nil
	}
	refused := domain.IsLadoWorkerClientRequestID(parent.ClientRequestID)
	if !refused && parent.ProjectID != "" {
		if refused, err = g.ladoMode(ctx, parent.ProjectID); err != nil {
			return err
		}
	}
	if !refused {
		return nil
	}
	return apierr.Conflict("LADO_TASK_REQUIRED",
		"This project is in LADO mode: sessions do not start subagents there. Create a task instead.",
		map[string]any{"projectId": string(parent.ProjectID), "parentSessionId": string(parent.ID)})
}
