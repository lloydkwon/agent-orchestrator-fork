import {
	attentionZone,
	attentionZoneOrder,
	boardAttentionZoneOrder,
	boardKanbanColumnOrder,
	getAgentActivityView as getPortableAgentActivityView,
	getAttentionZoneView as getPortableAttentionZoneView,
	getAttentionZoneViewForZone as getPortableAttentionZoneViewForZone,
	getKanbanColumnView as getPortableKanbanColumnView,
	getSessionStatusView as getPortableSessionStatusView,
	getSessionTimelinePillView as getPortableSessionTimelinePillView,
	isAgentActivityWorking,
	isSessionIdle,
	type AgentActivityView,
	type AttentionZone,
	type AttentionZoneView,
	type KanbanColumn,
	type KanbanColumnView,
	type ProductUITranslator,
	type SessionStatusView,
	type SessionTimelinePillStatus,
	type SessionTimelinePillView,
} from "@aoagents/product-ui";
import type { TFunction } from "i18next";
import { appI18n, type MessageKey } from "../i18n";
import { toKanbanColumn, type SessionActivity, type SessionStatus } from "../types/workspace";

function translator(t: TFunction): ProductUITranslator {
	return (key, values) => t(key as MessageKey, values);
}

export function getAgentActivityView(
	activity?: SessionActivity | null,
	t: TFunction = appI18n.t,
): AgentActivityView {
	return getPortableAgentActivityView(activity, translator(t));
}

export function getSessionStatusView(
	status: SessionStatus,
	t: TFunction = appI18n.t,
): SessionStatusView {
	return getPortableSessionStatusView(status, translator(t));
}

export function getAttentionZoneView(
	status: SessionStatus,
	t: TFunction = appI18n.t,
): AttentionZoneView {
	return getPortableAttentionZoneView(status, translator(t));
}

export function getAttentionZoneViewForZone(
	zone: AttentionZone,
	t: TFunction = appI18n.t,
): AttentionZoneView {
	return getPortableAttentionZoneViewForZone(zone, translator(t));
}

export type SessionStatusDotView = {
	className: string;
	breathe: boolean;
	/** The agent is waiting on the user; the sidebar swaps the dot for a question mark. */
	needsInput?: true;
};

// The session dot carries two independent signals. Colour matches the card on
// the board: the lane the session sits in (building, validating, in review,
// ready; a merged PR is purple), which survives a running agent — `status` is
// activity-first, so it collapses to `working` the moment an agent wakes and
// would otherwise take every pull request tone with it. A session that needs
// the user overrides the lane with the card's needs-attention tone. Finished
// sessions (archive lane) go grey.
//
// Motion stays on raw agent activity, except once the PR is done for good
// (merged or closed): the card drops its loader there, so the dot holds still
// even if the agent keeps running.
export function getSessionStatusDotView(
	session: {
		activity?: SessionActivity | null;
		displayStatus?: string;
		kanbanColumn?: KanbanColumn;
		scmStatus?: SessionStatus;
		status: SessionStatus;
	},
	t: TFunction = appI18n.t,
): SessionStatusDotView {
	const breathe = isAgentActivityWorking(session.activity);
	const sectionStatus: SessionStatus = session.scmStatus ?? session.status;
	const dot = (className: string): SessionStatusDotView => ({ className, breathe });

	if (session.displayStatus === "Closed without merge") {
		return { className: getSessionStatusView("exited", t).dotClassName, breathe: false };
	}
	if (sectionStatus === "exited") return dot("bg-passive");
	if (sessionNeedsInput(session)) return { ...dot("bg-status-needs-you"), needsInput: true };
	if (sessionNeedsYou(session)) return dot("bg-status-needs-you");

	const column = toKanbanColumn(session.kanbanColumn, sectionStatus);
	// The card paints a merged PR purple inside the Ready lane; the dot follows.
	const merged = session.displayStatus ? session.displayStatus === "Merged" : sectionStatus === "merged";
	if (column === "ready" && merged) {
		return { className: getSessionStatusView("merged", t).dotClassName, breathe: false };
	}
	return dot(getKanbanColumnView(column, t).dotClassName);
}

/**
 * The things a sidebar row may flag, in order of how much they ask of the
 * user. Everything else (working aside, which has its own spinner) is quiet, so
 * the few icons that appear stand out:
 *  - "input", amber question mark: the agent stopped to ask you something
 *    (a question, a decision or a permission prompt)
 *  - "attention", red: something went wrong that you have to fix (CI failing,
 *    merge conflicts or changes requested)
 *  - "ready", green: a PR you can merge
 *  - "review", amber alert: a person's review is next (same amber as "input";
 *    the shape tells them apart)
 *  - "merged", purple and dimmed: a PR that has landed, nothing left to do
 */
export type SessionRowMarker = "input" | "attention" | "ready" | "review" | "merged";

