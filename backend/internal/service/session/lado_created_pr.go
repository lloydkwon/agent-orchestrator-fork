package session

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// ladoClaimsNoPRs reports whether AO must not attach a pull request that a
// command of id printed (LADO fork, #108). A read-only LADO session (a plan
// worker or a knowledge gardener) opens none: what it prints is another
// session's, often the very PR it looks at. Execution workers claim as
// upstream does.
func (s *Service) ladoClaimsNoPRs(ctx context.Context, id domain.SessionID) bool {
	rec, ok, err := s.store.GetSession(ctx, id)
	return err == nil && ok && domain.IsLadoReadOnlyClientRequestID(rec.ClientRequestID)
}
