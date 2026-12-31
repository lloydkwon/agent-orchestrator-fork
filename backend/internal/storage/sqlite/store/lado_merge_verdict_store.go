package store

// LADO fork (#115, LJY 포크 PR 274·279): what the merge readiness verdict
// reads (service/ladomergeverdict, docs/LJY-PRD/TDD.md §3.2): the executions
// of a list of sessions and the records of their approved heads. Session
// lists read both, so neither may cost more reads for more sessions.

import (
	"context"
	"encoding/json"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// LadoExecutionsForSessions returns the executions the given sessions run,
// with the facts task reads give them (fillLadoExecutionFacts: tracked PRs,
// verification, integration approval and where its merge stands) and the
// project of each one's task. The reads do not grow with the sessions, but
// for one case fillLadoExecutionFacts has: a PR a worker reported that its
// session does not have (#71) costs a lookup of its owner.
func (s *Store) LadoExecutionsForSessions(ctx context.Context, ids []domain.SessionID) ([]domain.LadoProjectExecution, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = string(id)
	}
	rows, err := s.qr.ListLadoExecutionsForSessions(ctx, keys)
	if err != nil {
		return nil, errors.Errorf("read LADO executions of sessions: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	executions := make([]domain.LadoExecution, len(rows))
	for i, row := range rows {
		executions[i] = ladoExecutionFromGen(row.LadoExecution)
		executions[i].SessionTerminated = row.SessionTerminated
	}
	if err := s.fillLadoExecutionFacts(ctx, executions); err != nil {
		return nil, err
	}
	out := make([]domain.LadoProjectExecution, len(rows))
	for i, row := range rows {
		out[i] = domain.LadoProjectExecution{ProjectID: domain.ProjectID(row.ProjectID), Execution: executions[i]}
	}
	return out, nil
}

// LadoVerificationsForHeads returns the stored records of the given
// (session, head) pairs, sessions[i] with heads[i], with their PR and items.
// A pair without a record has none.
func (s *Store) LadoVerificationsForHeads(ctx context.Context, sessions []domain.SessionID, heads []string) ([]domain.LadoVerification, error) {
	if len(sessions) == 0 || len(sessions) != len(heads) {
		return nil, nil
	}
	type pair struct {
		session string
		head    string
	}
	wanted := make(map[pair]bool, len(sessions))
	keys := make([]string, len(sessions))
	for i, session := range sessions {
		keys[i] = string(session)
		wanted[pair{keys[i], heads[i]}] = true
	}
	rows, err := s.qr.ListLadoVerificationsForHeads(ctx, gen.ListLadoVerificationsForHeadsParams{SessionIds: keys, HeadShas: heads})
	if err != nil {
		return nil, errors.Errorf("read LADO verification records of heads: %w", err)
	}
	records := make([]domain.LadoVerification, 0, len(rows))
	for _, row := range rows {
		if !wanted[pair{row.ExecutionSessionID, row.HeadSha}] {
			continue
		}
		var content struct {
			Items []domain.LadoVerifyItem `json:"items"`
		}
		if err := json.Unmarshal([]byte(row.ContentJson), &content); err != nil {
			return nil, errors.Errorf("decode LADO verification of %s: %w", row.HeadSha, err)
		}
		records = append(records, domain.LadoVerification{
			ExecutionSessionID: domain.SessionID(row.ExecutionSessionID),
			HeadSHA:            row.HeadSha,
			PRURL:              row.PRURL,
			Items:              content.Items,
		})
	}
	return records, nil
}
