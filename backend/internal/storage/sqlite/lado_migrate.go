package sqlite

// LADO fork: the LADO migration track (docs/LJY-PRD/TDD.md §4.1 and
// docs/LJY-PRD/adr/0004-data-same-db-separate-migration-track.md). LADO tables
// share the database, but their migrations never enter upstream's
// goose_db_version: they run from their own directory and version table, after
// every upstream migration and repair, so fresh and upgraded databases apply
// the two tracks in the same order.

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"

	"github.com/pressly/goose/v3"
)

//go:embed migrations_lado/*.sql
var ladoMigrationsFS embed.FS

// ladoVersionTable is the LADO track's goose ledger.
const ladoVersionTable = "lado_goose_db_version"

// ladoCDCTriggers holds the CREATE TRIGGER statements, each named lado_cdc_*,
// that write LADO rows into change_log (TDD §4.3). Upstream rebuilds
// change_log and other tables by copy and rename, dropping only the triggers it
// knows, and a trigger it does not know fails that rename. So these are dropped
// before upstream runs and recreated after the LADO track on every open, and
// LADO migrations never create lado_cdc_* triggers themselves.
var ladoCDCTriggers = []string{
	// A task becomes visible once it has an issue. Rows without a session use
	// session_updated with a NULL session id, one row per project, and a
	// project that is not registered gets no row (TDD §4.3).
	`CREATE TRIGGER lado_cdc_tasks_insert
AFTER INSERT ON lado_tasks
WHEN NEW.issue_ref IS NOT NULL
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT projects.id, NULL, 'session_updated',
        json_object('kind', 'lado_task', 'taskId', NEW.id, 'projectId', projects.id),
        datetime('now')
    FROM projects
    WHERE projects.id = NEW.project_id;
END`,
	// Refreshing an issue that did not change touches only issue_observed_at
	// and updated_at, and publishes nothing.
	`CREATE TRIGGER lado_cdc_tasks_update
AFTER UPDATE ON lado_tasks
WHEN NEW.issue_ref IS NOT NULL AND (
    OLD.issue_ref IS NOT NEW.issue_ref OR
    OLD.agent IS NOT NEW.agent OR
    OLD.model IS NOT NEW.model OR
    OLD.issue_title IS NOT NEW.issue_title OR
    OLD.issue_state IS NOT NEW.issue_state OR
    OLD.issue_url IS NOT NEW.issue_url OR
    OLD.issue_snapshot_sha256 IS NOT NEW.issue_snapshot_sha256 OR
    OLD.cancelled_at IS NOT NEW.cancelled_at
)
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT projects.id, NULL, 'session_updated',
        json_object('kind', 'lado_task', 'taskId', NEW.id, 'projectId', projects.id),
        datetime('now')
    FROM projects
    WHERE projects.id = NEW.project_id;
END`,
	// Plan requests, revisions and approvals change a task's state, so they
	// publish the task's change. A delivery retry that changes only the
	// attempt count publishes nothing; delivery and giving up do, and so does
	// each step of a plan worker but a reminder and a spawn attempt.
	ladoPlanCDCTrigger("lado_cdc_plan_requests_insert", "AFTER INSERT ON lado_plan_requests", ""),
	ladoPlanCDCTrigger("lado_cdc_plan_requests_update", "AFTER UPDATE ON lado_plan_requests",
		`WHEN OLD.delivered_at IS NOT NEW.delivered_at OR OLD.failed_at IS NOT NEW.failed_at OR
    OLD.session_id IS NOT NEW.session_id OR
    OLD.waiting_reason IS NOT NEW.waiting_reason OR
    OLD.draft_submitted_at IS NOT NEW.draft_submitted_at OR
    OLD.feedback_sent_at IS NOT NEW.feedback_sent_at OR
    OLD.submitted_at IS NOT NEW.submitted_at OR
    OLD.fix_requested_at IS NOT NEW.fix_requested_at OR
    OLD.cleaned_at IS NOT NEW.cleaned_at`),
	// A plan worker's critique publishes its task's change when it is made,
	// when its critic starts and when it ends; revision metrics when they are
	// written.
	ladoPlanRequestChildCDCTrigger("lado_cdc_plan_critiques_insert", "AFTER INSERT ON lado_plan_critiques", ""),
	ladoPlanRequestChildCDCTrigger("lado_cdc_plan_critiques_update", "AFTER UPDATE ON lado_plan_critiques",
		"WHEN OLD.state IS NOT NEW.state OR OLD.session_id IS NOT NEW.session_id"),
	ladoPlanRequestChildCDCTrigger("lado_cdc_plan_revision_metrics_insert", "AFTER INSERT ON lado_plan_revision_metrics", ""),
	ladoPlanRequestChildCDCTrigger("lado_cdc_plan_revision_metrics_update", "AFTER UPDATE ON lado_plan_revision_metrics", ""),
	ladoPlanCDCTrigger("lado_cdc_plan_revisions_insert", "AFTER INSERT ON lado_plan_revisions", ""),
	ladoPlanCDCTrigger("lado_cdc_plan_approvals_insert", "AFTER INSERT ON lado_plan_approvals", ""),
	// A queue entry publishes its task's change when it is made and when a
	// fact the task's state or its reason reads changes; lease times, the
	// next attempt and the error text change only with one of those.
	ladoPlanCDCTrigger("lado_cdc_queue_entries_insert", "AFTER INSERT ON lado_queue_entries", ""),
	ladoPlanCDCTrigger("lado_cdc_queue_entries_update", "AFTER UPDATE ON lado_queue_entries",
		`WHEN OLD.lease_token IS NOT NEW.lease_token OR
    OLD.waiting_reason IS NOT NEW.waiting_reason OR
    OLD.review_required_reason IS NOT NEW.review_required_reason OR
    OLD.blocked_reason IS NOT NEW.blocked_reason OR
    OLD.dispatched_session_id IS NOT NEW.dispatched_session_id OR
    OLD.failed_at IS NOT NEW.failed_at OR
    OLD.superseded_at IS NOT NEW.superseded_at OR
    OLD.cancelled_at IS NOT NEW.cancelled_at OR
    OLD.attempt_count IS NOT NEW.attempt_count OR
    OLD.parts_started_at IS NOT NEW.parts_started_at OR
    OLD.waiting_detail IS NOT NEW.waiting_detail`),
	// A parts run publishes its task's change when it starts and when the
	// integration branch moves, and each part when it starts and when what
	// the task view shows of it changes (docs/LJY-PRD/TDD.md §5.4).
	ladoPlanCDCTrigger("lado_cdc_part_runs_insert", "AFTER INSERT ON lado_part_runs", ""),
	ladoPlanCDCTrigger("lado_cdc_part_runs_update", "AFTER UPDATE ON lado_part_runs", "WHEN OLD.head_sha IS NOT NEW.head_sha"),
	ladoPlanCDCTrigger("lado_cdc_task_parts_insert", "AFTER INSERT ON lado_task_parts", ""),
	ladoPlanCDCTrigger("lado_cdc_task_parts_update", "AFTER UPDATE ON lado_task_parts",
		`WHEN OLD.state IS NOT NEW.state OR
    OLD.waiting_reason IS NOT NEW.waiting_reason OR
    OLD.waiting_detail IS NOT NEW.waiting_detail OR
    OLD.session_id IS NOT NEW.session_id OR
    OLD.merge_session_id IS NOT NEW.merge_session_id OR
    OLD.attempts IS NOT NEW.attempts OR
    OLD.merge_repo IS NOT NEW.merge_repo`),
	// A parts run's integration branch in one repository publishes when it
	// moves (issue #64); its rows are written with the run, which publishes.
	ladoPartRunChildCDCTrigger("lado_cdc_part_run_repos_update", "AFTER UPDATE ON lado_part_run_repos", "WHEN OLD.head_sha IS NOT NEW.head_sha"),
	// An execution publishes on its session when it starts and when it times
	// out. Dispatch settings and project caps publish nothing.
	ladoExecutionCDCTrigger("lado_cdc_executions_insert", "AFTER INSERT ON lado_executions", ""),
	ladoExecutionCDCTrigger("lado_cdc_executions_update", "AFTER UPDATE ON lado_executions",
		"WHEN OLD.timed_out_at IS NOT NEW.timed_out_at"),
	// A verification record, an integration approval and a check run publish
	// their execution's change when they are made and when the fact the
	// execution's state and view read changes: a record's outcome, reason or
	// hash, an approval's status state or revocation, a run's status. Recomputing an
	// unchanged record touches only computed_at, and a fix request only
	// notified_json. Evidence links and review rounds publish nothing; the
	// record covers them.
	ladoExecutionChildCDCTrigger("lado_cdc_verifications_insert", "AFTER INSERT ON lado_verifications", ""),
	ladoExecutionChildCDCTrigger("lado_cdc_verifications_update", "AFTER UPDATE ON lado_verifications",
		"WHEN OLD.outcome IS NOT NEW.outcome OR OLD.reason IS NOT NEW.reason OR OLD.sha256 IS NOT NEW.sha256"),
	ladoExecutionChildCDCTrigger("lado_cdc_integration_approvals_insert", "AFTER INSERT ON lado_integration_approvals", ""),
	ladoExecutionChildCDCTrigger("lado_cdc_integration_approvals_update", "AFTER UPDATE ON lado_integration_approvals",
		"WHEN OLD.status_state IS NOT NEW.status_state OR OLD.revoked_at IS NOT NEW.revoked_at"),
	// An approval's merge (#31) publishes its execution's change when it is
	// made and when its mode, state or error changes: the run panel and the
	// task's state read them.
	ladoExecutionChildCDCTrigger("lado_cdc_integration_merges_insert", "AFTER INSERT ON lado_integration_merges", ""),
	ladoExecutionChildCDCTrigger("lado_cdc_integration_merges_update", "AFTER UPDATE ON lado_integration_merges",
		"WHEN OLD.mode IS NOT NEW.mode OR OLD.state IS NOT NEW.state OR OLD.error IS NOT NEW.error"),
	ladoExecutionChildCDCTrigger("lado_cdc_check_runs_insert", "AFTER INSERT ON lado_check_runs", ""),
	ladoExecutionChildCDCTrigger("lado_cdc_check_runs_update", "AFTER UPDATE ON lado_check_runs",
		"WHEN OLD.status IS NOT NEW.status"),
	// A PR resolve publishes its execution's change when it is made and when
	// what the execution's state and view read changes: the state, the failed
	// attempts, the resolve worker or the last error. A spawn request, a seen
	// done report and a notified head publish nothing.
	ladoExecutionChildCDCTrigger("lado_cdc_pr_resolves_insert", "AFTER INSERT ON lado_pr_resolves", ""),
	ladoExecutionChildCDCTrigger("lado_cdc_pr_resolves_update", "AFTER UPDATE ON lado_pr_resolves",
		"WHEN OLD.state IS NOT NEW.state OR OLD.attempts IS NOT NEW.attempts OR OLD.session_id IS NOT NEW.session_id OR OLD.error IS NOT NEW.error"),
	// A tracked PR publishes its execution's change when LADO starts tracking
	// it, replaces it with a newer PR, settles it or moves it in the merge
	// order (issue #64).
	ladoExecutionChildCDCTrigger("lado_cdc_execution_prs_insert", "AFTER INSERT ON lado_execution_prs", ""),
	ladoExecutionChildCDCTrigger("lado_cdc_execution_prs_update", "AFTER UPDATE ON lado_execution_prs",
		`WHEN OLD.replaced_at IS NOT NEW.replaced_at OR
    OLD.settled_at IS NOT NEW.settled_at OR
    OLD.settled_pr_state IS NOT NEW.settled_pr_state OR
    OLD.position IS NOT NEW.position OR
    OLD.repo_key IS NOT NEW.repo_key`),
	// A refused reported PR publishes its execution's change when it is
	// recorded and when its reason changes (issue #71).
	ladoExecutionChildCDCTrigger("lado_cdc_reported_pr_refusals_insert", "AFTER INSERT ON lado_reported_pr_refusals", ""),
	ladoExecutionChildCDCTrigger("lado_cdc_reported_pr_refusals_update", "AFTER UPDATE ON lado_reported_pr_refusals",
		"WHEN OLD.reason IS NOT NEW.reason"),
	// A relay of a developer instruction publishes its task's change when it
	// is recorded and when it is delivered or fails, so the task view's relay
	// tab follows (issue #49).
	ladoPlanCDCTrigger("lado_cdc_relays_insert", "AFTER INSERT ON lado_relays", ""),
	ladoPlanCDCTrigger("lado_cdc_relays_update", "AFTER UPDATE ON lado_relays", "WHEN OLD.state IS NOT NEW.state"),
	// A relay that waits for the developer's confirmation in the app (issue
	// #41) also publishes a lado_relay change when it is recorded, so the
	// desktop shows a notification that opens it. The change names the relay
	// and its task only: the event stream also reaches the LAN, and the
	// instruction stays on LADO's loopback routes.
	`CREATE TRIGGER lado_cdc_relays_awaiting_insert
AFTER INSERT ON lado_relays
WHEN NEW.state = 'awaiting_confirmation'
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT projects.id, NULL, 'session_updated',
        json_object('kind', 'lado_relay', 'relayId', NEW.id, 'taskId', NEW.task_id, 'op', 'awaiting', 'projectId', projects.id),
        datetime('now')
    FROM projects
    WHERE projects.id = NEW.project_id;
END`,
	// Rules apply in every LADO project, so a rule, a new version or a Global
	// binding publishes a lado_rules change in each project with LADO mode on.
	// Versions never change, and their deletes follow the rule's.
	ladoModeCDCTrigger("lado_rules", "lado_cdc_rules_insert", "AFTER INSERT ON lado_rules"),
	ladoModeCDCTrigger("lado_rules", "lado_cdc_rules_update", "AFTER UPDATE ON lado_rules"),
	ladoModeCDCTrigger("lado_rules", "lado_cdc_rules_delete", "AFTER DELETE ON lado_rules"),
	ladoModeCDCTrigger("lado_rules", "lado_cdc_rule_versions_insert", "AFTER INSERT ON lado_rule_versions"),
	ladoBindingCDCTrigger("lado_rules", "lado_cdc_rule_bindings_insert", "AFTER INSERT ON lado_rule_bindings", "NEW"),
	ladoBindingCDCTrigger("lado_rules", "lado_cdc_rule_bindings_update", "AFTER UPDATE ON lado_rule_bindings", "NEW"),
	ladoBindingCDCTrigger("lado_rules", "lado_cdc_rule_bindings_delete", "AFTER DELETE ON lado_rule_bindings", "OLD"),
	// Setup items apply in every LADO project as rules do, so an item, a new
	// version, a binding and an accepted conflict publish a lado_setup change
	// the same way; an acceptance has the scopes of a binding. Items change
	// only when they are deleted or restored, acceptances when they are
	// revoked, and adoptions publish through the items they record.
	ladoModeCDCTrigger("lado_setup", "lado_cdc_setup_items_insert", "AFTER INSERT ON lado_setup_items"),
	ladoModeCDCTrigger("lado_setup", "lado_cdc_setup_items_update", "AFTER UPDATE ON lado_setup_items"),
	ladoModeCDCTrigger("lado_setup", "lado_cdc_setup_item_versions_insert", "AFTER INSERT ON lado_setup_item_versions"),
	ladoBindingCDCTrigger("lado_setup", "lado_cdc_setup_bindings_insert", "AFTER INSERT ON lado_setup_bindings", "NEW"),
	ladoBindingCDCTrigger("lado_setup", "lado_cdc_setup_bindings_update", "AFTER UPDATE ON lado_setup_bindings", "NEW"),
	ladoBindingCDCTrigger("lado_setup", "lado_cdc_setup_bindings_delete", "AFTER DELETE ON lado_setup_bindings", "OLD"),
	ladoBindingCDCTrigger("lado_setup", "lado_cdc_conflict_acceptances_insert", "AFTER INSERT ON lado_conflict_acceptances", "NEW"),
	ladoBindingCDCTrigger("lado_setup", "lado_cdc_conflict_acceptances_update", "AFTER UPDATE ON lado_conflict_acceptances", "NEW"),
	// A watch alert publishes when it is raised and when it is seen, so the
	// desktop alert, the kanban badge and other windows follow. A session
	// watch publishes when its limit state, stall state or compactions
	// change; a new row and a moved read offset publish nothing.
	// A session's background tasks publish when AO first hears of them, when
	// they change and when AO forgets them (LADO fork, 2026-11-27): the
	// sidebar shows a session idle on its own background work.
	ladoBackgroundCDCTrigger("lado_cdc_session_background_insert", "AFTER INSERT ON lado_session_background", "", "NEW"),
	ladoBackgroundCDCTrigger("lado_cdc_session_background_update", "AFTER UPDATE ON lado_session_background",
		"WHEN OLD.tasks_json IS NOT NEW.tasks_json", "NEW"),
	ladoBackgroundCDCTrigger("lado_cdc_session_background_delete", "AFTER DELETE ON lado_session_background", "", "OLD"),
	ladoAlertCDCTrigger("lado_cdc_alerts_insert", "AFTER INSERT ON lado_alerts", "", "insert"),
	ladoAlertCDCTrigger("lado_cdc_alerts_update", "AFTER UPDATE ON lado_alerts", "WHEN OLD.seen_at IS NOT NEW.seen_at", "update"),
	// An orchestrator notice publishes once, when LADO queues it, so the
	// desktop app shows it as a notification too. The change names the notice
	// only: the event stream also reaches the LAN, and its text stays on
	// LADO's loopback routes. A repeated key inserts nothing, so it publishes
	// nothing; sending or dropping a notice publishes nothing either.
	`CREATE TRIGGER lado_cdc_orchestrator_notices_insert
AFTER INSERT ON lado_orchestrator_notices
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT projects.id, NULL, 'session_updated',
        json_object('kind', 'lado_notice', 'noticeId', NEW.id, 'op', 'insert', 'projectId', projects.id),
        datetime('now')
    FROM projects
    WHERE projects.id = NEW.project_id;
END`,
	// The log watch publishes a lado_log_watch change in the row's project:
	// a fingerprint when it is recorded and when what the incidents and the
	// card read of it changes, the settings when they are saved or the burst
	// notice is recorded, and a source when its connection state or
	// certificate copies change (issue #87). A settings save always moves
	// updated_at, so the sources and targets it writes need no trigger of
	// their own. Read cursors and per-instance counts publish nothing; the
	// fingerprint row moves with them.
	ladoLogWatchCDCTrigger("lado_cdc_log_fingerprints_insert", "AFTER INSERT ON lado_log_fingerprints", "", "NEW.id", "insert"),
	ladoLogWatchCDCTrigger("lado_cdc_log_fingerprints_update", "AFTER UPDATE ON lado_log_fingerprints",
		`WHEN OLD.count IS NOT NEW.count OR
    OLD.last_seen_at IS NOT NEW.last_seen_at OR
    OLD.task_id IS NOT NEW.task_id OR
    OLD.issue_ref IS NOT NEW.issue_ref OR
    OLD.previous_issue_ref IS NOT NEW.previous_issue_ref OR
    OLD.auto_plan_requested_at IS NOT NEW.auto_plan_requested_at OR
    OLD.auto_plan_held IS NOT NEW.auto_plan_held OR
    OLD.ignored IS NOT NEW.ignored`, "NEW.id", "update"),
	ladoLogWatchCDCTrigger("lado_cdc_log_watch_settings_insert", "AFTER INSERT ON lado_log_watch_settings", "", "NULL", "settings"),
	ladoLogWatchCDCTrigger("lado_cdc_log_watch_settings_update", "AFTER UPDATE ON lado_log_watch_settings", "", "NULL", "settings"),
	ladoLogWatchCDCTrigger("lado_cdc_log_sources_update", "AFTER UPDATE ON lado_log_sources",
		`WHEN OLD.down_since IS NOT NEW.down_since OR
    OLD.down_notified_at IS NOT NEW.down_notified_at OR
    OLD.cert_key IS NOT NEW.cert_key`, "NULL", "settings"),
	// Database changes publish a lado_db_change change in the row's project
	// (issue #97): the settings when they are saved, a run when it is created
	// or moves, and a file's application when it starts and when its result
	// changes. Baseline rows are written with the settings save, which
	// publishes for them.
	ladoDBChangeCDCTrigger("lado_cdc_db_change_settings_insert", "AFTER INSERT ON lado_db_change_settings", "", "NULL", "settings"),
	ladoDBChangeCDCTrigger("lado_cdc_db_change_settings_update", "AFTER UPDATE ON lado_db_change_settings", "", "NULL", "settings"),
	ladoDBChangeCDCTrigger("lado_cdc_db_change_runs_insert", "AFTER INSERT ON lado_db_change_runs", "", "NEW.execution_session_id", "run"),
	ladoDBChangeCDCTrigger("lado_cdc_db_change_runs_update", "AFTER UPDATE ON lado_db_change_runs",
		`WHEN OLD.state IS NOT NEW.state OR
    OLD.attempts IS NOT NEW.attempts OR
    OLD.error IS NOT NEW.error`, "NEW.execution_session_id", "run"),
	ladoDBChangeCDCTrigger("lado_cdc_db_change_applications_insert", "AFTER INSERT ON lado_db_change_applications",
		"WHEN NEW.result <> 'baseline'", "NEW.execution_session_id", "application"),
	ladoDBChangeCDCTrigger("lado_cdc_db_change_applications_update", "AFTER UPDATE ON lado_db_change_applications",
		"WHEN OLD.result IS NOT NEW.result", "NEW.execution_session_id", "application"),
	`CREATE TRIGGER lado_cdc_session_watch_update
AFTER UPDATE ON lado_session_watch
WHEN OLD.limit_state IS NOT NEW.limit_state OR
    OLD.stall_state IS NOT NEW.stall_state OR
    OLD.compactions IS NOT NEW.compactions
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT projects.id, (SELECT sessions.id FROM sessions WHERE sessions.id = NEW.session_id), 'session_updated',
        json_object('kind', 'lado_watch', 'sessionId', NEW.session_id, 'taskId', lado_tasks.id, 'projectId', projects.id),
        datetime('now')
    FROM lado_tasks
    JOIN projects ON projects.id = lado_tasks.project_id
    WHERE lado_tasks.id = NEW.task_id;
END`,
}

