import { QueryClient, type QueryKey } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import {
	type LadoAttention,
	type LadoTask,
	ladoAlertsQueryKey,
	ladoAttentionQueryKey,
	ladoEffectiveProjectQueryKey,
	ladoEffectiveQueryKey,
	ladoProjectUsageQueryKey,
	ladoRuleQueryKey,
	ladoRulesQueryKey,
	ladoTaskRelaysQueryKey,
	ladoTasksQueryKey,
	ladoTaskUsageQueryKey,
	ladoTaskViewQueryKey,
} from "./lado";
import {
	ladoDBChangeExecutionQueryKey,
	ladoDBChangeFileQueryKey,
	ladoDBChangeSettingsQueryKey,
	ladoDBChangeSummariesQueryKey,
} from "./lado-db-changes";
import { createLadoEventBatch } from "./lado-events";
import { ladoLogIncidentsQueryKey, ladoLogWatchQueryKey } from "./lado-log-watch";
import {
	ladoSetupAdoptionQueryKey,
	ladoSetupConflictsQueryKey,
	ladoSetupInventoryQueryKey,
	ladoSetupItemQueryKey,
	ladoSetupItemsQueryKey,
} from "./lado-setup";

// The views a test caches, by name.
const views: Record<string, QueryKey> = {
	inventory: ladoSetupInventoryQueryKey,
	globalConflicts: ladoSetupConflictsQueryKey(),
	projectConflicts: ladoSetupConflictsQueryKey({ projectId: "demo" }),
	taskConflicts: ladoSetupConflictsQueryKey({ projectId: "demo", taskId: "lado-task-1" }),
	projectItems: ladoSetupItemsQueryKey({ projectId: "demo" }),
	item: ladoSetupItemQueryKey("item-1"),
	adoption: ladoSetupAdoptionQueryKey("adoption-1"),
	projectEffective: ladoEffectiveProjectQueryKey("demo"),
	taskEffective: ladoEffectiveQueryKey("demo", "lado-task-1"),
	tasks: ladoTasksQueryKey("demo"),
	taskView: ladoTaskViewQueryKey("lado-task-1"),
	taskRelays: ladoTaskRelaysQueryKey("lado-task-1"),
	otherTaskRelays: ladoTaskRelaysQueryKey("lado-task-2"),
	otherEffective: ladoEffectiveProjectQueryKey("other"),
	otherTasks: ladoTasksQueryKey("other"),
	rules: ladoRulesQueryKey(false),
	rule: ladoRuleQueryKey("team.review"),
};

const setupViews = ["adoption", "globalConflicts", "inventory", "item", "projectConflicts", "projectItems", "taskConflicts"];

type Payload = Parameters<ReturnType<typeof createLadoEventBatch>["note"]>[0];
type Envelope = Parameters<ReturnType<typeof createLadoEventBatch>["note"]>[1];

// Notes the events, flushes the batch into a query client holding every view,
// and names the views the flush invalidated.
function invalidatedBy(events: { payload: Payload; event?: Envelope; lado: boolean }[]): string[] {
	const queryClient = new QueryClient();
	// Empty lists: a task list must read as one when an AO event checks it.
	for (const key of Object.values(views)) queryClient.setQueryData(key, []);
	const batch = createLadoEventBatch(queryClient);
	for (const { payload, event, lado } of events) {
		expect(batch.note(payload, event), JSON.stringify(payload)).toBe(lado);
	}
	batch.flush((queryKey) => void queryClient.invalidateQueries({ queryKey }));
	return Object.entries(views)
		.filter(([, key]) => queryClient.getQueryState(key)?.isInvalidated)
		.map(([name]) => name)
		.sort();
}

