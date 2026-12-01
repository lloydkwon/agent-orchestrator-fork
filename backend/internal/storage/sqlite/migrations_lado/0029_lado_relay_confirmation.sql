-- LADO fork: a terminal orchestrator's relay waits for the developer's
-- confirmation in the app (issue #41, docs/LJY-PRD/adr/0011-worker-relay.md).
--
-- LADO cannot verify a terminal orchestrator's evidence: its prompts mix what
-- the developer typed with what AO and workers paste. Its relay is recorded
-- as 'awaiting_confirmation' with confirm_by, the time it expires, and no
-- developer message: evidence keeps the orchestrator's quote, and
-- evidence_message_id and evidence_at stay '' and NULL. It reaches the worker
-- only once the developer confirms it with human presence (relay.confirm):
-- confirmed_at, confirmed_by (the proof's actor) and confirm_proof_nonce, and
-- the state moves on to 'sending'. It closes as 'rejected' or 'expired' with
-- closed_at and closed_by instead, and as 'failed' when its worker ended.
--
-- SQLite cannot widen a CHECK constraint in place, so the table is rebuilt;
-- every existing row is a Chat orchestrator's relay and keeps its values. The
-- lado_cdc_* triggers live in lado_migrate.go, never here.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE lado_relays_next (
    id                         TEXT PRIMARY KEY CHECK (id <> ''),
    task_id                    TEXT NOT NULL REFERENCES lado_tasks (id),
    project_id                 TEXT NOT NULL CHECK (project_id <> ''),
    orchestrator_session_id    TEXT NOT NULL CHECK (orchestrator_session_id <> ''),
    worker_session_id          TEXT NOT NULL CHECK (worker_session_id <> ''),
    worker_role                TEXT NOT NULL DEFAULT '' CHECK (worker_role IN ('', 'part', 'merge', 'integration')),
    part_id                    TEXT NOT NULL DEFAULT '',
    instruction                TEXT NOT NULL CHECK (instruction <> ''),
    evidence                   TEXT NOT NULL CHECK (evidence <> ''),
    evidence_message_id        TEXT NOT NULL DEFAULT '',
    evidence_at                TIMESTAMP,
    beyond_evidence            INTEGER NOT NULL DEFAULT 0 CHECK (beyond_evidence IN (0, 1)),
    outside_plan               INTEGER NOT NULL DEFAULT 0 CHECK (outside_plan IN (0, 1)),
    outside_plan_reasons_json  TEXT NOT NULL DEFAULT '[]'
        CHECK (json_valid(outside_plan_reasons_json) AND json_type(outside_plan_reasons_json, '$') = 'array'),
    state                      TEXT NOT NULL DEFAULT 'sending' CHECK (state IN (
        'sending', 'delivered', 'failed', 'awaiting_confirmation', 'rejected', 'expired'
    )),
    failure                    TEXT NOT NULL DEFAULT '',
    created_at                 TIMESTAMP NOT NULL,
    delivered_at               TIMESTAMP,
    confirm_by                 TIMESTAMP,
    confirmed_at               TIMESTAMP,
    confirmed_by               TEXT NOT NULL DEFAULT '',
    confirm_proof_nonce        TEXT UNIQUE REFERENCES lado_presence_proofs (nonce),
    closed_at                  TIMESTAMP,
    closed_by                  TEXT NOT NULL DEFAULT '',
    CHECK ((state = 'delivered') = (delivered_at IS NOT NULL)),
    -- A Chat orchestrator's relay names the developer message LADO matched;
    -- one that waits for the developer's confirmation names none.
    CHECK (CASE WHEN confirm_by IS NULL
        THEN evidence_message_id <> '' AND evidence_at IS NOT NULL
        ELSE evidence_message_id = '' AND evidence_at IS NULL END),
    -- Only a relay that needs a confirmation waits, is rejected or expires,
    -- and it is sent, delivered or failed only once it was confirmed.
    CHECK (state NOT IN ('awaiting_confirmation', 'rejected', 'expired') OR confirm_by IS NOT NULL),
    CHECK (confirm_by IS NULL OR state IN ('awaiting_confirmation', 'rejected', 'expired') OR confirmed_at IS NOT NULL),
    CHECK ((confirmed_at IS NULL) = (confirm_proof_nonce IS NULL)),
    CHECK ((confirmed_at IS NULL) = (confirmed_by = '')),
    CHECK ((state IN ('rejected', 'expired')) = (closed_at IS NOT NULL)),
    CHECK ((closed_at IS NULL) = (closed_by = ''))
);

INSERT INTO lado_relays_next (
    id, task_id, project_id, orchestrator_session_id, worker_session_id, worker_role, part_id,
    instruction, evidence, evidence_message_id, evidence_at, beyond_evidence, outside_plan,
    outside_plan_reasons_json, state, failure, created_at, delivered_at
)
SELECT id, task_id, project_id, orchestrator_session_id, worker_session_id, worker_role, part_id,
       instruction, evidence, evidence_message_id, evidence_at, beyond_evidence, outside_plan,
       outside_plan_reasons_json, state, failure, created_at, delivered_at
FROM lado_relays;

DROP INDEX lado_relays_by_task;
DROP TABLE lado_relays;
ALTER TABLE lado_relays_next RENAME TO lado_relays;

CREATE INDEX lado_relays_by_task ON lado_relays (task_id, created_at);
CREATE INDEX lado_relays_awaiting ON lado_relays (confirm_by) WHERE state = 'awaiting_confirmation';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE TABLE lado_relays_previous (
    id                         TEXT PRIMARY KEY CHECK (id <> ''),
    task_id                    TEXT NOT NULL REFERENCES lado_tasks (id),
    project_id                 TEXT NOT NULL CHECK (project_id <> ''),
    orchestrator_session_id    TEXT NOT NULL CHECK (orchestrator_session_id <> ''),
    worker_session_id          TEXT NOT NULL CHECK (worker_session_id <> ''),
    worker_role                TEXT NOT NULL DEFAULT '' CHECK (worker_role IN ('', 'part', 'merge', 'integration')),
    part_id                    TEXT NOT NULL DEFAULT '',
    instruction                TEXT NOT NULL CHECK (instruction <> ''),
    evidence                   TEXT NOT NULL CHECK (evidence <> ''),
    evidence_message_id        TEXT NOT NULL CHECK (evidence_message_id <> ''),
    evidence_at                TIMESTAMP NOT NULL,
    beyond_evidence            INTEGER NOT NULL DEFAULT 0 CHECK (beyond_evidence IN (0, 1)),
    outside_plan               INTEGER NOT NULL DEFAULT 0 CHECK (outside_plan IN (0, 1)),
    outside_plan_reasons_json  TEXT NOT NULL DEFAULT '[]'
        CHECK (json_valid(outside_plan_reasons_json) AND json_type(outside_plan_reasons_json, '$') = 'array'),
    state                      TEXT NOT NULL DEFAULT 'sending' CHECK (state IN ('sending', 'delivered', 'failed')),
    failure                    TEXT NOT NULL DEFAULT '',
    created_at                 TIMESTAMP NOT NULL,
    delivered_at               TIMESTAMP,
    CHECK ((state = 'delivered') = (delivered_at IS NOT NULL))
);

-- The relays that needed a confirmation have no developer message, which
-- the old table requires, so they go.
INSERT INTO lado_relays_previous (
    id, task_id, project_id, orchestrator_session_id, worker_session_id, worker_role, part_id,
    instruction, evidence, evidence_message_id, evidence_at, beyond_evidence, outside_plan,
    outside_plan_reasons_json, state, failure, created_at, delivered_at
)
SELECT id, task_id, project_id, orchestrator_session_id, worker_session_id, worker_role, part_id,
       instruction, evidence, evidence_message_id, evidence_at, beyond_evidence, outside_plan,
       outside_plan_reasons_json, state, failure, created_at, delivered_at
FROM lado_relays
WHERE confirm_by IS NULL;

DROP INDEX lado_relays_awaiting;
DROP INDEX lado_relays_by_task;
DROP TABLE lado_relays;
ALTER TABLE lado_relays_previous RENAME TO lado_relays;

CREATE INDEX lado_relays_by_task ON lado_relays (task_id, created_at);
-- +goose StatementEnd