// ladoLogWatchCDCTrigger publishes a lado_log_watch change with op in the
// project NEW.project_id names; fingerprint is the fingerprint id expression,
// NULL for a settings change.
func ladoLogWatchCDCTrigger(name, event, when, fingerprint, op string) string {
	if when != "" {
		when = "\n" + when
	}
	return `CREATE TRIGGER ` + name + `
` + event + when + `
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT projects.id, NULL, 'session_updated',
        json_object('kind', 'lado_log_watch', 'projectId', projects.id, 'fingerprintId', ` + fingerprint + `, 'op', '` + op + `'),
        datetime('now')
    FROM projects
    WHERE projects.id = NEW.project_id;
END`
}

// ladoDBChangeCDCTrigger publishes a lado_db_change change with op in the
// project NEW.project_id names; session is the execution session id
// expression, NULL for a settings change. change_log.session_id stays NULL:
// it names only sessions that exist, and the payload carries the id.
func ladoDBChangeCDCTrigger(name, event, when, session, op string) string {
	if when != "" {
		when = "\n" + when
	}
	return `CREATE TRIGGER ` + name + `
` + event + when + `
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT projects.id, NULL, 'session_updated',
        json_object('kind', 'lado_db_change', 'projectId', projects.id, 'sessionId', ` + session + `, 'op', '` + op + `'),
        datetime('now')
    FROM projects
    WHERE projects.id = NEW.project_id;
END`
}