// LADO fork: a local setup change reaches every LADO project the way a rule
// change does (docs/LJY-PRD/TDD.md §4.3).
describe("createLadoEventBatch and local setup", () => {
	it("refreshes the setup views and what applies in each project the change reaches", () => {
		expect(invalidatedBy([{ payload: { kind: "lado_setup", projectId: "demo" }, lado: true }])).toEqual(
			[...setupViews, "projectEffective", "taskEffective", "taskView", "tasks"].sort(),
		);
		// One event per LADO project: both projects refresh.
		expect(
			invalidatedBy([
				{ payload: { kind: "lado_setup", projectId: "demo" }, lado: true },
				{ payload: { kind: "lado_setup", projectId: "other" }, lado: true },
			]),
		).toEqual([...setupViews, "otherEffective", "otherTasks", "projectEffective", "taskEffective", "taskView", "tasks"].sort());
	});

	it("refreshes only the setup views when the change names no project", () => {
		expect(invalidatedBy([{ payload: { kind: "lado_setup" }, lado: true }])).toEqual(setupViews);
	});

	it("flushes a setup change once", () => {
		const queryClient = new QueryClient();
		const batch = createLadoEventBatch(queryClient);
		batch.note({ kind: "lado_setup", projectId: "demo" });
		const first: QueryKey[] = [];
		batch.flush((queryKey) => first.push(queryKey));
		expect(first).toContainEqual(["lado", "setup"]);
		const second: QueryKey[] = [];
		batch.flush((queryKey) => second.push(queryKey));
		expect(second).toEqual([]);
	});

	it("leaves the setup views alone for every other kind", () => {
		// A rule change reaches the rules and what applies, never the setup views.
		expect(invalidatedBy([{ payload: { kind: "lado_rules", projectId: "demo" }, lado: true }])).toEqual(
			["projectEffective", "rule", "rules", "taskEffective", "taskView", "tasks"].sort(),
		);
		expect(invalidatedBy([{ payload: { kind: "lado_task", projectId: "demo", taskId: "lado-task-1" }, lado: true }])).toEqual([
			"taskEffective",
			"taskRelays",
		]);
		expect(
			invalidatedBy([{ payload: { kind: "lado_execution", projectId: "demo", sessionId: "demo-7", taskId: "lado-task-1" }, lado: true }]),
		).toEqual(["taskView", "tasks"]);
		// An event of AO's own is not LADO's.
		expect(
			invalidatedBy([{ payload: { isTerminated: true }, event: { type: "session_updated", projectId: "demo", sessionId: "demo-7" }, lado: false }]),
		).toEqual([]);
	});
});

// LADO fork: a task approved again keeps its older run as previousExecution
// (issue #61). The approve button waits while that run's session lives, so
// the task list refreshes when AO ends or restores the session.
describe("createLadoEventBatch and a task's older run", () => {
	const previousTask = (sessionEnded: boolean): LadoTask =>
		({
			id: "lado-task-1",
			projectId: "demo",
			state: "running",
			previousExecution: { sessionId: "demo-7", planRevisionId: "lado-plan-1", startedAt: "2026-11-05T00:00:00Z", timedOut: false, sessionEnded },
		}) as LadoTask;

	function sessionUpdated(tasks: LadoTask[], isTerminated: boolean): QueryKey[] {
		const queryClient = new QueryClient();
		queryClient.setQueryData(ladoTasksQueryKey("demo"), tasks);
		const batch = createLadoEventBatch(queryClient);
		expect(batch.note({ isTerminated }, { type: "session_updated", projectId: "demo", sessionId: "demo-7" })).toBe(false);
		const invalidated: QueryKey[] = [];
		batch.flush((queryKey) => invalidated.push(queryKey));
		return invalidated;
	}

	it("refreshes the project's tasks when the older run's session comes back", () => {
		expect(sessionUpdated([previousTask(true)], false)).toContainEqual(ladoTasksQueryKey("demo"));
	});

	it("leaves the tasks alone while the older run's session stays as the list shows it", () => {
		expect(sessionUpdated([previousTask(true)], true)).not.toContainEqual(ladoTasksQueryKey("demo"));
		expect(sessionUpdated([previousTask(false)], false)).not.toContainEqual(ladoTasksQueryKey("demo"));
	});
});

// LADO fork: relays of developer instructions (issue #49). A relay's row is a
// task event when LADO records it and when it is delivered or fails, so the
// task's open Relays tab reads again.
describe("createLadoEventBatch and relays", () => {
	it("refreshes the Relays tab of the task the event names", () => {
		expect(invalidatedBy([{ payload: { kind: "lado_task", projectId: "demo", taskId: "lado-task-1" }, lado: true }])).toContain("taskRelays");
		expect(invalidatedBy([{ payload: { kind: "lado_task", projectId: "demo", taskId: "lado-task-2" }, lado: true }])).toEqual(["otherTaskRelays"]);
	});

	it("leaves the Relays tab alone for an event without a task and for other kinds", () => {
		expect(invalidatedBy([{ payload: { kind: "lado_task", projectId: "demo" }, lado: true }])).toEqual([]);
		expect(invalidatedBy([{ payload: { kind: "lado_rules", projectId: "demo" }, lado: true }])).not.toContain("taskRelays");
		expect(
			invalidatedBy([{ payload: { kind: "lado_execution", projectId: "demo", sessionId: "demo-7", taskId: "lado-task-1" }, lado: true }]),
		).not.toContain("taskRelays");
	});
});

