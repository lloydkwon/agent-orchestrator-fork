// LADO fork: how long AO keeps the parts of chats that only pile up (issue
// #110): the raw provider events and the output of finished activities. The
// daemon answers every call with the whole state, so a change needs no second
// read. A count and a clean go on in the daemon after the call; the state's
// job is their progress.
import type { components } from "../../api/schema";
import { apiClient } from "./api-client";
import { ladoError } from "./lado";

export type LadoChatRetention = components["schemas"]["LadoChatRetentionResponse"];
export type LadoChatRetentionJob = components["schemas"]["LadoChatRetentionJobResponse"];
export type LadoChatRetentionEstimate = components["schemas"]["LadoChatRetentionEstimateResponse"];
export type LadoChatRetentionRun = components["schemas"]["LadoChatRetentionRunResponse"];
export type LadoChatRetentionChange = components["schemas"]["UpdateLadoChatRetentionRequest"];

export const ladoChatRetentionQueryKey = ["lado", "chat-retention"] as const;

/** How often the state is read again while a job runs; only then. */
export const LADO_CHAT_RETENTION_JOB_REFRESH_MS = 2_000;

/**
 * One call that changes something. A clean and a compaction say that the
 * developer confirmed them, so they are sent only after the confirmation; an
 * update says it itself.
 */
export type LadoChatRetentionAction =
	| { kind: "update"; change: LadoChatRetentionChange }
	| { kind: "count" }
	| { kind: "clean" }
	| { kind: "stop" }
	| { kind: "compact" }
	| { kind: "cancelCompact" };

/** The settings, the database's size, the running job and the last results. */
export async function fetchLadoChatRetention(signal?: AbortSignal): Promise<LadoChatRetention> {
	const { data, error } = await apiClient.GET("/api/v1/lado/chat-retention", { signal });
	if (error) throw ladoError(error, "Could not load the chat history settings");
	return data;
}

/** Does the action and returns the state after it. */
export async function runLadoChatRetentionAction(action: LadoChatRetentionAction): Promise<LadoChatRetention> {
	const { data, error } = await send(action);
	if (error) throw ladoError(error, "Could not change the chat history");
	return data;
}

function send(action: LadoChatRetentionAction) {
	switch (action.kind) {
		case "update":
			return apiClient.PUT("/api/v1/lado/chat-retention", { body: action.change });
		case "count":
			return apiClient.POST("/api/v1/lado/chat-retention/count");
		case "clean":
			return apiClient.POST("/api/v1/lado/chat-retention/clean", { body: { confirm: true } });
		case "stop":
			return apiClient.POST("/api/v1/lado/chat-retention/stop");
		case "compact":
			return apiClient.POST("/api/v1/lado/chat-retention/compact", { body: { confirm: true } });
		case "cancelCompact":
			return apiClient.DELETE("/api/v1/lado/chat-retention/compact");
	}
}

/**
 * Whether a change makes the automatic clean delete more than it does now:
 * turning it on, or a shorter period while it is on. The daemon refuses such
 * a change without confirm.
 */
export function ladoChatRetentionDeletesMore(saved: LadoChatRetention, change: LadoChatRetentionChange): boolean {
	if (!(change.enabled ?? saved.enabled)) return false;
	return (
		!saved.enabled ||
		(change.eventDays ?? saved.eventDays) < saved.eventDays ||
		(change.outputDays ?? saved.outputDays) < saved.outputDays
	);
}

const byteUnits = ["kilobyte", "megabyte", "gigabyte", "terabyte"] as const;

/** A size in the locale's words, in steps of 1024 from kilobytes up: 0 kB, 340 MB, 11.6 GB. */
export function ladoBytesText(bytes: number, locale: string): string {
	let value = Math.max(0, bytes) / 1024;
	let unit = 0;
	// 1023.96 would round up to 1024 of its unit.
	while (value >= 1023.95 && unit < byteUnits.length - 1) {
		value /= 1024;
		unit += 1;
	}
	return new Intl.NumberFormat(locale, {
		style: "unit",
		unit: byteUnits[unit],
		unitDisplay: "short",
		maximumFractionDigits: value < 100 && unit > 0 ? 1 : 0,
	}).format(value);
}
