import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { CHAT_FONT_SIZE_DEFAULT } from "./design-tokens";

// LADO fork (#69): the Chat text size, saved under its own key and shared by every open Chat.

const KEY = "ao.chat.fontSize";

// The size lives in module state; each test starts from a fresh module.
async function freshModule() {
	vi.resetModules();
	return import("./chat-font-size");
}

describe("chat font size", () => {
	beforeEach(() => window.localStorage.clear());
	afterEach(() => vi.restoreAllMocks());

	it.each([
		["nothing saved", null, 14],
		["an empty value", "", 14],
		["blank text", "  ", 14],
		["text that is not a number", "large", 14],
		["infinity", "Infinity", 14],
		["a size in range", "18", 18],
		["the minimum", "10", 10],
		["the maximum", "20", 20],
		["a size below the range", "3", 10],
		["a size above the range", "99", 20],
		["a fraction", "15.6", 16],
	])("reads %s as %s → %i", async (_label, saved, expected) => {
		if (saved !== null) window.localStorage.setItem(KEY, saved);
		const { storedChatFontSize } = await freshModule();

		expect(storedChatFontSize()).toBe(expected);
	});

	it("keeps the terminal's saved size apart from the Chat's", async () => {
		window.localStorage.setItem("ao.terminal.fontSize", "19");
		const { storedChatFontSize } = await freshModule();

		expect(storedChatFontSize()).toBe(14);
	});

	it("falls back to the default when storage cannot be read", async () => {
		vi.spyOn(window.localStorage, "getItem").mockImplementation(() => {
			throw new Error("denied");
		});
		const { storedChatFontSize } = await freshModule();

		expect(storedChatFontSize()).toBe(14);
	});

	it("steps by one pixel within 10 to 20 and saves each step", async () => {
		window.localStorage.setItem(KEY, "19");
		const { changeChatFontSize, useChatFontSize } = await freshModule();
		const { result } = renderHook(() => useChatFontSize());
		expect(result.current).toBe(19);

		act(() => changeChatFontSize(1));
		expect(result.current).toBe(20);
		expect(window.localStorage.getItem(KEY)).toBe("20");

		act(() => changeChatFontSize(1));
		expect(result.current).toBe(20);

		for (let step = 0; step < 12; step += 1) act(() => changeChatFontSize(-1));
		expect(result.current).toBe(10);
		expect(window.localStorage.getItem(KEY)).toBe("10");
	});

	it("shows one size in every open Chat", async () => {
		const { changeChatFontSize, useChatFontSize } = await freshModule();
		const left = renderHook(() => useChatFontSize());
		const right = renderHook(() => useChatFontSize());
		expect(left.result.current).toBe(14);

		act(() => changeChatFontSize(1));

		expect(left.result.current).toBe(15);
		expect(right.result.current).toBe(15);
	});

	it("still applies a step when storage cannot be written", async () => {
		vi.spyOn(window.localStorage, "setItem").mockImplementation(() => {
			throw new Error("full");
		});
		const { changeChatFontSize, useChatFontSize } = await freshModule();
		const { result } = renderHook(() => useChatFontSize());

		act(() => changeChatFontSize(-1));

		expect(result.current).toBe(13);
	});
});

describe("chat font CSS", () => {
	const tokens = readFileSync(resolve(__dirname, "../../styles/tokens.css"), "utf8");
	const styles = readFileSync(resolve(__dirname, "../styles.css"), "utf8");
	// The body of the top-level rule whose selector is exactly `selector`.
	const rule = (css: string, selector: string) =>
		css.match(new RegExp(`^${selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")} \\{([^}]*)\\}`, "m"))?.[1] ?? "";

	it("gives the Chat the terminal's face, so each platform's terminal stack applies", () => {
		expect(tokens.match(/--font-chat:[^;]*;/g)).toEqual(["--font-chat: var(--font-terminal);"]);
	});

	it("sets the transcript and its code in the Chat face", () => {
		const timeline = rule(styles, ".cursor-chat-timeline");
		expect(timeline).toMatch(/font-family: var\(--font-chat\);/);
		expect(timeline).toMatch(/--font-family-mono: var\(--font-chat\);/);
		expect(timeline).toMatch(/--font-mono: var\(--font-chat\);/);
	});

	it("sizes the composer from the Chat size, 14px by default as before", () => {
		const composer = rule(styles, ".chat-composer-text");
		expect(composer).toMatch(/font-family: var\(--font-chat\);/);
		expect(composer).toMatch(/font-size: var\(--chat-font-size, var\(--font-size-md\)\);/);
		// The composer used `text-base!`, which this app maps to --font-size-md.
		expect(styles).toMatch(/--text-base: var\(--font-size-md\);/);
		expect(tokens).toMatch(/--font-size-md: 14px;/);
		expect(CHAT_FONT_SIZE_DEFAULT).toBe(14);
	});

	it("lets sent messages follow the Chat size instead of a fixed 14px", () => {
		expect(styles).not.toMatch(/\.cursor-chat-human-message \{\s*font-size: 14px;/);
	});
});