// ladoBackgroundCDCTrigger publishes a session's background-task change on
// the session, in its project. A session already gone publishes nothing.
func ladoBackgroundCDCTrigger(name, event, when, row string) string {
	if when != "" {
		when = "\n" + when
	}
	return `CREATE TRIGGER ` + name + `
` + event + when + `
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT sessions.project_id, sessions.id, 'session_updated',
        json_object('kind', 'lado_background', 'sessionId', sessions.id, 'projectId', sessions.project_id),
        datetime('now')
    FROM sessions
    WHERE sessions.id = ` + row + `.session_id;
END`
}

// ladoAlertCDCTrigger publishes an alert NEW names, with op, on its session,
// in its task's project. change_log names only sessions that exist, so a
// task's alert, whose session is empty, publishes without one.
func ladoAlertCDCTrigger(name, event, when, op string) string {
	if when != "" {
		when = "\n" + when
	}
	return `CREATE TRIGGER ` + name + `
` + event + when + `
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT projects.id, (SELECT sessions.id FROM sessions WHERE sessions.id = NEW.session_id), 'session_updated',
        json_object('kind', 'lado_alert', 'alertId', NEW.id, 'op', '` + op + `', 'sessionId', NEW.session_id,
            'taskId', lado_tasks.id, 'projectId', projects.id),
        datetime('now')
    FROM lado_tasks
    JOIN projects ON projects.id = lado_tasks.project_id
    WHERE lado_tasks.id = NEW.task_id;
END`
}

