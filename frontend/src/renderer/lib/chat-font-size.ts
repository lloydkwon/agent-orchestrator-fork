import { useSyncExternalStore } from "react";
import { CHAT_FONT_SIZE_DEFAULT, CHAT_FONT_SIZE_MAX, CHAT_FONT_SIZE_MIN } from "./design-tokens";

// LADO fork (#69): the Chat text size, saved apart from the terminal's
// `ao.terminal.fontSize`. Every open Chat, split panes included, shows one size.

export const chatFontSizeStorageKey = "ao.chat.fontSize";

export function clampChatFontSize(size: number): number {
	return Math.min(CHAT_FONT_SIZE_MAX, Math.max(CHAT_FONT_SIZE_MIN, Math.round(size)));
}

/** The saved size, clamped to the range; the default when nothing usable is saved. */
export function storedChatFontSize(): number {
	let raw: string | null | undefined;
	try {
		raw = window.localStorage?.getItem(chatFontSizeStorageKey);
	} catch {
		return CHAT_FONT_SIZE_DEFAULT;
	}
	// Number("") is 0, which would clamp to the minimum instead of the default.
	if (!raw?.trim()) return CHAT_FONT_SIZE_DEFAULT;
	const parsed = Number(raw);
	return Number.isFinite(parsed) ? clampChatFontSize(parsed) : CHAT_FONT_SIZE_DEFAULT;
}

let current: number | undefined;
const listeners = new Set<() => void>();

function currentChatFontSize(): number {
	current ??= storedChatFontSize();
	return current;
}

function subscribeChatFontSize(listener: () => void): () => void {
	listeners.add(listener);
	return () => {
		listeners.delete(listener);
	};
}

/** Steps the size by `delta` px within the range, saves it, and redraws every Chat. */
export function changeChatFontSize(delta: number): void {
	const next = clampChatFontSize(currentChatFontSize() + delta);
	if (next === current) return;
	current = next;
	try {
		window.localStorage?.setItem(chatFontSizeStorageKey, String(next));
	} catch {
		// Storage is unavailable: the size still holds until the app restarts.
	}
	for (const listener of listeners) listener();
}

export function useChatFontSize(): number {
	return useSyncExternalStore(subscribeChatFontSize, currentChatFontSize);
}
