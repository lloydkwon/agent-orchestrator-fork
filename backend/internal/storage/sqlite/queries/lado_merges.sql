-- LADO fork: what LADO does with an approved PR head (GitHub issue #31).

-- name: UpsertLadoIntegrationMerge :exec
-- Writes an approval's merge row in the approval's transaction; a renewed
-- approval (#64) rewrites its row.
INSERT INTO lado_integration_merges (
    approval_id, execution_session_id, pr_url, head_sha, mode, recommended_mode, recommendation_json, state,
    error, attempts, started_at, requested_by, proof_nonce, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', 0, NULL, '', NULL, ?, ?)
ON CONFLICT (approval_id) DO UPDATE SET
    execution_session_id = excluded.execution_session_id,
    pr_url = excluded.pr_url,
    head_sha = excluded.head_sha,
    mode = excluded.mode,
    recommended_mode = excluded.recommended_mode,
    recommendation_json = excluded.recommendation_json,
    state = excluded.state,
    error = '',
    attempts = 0,
    started_at = NULL,
    requested_by = '',
    proof_nonce = NULL,
    updated_at = excluded.updated_at;

-- name: GetLadoIntegrationMerge :one
SELECT * FROM lado_integration_merges WHERE approval_id = ?;

-- name: ListLadoIntegrationMergesForApprovals :many
SELECT * FROM lado_integration_merges WHERE approval_id IN (sqlc.slice('approval_ids'));

-- name: ListLadoIntegrationMergesByState :many
-- The merges in the given states whose approval still holds, oldest change
-- first. The caller cuts the list: sqlc numbers a parameter after a slice
-- wrongly.
SELECT lado_integration_merges.*
FROM lado_integration_merges
JOIN lado_integration_approvals ON lado_integration_approvals.id = lado_integration_merges.approval_id
WHERE lado_integration_merges.state IN (sqlc.slice('states'))
  AND lado_integration_approvals.revoked_at IS NULL
ORDER BY lado_integration_merges.updated_at, lado_integration_merges.approval_id;

-- name: TransitionLadoIntegrationMerge :execrows
-- Moves a merge in one of the given states to state, with its attempts and
-- error; started_at is set when given and kept otherwise.
UPDATE lado_integration_merges
SET state = sqlc.arg(state),
    attempts = sqlc.arg(attempts),
    error = sqlc.arg(error),
    started_at = COALESCE(sqlc.narg(started_at), lado_integration_merges.started_at),
    updated_at = sqlc.arg(updated_at)
WHERE lado_integration_merges.approval_id = sqlc.arg(approval_id)
  AND lado_integration_merges.state IN (sqlc.slice('from_states'));

-- name: RequestLadoIntegrationMerge :execrows
-- Queues a merge the developer's Merge button asked for, from one of the
-- given states, with who asked and the proof.
UPDATE lado_integration_merges
SET state = 'queued',
    error = '',
    started_at = NULL,
    requested_by = sqlc.arg(requested_by),
    proof_nonce = sqlc.arg(proof_nonce),
    updated_at = sqlc.arg(updated_at)
WHERE lado_integration_merges.approval_id = sqlc.arg(approval_id)
  AND lado_integration_merges.state IN (sqlc.slice('from_states'));

-- name: UpdateLadoProjectMergeDeploys :exec
-- A project without a settings row gets one with LADO mode off and
-- overlap_wait 0 (#101).
INSERT INTO lado_project_settings (project_id, lado_mode, overlap_wait, merge_deploys, updated_at)
VALUES (?, 0, 0, ?, ?)
ON CONFLICT (project_id) DO UPDATE SET merge_deploys = excluded.merge_deploys, updated_at = excluded.updated_at;
