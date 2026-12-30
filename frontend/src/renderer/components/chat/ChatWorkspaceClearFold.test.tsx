import { act, fireEvent, render as rtlRender, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ComponentProps } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useUiStore } from "../../stores/ui-store";
import { TooltipProvider } from "../ui/tooltip";
import { ChatWorkspace } from "./ChatWorkspace";
import type { ConversationActivity, ConversationItem, ConversationSnapshot, ConversationTurn } from "../../types/conversation";

vi.mock("../../hooks/useAgentAccounts", async (importOriginal) => ({
	...(await importOriginal<typeof import("../../hooks/useAgentAccounts")>()),
	useSessionAgentAccounts: () => ({ data: {}, isPending: false }),
}));

const CREATED = "2026-12-01T10:00:00Z";

function said(sequence: number, text: string, turnId?: string): ConversationItem {
	return {
		kind: "message", id: `m${sequence}`, turnId, sequence, revision: 0, role: "assistant", origin: "provider",
		text, streaming: false, createdAt: CREATED,
	};
}

function cleared(sequence: number): ConversationActivity {
	return {
		kind: "activity", id: `clear-${sequence}`, sequence, revision: 0, activityKind: "system", status: "completed",
		summary: "Context cleared.", detail: { event: "context.reset", reason: "user_clear" }, createdAt: CREATED,
	};
}

function snapshot(items: ConversationItem[], turns: ConversationTurn[] = []): ConversationSnapshot {
	return {
		conversationId: "c1", sessionId: "p1-1", harness: "claude-code", mode: "chat", controller: { state: "ready" },
		turns, items, latestSequence: items.at(-1)?.sequence ?? 0, oldestSequence: items[0]?.sequence ?? 1,
		hasMoreBefore: false, settings: {},
	};
}

function ui(props: ComponentProps<typeof ChatWorkspace>) {
	return <TooltipProvider><ChatWorkspace {...props} /></TooltipProvider>;
}

const twoClears = [said(1, "First chat."), cleared(2), said(3, "Second chat."), cleared(4), said(5, "Third chat.")];
const showButton = () => screen.queryByRole("button", { name: "Show earlier messages" });
const hideButton = () => screen.queryByRole("button", { name: "Hide earlier messages" });

beforeEach(() => {
	localStorage.clear();
	// jsdom has none, and reaching an annotation scrolls to it.
	HTMLElement.prototype.scrollTo = vi.fn();
	useUiStore.setState({ foldClearedChat: false });
});

