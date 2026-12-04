-- LADO fork: the compact window of the orchestrator alone (issue #86).
--
-- lado_watch_settings.orchestrator_compact_window is the token count a
-- project's orchestrator session compacts at. Workers, plan workers and AO's
-- reviewers keep compact_window. NULL follows the row below it: a project's
-- row the global row, and the global row the compact_window the project runs
-- with, so a database without the value behaves as before. Its range is
-- compact_window's. Keep this file ASCII: sqlc miscounts offsets after
-- non-ASCII text.

-- +goose Up
ALTER TABLE lado_watch_settings ADD COLUMN orchestrator_compact_window INTEGER
    CHECK (orchestrator_compact_window IS NULL OR orchestrator_compact_window BETWEEN 100000 AND 1000000);

-- +goose Down
ALTER TABLE lado_watch_settings DROP COLUMN orchestrator_compact_window;
