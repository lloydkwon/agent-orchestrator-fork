import { useEffect } from "react";
import { aoBridge } from "../lib/bridge";
import { changeChatFontSize } from "../lib/chat-font-size";

// LADO fork (#69): while the user is in a Chat surface (clicked it, or the
// composer holds the caret), main sends Ctrl/Cmd plus and minus here instead
// of zooming the whole window. A focused terminal and an engaged artifact
// viewer still come first; main orders the three.

const CHAT_SURFACE_SELECTOR = ".cursor-chat-surface";
// The reviewer and shell terminal tabs inside a Chat resize their own font.
const TERMINAL_SELECTOR = "[data-testid='session-terminal'], .xterm, .terminal-surface";

export function isChatFontSizeTarget(target: EventTarget | null): boolean {
	if (!(target instanceof Element)) return false;
	return target.closest(CHAT_SURFACE_SELECTOR) !== null && target.closest(TERMINAL_SELECTOR) === null;
}

// One listener set for every mounted Chat: split panes would otherwise report
// over each other and apply one chord once per pane.
let mountedChats = 0;
let engaged = false;
let detach: (() => void) | undefined;

function reportEngaged(next: boolean) {
	if (next === engaged) return;
	engaged = next;
	// A renderer run against an older preload has no Chat bridge; app zoom stays.
	aoBridge.chatFontSize?.setEngaged(next);
}

function attach(): () => void {
	const track = (event: Event) => reportEngaged(isChatFontSizeTarget(event.target));
	document.addEventListener("pointerdown", track, true);
	document.addEventListener("focusin", track, true);
	const stopShortcuts = aoBridge.chatFontSize?.onShortcut(changeChatFontSize);
	// A Chat that mounts with focus already inside it is engaged at once.
	reportEngaged(isChatFontSizeTarget(document.activeElement));
	return () => {
		document.removeEventListener("pointerdown", track, true);
		document.removeEventListener("focusin", track, true);
		stopShortcuts?.();
		reportEngaged(false);
	};
}

/** Call once per Chat surface. */
export function useChatFontSizeShortcuts(): void {
	useEffect(() => {
		mountedChats += 1;
		if (mountedChats === 1) detach = attach();
		return () => {
			mountedChats -= 1;
			if (mountedChats > 0) return;
			detach?.();
			detach = undefined;
		};
	}, []);
}
