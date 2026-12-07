-- LADO fork: chat retention (issue #110). Keep these comments ASCII: sqlc
-- locates its edits by byte offset.

-- name: GetLadoChatRetention :one
SELECT * FROM lado_chat_retention
WHERE id = 1;

-- Saving the settings leaves a requested compaction as it is.
-- name: UpsertLadoChatRetention :exec
INSERT INTO lado_chat_retention (id, enabled, event_days, output_days, updated_at)
VALUES (1, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET
    enabled     = excluded.enabled,
    event_days  = excluded.event_days,
    output_days = excluded.output_days,
    updated_at  = excluded.updated_at;

-- Asking for a compaction before any settings are stored stores the defaults.
-- name: RequestLadoCompact :exec
INSERT INTO lado_chat_retention (id, enabled, event_days, output_days, compact_requested_at, updated_at)
VALUES (1, 0, sqlc.arg(event_days), sqlc.arg(output_days), sqlc.arg(requested_at), sqlc.arg(updated_at))
ON CONFLICT (id) DO UPDATE SET
    compact_requested_at = excluded.compact_requested_at;

-- name: ClearLadoCompactRequest :execrows
UPDATE lado_chat_retention
SET compact_requested_at = NULL
WHERE id = 1 AND compact_requested_at IS NOT NULL;

-- name: ListLadoRetentionRuns :many
SELECT * FROM lado_chat_retention_runs
ORDER BY kind;

-- name: UpsertLadoRetentionRun :exec
INSERT INTO lado_chat_retention_runs (
    kind, started_by, outcome, reason, started_at, finished_at,
    events_deleted, events_cleared, outputs_cleared, freed_bytes, db_bytes_before, db_bytes_after
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (kind) DO UPDATE SET
    started_by      = excluded.started_by,
    outcome         = excluded.outcome,
    reason          = excluded.reason,
    started_at      = excluded.started_at,
    finished_at     = excluded.finished_at,
    events_deleted  = excluded.events_deleted,
    events_cleared  = excluded.events_cleared,
    outputs_cleared = excluded.outputs_cleared,
    freed_bytes     = excluded.freed_bytes,
    db_bytes_before = excluded.db_bytes_before,
    db_bytes_after  = excluded.db_bytes_after;

-- name: ListLadoRetentionConversations :many
SELECT id FROM conversations
ORDER BY id;

-- name: HasRunningConversationTurnForLado :one
SELECT EXISTS(
    SELECT 1 FROM conversation_turns
    WHERE state = 'running' AND rolled_back_at IS NULL
);

-- The times are compared in Go: the stored text is not one sortable format.
-- name: ListLadoRetentionOpenTurns :many
SELECT requested_at FROM conversation_turns
WHERE conversation_id = ?
  AND state IN ('queued', 'running')
  AND rolled_back_at IS NULL;

-- name: ListLadoRetentionSentTurns :many
SELECT requested_at FROM conversation_turns
WHERE conversation_id = ?
  AND state NOT IN ('queued', 'cancelled')
  AND provider_turn_id <> '';

-- The store names the rows; the other terms only keep a mistake there from
-- deleting what must stay (domain.LadoRetentionEventActionFor).
-- name: DeleteLadoRetentionEvents :execrows
DELETE FROM conversation_provider_events
WHERE conversation_id = sqlc.arg(conversation_id)
  AND id IN (sqlc.slice('ids'))
  AND method NOT IN ('turn.started', 'turn.completed')
  AND (provider_event_id = '' OR provider_event_id GLOB 'acp-host:*');

-- name: ClearLadoRetentionEvents :execrows
UPDATE conversation_provider_events
SET payload_json = '{}'
WHERE conversation_id = sqlc.arg(conversation_id)
  AND id IN (sqlc.slice('ids'))
  AND method NOT IN ('turn.started', 'turn.completed');

-- Empty with the truncated flag set is how the app knows the text was cleaned,
-- and it stops a late delta. The revision and the times stay: no change event,
-- and LADO's timings read updated_at. A row that changed since it was read has
-- another revision and is left.
-- name: ClearLadoRetentionActivityOutput :execrows
UPDATE conversation_activities
SET command_output = CASE WHEN CAST(sqlc.arg(clear_output) AS INTEGER) = 1 THEN '' ELSE command_output END,
    command_output_truncated = CASE WHEN CAST(sqlc.arg(clear_output) AS INTEGER) = 1 THEN 1 ELSE command_output_truncated END,
    streamed_text = CASE WHEN CAST(sqlc.arg(clear_text) AS INTEGER) = 1 THEN '' ELSE streamed_text END,
    streamed_text_truncated = CASE WHEN CAST(sqlc.arg(clear_text) AS INTEGER) = 1 THEN 1 ELSE streamed_text_truncated END
WHERE id = sqlc.arg(id)
  AND conversation_id = sqlc.arg(conversation_id)
  AND revision = sqlc.arg(revision)
  AND status NOT IN ('running', 'pending');
