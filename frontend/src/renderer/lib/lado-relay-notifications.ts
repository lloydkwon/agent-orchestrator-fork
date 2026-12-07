// LADO fork: the desktop notification of a relay that awaits the developer
// (issue #41, docs/LJY-PRD/adr/0011-worker-relay.md). A terminal
// orchestrator's relay is recorded as awaiting confirmation and sends nothing
// until the developer sends it in the app; its lado_relay "awaiting" event
// shows it here once, with the id lado-relay:<relayId>. The ids shown are kept
// in a ring in localStorage, which every window of the app shares, so a
// replayed event, a reload or a second window shows nothing again. A relay
// that no longer waits or whose deadline passed shows nothing. A click on one
// opens its task view on the Relays tab with its confirm dialog.
import { appI18n } from "../i18n/instance";
import { aoBridge } from "./bridge";
import { fetchLadoRelay, type LadoRelayDetail } from "./lado";
import { requestLadoTaskOpen } from "./lado-alert-notifications";

export const LADO_RELAY_NOTIFICATION_PREFIX = "lado-relay:";
/** The localStorage key of the ring of shown relays. */
export const LADO_RELAY_RING_KEY = "ao.lado.shownRelays";
/** How many shown relays the ring remembers. */
export const LADO_RELAY_RING_SIZE = 512;

/** A relay awaiting the developer as its event names it. */
export type LadoRelayEvent = { relayId: string; projectId: string; taskId: string };

/** Where a shown relay leads; the ring keeps it so a click after a reload still opens it. */
type ShownRelay = LadoRelayEvent;

function storage(): Storage | undefined {
	try {
		return typeof window === "undefined" ? undefined : window.localStorage;
	} catch {
		return undefined;
	}
}

function readRing(): ShownRelay[] {
	const raw = storage()?.getItem(LADO_RELAY_RING_KEY);
	if (!raw) return [];
	try {
		const parsed: unknown = JSON.parse(raw);
		if (!Array.isArray(parsed)) return [];
		return parsed.filter(
			(entry): entry is ShownRelay =>
				typeof entry === "object" &&
				entry !== null &&
				typeof (entry as ShownRelay).relayId === "string" &&
				typeof (entry as ShownRelay).projectId === "string" &&
				typeof (entry as ShownRelay).taskId === "string",
		);
	} catch {
		return [];
	}
}

function writeRing(entries: readonly ShownRelay[]): void {
	try {
		storage()?.setItem(LADO_RELAY_RING_KEY, JSON.stringify(entries.slice(-LADO_RELAY_RING_SIZE)));
	} catch {
		// A full or blocked storage shows the relay in this window anyway.
	}
}

/**
 * Records the relay as shown and says whether this call was first. The ring
 * is read again right before the write, so of two windows the later one sees
 * the earlier one's entry.
 */
function claimLadoRelay(entry: ShownRelay): boolean {
	const ring = readRing();
	if (ring.some((shown) => shown.relayId === entry.relayId)) return false;
	writeRing([...ring, entry]);
	return true;
}

/** "#41" from "github:acme/demo#41" or "gitlab:group/app#41@gitlab.example.com". */
function issueNumber(issueRef: string): string {
	const match = /#(\d+)(?:@[^#]*)?$/.exec(issueRef);
	return match ? `#${match[1]}` : "";
}

type NotifyDeps = {
	fetchRelay: (relayId: string) => Promise<LadoRelayDetail>;
	show: (notification: { id: string; title: string; body?: string; type?: string }) => Promise<unknown> | void;
	now: () => number;
};

const defaultDeps: NotifyDeps = {
	fetchRelay: fetchLadoRelay,
	show: (notification) => aoBridge.notifications.show(notification),
	now: () => Date.now(),
};

/**
 * Shows each relay awaiting the developer once across windows, as a banner:
 * nothing reaches the worker until the developer acts. One already shown,
 * gone, no longer waiting or past its deadline shows nothing; one that could
 * not be read is not recorded, so a later event of it may still show it.
 */
export async function showLadoRelayNotifications(events: readonly LadoRelayEvent[], deps: NotifyDeps = defaultDeps): Promise<void> {
	const shown = new Set(readRing().map((entry) => entry.relayId));
	const pending = new Map<string, LadoRelayEvent>();
	for (const event of events) if (!shown.has(event.relayId)) pending.set(event.relayId, event);
	for (const event of pending.values()) {
		let detail: LadoRelayDetail;
		try {
			detail = await deps.fetchRelay(event.relayId);
		} catch {
			continue;
		}
		const { relay } = detail;
		if (relay.state !== "awaiting_confirmation") continue;
		if (!relay.confirmBy || Date.parse(relay.confirmBy) <= deps.now()) continue;
		if (!claimLadoRelay({ relayId: relay.id, projectId: relay.projectId, taskId: relay.taskId })) continue;
		const issue = issueNumber(detail.issueRef);
		void deps.show({
			id: `${LADO_RELAY_NOTIFICATION_PREFIX}${relay.id}`,
			title: appI18n.t("lado.relayNotice.title"),
			body: issue ? appI18n.t("lado.relayNotice.body", { issue }) : appI18n.t("lado.relayNotice.bodyNoIssue"),
			// main shows this type as a banner.
			type: "lado_notice_urgent",
		});
	}
}

/** Shows the project's board, where the task view opens. */
function showProjectBoard(projectId: string): void {
	const hash = `#/projects/${encodeURIComponent(projectId)}`;
	if (window.location.hash !== hash) window.location.hash = hash;
}

/**
 * Opens the relay's task on its Relays tab with the relay's confirm dialog,
 * on its project's board: the board of all projects has no LADO lanes to
 * open it (a notification's click, or a session card's badge, issue #66).
 */
export function openLadoRelayConfirm(relay: LadoRelayEvent, navigate: (projectId: string) => void = showProjectBoard): void {
	requestLadoTaskOpen({ projectId: relay.projectId, taskId: relay.taskId, tab: "relays", relayId: relay.relayId });
	navigate(relay.projectId);
}

/**
 * Listens for clicks on LADO's relay notifications and opens the relay's task
 * on its Relays tab with the relay's confirm dialog. Other ids are AO's or
 * LADO's other notifications' and left to their listeners.
 */
export function listenLadoRelayClicks(navigate: (projectId: string) => void = showProjectBoard): () => void {
	return aoBridge.notifications.onClick((id) => {
		if (!id.startsWith(LADO_RELAY_NOTIFICATION_PREFIX)) return;
		const relayId = id.slice(LADO_RELAY_NOTIFICATION_PREFIX.length);
		const shown = readRing().find((entry) => entry.relayId === relayId);
		if (!shown) return;
		openLadoRelayConfirm(shown, navigate);
	});
}
