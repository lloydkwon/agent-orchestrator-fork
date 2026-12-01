-- name: InsertLadoRelay :exec
-- A Chat orchestrator's relay is written as sending with the developer
-- message LADO matched; a relay that needs the developer's confirmation
-- (issue #41) as awaiting_confirmation with confirm_by and no message.
INSERT INTO lado_relays (
    id, task_id, project_id, orchestrator_session_id, worker_session_id, worker_role, part_id,
    instruction, evidence, evidence_message_id, evidence_at, beyond_evidence, outside_plan,
    outside_plan_reasons_json, state, failure, created_at, delivered_at, confirm_by
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, NULL, ?);

-- name: MarkLadoRelayDelivered :execrows
-- Only a relay still sending changes.
UPDATE lado_relays
SET state = 'delivered', delivered_at = sqlc.arg(delivered_at)
WHERE lado_relays.id = sqlc.arg(id) AND lado_relays.state = 'sending';

-- name: MarkLadoRelayFailed :execrows
-- Only a relay still sending changes.
UPDATE lado_relays
SET state = 'failed', failure = sqlc.arg(failure)
WHERE lado_relays.id = sqlc.arg(id) AND lado_relays.state = 'sending';

-- name: ConfirmLadoRelay :execrows
-- Only a relay still awaiting a confirmation, and not past its deadline,
-- moves on to sending (issue #41).
UPDATE lado_relays
SET state = 'sending',
    confirmed_at = sqlc.arg(confirmed_at),
    confirmed_by = sqlc.arg(confirmed_by),
    confirm_proof_nonce = sqlc.arg(confirm_proof_nonce)
WHERE lado_relays.id = sqlc.arg(id)
  AND lado_relays.state = 'awaiting_confirmation'
  AND lado_relays.confirm_by > sqlc.arg(confirmed_at);

-- name: CloseLadoRelay :execrows
-- Only a relay still awaiting a confirmation closes: as rejected or expired
-- (issue #41).
UPDATE lado_relays
SET state = sqlc.arg(state), closed_at = sqlc.arg(closed_at), closed_by = sqlc.arg(closed_by)
WHERE lado_relays.id = sqlc.arg(id) AND lado_relays.state = 'awaiting_confirmation';

-- name: GetLadoRelay :one
SELECT *
FROM lado_relays
WHERE id = ?;

-- name: ListLadoRelaysByTask :many
-- Newest first.
SELECT *
FROM lado_relays
WHERE task_id = ?
ORDER BY created_at DESC, id DESC;

-- name: ListLadoRelaysAwaiting :many
-- Every relay awaiting the developer's confirmation, the one that expires
-- first first (issue #41).
SELECT *
FROM lado_relays
WHERE state = 'awaiting_confirmation'
ORDER BY confirm_by, id;

-- name: ListLadoRelayExecutionsByTask :many
-- Every execution of a task, of every role, newest first, with whether its
-- session ended and the session's activity. An execution without a session
-- row counts as ended, as in ListLadoExecutionsForTasks, and has no activity.
SELECT sqlc.embed(e),
    NOT EXISTS (
        SELECT 1 FROM sessions s WHERE s.id = e.session_id AND s.is_terminated = 0
    ) AS session_terminated,
    CAST(COALESCE((SELECT s.activity_state FROM sessions s WHERE s.id = e.session_id), '') AS TEXT) AS session_activity
FROM lado_executions e
WHERE e.task_id = ?
ORDER BY e.started_at DESC, e.session_id DESC;
