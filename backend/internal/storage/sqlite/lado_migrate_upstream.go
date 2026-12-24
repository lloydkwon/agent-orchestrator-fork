package sqlite

// LADO fork: what the LADO track needs around upstream's track since v0.16.2
// (docs/LJY-PRD/TDD.md §4). Two upstream migrations of that version meet
// something LADO changed first, and neither can be edited once merged:
//
//   - 20261210221132980 rewrites the declaration of reports.project_id, which
//     LADO 0027 had already rewritten another way. The fork takes upstream's
//     shape: NOT NULL, no foreign key, blank for a session without a project.
//   - 20261210073958715 turns "end when the PR merges" on for every live
//     worker. LADO decides that value per execution, so its sessions get theirs
//     back.
//
// Upstream's change trigger for a reported pull request also copies the blank
// project into change_log, whose foreign key refuses it, so it is patched here.

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/pressly/goose/v3"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

const (
	upstreamArchiveOnMergeVersion   int64 = 20261210073958715
	upstreamSessionSubagentsVersion int64 = 20261210221132980
	ladoStandaloneReportsVersion    int64 = 27

	// The declarations of reports.project_id that LADO 0027 and upstream's
	// 20261210221132980 leave behind.
	ladoReportProjectDeclaration     = "project_id TEXT REFERENCES projects(id) ON DELETE CASCADE"
	upstreamReportProjectDeclaration = "project_id TEXT NOT NULL"

	// ladoKeepOpenTable holds, while upstream's track runs, the live LADO
	// sessions that stay open after a merge. It is an ordinary table so an
	// upgrade that stops in between can be finished by the next Open.
	ladoKeepOpenTable = "lado_keep_open_sessions"
)

// prepareLadoForUpstream runs before upstream's repairs and migrations.
func prepareLadoForUpstream(ctx context.Context, db *sql.DB) error {
	if err := reshapeStandaloneReports(ctx, db); err != nil {
		return fmt.Errorf("give reports.project_id upstream's shape: %w", err)
	}
	if err := rememberLadoKeepOpenSessions(ctx, db); err != nil {
		return fmt.Errorf("remember LADO sessions that stay open: %w", err)
	}
	return nil
}

// upstreamMigrationPending reports whether an existing database still has to
// apply an upstream migration. A new database has no ledger and nothing to
// prepare, so it answers false.
func upstreamMigrationPending(ctx context.Context, db *sql.DB, version int64) (bool, error) {
	var ledger int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE type = 'table' AND name = 'goose_db_version'`).Scan(&ledger); err != nil || ledger == 0 {
		return false, err
	}
	var applied bool
	err := db.QueryRowContext(ctx, `SELECT is_applied FROM goose_db_version WHERE version_id = ? ORDER BY id DESC LIMIT 1`, version).Scan(&applied)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return !applied, err
}

func reportsDeclaration(ctx context.Context, db *sql.DB) (string, error) {
	var declaration string
	err := db.QueryRowContext(ctx, `SELECT sql FROM sqlite_schema WHERE type = 'table' AND name = 'reports'`).Scan(&declaration)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return declaration, err
}

// reshapeStandaloneReports gives a database that went through LADO 0027 the
// reports.project_id upstream's 20261210221132980 expects, and turns the NULL
// 0027 allowed into upstream's blank. The two steps are judged apart, so the
// next Open finishes one that stopped between them.
func reshapeStandaloneReports(ctx context.Context, db *sql.DB) error {
	pending, err := upstreamMigrationPending(ctx, db, upstreamSessionSubagentsVersion)
	if err != nil || !pending {
		return err
	}
	declaration, err := reportsDeclaration(ctx, db)
	if err != nil || declaration == "" {
		return err
	}
	if strings.Contains(declaration, ladoReportProjectDeclaration) {
		if err := declareReportProjectRequired(ctx, db); err != nil {
			return err
		}
	}
	// typeof, not IS NULL: SQLite answers IS NULL on a NOT NULL column with
	// false without reading the row.
	_, err = db.ExecContext(ctx, `UPDATE reports SET project_id = '' WHERE typeof(project_id) = 'null'`)
	return err
}

// declareReportProjectRequired rewrites the declaration in sqlite_schema, as
// 0027 did: SQLite has no ALTER COLUMN, and the stored rows do not change.
func declareReportProjectRequired(ctx context.Context, db *sql.DB) (err error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	if _, err := conn.ExecContext(ctx, `PRAGMA writable_schema=ON`); err != nil {
		return err
	}
	_, updateErr := conn.ExecContext(ctx, `UPDATE sqlite_schema SET sql = replace(sql, ?, ?) WHERE type = 'table' AND name = 'reports'`,
		ladoReportProjectDeclaration, upstreamReportProjectDeclaration)
	// RESET turns writable_schema off and makes the connection reload the schema.
	_, resetErr := conn.ExecContext(ctx, `PRAGMA writable_schema=RESET`)
	if err := errors.Join(updateErr, resetErr); err != nil {
		return err
	}
	var required, foreignKeys int
	if err := conn.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM pragma_table_info('reports') WHERE name = 'project_id' AND "notnull" = 1),
		(SELECT COUNT(*) FROM pragma_foreign_key_list('reports') WHERE "from" = 'project_id')`).Scan(&required, &foreignKeys); err != nil {
		return err
	}
	if required != 1 || foreignKeys != 0 {
		return fmt.Errorf("reports.project_id did not take upstream's declaration (not null %d, foreign keys %d)", required, foreignKeys)
	}
	return nil
}

