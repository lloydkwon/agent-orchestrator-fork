package daemon

// LADO fork (#101): the session manager restores a restored worker's reviewer
// through the review service's LADO method when the service has it
// (session_manager/lado_reviewer_restore.go), so a LADO worker's reviewer
// closed after its verdict stays closed. The check finds that method by an
// interface assertion at run time; this keeps the daemon from building when
// the review service no longer has it.

import (
	reviewsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/review"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
)

var _ sessionmanager.LadoWorkerReviewerRestorer = (*reviewsvc.Service)(nil)
