-- LADO fork: how many heavy builds and tests run at once on the computer
-- (LJY981008 fork #257, here #118; docs/LJY-PRD/TDD.md §5.13).
--
-- lado_dispatch_settings.max_heavy_runs is
-- domain.LadoDispatchSettings.MaxHeavyRuns: -1 lets LADO pick from the core
-- count, 0 turns the turns off, and 1 to 8 sets the number. A stored settings
-- row reads as automatic.

-- +goose Up
ALTER TABLE lado_dispatch_settings ADD COLUMN max_heavy_runs INTEGER NOT NULL DEFAULT -1
    CHECK (max_heavy_runs BETWEEN -1 AND 8);

-- +goose Down
ALTER TABLE lado_dispatch_settings DROP COLUMN max_heavy_runs;
