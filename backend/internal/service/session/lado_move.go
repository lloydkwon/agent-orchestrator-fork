package session

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
)

// ladoTransferGate is the session manager's side of LADO's worker gate for the
// moves this service starts itself: to another computer, a whole project, and
// to Orchestrator Cloud (#108), and for a session Orchestrator Cloud moves
// here (#114).
type ladoTransferGate interface {
	AuthorizeTransfer(ctx context.Context, id domain.SessionID) error
	AuthorizeProjectTransfer(ctx context.Context, projectID domain.ProjectID) error
	AuthorizeMoveHere(ctx context.Context, projectID domain.ProjectID, moveID string) error
}

var _ ladoTransferGate = (*sessionmanager.Manager)(nil)

func (s *Service) authorizeLadoTransfer(ctx context.Context, id domain.SessionID) error {
	gate, ok := s.manager.(ladoTransferGate)
	if !ok {
		return nil
	}
	return gate.AuthorizeTransfer(ctx, id)
}

func (s *Service) authorizeLadoProjectTransfer(ctx context.Context, projectID domain.ProjectID) error {
	gate, ok := s.manager.(ladoTransferGate)
	if !ok {
		return nil
	}
	return gate.AuthorizeProjectTransfer(ctx, projectID)
}

// authorizeLadoMoveHere gives the refusal Spawn gives a session that moves
// into a LADO project, before the move places a branch in its repositories.
func (s *Service) authorizeLadoMoveHere(ctx context.Context, projectID domain.ProjectID, moveID string) error {
	gate, ok := s.manager.(ladoTransferGate)
	if !ok {
		return nil
	}
	return gate.AuthorizeMoveHere(ctx, projectID, moveID)
}
