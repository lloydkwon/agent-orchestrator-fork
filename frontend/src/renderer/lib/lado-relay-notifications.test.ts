import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { LadoRelay, LadoRelayDetail } from "./lado";

const clickListeners = vi.hoisted(() => new Set<(id: string) => void>());

vi.mock("./bridge", () => ({
	aoBridge: {
		notifications: {
			show: vi.fn(async () => undefined),
			onClick: (listener: (id: string) => void) => {
				clickListeners.add(listener);
				return () => clickListeners.delete(listener);
			},
		},
	},
}));

import { subscribeLadoTaskOpenRequests, takeLadoTaskOpenRequest } from "./lado-alert-notifications";
import { createLadoEventBatch } from "./lado-events";
import {
	LADO_RELAY_RING_KEY,
	LADO_RELAY_RING_SIZE,
	listenLadoRelayClicks,
	showLadoRelayNotifications,
} from "./lado-relay-notifications";

const NOW = Date.parse("2026-11-25T03:01:00Z");

function relay(change: Partial<LadoRelay> = {}): LadoRelay {
	return {
		id: "lado-relay-1",
		taskId: "lado-task-1",
		projectId: "water_ai",
		orchestratorSessionId: "water_ai-orchestrator-1",
		workerSessionId: "water_ai-7",
		instruction: "Run the migration tests again",
		evidence: "migration 테스트 다시 돌려",
		evidenceMessageId: "",
		beyondEvidence: false,
		outsidePlan: false,
		outsidePlanReasons: [],
		state: "awaiting_confirmation",
		confirmBy: "2026-11-25T03:30:00Z",
		createdAt: "2026-11-25T03:00:00Z",
		...change,
	};
}

function detail(change: Partial<LadoRelay> = {}, issueRef = "gitlab:si/water_ai#41@gitlab.example.com"): LadoRelayDetail {
	return { relay: relay(change), issueRef, issueTitle: "Relay from a terminal" };
}

function deps(details: LadoRelayDetail[]) {
	return {
		fetchRelay: vi.fn(async (id: string): Promise<LadoRelayDetail> => {
			const found = details.find((d) => d.relay.id === id);
			if (!found) throw new Error("no relay");
			return found;
		}),
		show: vi.fn(),
		now: () => NOW,
	};
}

const event = (relayId: string, taskId = "lado-task-1") => ({ relayId, projectId: "water_ai", taskId });

beforeEach(() => {
	window.localStorage.clear();
	clickListeners.clear();
	takeLadoTaskOpenRequest("water_ai");
});

afterEach(() => {
	window.localStorage.clear();
});

describe("showLadoRelayNotifications", () => {
	it("shows a relay awaiting the developer once across windows, as a banner naming its issue", async () => {
		const d = deps([detail()]);
		await showLadoRelayNotifications([event("lado-relay-1"), event("lado-relay-1")], d);
		// A replayed event, or the same event in another window.
		await showLadoRelayNotifications([event("lado-relay-1")], d);
		expect(d.show).toHaveBeenCalledTimes(1);
		expect(d.show).toHaveBeenCalledWith({
			id: "lado-relay:lado-relay-1",
			title: "An instruction to a worker awaits you",
			body: "#41: the orchestrator asked to send an instruction to its worker. Click to review it and send or reject it.",
			type: "lado_notice_urgent",
		});
		expect(d.fetchRelay).toHaveBeenCalledTimes(1);
	});

	it("shows nothing for a relay that no longer waits, is past its deadline, is gone or could not be read", async () => {
		const d = deps([
			detail({ id: "lado-relay-2", state: "delivered" }),
			detail({ id: "lado-relay-3", state: "rejected" }),
			detail({ id: "lado-relay-4", confirmBy: new Date(NOW).toISOString() }),
			detail({ id: "lado-relay-5", confirmBy: null }),
		]);
		await showLadoRelayNotifications(["lado-relay-2", "lado-relay-3", "lado-relay-4", "lado-relay-5", "lado-relay-6"].map((id) => event(id)), d);
		expect(d.show).not.toHaveBeenCalled();
		// None is recorded, so a later event of one may still show it.
		expect(window.localStorage.getItem(LADO_RELAY_RING_KEY)).toBeNull();
	});

	it("words a relay of a task without an issue number", async () => {
		const d = deps([detail({}, "")]);
		await showLadoRelayNotifications([event("lado-relay-1")], d);
		expect(d.show.mock.calls[0]?.[0].body).toBe("The orchestrator asked to send an instruction to its worker. Click to review it and send or reject it.");
	});

	it("remembers at most the ring's size of shown relays", async () => {
		const ring = Array.from({ length: LADO_RELAY_RING_SIZE }, (_, i) => ({ relayId: `old-${i}`, projectId: "water_ai", taskId: "t" }));
		window.localStorage.setItem(LADO_RELAY_RING_KEY, JSON.stringify(ring));
		await showLadoRelayNotifications([event("lado-relay-1")], deps([detail()]));
		const stored = JSON.parse(window.localStorage.getItem(LADO_RELAY_RING_KEY) ?? "[]") as { relayId: string }[];
		expect(stored).toHaveLength(LADO_RELAY_RING_SIZE);
		expect(stored.at(-1)?.relayId).toBe("lado-relay-1");
		expect(stored[0]?.relayId).toBe("old-1");
	});
});

describe("listenLadoRelayClicks", () => {
	it("opens a shown relay's task on its Relays tab with the relay, and leaves other ids alone", async () => {
		await showLadoRelayNotifications([event("lado-relay-1")], deps([detail()]));
		const navigate = vi.fn();
		const asked = vi.fn();
		const unsubscribe = subscribeLadoTaskOpenRequests(asked);
		const stop = listenLadoRelayClicks(navigate);
		for (const listener of clickListeners) {
			listener("lado-notice:7");
			listener("lado-relay:lado-relay-99");
			listener("lado-relay:lado-relay-1");
		}
		expect(navigate).toHaveBeenCalledTimes(1);
		expect(navigate).toHaveBeenCalledWith("water_ai");
		expect(asked).toHaveBeenCalledTimes(1);
		expect(takeLadoTaskOpenRequest("water_ai")).toEqual({
			projectId: "water_ai",
			taskId: "lado-task-1",
			tab: "relays",
			relayId: "lado-relay-1",
		});
		stop();
		unsubscribe();
		expect(clickListeners.size).toBe(0);
	});
});

describe("the relay's awaiting event", () => {
	it("hands the relays recorded as awaiting to the batch's option once per flush", () => {
		const onAwaitingRelays = vi.fn();
		const batch = createLadoEventBatch({ getQueryData: () => undefined, getQueryState: () => undefined }, { onAwaitingRelays });
		expect(batch.note({ kind: "lado_relay", op: "awaiting", relayId: "lado-relay-1", taskId: "lado-task-1", projectId: "water_ai" })).toBe(true);
		expect(batch.note({ kind: "lado_relay", op: "awaiting", relayId: "lado-relay-1", taskId: "lado-task-1", projectId: "water_ai" })).toBe(true);
		// An event without a relay or task names nothing to show.
		expect(batch.note({ kind: "lado_relay", op: "awaiting", projectId: "water_ai" })).toBe(true);
		batch.flush(() => undefined);
		expect(onAwaitingRelays).toHaveBeenCalledTimes(1);
		expect(onAwaitingRelays).toHaveBeenCalledWith([event("lado-relay-1")]);
		batch.flush(() => undefined);
		expect(onAwaitingRelays).toHaveBeenCalledTimes(1);
	});
});
