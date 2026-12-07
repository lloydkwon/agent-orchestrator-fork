import { isContextClear, type ConversationItem, type ConversationMessage } from "../types/conversation";

export interface ClearSplit {
	/** The last `/clear` marker in the loaded timeline, when there is one. */
	boundaryId?: string;
	/** What the marker can fold away, in timeline order. */
	before: ConversationItem[];
	/** What stays on screen while folded: the marker and everything after it. */
	after: ConversationItem[];
}

/**
 * Split the timeline at its last `/clear` marker.
 *
 * Sequence decides, not position: local echoes and paged history are joined to the
 * list, and only the daemon's order says what the agent no longer remembers.
 * `keepTurnIds` are turns that are still queued or running; folding one away would
 * hide work that is happening now.
 */
export function splitAtLastClear(
	items: ConversationItem[],
	keepTurnIds: ReadonlySet<string> = new Set(),
): ClearSplit {
	let boundary: ConversationItem | undefined;
	for (const item of items) {
		if (isContextClear(item) && (!boundary || item.sequence >= boundary.sequence)) boundary = item;
	}
	if (!boundary) return { before: [], after: items };
	const before: ConversationItem[] = [];
	const after: ConversationItem[] = [];
	for (const item of items) {
		const folds = item.sequence < boundary.sequence && !(item.turnId && keepTurnIds.has(item.turnId));
		(folds ? before : after).push(item);
	}
	return { boundaryId: boundary.id, before, after };
}

/** The folded message an annotation without a message id quotes. */
export function foldedMessageWithText(items: ConversationItem[], text: string): ConversationMessage | undefined {
	const wanted = collapse(text);
	if (!wanted) return undefined;
	return items.find(
		(item): item is ConversationMessage => item.kind === "message" && collapse(item.text).includes(wanted),
	);
}

function collapse(text: string): string {
	return text.replace(/\s+/g, " ").trim();
}
