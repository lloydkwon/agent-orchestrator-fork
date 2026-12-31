package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// LADO fork (#116, LJY 224): ListAllSessions and ListSessions leave the prompt
// and latest_user_prompt bodies of terminated sessions out, marking those
// records PromptsOmitted. This file holds what keeps that safe and cheap: the
// write-back guard and the list's batch read of latest prompts. The live list
// (ListLiveSessions) is upstream's own since v0.16.3.

// ladoMarkPromptsOmitted marks a terminated record read through a list, whose
// bodies the list query returns empty.
func ladoMarkPromptsOmitted(rec domain.SessionRecord) domain.SessionRecord {
	if rec.IsTerminated {
		rec.Metadata.PromptsOmitted = true
	}
	return rec
}

// ladoNeedsStoredPrompts reports whether writing rec back would replace a
// stored body with the empty value a list left in it.
func ladoNeedsStoredPrompts(rec domain.SessionRecord) bool {
	return rec.Metadata.PromptsOmitted && (rec.Metadata.Prompt == "" || rec.Metadata.LatestUserPrompt == "")
}

// ladoKeepStoredPrompts fills the bodies a list left empty from the stored
// row, inside the caller's write. A body the caller set is kept as given.
func ladoKeepStoredPrompts(ctx context.Context, q *gen.Queries, rec domain.SessionRecord) (domain.SessionRecord, error) {
	if !ladoNeedsStoredPrompts(rec) {
		return rec, nil
	}
	stored, err := q.GetSessionPrompts(ctx, rec.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return rec, nil
	}
	if err != nil {
		return rec, errors.Errorf("read stored prompts of %s: %w", rec.ID, err)
	}
	if rec.Metadata.Prompt == "" {
		rec.Metadata.Prompt = stored.Prompt
	}
	if rec.Metadata.LatestUserPrompt == "" {
		rec.Metadata.LatestUserPrompt = stored.LatestUserPrompt
	}
	return rec, nil
}

// sessionLatestUserPromptsSQL reads the latest user prompt of each listed
// terminated session. The ids arrive as one JSON array.
const sessionLatestUserPromptsSQL = `
SELECT id, latest_user_prompt FROM sessions
WHERE is_terminated = 1 AND latest_user_prompt <> ''
  AND id IN (SELECT value FROM json_each(?))`

// SessionLatestUserPrompts reads the stored latest user prompt of each
// terminated session in ids, the body a session list leaves out. A live
// session, an unknown id or an empty prompt is absent.
func (s *Store) SessionLatestUserPrompts(ctx context.Context, ids []domain.SessionID) (map[domain.SessionID]string, error) {
	out := make(map[domain.SessionID]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, errors.Errorf("session latest user prompts: %w", err)
	}
	rows, err := s.readDB.QueryContext(ctx, sessionLatestUserPromptsSQL, string(encoded))
	if err != nil {
		return nil, errors.Errorf("session latest user prompts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, text string
		if err := rows.Scan(&id, &text); err != nil {
			return nil, errors.Errorf("session latest user prompts: %w", err)
		}
		out[domain.SessionID(id)] = text
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Errorf("session latest user prompts: %w", err)
	}
	return out, nil
}
