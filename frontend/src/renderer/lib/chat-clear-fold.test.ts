import { describe, expect, it } from "vitest";
import type { ConversationActivity, ConversationItem, ConversationMessage } from "../types/conversation";
import { foldedMessageWithText, splitAtLastClear } from "./chat-clear-fold";

function said(sequence: number, overrides: Partial<ConversationMessage> = {}): ConversationMessage {
	return {
		kind: "message", id: `m${sequence}`, sequence, revision: 0, role: "assistant", origin: "provider",
		text: `message ${sequence}`, streaming: false, createdAt: "2026-12-01T00:00:00Z", ...overrides,
	};
}

function reset(sequence: number, reason?: string): ConversationActivity {
	return {
		kind: "activity", id: `clear-${sequence}`, sequence, revision: 0, activityKind: "system", status: "completed",
		summary: "Context cleared.", detail: { event: "context.reset", reason }, createdAt: "2026-12-01T00:00:00Z",
	};
}

const ids = (items: ConversationItem[]) => items.map((item) => item.id);

describe("splitAtLastClear", () => {
	it("keeps everything when there is no /clear", () => {
		const items = [said(1), reset(2), said(3)];
		expect(splitAtLastClear(items)).toEqual({ before: [], after: items });
	});

	it("splits at the last of several /clear markers", () => {
		const split = splitAtLastClear([said(1), reset(2, "user_clear"), said(3), reset(4, "user_clear"), said(5)]);
		expect(split.boundaryId).toBe("clear-4");
		expect(ids(split.before)).toEqual(["m1", "clear-2", "m3"]);
		expect(ids(split.after)).toEqual(["clear-4", "m5"]);
	});

	it("goes by sequence rather than list position", () => {
		const split = splitAtLastClear([reset(4, "user_clear"), said(5), said(1)]);
		expect(ids(split.before)).toEqual(["m1"]);
		expect(ids(split.after)).toEqual(["clear-4", "m5"]);
	});

	it("never folds a turn that is still queued or running", () => {
		const split = splitAtLastClear(
			[said(1, { turnId: "done" }), said(2, { turnId: "live" }), reset(3, "user_clear")],
			new Set(["live"]),
		);
		expect(ids(split.before)).toEqual(["m1"]);
		expect(ids(split.after)).toEqual(["m2", "clear-3"]);
	});
});

describe("foldedMessageWithText", () => {
	it("finds the message across collapsed whitespace", () => {
		expect(foldedMessageWithText([reset(1), said(2, { text: "one\n  two" })], "one two")?.id).toBe("m2");
		expect(foldedMessageWithText([said(2)], "absent")).toBeUndefined();
		expect(foldedMessageWithText([said(2)], "  ")).toBeUndefined();
	});
});
