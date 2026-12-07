import { beforeEach, describe, expect, it, vi } from "vitest";
import { apiClient } from "./api-client";
import {
	fetchLadoChatRetention,
	ladoBytesText,
	ladoChatRetentionDeletesMore,
	runLadoChatRetentionAction,
	type LadoChatRetention,
} from "./lado-chat-retention";

const state = { enabled: false, eventDays: 14, outputDays: 30 } as LadoChatRetention;

beforeEach(() => {
	vi.restoreAllMocks();
});

describe("chat retention calls", () => {
	it("sends each action to its route and confirms only what deletes or holds up the start", async () => {
		const answer = { data: state, error: undefined } as never;
		const put = vi.spyOn(apiClient, "PUT").mockResolvedValue(answer);
		const post = vi.spyOn(apiClient, "POST").mockResolvedValue(answer);
		const del = vi.spyOn(apiClient, "DELETE").mockResolvedValue(answer);

		await runLadoChatRetentionAction({ kind: "update", change: { eventDays: 30 } });
		expect(put).toHaveBeenLastCalledWith("/api/v1/lado/chat-retention", { body: { eventDays: 30 } });
		await runLadoChatRetentionAction({ kind: "count" });
		expect(post).toHaveBeenLastCalledWith("/api/v1/lado/chat-retention/count");
		await runLadoChatRetentionAction({ kind: "clean" });
		expect(post).toHaveBeenLastCalledWith("/api/v1/lado/chat-retention/clean", { body: { confirm: true } });
		await runLadoChatRetentionAction({ kind: "stop" });
		expect(post).toHaveBeenLastCalledWith("/api/v1/lado/chat-retention/stop");
		await runLadoChatRetentionAction({ kind: "compact" });
		expect(post).toHaveBeenLastCalledWith("/api/v1/lado/chat-retention/compact", { body: { confirm: true } });
		expect(await runLadoChatRetentionAction({ kind: "cancelCompact" })).toBe(state);
		expect(del).toHaveBeenLastCalledWith("/api/v1/lado/chat-retention/compact");
	});

	it("throws the daemon's code", async () => {
		const error = { code: "LADO_CHAT_RETENTION_BUSY", message: "busy", details: { job: "clean" } };
		vi.spyOn(apiClient, "GET").mockResolvedValue({ data: undefined, error } as never);
		vi.spyOn(apiClient, "POST").mockResolvedValue({ data: undefined, error } as never);
		const refused = { name: "LadoApiError", code: "LADO_CHAT_RETENTION_BUSY", details: { job: "clean" } };
		await expect(fetchLadoChatRetention()).rejects.toMatchObject(refused);
		await expect(runLadoChatRetentionAction({ kind: "count" })).rejects.toMatchObject(refused);
	});
});

describe("ladoChatRetentionDeletesMore", () => {
	it("is turning the automatic clean on, or a shorter period while it is on", () => {
		const on = { ...state, enabled: true };
		expect(ladoChatRetentionDeletesMore(state, { enabled: true })).toBe(true);
		expect(ladoChatRetentionDeletesMore(state, { eventDays: 7 })).toBe(false);
		expect(ladoChatRetentionDeletesMore(on, { eventDays: 7 })).toBe(true);
		expect(ladoChatRetentionDeletesMore(on, { outputDays: 14 })).toBe(true);
		expect(ladoChatRetentionDeletesMore(on, { outputDays: 60 })).toBe(false);
		expect(ladoChatRetentionDeletesMore(on, { enabled: false })).toBe(false);
	});
});

describe("ladoBytesText", () => {
	it("picks the unit and the locale's form", () => {
		expect(ladoBytesText(0, "en")).toBe("0 kB");
		expect(ladoBytesText(340 * 1024, "en")).toBe("340 kB");
		expect(ladoBytesText(1024 * 1024 - 1, "en")).toBe("1 MB");
		expect(ladoBytesText(11.6 * 1024 ** 3, "en")).toBe("11.6 GB");
		expect(ladoBytesText(11.6 * 1024 ** 3, "ko")).toBe("11.6GB");
		expect(ladoBytesText(3 * 1024 ** 5, "en")).toBe("3,072 TB");
	});
});