// ladoPlanCDCTrigger publishes a change of the task that NEW.task_id names,
// in the task's project.
func ladoPlanCDCTrigger(name, event, when string) string {
	if when != "" {
		when = "\n" + when
	}
	return `CREATE TRIGGER ` + name + `
` + event + when + `
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT projects.id, NULL, 'session_updated',
        json_object('kind', 'lado_task', 'taskId', lado_tasks.id, 'projectId', projects.id),
        datetime('now')
    FROM lado_tasks
    JOIN projects ON projects.id = lado_tasks.project_id
    WHERE lado_tasks.id = NEW.task_id;
END`
}

// ladoPartRunChildCDCTrigger publishes a change of the task whose parts run
// NEW.queue_entry_id names, in the task's project.
func ladoPartRunChildCDCTrigger(name, event, when string) string {
	if when != "" {
		when = "\n" + when
	}
	return `CREATE TRIGGER ` + name + `
` + event + when + `
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT projects.id, NULL, 'session_updated',
        json_object('kind', 'lado_task', 'taskId', lado_tasks.id, 'projectId', projects.id),
        datetime('now')
    FROM lado_part_runs
    JOIN lado_tasks ON lado_tasks.id = lado_part_runs.task_id
    JOIN projects ON projects.id = lado_tasks.project_id
    WHERE lado_part_runs.queue_entry_id = NEW.queue_entry_id;
END`
}

