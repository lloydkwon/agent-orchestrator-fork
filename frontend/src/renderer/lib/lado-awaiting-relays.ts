// LADO fork: the relays that wait for the developer's Send, read from the
// project's attention lists (issue #66). A terminal orchestrator's relay
// reaches its worker only when the developer sends it (issue #41); while it
// waits, the board's card of that worker says so. The attention lists name
// the worker, the relay and its deadline, and the daemon leaves out a relay
// past its deadline when it computes them.
import type { LadoAttention } from "./lado";

/** A relay that waits for the developer, as the board's session card shows it. */
export type LadoAwaitingRelay = {
	relayId: string;
	taskId: string;
	/** The worker session the relay waits to reach. */
	sessionId: string;
	/** Its deadline, in epoch milliseconds. */
	confirmBy: number;
};

/**
 * The project's relays that wait for the developer, earliest deadline first.
 * An item without its relay, its worker or a readable deadline is left out:
 * the card could neither tell where it goes nor when it stops waiting.
 */
export function ladoAwaitingRelays(attention: LadoAttention | undefined): LadoAwaitingRelay[] {
	if (!attention) return [];
	return attention.human
		.flatMap((item): LadoAwaitingRelay[] => {
			if (item.kind !== "relay_confirmation" || !item.relayId || !item.sessionId || !item.confirmBy) return [];
			const confirmBy = Date.parse(item.confirmBy);
			if (Number.isNaN(confirmBy)) return [];
			return [{ relayId: item.relayId, taskId: item.taskId, sessionId: item.sessionId, confirmBy }];
		})
		.sort((a, b) => a.confirmBy - b.confirmBy);
}

/**
 * Whether the attention lists show a relay of the task that waits. A relay
 * that is sent, rejected, expires or fails publishes only its task's change,
 * so that change is what ends the wait on the card.
 */
export function ladoTaskHasAwaitingRelay(attention: LadoAttention | undefined, taskId: string): boolean {
	return attention?.human.some((item) => item.kind === "relay_confirmation" && item.taskId === taskId) ?? false;
}