// LADO fork: the board's session cards say which relays wait for the
// developer (issue #66). They read the project's attention lists, which a
// relay that starts waiting refreshes, and a task change refreshes only when
// the lists show a relay of that task waiting: sending, rejecting, expiring
// and failing a relay publish its task's change, and nothing else of it.
describe("createLadoEventBatch and the relays on the session cards", () => {
	const attention = (taskId: string): LadoAttention => ({
		projectId: "demo",
		computedAt: "2026-12-02T03:00:00Z",
		archived: false,
		ladoMode: true,
		human: [
			{
				kind: "relay_confirmation",
				label: "워커 지시 확인 대기",
				taskId,
				issue: { ref: "github:acme/demo#7", number: 7, title: "Relay" },
				prs: [],
				state: "running",
				sessionId: "demo-7",
				relayId: "lado-relay-1",
				confirmBy: "2026-12-02T03:30:00Z",
			},
		],
		inProgress: [],
		recent: [],
		lanes: { plan: 0, planReview: 0, queued: 0, board: 1 },
		statusLine: "",
	});

	function refreshed(payloads: Payload[]): string[] {
		const queryClient = new QueryClient();
		queryClient.setQueryData(ladoAttentionQueryKey("demo"), attention("lado-task-1"));
		queryClient.setQueryData(ladoAttentionQueryKey("other"), attention("lado-task-9"));
		const batch = createLadoEventBatch(queryClient);
		for (const payload of payloads) expect(batch.note(payload)).toBe(true);
		batch.flush((queryKey) => void queryClient.invalidateQueries({ queryKey }));
		return ["demo", "other"].filter((projectId) => queryClient.getQueryState(ladoAttentionQueryKey(projectId))?.isInvalidated);
	}

	it("refreshes the project's lists when a relay starts waiting", () => {
		expect(refreshed([{ kind: "lado_relay", op: "awaiting", relayId: "lado-relay-2", taskId: "lado-task-3", projectId: "demo" }])).toEqual(["demo"]);
	});

	it("refreshes them when a task whose relay waits changes", () => {
		expect(refreshed([{ kind: "lado_task", projectId: "demo", taskId: "lado-task-1" }])).toEqual(["demo"]);
	});

	// A read of the lists may answer after a relay closed: a task change that
	// comes while they are read asks for them again, with or without an
	// earlier answer. The event transport's invalidation waits for the running
	// read and then reads once more ("catches up after a fetch started outside
	// the transport", event-transport.test.ts), so that answer is not the last.
	it("asks for the project's lists again on any task's change while they are being read", () => {
		for (const earlier of [undefined, attention("lado-task-9")]) {
			const queryClient = new QueryClient();
			if (earlier) queryClient.setQueryData(ladoAttentionQueryKey("demo"), earlier);
			void queryClient.fetchQuery({ queryKey: ladoAttentionQueryKey("demo"), queryFn: () => new Promise<LadoAttention>(() => undefined), staleTime: 0 });
			expect(queryClient.getQueryState(ladoAttentionQueryKey("demo"))?.fetchStatus).toBe("fetching");
			const batch = createLadoEventBatch(queryClient);
			expect(batch.note({ kind: "lado_task", projectId: "demo", taskId: "lado-task-1" })).toBe(true);
			const asked: QueryKey[] = [];
			batch.flush((queryKey) => asked.push(queryKey));
			expect(asked, earlier ? "a read again" : "the first read").toContainEqual(ladoAttentionQueryKey("demo"));
		}
	});

	it("leaves them alone for another task's change and for a relay event that is not a wait", () => {
		expect(refreshed([{ kind: "lado_task", projectId: "demo", taskId: "lado-task-2" }])).toEqual([]);
		expect(refreshed([{ kind: "lado_task", projectId: "demo" }])).toEqual([]);
		expect(refreshed([{ kind: "lado_relay", op: "delivered", relayId: "lado-relay-1", taskId: "lado-task-1", projectId: "demo" }])).toEqual([]);
	});
});