// ladoPlanRequestChildCDCTrigger publishes a change of the task whose plan
// request NEW.request_id names, in the task's project.
func ladoPlanRequestChildCDCTrigger(name, event, when string) string {
	if when != "" {
		when = "\n" + when
	}
	return `CREATE TRIGGER ` + name + `
` + event + when + `
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT projects.id, NULL, 'session_updated',
        json_object('kind', 'lado_task', 'taskId', lado_tasks.id, 'projectId', projects.id),
        datetime('now')
    FROM lado_plan_requests
    JOIN lado_tasks ON lado_tasks.id = lado_plan_requests.task_id
    JOIN projects ON projects.id = lado_tasks.project_id
    WHERE lado_plan_requests.id = NEW.request_id;
END`
}

// ladoExecutionCDCTrigger publishes a change of the execution NEW names, on
// its session, in its task's project. change_log names only sessions that
// exist, so an execution whose session row is gone publishes without one.
func ladoExecutionCDCTrigger(name, event, when string) string {
	if when != "" {
		when = "\n" + when
	}
	return `CREATE TRIGGER ` + name + `
` + event + when + `
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT projects.id, (SELECT sessions.id FROM sessions WHERE sessions.id = NEW.session_id), 'session_updated',
        json_object('kind', 'lado_execution', 'sessionId', NEW.session_id, 'taskId', lado_tasks.id, 'projectId', projects.id),
        datetime('now')
    FROM lado_tasks
    JOIN projects ON projects.id = lado_tasks.project_id
    WHERE lado_tasks.id = NEW.task_id;
END`
}

