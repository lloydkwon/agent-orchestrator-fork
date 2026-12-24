package store

import (
	"context"
	"fmt"
	"slices"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// withoutLadoAwaiting drops from answered the sessions whose needs_input row the
// LADO watch raised for a worker that is still idle after asking its owner: the
// watch resolves that row itself, so a daemon restart must not (LADO fork).
func withoutLadoAwaiting(ctx context.Context, q *gen.Queries, answered []domain.SessionID) ([]domain.SessionID, error) {
	awaiting, err := q.ListIdleLadoAwaitSessions(ctx)
	if err != nil {
		return nil, fmt.Errorf("list idle LADO awaiting sessions: %w", err)
	}
	kept := make([]domain.SessionID, 0, len(answered))
	for _, id := range answered {
		if !slices.Contains(awaiting, id) {
			kept = append(kept, id)
		}
	}
	return kept, nil
}