// LADO fork: the worker watch (issue #42). A session watch or alert event
// refreshes the board's costs and badges and the task's Usage tab; an alert's
// INSERT also hands the alert on for its desktop notification.
describe("createLadoEventBatch and the worker watch", () => {
	const watchViews: Record<string, QueryKey> = {
		projectUsage: ladoProjectUsageQueryKey("demo"),
		taskUsage: ladoTaskUsageQueryKey("lado-task-1"),
		unseenAlerts: ladoAlertsQueryKey("demo", { unseen: true }),
		taskAlerts: ladoAlertsQueryKey("demo", { taskId: "lado-task-1" }),
		otherAlerts: ladoAlertsQueryKey("other", { unseen: true }),
		tasks: ladoTasksQueryKey("demo"),
	};

	function watched(payloads: Payload[]) {
		const queryClient = new QueryClient();
		for (const key of Object.values(watchViews)) queryClient.setQueryData(key, []);
		const onNewAlerts = vi.fn();
		const batch = createLadoEventBatch(queryClient, { onNewAlerts });
		for (const payload of payloads) expect(batch.note(payload, { type: "session_updated", projectId: "demo", sessionId: "demo-3" })).toBe(true);
		batch.flush((queryKey) => void queryClient.invalidateQueries({ queryKey }));
		const invalidated = Object.entries(watchViews)
			.filter(([, key]) => queryClient.getQueryState(key)?.isInvalidated)
			.map(([name]) => name)
			.sort();
		return { invalidated, onNewAlerts, batch };
	}

	it("hands a raised alert on once and refreshes the usage and alert views", () => {
		const insert = { kind: "lado_alert", alertId: 7, op: "insert", projectId: "demo", taskId: "lado-task-1", sessionId: "demo-3" };
		const { invalidated, onNewAlerts, batch } = watched([insert, insert]);
		expect(invalidated).toEqual(["projectUsage", "taskAlerts", "taskUsage", "unseenAlerts"]);
		expect(onNewAlerts).toHaveBeenCalledTimes(1);
		expect(onNewAlerts).toHaveBeenCalledWith([{ alertId: 7, projectId: "demo", taskId: "lado-task-1" }]);
		// A second flush hands nothing on.
		batch.flush(() => undefined);
		expect(onNewAlerts).toHaveBeenCalledTimes(1);
	});

	it("refreshes the badges for a seen alert without a notification", () => {
		const { invalidated, onNewAlerts } = watched([
			{ kind: "lado_alert", alertId: 7, op: "update", projectId: "demo", taskId: "lado-task-1", sessionId: "" },
		]);
		expect(invalidated).toEqual(["projectUsage", "taskAlerts", "taskUsage", "unseenAlerts"]);
		expect(onNewAlerts).not.toHaveBeenCalled();
	});

	it("refreshes only the usage for a session watch change", () => {
		const { invalidated, onNewAlerts } = watched([{ kind: "lado_watch", projectId: "demo", taskId: "lado-task-1", sessionId: "demo-3" }]);
		expect(invalidated).toEqual(["projectUsage", "taskUsage"]);
		expect(onNewAlerts).not.toHaveBeenCalled();
	});
});

// LADO fork: a log watch event (issue #87) refreshes the project's log watch
// settings and its incidents, which the board's cards count.
describe("createLadoEventBatch and the log watch", () => {
	const logViews: Record<string, QueryKey> = {
		settings: ladoLogWatchQueryKey("demo"),
		incidents: ladoLogIncidentsQueryKey("demo"),
		otherIncidents: ladoLogIncidentsQueryKey("other"),
		tasks: ladoTasksQueryKey("demo"),
	};

	function invalidatedByLog(payload: Payload, event?: Envelope): string[] {
		const queryClient = new QueryClient();
		for (const key of Object.values(logViews)) queryClient.setQueryData(key, []);
		const batch = createLadoEventBatch(queryClient);
		expect(batch.note(payload, event)).toBe(true);
		batch.flush((queryKey) => void queryClient.invalidateQueries({ queryKey }));
		return Object.entries(logViews)
			.filter(([, key]) => queryClient.getQueryState(key)?.isInvalidated)
			.map(([name]) => name)
			.sort();
	}

	it("refreshes the project's incidents and settings for a fingerprint change", () => {
		expect(
			invalidatedByLog(
				{ kind: "lado_log_watch", projectId: "demo", fingerprintId: 4, op: "update" } as Payload,
				{ type: "session_updated", projectId: "demo" },
			),
		).toEqual(["incidents", "settings"]);
	});

	it("refreshes them for a settings change without a fingerprint", () => {
		expect(invalidatedByLog({ kind: "lado_log_watch", projectId: "demo", op: "settings" })).toEqual(["incidents", "settings"]);
	});

	it("leaves other projects alone and ignores an event without a project", () => {
		expect(invalidatedByLog({ kind: "lado_log_watch", projectId: "other", op: "insert" })).toEqual(["otherIncidents"]);
		const batch = createLadoEventBatch(new QueryClient());
		expect(batch.note({ kind: "lado_log_watch" })).toBe(false);
	});
});