/**
 * What a sidebar row says about its session, if anything, from the daemon's
 * display status (with a fallback to the status for an older daemon). Idle,
 * exited, draft, AO's active review and closed sessions get no marker: they need
 * nothing from the user, and the hover card has the detail.
 */
export function getSessionRowMarker(session: {
	activity?: SessionActivity | null;
	displayStatus?: string;
	kanbanColumn?: KanbanColumn;
	scmStatus?: SessionStatus;
	status: SessionStatus;
}): SessionRowMarker | null {
	const sectionStatus: SessionStatus = session.scmStatus ?? session.status;
	const display = session.displayStatus;
	if (display === "Terminated" || sectionStatus === "terminated" || display === "Closed without merge") return null;

	if (sessionNeedsInput(session)) return "input";
	if (display === "CI failing" || display === "Merge conflicts" || display === "Changes requested") return "attention";
	if (!display && (session.status === "ci_failed" || session.status === "changes_requested")) {
		return "attention";
	}

	switch (toKanbanColumn(session.kanbanColumn, sectionStatus)) {
		case "needs_review":
			// The review lane is the person's turn, short of the red states above.
			// A draft is still the author's, and a PR waiting on its stack parent
			// is waiting on another PR, so both stay quiet.
			if (display === "Waiting on base PR") return null;
			return (display ? display === "Draft" : sectionStatus === "draft") ? null : "review";
		case "validating":
			// AO's own review loop needs nothing from the user unless it failed.
			return display === "Review failed" ? "review" : null;
		case "ready":
			if (display ? display === "Merged" : sectionStatus === "merged") return "merged";
			return (display ? display === "Mergeable" || display === "Approved" : sectionStatus === "mergeable" || sectionStatus === "approved")
				? "ready"
				: null;
		default:
			return null;
	}
}

/**
 * A sidebar row spins while its agent works, from the moment it is set up.
 * Working wins over any PR state: the agent may already be on its next PR, and
 * the hover card has the PR detail.
 */
export function isSessionRowWorking(session: {
	activity?: SessionActivity | null;
	displayStatus?: string;
	provisionState?: string;
}): boolean {
	if (session.displayStatus === "Terminated") return false;
	return session.provisionState === "provisioning" || isAgentActivityWorking(session.activity);
}

export type SessionRowIndicator = "working" | "fixing_ci" | SessionRowMarker;

export function isSessionRowWorkingIndicator(indicator: SessionRowIndicator | null): indicator is "working" | "fixing_ci" {
	return indicator === "working" || indicator === "fixing_ci";
}

/**
 * The icon that leads a sidebar row: the working spinner while the agent works
 * (tinted validating-pink while fixing CI failures), then what the user has to
 * act on (input, CI, review), then the PR state. Null leaves the quiet dot.
 */
export function getSessionRowIndicator(
	session: Parameters<typeof getSessionRowMarker>[0] & Parameters<typeof isSessionRowWorking>[0],
): SessionRowIndicator | null {
	if (isSessionRowWorking(session)) {
		return session.displayStatus === "Fixing CI failures" ? "fixing_ci" : "working";
	}
	return getSessionRowMarker(session);
}

// The agent has stopped and is waiting on the user (a question or a decision).
export function sessionNeedsInput(session: {
	activity?: SessionActivity | null;
	displayStatus?: string;
	status: SessionStatus;
}): boolean {
	return (
		session.status === "needs_input" ||
		session.activity?.state === "waiting_input" ||
		session.activity?.state === "blocked" ||
		session.displayStatus === "Blocked" ||
		session.displayStatus === "Needs input"
	);
}

// Mirrors the board card's needs-attention check; waiting on input is handled
// before this by sessionNeedsInput.
function sessionNeedsYou(session: {
	displayStatus?: string;
	status: SessionStatus;
}): boolean {
	switch (session.displayStatus) {
		case "CI failing":
		case "Merge conflicts":
		case "Changes requested":
			return true;
		case undefined:
			// A daemon too old to send `displayStatus`: the card falls back to the zone.
			return attentionZone(session.status) === "action";
		default:
			return false;
	}
}

/** What fills a sidebar row's status slot. `dot` keeps the plain section dot. */
export type SessionStatusGlyph = "working" | "needs_you" | "done" | "background" | "dot";

export type SessionStatusGlyphView = {
	glyph: SessionStatusGlyph;
	/** mux 와 같은 상태 이모지(⏳❗✅). `dot` 이면 "". */
	symbol: string;
	/** 점의 `bg-*` 구역 색. `dot` 일 때만 채운다. */
	dotClassName: string;
	/** 행의 시간 숫자 색. "" 이면 기본(흐린 회색) 그대로다. */
	ageClassName: string;
};

// mux(`tmux/aitools.go` 의 AIState.Icon)와 같은 글자다 — 사용자가 두 도구를 같은 눈으로 읽는다.
const MUX_STATE_SYMBOLS = { working: "⏳", needs_you: "❗", done: "✅", background: "💻" } as const;