// ladoExecutionChildCDCTrigger publishes, like ladoExecutionCDCTrigger, a
// change of the execution that NEW.execution_session_id names, for a row that
// belongs to it.
func ladoExecutionChildCDCTrigger(name, event, when string) string {
	if when != "" {
		when = "\n" + when
	}
	return `CREATE TRIGGER ` + name + `
` + event + when + `
BEGIN
    INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT projects.id, (SELECT sessions.id FROM sessions WHERE sessions.id = NEW.execution_session_id), 'session_updated',
        json_object('kind', 'lado_execution', 'sessionId', NEW.execution_session_id, 'taskId', lado_tasks.id, 'projectId', projects.id),
        datetime('now')
    FROM lado_executions
    JOIN lado_tasks ON lado_tasks.id = lado_executions.task_id
    JOIN projects ON projects.id = lado_tasks.project_id
    WHERE lado_executions.session_id = NEW.execution_session_id;
END`
}

// ladoProjectChangeInsert writes one change of kind, lado_rules or
// lado_setup, per project the FROM and WHERE clauses that follow it select.
func ladoProjectChangeInsert(kind string) string {
	return `INSERT INTO change_log (project_id, session_id, event_type, payload, created_at)
    SELECT projects.id, NULL, 'session_updated',
        json_object('kind', '` + kind + `', 'projectId', projects.id),
        datetime('now')`
}