// LADO fork: a database change event (issue #97) refreshes the project's
// settings and the board's summary, and the run's SQL files when it names one.
describe("createLadoEventBatch and database changes", () => {
	const dbViews: Record<string, QueryKey> = {
		settings: ladoDBChangeSettingsQueryKey("demo"),
		summaries: ladoDBChangeSummariesQueryKey("demo"),
		otherSummaries: ladoDBChangeSummariesQueryKey("other"),
		execution: ladoDBChangeExecutionQueryKey("demo-3"),
		file: ladoDBChangeFileQueryKey("demo-3", "https://github.com/o/r/pull/1", "abc"),
		otherExecution: ladoDBChangeExecutionQueryKey("demo-4"),
		tasks: ladoTasksQueryKey("demo"),
	};

	function invalidatedByDB(payload: Payload): string[] {
		const queryClient = new QueryClient();
		for (const key of Object.values(dbViews)) queryClient.setQueryData(key, []);
		const batch = createLadoEventBatch(queryClient);
		expect(batch.note(payload, { type: "session_updated", projectId: "demo" })).toBe(true);
		batch.flush((queryKey) => void queryClient.invalidateQueries({ queryKey }));
		return Object.entries(dbViews)
			.filter(([, key]) => queryClient.getQueryState(key)?.isInvalidated)
			.map(([name]) => name)
			.sort();
	}

	it("refreshes the settings and the summary for a settings change", () => {
		expect(invalidatedByDB({ kind: "lado_db_change", projectId: "demo", sessionId: null, op: "settings" } as Payload)).toEqual([
			"settings",
			"summaries",
		]);
	});

	it("refreshes the run's SQL files too for a run or an application", () => {
		expect(invalidatedByDB({ kind: "lado_db_change", projectId: "demo", sessionId: "demo-3", op: "run" } as Payload)).toEqual([
			"execution",
			"file",
			"settings",
			"summaries",
		]);
	});

	it("ignores an event without a project", () => {
		const batch = createLadoEventBatch(new QueryClient());
		expect(batch.note({ kind: "lado_db_change", sessionId: "demo-3" } as Payload)).toBe(false);
	});
});

// LADO fork: an orchestrator notice's INSERT hands the notice on for its
// desktop notification, once per batch; it refreshes nothing.
describe("createLadoEventBatch and orchestrator notices", () => {
	it("hands a queued notice on once and refreshes nothing", () => {
		const queryClient = new QueryClient();
		queryClient.setQueryData(ladoTasksQueryKey("demo"), []);
		const onNewNotices = vi.fn();
		const batch = createLadoEventBatch(queryClient, { onNewNotices });
		const insert = { kind: "lado_notice", noticeId: 5, op: "insert", projectId: "demo" };
		for (const payload of [insert, insert]) expect(batch.note(payload, { type: "session_updated", projectId: "demo" })).toBe(true);
		const invalidate = vi.fn();
		batch.flush(invalidate);
		expect(invalidate).not.toHaveBeenCalled();
		expect(onNewNotices).toHaveBeenCalledTimes(1);
		expect(onNewNotices).toHaveBeenCalledWith([{ noticeId: 5, projectId: "demo" }]);
		batch.flush(() => undefined);
		expect(onNewNotices).toHaveBeenCalledTimes(1);
	});

	it("takes a notice event without an id or project as LADO's and hands nothing on", () => {
		const onNewNotices = vi.fn();
		const batch = createLadoEventBatch(new QueryClient(), { onNewNotices });
		expect(batch.note({ kind: "lado_notice", op: "insert", projectId: "demo" })).toBe(true);
		expect(batch.note({ kind: "lado_notice", noticeId: 6, op: "insert" })).toBe(false);
		batch.flush(() => undefined);
		expect(onNewNotices).not.toHaveBeenCalled();
	});
});
