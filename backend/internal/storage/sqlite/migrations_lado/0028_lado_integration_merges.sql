-- LADO fork: what LADO does with an approved PR head (GitHub issue #31,
-- docs/LJY-PRD/adr/0015-merge-on-integration-approval.md).
--
-- lado_integration_merges holds one row per integration approval, written
-- in the approval's transaction: the mode the developer chose (merge_now or
-- approve_only), what LADO recommended and why (recommendation_json, a JSON
-- array of reasons), and where LADO's merge stands. state is waiting (an
-- approve_only head before the developer's Merge button), queued (LADO's
-- merge loop takes it in the plan's order), merging (AO was asked to merge;
-- started_at counts the retry window), merged, blocked (the check before the
-- merge failed), failed (the host kept refusing) or db_change (the database
-- change service merges it after its SQL, ADR 0013). error is one line
-- without secrets. requested_by and proof_nonce are the developer's Merge
-- button, when it was pressed. A renewed approval (#64) rewrites its row.
--
-- Approvals recorded before this migration that still hold get a row as
-- approve_only, since LADO did not merge them: waiting, or db_change when the
-- database change service has a pre-merge run for the head.
--
-- lado_project_settings.merge_deploys marks a merge into the project's base
-- branch as a deploy; LADO then recommends approving without merging. Off by
-- default, for existing rows too.
--
-- The change triggers live in lado_migrate.go, never here.

-- +goose Up
CREATE TABLE lado_integration_merges (
    approval_id          TEXT PRIMARY KEY REFERENCES lado_integration_approvals (id),
    execution_session_id TEXT NOT NULL CHECK (execution_session_id <> ''),
    pr_url               TEXT NOT NULL CHECK (pr_url <> ''),
    head_sha             TEXT NOT NULL CHECK (length(head_sha) IN (40, 64)),
    mode                 TEXT NOT NULL CHECK (mode IN ('merge_now', 'approve_only')),
    recommended_mode     TEXT NOT NULL DEFAULT '' CHECK (recommended_mode IN ('', 'merge_now', 'approve_only')),
    recommendation_json  TEXT NOT NULL DEFAULT '[]'
        CHECK (json_valid(recommendation_json) AND json_type(recommendation_json, '$') = 'array'),
    state                TEXT NOT NULL CHECK (state IN ('waiting', 'queued', 'merging', 'merged', 'blocked', 'failed', 'db_change')),
    error                TEXT NOT NULL DEFAULT '',
    attempts             INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    started_at           TIMESTAMP,
    requested_by         TEXT NOT NULL DEFAULT '',
    proof_nonce          TEXT REFERENCES lado_presence_proofs (nonce),
    created_at           TIMESTAMP NOT NULL,
    updated_at           TIMESTAMP NOT NULL
);
CREATE INDEX lado_integration_merges_by_state ON lado_integration_merges (state, updated_at);
CREATE INDEX lado_integration_merges_by_execution ON lado_integration_merges (execution_session_id);

INSERT INTO lado_integration_merges (approval_id, execution_session_id, pr_url, head_sha, mode, state, created_at, updated_at)
SELECT a.id, a.execution_session_id, a.pr_url, a.head_sha, 'approve_only',
    CASE WHEN EXISTS (
        SELECT 1 FROM lado_db_change_runs r
        WHERE r.pr_url = a.pr_url AND r.head_sha = a.head_sha AND r.kind = 'pre_merge'
    ) THEN 'db_change' ELSE 'waiting' END,
    a.approved_at, a.approved_at
FROM lado_integration_approvals a
WHERE a.revoked_at IS NULL;

ALTER TABLE lado_project_settings ADD COLUMN merge_deploys INTEGER NOT NULL DEFAULT 0 CHECK (merge_deploys IN (0, 1));

-- +goose Down
ALTER TABLE lado_project_settings DROP COLUMN merge_deploys;
DROP TABLE lado_integration_merges;