// ladoModeCDCTrigger publishes a change of kind in every registered project
// with LADO mode on.
func ladoModeCDCTrigger(kind, name, event string) string {
	return `CREATE TRIGGER ` + name + `
` + event + `
BEGIN
    ` + ladoProjectChangeInsert(kind) + `
    FROM projects
    JOIN lado_project_settings ON lado_project_settings.project_id = projects.id
    WHERE lado_project_settings.lado_mode = 1;
END`
}

// ladoBindingCDCTrigger publishes a change of kind for the scoped row that row
// names, NEW or OLD for a delete: a Global row in every registered project
// with LADO mode on, a project row in that project and a task row in the
// task's project.
func ladoBindingCDCTrigger(kind, name, event, row string) string {
	return `CREATE TRIGGER ` + name + `
` + event + `
BEGIN
    ` + ladoProjectChangeInsert(kind) + `
    FROM projects
    WHERE (` + row + `.scope = 'global' AND projects.id IN (
            SELECT project_id FROM lado_project_settings WHERE lado_mode = 1))
        OR (` + row + `.scope = 'project' AND projects.id = ` + row + `.scope_id)
        OR (` + row + `.scope = 'task' AND projects.id = (
            SELECT project_id FROM lado_tasks WHERE id = ` + row + `.scope_id));
END`
}

