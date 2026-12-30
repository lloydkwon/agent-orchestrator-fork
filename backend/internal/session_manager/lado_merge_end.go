package sessionmanager

// LADO fork (#108, #114, docs/LJY-PRD/TDD.md §5.3): a session LADO started
// ends on its merged pull request whatever keeps a worker of the user's own,
// because a session held would keep its concurrency slot
// (lifecycle/merge_end_deferred.go). Upstream v0.16.3 moved two of those
// holds, a pin and an unanswered prompt, into KillMerged itself; they do not
// hold a LADO session. A controller replaced since the merge and a Chat still
// starting do: someone resumed the session.

import "github.com/aoagents/agent-orchestrator/backend/internal/domain"

func ladoEndsOnMergeUnheld(rec domain.SessionRecord) bool {
	return domain.IsLadoWorkerClientRequestID(rec.ClientRequestID)
}
