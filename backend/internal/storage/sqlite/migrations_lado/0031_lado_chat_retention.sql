-- LADO fork: how long AO keeps raw provider events and activity output (issue
-- #110, domain.LadoChatRetention).
--
-- lado_chat_retention holds the settings on one row; no row means the
-- defaults. The automatic clean is off until the developer turns it on:
-- an update alone must not start deleting. compact_requested_at asks for the
-- database file to be made smaller at the next daemon start, once.
-- lado_chat_retention_runs keeps the last result of each kind of run. No
-- change trigger and no FOREIGN KEY: neither belongs to a project or session.

-- +goose Up
CREATE TABLE lado_chat_retention (
    id                   INTEGER PRIMARY KEY CHECK (id = 1),
    enabled              INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    event_days           INTEGER NOT NULL DEFAULT 14 CHECK (event_days BETWEEN 7 AND 365),
    output_days          INTEGER NOT NULL DEFAULT 30 CHECK (output_days BETWEEN 7 AND 365),
    compact_requested_at TIMESTAMP,
    updated_at           TIMESTAMP NOT NULL
);

CREATE TABLE lado_chat_retention_runs (
    kind            TEXT PRIMARY KEY NOT NULL CHECK (kind IN ('run', 'compact')),
    started_by      TEXT NOT NULL CHECK (started_by IN ('auto', 'manual', 'startup')),
    outcome         TEXT NOT NULL CHECK (outcome IN
        ('completed', 'limited', 'stopped', 'timed_out', 'refused', 'failed', 'interrupted')),
    reason          TEXT NOT NULL DEFAULT '',
    started_at      TIMESTAMP NOT NULL,
    finished_at     TIMESTAMP NOT NULL,
    events_deleted  INTEGER NOT NULL DEFAULT 0 CHECK (events_deleted >= 0),
    events_cleared  INTEGER NOT NULL DEFAULT 0 CHECK (events_cleared >= 0),
    outputs_cleared INTEGER NOT NULL DEFAULT 0 CHECK (outputs_cleared >= 0),
    freed_bytes     INTEGER NOT NULL DEFAULT 0 CHECK (freed_bytes >= 0),
    db_bytes_before INTEGER NOT NULL DEFAULT 0 CHECK (db_bytes_before >= 0),
    db_bytes_after  INTEGER NOT NULL DEFAULT 0 CHECK (db_bytes_after >= 0)
);

-- +goose Down
DROP TABLE lado_chat_retention_runs;
DROP TABLE lado_chat_retention;
