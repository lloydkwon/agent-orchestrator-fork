// LADO fork: what LADO's change events refresh beyond the Plan lane
// (docs/LJY-PRD/TDD.md §4.3). The shared event transport notes each event's
// payload here and flushes the batch with its own invalidation, so it only
// carries hook lines (TDD §1.2).
import type { QueryClient, QueryKey } from "@tanstack/react-query";
import {
	ladoAlertsProjectQueryKey,
	ladoAttentionQueryKey,
	ladoCheckLogSessionQueryKey,
	ladoEffectiveProjectQueryKey,
	ladoEffectiveQueryKey,
	ladoExecutionQueryKey,
	ladoProjectUsageQueryKey,
	ladoRuleQueryRoot,
	ladoRulesQueryRoot,
	ladoTaskForSession,
	ladoTaskRelaysQueryKey,
	ladoTasksQueryKey,
	ladoTaskUsageQueryKey,
	ladoTaskViewQueryKey,
	ladoTaskViewQueryRoot,
	type LadoAttention,
	type LadoExecution,
	type LadoTask,
} from "./lado";
import { ladoTaskHasAwaitingRelay } from "./lado-awaiting-relays";
import type { LadoAlertEvent } from "./lado-alert-notifications";
import type { LadoNoticeEvent } from "./lado-notice-notifications";
import type { LadoRelayEvent } from "./lado-relay-notifications";
import { ladoDBChangeExecutionQueryKey, ladoDBChangeProjectQueryKey } from "./lado-db-changes";
import { ladoBackgroundQueryKey } from "./lado-background";
import { ladoLogWatchProjectQueryKey } from "./lado-log-watch";
import { ladoSetupQueryRoot } from "./lado-setup";

type LadoEventPayload =
	| {
			kind?: unknown;
			projectId?: unknown;
			taskId?: unknown;
			sessionId?: unknown;
			isTerminated?: unknown;
			fromSession?: unknown;
			alertId?: unknown;
			noticeId?: unknown;
			relayId?: unknown;
			op?: unknown;
	  }
	| undefined;
/** The change event's own routing fields: its type, and the project and session it names. */
type LadoEventEnvelope = { type?: unknown; projectId?: unknown; sessionId?: unknown } | undefined;

// AO's PR events. With a session ending or coming back, they move what an
// execution's task shows (running, completed, failed, closed unmerged), and
// LADO's own tables do not change then.
const prEventTypes = new Set(["pr_created", "pr_updated", "pr_session_changed"]);

/**
 * The task list's older run in the session: a task approved again after it
 * keeps it as previousExecution. Kept apart from ladoTaskForSession, which
 * gives the session's card its task and must not take an older run's.
 */
function previousRunInSession(tasks: readonly LadoTask[], sessionId: string): LadoTask["previousExecution"] {
	return tasks.find((task) => task.previousExecution?.sessionId === sessionId)?.previousExecution;
}

/**
 * Whether the board's task list and the session's run panel show the run in
 * the session as ended; empty when neither shows a run there. The list counts
 * a task's older run too: the approve button waits while its session lives,
 * and AO can restore it. Every update of a session says whether it ended, so
 * comparing keeps a live run's activity from refetching LADO's views.
 */
function shownRunEnds(queryClient: Pick<QueryClient, "getQueryData">, projectId: string, sessionId: string): boolean[] {
	const tasks = queryClient.getQueryData<LadoTask[]>(ladoTasksQueryKey(projectId));
	const task = tasks ? ladoTaskForSession(tasks, sessionId) : undefined;
	const previous = tasks ? previousRunInSession(tasks, sessionId) : undefined;
	const run = queryClient.getQueryData<LadoExecution | null>(ladoExecutionQueryKey(sessionId));
	return [task?.execution?.sessionEnded, previous?.sessionEnded, run?.sessionEnded].filter((ended) => ended !== undefined);
}

/** Whether the event can move a session's LADO merge verdict, which the session list carries (#115). */
export function ladoEventMovesSessionList(payload: LadoEventPayload): boolean {
	return payload?.kind === "lado_execution" || payload?.kind === "lado_db_change";
}