describe("folding the chat before /clear", () => {
	it("changes nothing while the setting is off", () => {
		rtlRender(ui({ snapshot: snapshot(twoClears) }));
		expect(screen.getByText("First chat.")).toBeInTheDocument();
		expect(screen.getAllByText("Context cleared")).toHaveLength(2);
		expect(showButton()).not.toBeInTheDocument();
		expect(hideButton()).not.toBeInTheDocument();
	});

	it("hides everything before the last marker and shows it all again on demand", async () => {
		useUiStore.setState({ foldClearedChat: true });
		rtlRender(ui({ snapshot: snapshot(twoClears) }));

		expect(screen.queryByText("First chat.")).not.toBeInTheDocument();
		expect(screen.queryByText("Second chat.")).not.toBeInTheDocument();
		expect(screen.getByText("Third chat.")).toBeInTheDocument();
		expect(screen.getAllByText("Context cleared")).toHaveLength(1);
		expect(screen.getByText(/earlier messages are hidden/)).toBeInTheDocument();
		expect(showButton()).toHaveAttribute("aria-expanded", "false");

		await userEvent.click(showButton()!);
		expect(screen.getByText("First chat.")).toBeInTheDocument();
		expect(screen.getByText("Second chat.")).toBeInTheDocument();
		expect(screen.getAllByText("Context cleared")).toHaveLength(2);
		// Only the last marker carries the control.
		expect(screen.getAllByRole("button", { name: "Hide earlier messages" })).toHaveLength(1);

		await userEvent.click(hideButton()!);
		expect(screen.queryByText("First chat.")).not.toBeInTheDocument();
	});

	it("follows the setting without a reload", () => {
		rtlRender(ui({ snapshot: snapshot(twoClears) }));
		act(() => useUiStore.getState().setFoldClearedChat(true));
		expect(screen.queryByText("First chat.")).not.toBeInTheDocument();
		act(() => useUiStore.getState().setFoldClearedChat(false));
		expect(screen.getByText("First chat.")).toBeInTheDocument();
	});

	it("folds again when a new /clear arrives", async () => {
		useUiStore.setState({ foldClearedChat: true });
		const view = rtlRender(ui({ snapshot: snapshot(twoClears) }));
		await userEvent.click(showButton()!);
		view.rerender(ui({ snapshot: snapshot([...twoClears, cleared(6), said(7, "Fourth chat.")]) }));
		expect(screen.queryByText("Third chat.")).not.toBeInTheDocument();
		expect(screen.getByText("Fourth chat.")).toBeInTheDocument();
		expect(showButton()).toBeInTheDocument();
	});

	it("leaves a lone marker alone and keeps a running turn on screen", () => {
		useUiStore.setState({ foldClearedChat: true });
		const view = rtlRender(ui({ snapshot: snapshot([cleared(2), said(3, "Only chat.")]) }));
		expect(showButton()).not.toBeInTheDocument();
		view.unmount();

		rtlRender(ui({
			snapshot: snapshot(
				[said(1, "Old chat."), said(2, "Live work.", "t1"), cleared(3)],
				[{ id: "t1", state: "running", requestedAt: CREATED, startedAt: CREATED }],
			),
		}));
		expect(screen.queryByText("Old chat.")).not.toBeInTheDocument();
		expect(screen.getByText("Live work.")).toBeInTheDocument();
	});

	it("offers older pages only once the fold is open", async () => {
		useUiStore.setState({ foldClearedChat: true });
		rtlRender(ui({ snapshot: snapshot([cleared(2), said(3, "Only chat.")]), hasOlder: true, onLoadOlder: vi.fn() }));
		expect(screen.queryByRole("button", { name: "Load earlier messages" })).not.toBeInTheDocument();
		await userEvent.click(showButton()!);
		expect(screen.getByRole("button", { name: "Load earlier messages" })).toBeInTheDocument();
	});

	// A page loaded while folded lands in the folded part, so the view never grows and
	// every upward scroll, wheel or fill asked for one more: the whole history piled up
	// in the renderer without a loading row.
	describe("does not page older history in on its own while folded", () => {
		const folded = () => snapshot([cleared(2), said(3, "Only chat.")]);
		const layout = (log: HTMLElement, scrollTop: number) => {
			Object.defineProperty(log, "scrollHeight", { configurable: true, value: 4000 });
			Object.defineProperty(log, "clientHeight", { configurable: true, value: 800 });
			Object.defineProperty(log, "scrollTop", { configurable: true, writable: true, value: scrollTop });
		};
		const scrollUpNearTheTop = (log: HTMLElement) => {
			layout(log, 3200);
			fireEvent.scroll(log);
			log.scrollTop = 600;
			fireEvent.scroll(log);
		};

		it("on an upward scroll within a screen of the top", async () => {
			useUiStore.setState({ foldClearedChat: true });
			const onLoadOlder = vi.fn();
			rtlRender(ui({ snapshot: folded(), hasOlder: true, onLoadOlder }));
			scrollUpNearTheTop(screen.getByRole("log"));
			expect(onLoadOlder).not.toHaveBeenCalled();

			await userEvent.click(showButton()!);
			scrollUpNearTheTop(screen.getByRole("log"));
			expect(onLoadOlder).toHaveBeenCalledTimes(1);
		});

		it("on an upward wheel or key at the top", async () => {
			useUiStore.setState({ foldClearedChat: true });
			const onLoadOlder = vi.fn();
			rtlRender(ui({ snapshot: folded(), hasOlder: true, onLoadOlder }));
			const log = screen.getByRole("log");
			layout(log, 0);
			fireEvent.wheel(log, { deltaY: -120 });
			fireEvent.keyDown(log, { key: "PageUp" });
			expect(onLoadOlder).not.toHaveBeenCalled();

			await userEvent.click(showButton()!);
			layout(log, 0);
			fireEvent.wheel(log, { deltaY: -120 });
			expect(onLoadOlder).toHaveBeenCalledTimes(1);
		});

		describe("to fill a view it does not fill", () => {
			let restore: () => void;
			beforeEach(() => {
				const client = Object.getOwnPropertyDescriptor(Element.prototype, "clientHeight")!.get!;
				const scroll = Object.getOwnPropertyDescriptor(Element.prototype, "scrollHeight")!.get!;
				const spies = [
					vi.spyOn(Element.prototype, "clientHeight", "get").mockImplementation(function (this: Element) {
						return this.getAttribute("role") === "log" ? 800 : client.call(this);
					}),
					vi.spyOn(Element.prototype, "scrollHeight", "get").mockImplementation(function (this: Element) {
						return this.getAttribute("role") === "log" ? 600 : scroll.call(this);
					}),
				];
				restore = () => spies.forEach((spy) => spy.mockRestore());
			});
			afterEach(() => restore());

			it("and fills it once the fold is open", async () => {
				useUiStore.setState({ foldClearedChat: true });
				const onLoadOlder = vi.fn();
				rtlRender(ui({ snapshot: folded(), hasOlder: true, onLoadOlder }));
				expect(onLoadOlder).not.toHaveBeenCalled();

				await userEvent.click(showButton()!);
				await waitFor(() => expect(onLoadOlder).toHaveBeenCalledTimes(1));
			});
		});
	});

	it("opens the fold for an annotation that quotes a folded message", async () => {
		useUiStore.setState({ foldClearedChat: true });
		const props = { snapshot: snapshot(twoClears) };
		const view = rtlRender(ui(props));
		view.rerender(ui({ ...props, annotationNavigationRequest: { id: "n1", text: "First chat.", messageId: "m1" } }));
		await waitFor(() => expect(screen.getByText("First chat.")).toBeInTheDocument());
		expect(screen.queryByText(/no longer available/)).not.toBeInTheDocument();
	});

	it("opens the fold for a quote that carries no message id", async () => {
		useUiStore.setState({ foldClearedChat: true });
		const props = { snapshot: snapshot(twoClears) };
		const view = rtlRender(ui(props));
		view.rerender(ui({ ...props, annotationNavigationRequest: { id: "n1", text: "Second chat." } }));
		await waitFor(() => expect(screen.getByText("Second chat.")).toBeInTheDocument());
		expect(screen.queryByText(/source is unavailable/)).not.toBeInTheDocument();
	});

	it("looks on older pages for an annotation it cannot find folded", async () => {
		useUiStore.setState({ foldClearedChat: true });
		const onLoadOlder = vi.fn();
		const props = { snapshot: snapshot(twoClears), hasOlder: true, onLoadOlder };
		const view = rtlRender(ui(props));
		view.rerender(ui({ ...props, annotationNavigationRequest: { id: "n1", text: "Oldest.", messageId: "m0" } }));
		await waitFor(() => expect(onLoadOlder).toHaveBeenCalledTimes(1));
		expect(screen.getByText("First chat.")).toBeInTheDocument();
	});
});
