package store

// LADO fork: the facts of a project's attention lists that task reads do not
// carry (agent-orchestrator-fork#46, service/ladoattention).

import (
	"context"
	"fmt"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// ListLadoWorkersAwaitingInput returns the running workers of a project's
// LADO tasks whose session has an open needs_input notification, one per
// session with its oldest such notification, the oldest first.
func (s *Store) ListLadoWorkersAwaitingInput(ctx context.Context, projectID domain.ProjectID) ([]domain.LadoAwaitingWorker, error) {
	rows, err := s.qr.ListLadoWorkersAwaitingInput(ctx, string(projectID))
	if err != nil {
		return nil, fmt.Errorf("list LADO workers awaiting input: %w", err)
	}
	seen := make(map[domain.SessionID]bool, len(rows))
	out := make([]domain.LadoAwaitingWorker, 0, len(rows))
	for _, row := range rows {
		id := domain.SessionID(row.SessionID)
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, domain.LadoAwaitingWorker{
			TaskID: domain.LadoTaskID(row.TaskID), SessionID: id, Role: row.Role, Since: row.CreatedAt.UTC(),
		})
	}
	return out, nil
}