// dropLadoCDCTriggers removes every lado_cdc_* trigger ahead of upstream.
func dropLadoCDCTriggers(db *sql.DB) error {
	// Collect the names first: the writer pool has one connection, and open
	// rows would hold it while the drops wait for it.
	names, err := ladoCDCTriggerNames(db)
	if err != nil {
		return err
	}
	for _, name := range names {
		if _, err := db.Exec(`DROP TRIGGER IF EXISTS ` + quoteSQLiteIdent(name)); err != nil {
			return fmt.Errorf("drop %s: %w", name, err)
		}
	}
	return nil
}

func ladoCDCTriggerNames(db *sql.DB) ([]string, error) {
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'trigger' AND name GLOB 'lado_cdc_*'`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// migrateLado applies the LADO track, then recreates the LADO change triggers.
func migrateLado(db *sql.DB) error {
	migrations, err := fs.Sub(ladoMigrationsFS, "migrations_lado")
	if err != nil {
		return fmt.Errorf("open LADO migrations: %w", err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations,
		goose.WithTableName(ladoVersionTable),
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return fmt.Errorf("prepare LADO migrations: %w", err)
	}
	if err := upLadoTrack(context.Background(), db, provider); err != nil {
		return fmt.Errorf("run LADO migrations: %w", err)
	}
	for _, statement := range ladoCDCTriggers {
		if _, err := db.Exec(statement); err != nil {
			return fmt.Errorf("create LADO change trigger: %w", err)
		}
	}
	return nil
}