// LADO fork: 사이드바 행의 상태 칸. mux(tmux 세션 매니저)와 같은 규칙이다 — 살아 있는 에이전트 상태가 있으면 그
// 이모지가 점 자리를 «대신» 차지하고, 옆에 붙지 않는다(DESIGN.md «Status glyph rules»).
//
// 깜빡이는 8px 점은 흐려진 순간에 회색 점과 구별되지 않았고(2026-11-26 사용자 보고), PR 이 있으면 구역 색이
// 이겨서 사람을 기다리는 세션이 아무 신호도 내지 않았다. 처음에는 Lucide 선 아이콘으로 바꿨는데 mux 와 달라 보여
// 알아보기 어렵다고 해서(2026-11-27) mux 의 이모지를 그대로 쓴다 — ⏳ 작업 중, ❗ 사람 기다림, ✅ 턴 끝남.
// ✅ 는 PR 과 상관없이 늘 같다(사용자 선택). 시간 숫자도 mux 목록처럼 상태 색을 입힌다 — 작업 중은 mux 와 같은
// 터미널 청록, 기다림은 빨강, 끝난 행은 흐린 기본색이다(눈의 피로).
// 활동을 모르면(옛 데몬, exited, unknown) 점 그대로다. no_signal 도 점이다 — 데몬이 신호 없이 유예가 지난
// 세션을 «확신 있는 idle» 로 말하지 않으려고 낮춘 상태인데 activity 는 idle 로 남아 있다.
export type SessionStatusGlyphOptions = {
	/**
	 * The session has an open needs_input notification. The LADO watch raises one for a worker
	 * that rests idle after asking its owner (2026-11-27), so the warning shows without
	 * waiting_input. A working session keeps ⏳: it already got its answer.
	 */
	awaitingOwner?: boolean;
	/**
	 * How many background tasks (shells, Monitors, subagents) the session's agent left running
	 * (LADO fork, 2026-11-27). Idle with one running waits on its own work: 💻, as mux shows a
	 * shell it waits on. Unknown is 0.
	 */
	backgroundTasks?: number;
};

export function getSessionStatusGlyphView(
	session: Parameters<typeof getSessionStatusDotView>[0],
	t: TFunction = appI18n.t,
	options: SessionStatusGlyphOptions = {},
): SessionStatusGlyphView {
	const state = session.activity?.state;
	if (options.awaitingOwner && state !== "active") {
		return { glyph: "needs_you", symbol: MUX_STATE_SYMBOLS.needs_you, dotClassName: "", ageClassName: "text-status-needs-you" };
	}
	if (state === "active") {
		return { glyph: "working", symbol: MUX_STATE_SYMBOLS.working, dotClassName: "", ageClassName: "text-[var(--color-term-cyan)]" };
	}
	if (state === "waiting_input" || state === "blocked") {
		return { glyph: "needs_you", symbol: MUX_STATE_SYMBOLS.needs_you, dotClassName: "", ageClassName: "text-status-needs-you" };
	}
	if (state === "idle" && (options.backgroundTasks ?? 0) > 0) {
		return { glyph: "background", symbol: MUX_STATE_SYMBOLS.background, dotClassName: "", ageClassName: "" };
	}
	if (state === "idle" && session.status !== "no_signal") {
		return { glyph: "done", symbol: MUX_STATE_SYMBOLS.done, dotClassName: "", ageClassName: "" };
	}
	return { glyph: "dot", symbol: "", dotClassName: getSessionStatusDotView(session, t).className, ageClassName: "" };
}

export function getKanbanColumnView(
	column: KanbanColumn,
	t: TFunction = appI18n.t,
): KanbanColumnView {
	return getPortableKanbanColumnView(column, translator(t));
}

export function getSessionTimelinePillView(
	status: SessionTimelinePillStatus,
	t: TFunction = appI18n.t,
): SessionTimelinePillView {
	return getPortableSessionTimelinePillView(status, translator(t));
}

/** Live labels for the current locale (getters re-resolve on each access). */
export const attentionZoneLabel: Record<AttentionZone, string> = {
	get merge() {
		return getAttentionZoneViewForZone("merge").label;
	},
	get action() {
		return getAttentionZoneViewForZone("action").label;
	},
	get pending() {
		return getAttentionZoneViewForZone("pending").label;
	},
	get working() {
		return getAttentionZoneViewForZone("working").label;
	},
	get done() {
		return getAttentionZoneViewForZone("done").label;
	},
};

export {
	attentionZone,
	attentionZoneOrder,
	boardAttentionZoneOrder,
	boardKanbanColumnOrder,
	isAgentActivityWorking,
	isSessionIdle,
};
export type {
	AgentActivityView,
	AttentionZone,
	AttentionZoneView,
	KanbanColumnView,
	SessionStatusView,
	SessionTimelinePillStatus,
	SessionTimelinePillView,
};