// rememberLadoKeepOpenSessions notes the live LADO sessions that stay open
// after a merge, before upstream turns the value on for every live worker.
// Until that migration is applied the values are still LADO's own, so a list an
// earlier attempt left is written again.
func rememberLadoKeepOpenSessions(ctx context.Context, db *sql.DB) error {
	pending, err := upstreamMigrationPending(ctx, db, upstreamArchiveOnMergeVersion)
	if err != nil || !pending {
		return err
	}
	var columns int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('sessions')
		WHERE name IN ('terminate_on_pr_merge', 'client_request_id', 'is_terminated')`).Scan(&columns); err != nil || columns != 3 {
		return err
	}
	return inMigrationTx(ctx, db, func(tx *sql.Tx) error {
		for _, statement := range []string{
			`DROP TABLE IF EXISTS ` + ladoKeepOpenTable,
			`CREATE TABLE ` + ladoKeepOpenTable + ` (session_id TEXT PRIMARY KEY)`,
		} {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return err
			}
		}
		// domain.IsLadoWorkerClientRequestID, in SQL.
		_, err := tx.ExecContext(ctx, `INSERT INTO `+ladoKeepOpenTable+` (session_id)
			SELECT id FROM sessions
			WHERE is_terminated = 0 AND terminate_on_pr_merge = 0 AND substr(client_request_id, 1, 5) = 'lado:'`)
		return err
	})
}

// finishLadoAfterUpstream runs once upstream's track is up to date.
func finishLadoAfterUpstream(ctx context.Context, db *sql.DB) error {
	if err := restoreLadoKeepOpenSessions(ctx, db); err != nil {
		return fmt.Errorf("restore LADO sessions that stay open: %w", err)
	}
	if err := allowStandaloneReportedPRs(ctx, db); err != nil {
		return fmt.Errorf("let sessions without a project report pull requests: %w", err)
	}
	return nil
}

// restoreLadoKeepOpenSessions gives the remembered sessions their value back
// and drops the list with it.
func restoreLadoKeepOpenSessions(ctx context.Context, db *sql.DB) error {
	var remembered int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE type = 'table' AND name = ?`, ladoKeepOpenTable).Scan(&remembered); err != nil || remembered == 0 {
		return err
	}
	return inMigrationTx(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET terminate_on_pr_merge = 0
			WHERE id IN (SELECT session_id FROM `+ladoKeepOpenTable+`)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DROP TABLE `+ladoKeepOpenTable)
		return err
	})
}

const reportedPRTrigger = "report_outputs_pr_created_cdc"

// allowStandaloneReportedPRs lets a session without a project report a pull
// request (GitHub issue #8). Upstream's trigger copies reports.project_id into
// change_log; a blank one has to become NULL there. The trigger keeps its
// name, so an upstream migration that replaces it still finds it, and the next
// Open patches what that migration wrote.
func allowStandaloneReportedPRs(ctx context.Context, db *sql.DB) error {
	var body string
	err := db.QueryRowContext(ctx, `SELECT sql FROM sqlite_schema WHERE type = 'trigger' AND name = ?`, reportedPRTrigger).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	patched := strings.Replace(body, "SELECT r.project_id,", "SELECT NULLIF(r.project_id, ''),", 1)
	if patched == body {
		return nil
	}
	return inMigrationTx(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DROP TRIGGER `+reportedPRTrigger); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, patched)
		return err
	})
}

func inMigrationTx(ctx context.Context, db *sql.DB, run func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := run(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// upLadoTrack applies the LADO migrations a database is missing. Where
// upstream already gave reports.project_id its shape, 0027 has nothing left to
// widen and its own check would fail, so it is recorded as applied without
// running, as upstream's own repairs do with a migration whose effect is there.
func upLadoTrack(ctx context.Context, db *sql.DB, provider *goose.Provider) error {
	declaration, err := reportsDeclaration(ctx, db)
	if err != nil {
		return err
	}
	recorded, err := provider.GetDBVersion(ctx)
	if err != nil {
		return err
	}
	if recorded < ladoStandaloneReportsVersion && declaration != "" && !strings.Contains(declaration, "REFERENCES projects") {
		if _, err := provider.UpTo(ctx, ladoStandaloneReportsVersion-1); err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO `+ladoVersionTable+` (version_id, is_applied)
			SELECT ?, 1 WHERE NOT EXISTS (
				SELECT 1 FROM `+ladoVersionTable+` WHERE version_id = ? AND is_applied = 1
			)`, ladoStandaloneReportsVersion, ladoStandaloneReportsVersion); err != nil {
			return fmt.Errorf("record LADO migration %d as applied: %w", ladoStandaloneReportsVersion, err)
		}
	}
	_, err = provider.Up(ctx)
	return err
}
