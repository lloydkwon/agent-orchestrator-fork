package review

// LADO fork (#101): the review engine closes a LADO execution worker's
// reviewer after its verdict (review/lado_reviewer_retire.go). Restoring the
// worker's session relaunches its reviewer, which would bring a closed
// reviewer back into the worker's folder; the session manager restores a
// worker's reviewer through LadoRestoreReviewerWithWorker
// (session_manager/lado_reviewer_restore.go). A person's own Resume of the
// reviewer still goes through RestoreReviewer.

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// LadoRestoreReviewerWithWorker restores workerID's reviewer after its worker
// was restored, as RestoreReviewer does, unless the reviewer of a LADO
// execution worker was closed after its verdict and stays closed until its
// next pass.
func (s *Service) LadoRestoreReviewerWithWorker(ctx context.Context, workerID domain.SessionID) error {
	keepClosed, err := s.engine.LadoKeepsReviewerClosed(ctx, workerID)
	if err != nil {
		return err
	}
	if keepClosed {
		return nil
	}
	return s.RestoreReviewer(ctx, workerID)
}