/** What a batch hands on besides invalidations. */
export type LadoEventBatchOptions = {
	/** The alerts raised since the last flush, from their INSERT events; a replay can name one again. */
	onNewAlerts?: (alerts: LadoAlertEvent[]) => void;
	/** The orchestrator notices queued since the last flush, from their INSERT events; a replay can name one again. */
	onNewNotices?: (notices: LadoNoticeEvent[]) => void;
	/** The relays recorded as awaiting the developer since the last flush (issue #41); a replay can name one again. */
	onAwaitingRelays?: (relays: LadoRelayEvent[]) => void;
};

/**
 * Collects LADO refreshes between flushes. note() reads one change event's
 * payload and says whether it was LADO's, which leaves the workspaces alone;
 * flush() invalidates what the noted events reach. The query client tells
 * which sessions run LADO's work as the open views show them.
 */
export function createLadoEventBatch(queryClient: Pick<QueryClient, "getQueryData" | "getQueryState">, options: LadoEventBatchOptions = {}) {
	// Whether rules changed, and the LADO projects the change reaches.
	let rulesChanged = false;
	const ruleProjects = new Set<string>();
	// Whether local setup changed, and the LADO projects the change reaches.
	let setupChanged = false;
	const setupProjects = new Set<string>();
	// Tasks whose effective rules a task change can change: its agent, its approval.
	const tasks = new Map<string, { projectId: string; taskId: string }>();
	// Runs that started or timed out, or whose session ended or PR changed;
	// the projects whose tasks they move; and the tasks LADO named.
	const executions = new Set<string>();
	const executionProjects = new Set<string>();
	const executionTasks = new Set<string>();
	// The worker watch (issue #42): projects and tasks whose usage, compactions
	// or alerts moved, projects whose alerts moved, and the alerts raised.
	const watchProjects = new Set<string>();
	const watchTasks = new Set<string>();
	const alertProjects = new Set<string>();
	const newAlerts = new Map<number, LadoAlertEvent>();
	// The production log watch (issue #87): projects whose settings, sources
	// or fingerprints changed.
	const logWatchProjects = new Set<string>();
	// Production database changes (issue #97): projects whose settings, runs
	// or applications changed, and the runs whose SQL files moved.
	const dbChangeProjects = new Set<string>();
	const dbChangeSessions = new Set<string>();
	// A session's background tasks changed (LADO fork, 2026-11-27): the sidebar's 💻.
	let backgroundChanged = false;
	// Orchestrator notices queued, for their desktop notifications; they
	// refresh no view.
	const newNotices = new Map<number, LadoNoticeEvent>();
	// Terminal orchestrators' relays that wait for the developer (issue #41),
	// for their desktop notifications; the task's lado_task event refreshes
	// its Relays tab.
	const awaitingRelays = new Map<string, LadoRelayEvent>();
	// Projects whose relays started or stopped waiting for the developer: the
	// board's session cards (issue #66).
	const relayProjects = new Set<string>();
	return {
		note(payload: LadoEventPayload, event?: LadoEventEnvelope): boolean {
			if (payload?.kind === "lado_background") {
				backgroundChanged = true;
				return true;
			}
			// A session's limit, stall or compactions changed, or an alert was
			// raised or seen: the board's costs and badges and the task's usage.
			if ((payload?.kind === "lado_watch" || payload?.kind === "lado_alert") && typeof payload.projectId === "string" && payload.projectId) {
				const projectId = payload.projectId;
				const taskId = typeof payload.taskId === "string" ? payload.taskId : "";
				watchProjects.add(projectId);
				if (taskId) watchTasks.add(taskId);
				if (payload.kind === "lado_alert") {
					alertProjects.add(projectId);
					if (payload.op === "insert" && typeof payload.alertId === "number" && taskId) {
						newAlerts.set(payload.alertId, { alertId: payload.alertId, projectId, taskId });
					}
				}
				return true;
			}
			// An orchestrator notice was queued: its desktop notification.
			if (payload?.kind === "lado_notice" && typeof payload.projectId === "string" && payload.projectId) {
				if (payload.op === "insert" && typeof payload.noticeId === "number") {
					newNotices.set(payload.noticeId, { noticeId: payload.noticeId, projectId: payload.projectId });
				}
				return true;
			}
			// A relay was recorded as awaiting the developer: its desktop notification.
			if (payload?.kind === "lado_relay" && typeof payload.projectId === "string" && payload.projectId) {
				if (payload.op === "awaiting" && typeof payload.relayId === "string" && payload.relayId && typeof payload.taskId === "string" && payload.taskId) {
					awaitingRelays.set(payload.relayId, { relayId: payload.relayId, projectId: payload.projectId, taskId: payload.taskId });
					relayProjects.add(payload.projectId);
				}
				return true;
			}
			// A log watch's settings or a fingerprint changed: the project's log
			// watch settings and its incidents, which the board's cards count.
			if (payload?.kind === "lado_log_watch" && typeof payload.projectId === "string" && payload.projectId) {
				logWatchProjects.add(payload.projectId);
				return true;
			}
			// A repository's database change settings, a run of its SQL or a
			// file's application changed: the project's settings and the board's
			// summary, and the run's SQL files in its open panel.
			if (payload?.kind === "lado_db_change" && typeof payload.projectId === "string" && payload.projectId) {
				dbChangeProjects.add(payload.projectId);
				if (typeof payload.sessionId === "string" && payload.sessionId) dbChangeSessions.add(payload.sessionId);
				return true;
			}
			if (payload?.kind === "lado_task" && typeof payload.projectId === "string" && payload.projectId) {
				if (typeof payload.taskId === "string" && payload.taskId) {
					tasks.set(`${payload.projectId}\0${payload.taskId}`, { projectId: payload.projectId, taskId: payload.taskId });
					// A relay that was sent, rejected, expired or failed publishes
					// only its task's change; the other task changes leave the
					// cards' relays alone, so the project's lists are not read again.
					// While they are being read, the answer may name a relay that
					// this change closed, so they are read again then too.
					const attentionKey = ladoAttentionQueryKey(payload.projectId);
					const reading = queryClient.getQueryState(attentionKey)?.fetchStatus === "fetching";
					if (reading || ladoTaskHasAwaitingRelay(queryClient.getQueryData<LadoAttention>(attentionKey), payload.taskId)) {
						relayProjects.add(payload.projectId);
					}
				}
				return true;
			}
			// Rules are global; the daemon sends one event for each LADO project a
			// change reaches.
			if (payload?.kind === "lado_rules") {
				rulesChanged = true;
				if (typeof payload.projectId === "string" && payload.projectId) ruleProjects.add(payload.projectId);
				return true;
			}
			// Local setup applies like rules: one event for each LADO project a
			// managed item, version, binding or acceptance reaches.
			if (payload?.kind === "lado_setup") {
				setupChanged = true;
				if (typeof payload.projectId === "string" && payload.projectId) setupProjects.add(payload.projectId);
				return true;
			}
			// A run started, or LADO stopped it at its deadline.
			if (payload?.kind === "lado_execution" && typeof payload.projectId === "string" && payload.projectId) {
				executionProjects.add(payload.projectId);
				if (typeof payload.sessionId === "string" && payload.sessionId) executions.add(payload.sessionId);
				if (typeof payload.taskId === "string" && payload.taskId) executionTasks.add(payload.taskId);
				return true;
			}
			// Not LADO's own event, but it can end a run, bring it back when AO
			// restores its session (a failed run runs again), or change its PR.
			// Only a project's open lanes and a session's open run panel refetch.
			if (typeof event?.projectId === "string" && event.projectId && typeof event.sessionId === "string" && event.sessionId) {
				const isTerminated = payload?.isTerminated;
				const moved =
					event.type === "session_updated" &&
					typeof isTerminated === "boolean" &&
					shownRunEnds(queryClient, event.projectId, event.sessionId).some((ended) => ended !== isTerminated);
				if (moved || (typeof event.type === "string" && prEventTypes.has(event.type))) {
					executionProjects.add(event.projectId);
					executions.add(event.sessionId);
					// A PR that moved to another session also leaves its old run.
					if (typeof payload?.fromSession === "string" && payload.fromSession) executions.add(payload.fromSession);
				}
			}
			return false;
		},
		flush(invalidate: (queryKey: QueryKey) => void): void {
			if (backgroundChanged) {
				invalidate(ladoBackgroundQueryKey);
				backgroundChanged = false;
			}
			// A rule change can send approved tasks back to review: refresh the
			// rules, what applies in each project reached, its lanes, and the
			// open task view, whose key does not name its project.
			if (rulesChanged) {
				invalidate(ladoRulesQueryRoot);
				invalidate(ladoRuleQueryRoot);
				if (ruleProjects.size > 0) invalidate(ladoTaskViewQueryRoot);
				rulesChanged = false;
			}
			for (const projectId of ruleProjects) {
				invalidate(ladoEffectiveProjectQueryKey(projectId));
				invalidate(ladoTasksQueryKey(projectId));
			}
			ruleProjects.clear();
			// A setup change can send approved tasks back to review as a rule
			// change does: refresh the inventory, the items, conflicts and
			// adoptions of every scope, and what applies in each project reached.
			if (setupChanged) {
				invalidate(ladoSetupQueryRoot);
				if (setupProjects.size > 0) invalidate(ladoTaskViewQueryRoot);
				setupChanged = false;
			}
			for (const projectId of setupProjects) {
				invalidate(ladoEffectiveProjectQueryKey(projectId));
				invalidate(ladoTasksQueryKey(projectId));
			}
			setupProjects.clear();
			// The task's open Rules tab, and its Relays tab: a relay's row is a
			// task event when LADO records it and when it is delivered or fails.
			for (const { projectId, taskId } of tasks.values()) {
				invalidate(ladoEffectiveQueryKey(projectId, taskId));
				invalidate(ladoTaskRelaysQueryKey(taskId));
			}
			tasks.clear();
			// The run's panel with its check output, and its task's lanes, board
			// card and open view.
			for (const sessionId of executions) {
				invalidate(ladoExecutionQueryKey(sessionId));
				invalidate(ladoCheckLogSessionQueryKey(sessionId));
			}
			executions.clear();
			for (const projectId of executionProjects) invalidate(ladoTasksQueryKey(projectId));
			executionProjects.clear();
			for (const taskId of executionTasks) invalidate(ladoTaskViewQueryKey(taskId));
			executionTasks.clear();
			// The worker watch's board costs and badges, and the task's open Usage tab.
			for (const projectId of watchProjects) invalidate(ladoProjectUsageQueryKey(projectId));
			watchProjects.clear();
			for (const taskId of watchTasks) invalidate(ladoTaskUsageQueryKey(taskId));
			watchTasks.clear();
			for (const projectId of alertProjects) invalidate(ladoAlertsProjectQueryKey(projectId));
			alertProjects.clear();
			for (const projectId of logWatchProjects) invalidate(ladoLogWatchProjectQueryKey(projectId));
			logWatchProjects.clear();
			for (const projectId of dbChangeProjects) invalidate(ladoDBChangeProjectQueryKey(projectId));
			dbChangeProjects.clear();
			for (const sessionId of dbChangeSessions) invalidate(ladoDBChangeExecutionQueryKey(sessionId));
			dbChangeSessions.clear();
			for (const projectId of relayProjects) invalidate(ladoAttentionQueryKey(projectId));
			relayProjects.clear();
			if (newAlerts.size > 0) {
				const raised = [...newAlerts.values()];
				newAlerts.clear();
				options.onNewAlerts?.(raised);
			}
			if (newNotices.size > 0) {
				const queued = [...newNotices.values()];
				newNotices.clear();
				options.onNewNotices?.(queued);
			}
			if (awaitingRelays.size > 0) {
				const awaiting = [...awaitingRelays.values()];
				awaitingRelays.clear();
				options.onAwaitingRelays?.(awaiting);
			}
		},
	};
}
