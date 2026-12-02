import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi, type Mock, type MockInstance } from "vitest";
import { aoBridge } from "../lib/bridge";
import { useChatFontSize } from "../lib/chat-font-size";
import { useChatFontSizeShortcuts } from "./useChatFontSizeShortcuts";

// LADO fork (#69): main sends Ctrl/Cmd plus and minus to the Chat while the user is in one.

function Chat({ name }: { name: string }) {
	useChatFontSizeShortcuts();
	const size = useChatFontSize();
	return (
		<section aria-label={name} className="cursor-chat-surface">
			<p>{`${name} transcript`}</p>
			<output aria-label={`${name} size`}>{size}</output>
			<textarea aria-label={`${name} composer`} />
			<div className="xterm">
				<textarea aria-label={`${name} terminal`} />
			</div>
		</section>
	);
}

function Workspace({ chats }: { chats: string[] }) {
	return (
		<>
			<nav>
				<button type="button">Sidebar</button>
			</nav>
			{chats.map((name) => <Chat key={name} name={name} />)}
		</>
	);
}

describe("useChatFontSizeShortcuts", () => {
	let shortcut: ((delta: -1 | 1) => void) | undefined;
	let stopShortcut: Mock<() => void>;
	let onShortcut: MockInstance<typeof aoBridge.chatFontSize.onShortcut>;
	let setEngaged: MockInstance<typeof aoBridge.chatFontSize.setEngaged>;

	beforeEach(() => {
		shortcut = undefined;
		stopShortcut = vi.fn<() => void>();
		onShortcut = vi.spyOn(aoBridge.chatFontSize, "onShortcut").mockImplementation((listener) => {
			shortcut = listener;
			return () => {
				shortcut = undefined;
				stopShortcut();
			};
		});
		setEngaged = vi.spyOn(aoBridge.chatFontSize, "setEngaged");
	});
	afterEach(() => vi.restoreAllMocks());

	it("applies one chord once across split Chats and shows the same size in both", () => {
		render(<Workspace chats={["Left", "Right"]} />);
		const before = Number(screen.getByLabelText("Left size").textContent);

		expect(onShortcut).toHaveBeenCalledOnce();
		act(() => shortcut?.(1));

		expect(screen.getByLabelText("Left size")).toHaveTextContent(String(before + 1));
		expect(screen.getByLabelText("Right size")).toHaveTextContent(String(before + 1));

		act(() => shortcut?.(-1));
		expect(screen.getByLabelText("Right size")).toHaveTextContent(String(before));
	});

	it("is engaged after a click or the caret in a Chat, and not in its terminal or outside", () => {
		render(<Workspace chats={["Left", "Right"]} />);

		fireEvent.pointerDown(screen.getByText("Left transcript"));
		expect(setEngaged).toHaveBeenLastCalledWith(true);

		fireEvent.pointerDown(screen.getByRole("button", { name: "Sidebar" }));
		expect(setEngaged).toHaveBeenLastCalledWith(false);

		act(() => screen.getByLabelText("Right composer").focus());
		expect(setEngaged).toHaveBeenLastCalledWith(true);

		act(() => screen.getByLabelText("Right terminal").focus());
		expect(setEngaged).toHaveBeenLastCalledWith(false);

		// Moving between the two Chats reports nothing new to main.
		act(() => screen.getByLabelText("Left composer").focus());
		setEngaged.mockClear();
		fireEvent.pointerDown(screen.getByText("Right transcript"));
		expect(setEngaged).not.toHaveBeenCalled();
	});

	it("keeps listening while one Chat stays open and lets go when the last one closes", () => {
		const view = render(<Workspace chats={["Left", "Right"]} />);
		act(() => screen.getByLabelText("Left composer").focus());
		expect(setEngaged).toHaveBeenLastCalledWith(true);

		view.rerender(<Workspace chats={["Right"]} />);
		expect(stopShortcut).not.toHaveBeenCalled();
		expect(shortcut).toBeDefined();

		view.rerender(<Workspace chats={[]} />);
		expect(stopShortcut).toHaveBeenCalledOnce();
		expect(setEngaged).toHaveBeenLastCalledWith(false);

		setEngaged.mockClear();
		fireEvent.pointerDown(screen.getByRole("button", { name: "Sidebar" }));
		expect(setEngaged).not.toHaveBeenCalled();
	});

	it("is engaged at once when a Chat opens with the caret already inside it", () => {
		const host = document.createElement("section");
		host.className = "cursor-chat-surface";
		const composer = document.createElement("textarea");
		host.append(composer);
		document.body.append(host);
		composer.focus();

		render(<Workspace chats={["Left"]} />);

		expect(setEngaged).toHaveBeenLastCalledWith(true);
		host.remove();
	});
});
