import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { fireEvent, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import { TooltipProvider } from "../ui/tooltip";
import { CHAT_BUBBLE_SHAPE, REPLY_BUBBLE_CLASS } from "./chatBubble";
import { ChatMarkdown } from "./ChatMarkdown";
import { ActivityRow } from "./ChatTimelineItems";

// LADO fork (#82): Chat 타임라인의 줄 높이. jsdom 은 CSS 를 풀지 못하니
// styles.css 원문에서 타임라인 범위의 line-height 규칙을 뽑아, 렌더한 요소에
// 맞대어 어느 요소에 어떤 줄 높이가 걸리는지 확인한다.

// jsdom 에는 SVG 배치가 없다. 그림이 안 그려진 Mermaid 는 원문을 보인다.
vi.mock("../../lib/mermaid-diagram", () => ({
	isRenderableDiagram: () => true,
	renderMermaidDiagram: vi.fn(async () => {
		throw new Error("no SVG layout in jsdom");
	}),
}));

const read = (path: string) => readFileSync(resolve(__dirname, path), "utf8");
const styles = read("../../styles.css");
const tokens = read("../../../styles/tokens.css");

const LINE_HEIGHT = /(?:^|[;\s])line-height:\s*([^;]+);/;
const VARIABLE = "var(--chat-line-height)";

// 중첩 없는 규칙만 읽는다. 쉼표는 괄호 밖의 것만 선택자를 나눈다.
const rules = [...styles.replace(/\/\*[\s\S]*?\*\//g, "").matchAll(/([^{}]+)\{([^{}]*)\}/g)].map(([, selectorText, body]) => ({
	selectors: selectorText.split(/,(?![^(]*\))/).map((selector) => selector.trim()).filter(Boolean),
	body,
}));
const timelineLineHeightRules = rules.filter(
	({ selectors, body }) => LINE_HEIGHT.test(body) && selectors.some((selector) => selector.includes(".cursor-chat-timeline")),
);

const matches = (element: Element, selector: string) => {
	try {
		return element.matches(selector);
	} catch {
		return false;
	}
};

/** 타임라인 규칙이 `element` 에 주는 line-height 값들. */
function timelineLineHeights(element: Element | null): string[] {
	if (!element) throw new Error("element not rendered");
	return timelineLineHeightRules
		.filter(({ selectors }) => selectors.some((selector) => matches(element, selector)))
		.map(({ body }) => LINE_HEIGHT.exec(body)?.[1].trim() ?? "");
}

const inTimeline = (ui: ReactElement) => render(<TooltipProvider><div className="cursor-chat-timeline">{ui}</div></TooltipProvider>);

describe("chat timeline line height", () => {
	it("keeps the value in one variable on the timeline, and every timeline rule reads it", () => {
		expect(`${styles}\n${tokens}`.match(/--chat-line-height:[^;]*;/g)).toEqual(["--chat-line-height: 1.32;"]);
		const timeline = rules.find(({ selectors }) => selectors.length === 1 && selectors[0] === ".cursor-chat-timeline");
		expect(timeline?.body).toMatch(/--chat-line-height: 1\.32;/);

		const values = timelineLineHeightRules.map(({ body }) => LINE_HEIGHT.exec(body)?.[1].trim());
		expect(values.length).toBeGreaterThanOrEqual(2);
		expect(new Set(values)).toEqual(new Set([VARIABLE]));
	});

	it("gives an answer's prose, list, quote and code block the variable, and leaves its heading snug", () => {
		const answer = ["# Plan", "", "First line", "", "- one", "- two", "", "> quoted", "", "```ts", "const x = 1;", "```"].join("\n");
		const { container } = inTimeline(<ChatMarkdown text={answer} />);
		const markdown = container.querySelector(".chat-md");

		expect(timelineLineHeights(markdown)).toEqual([VARIABLE]);
		expect(timelineLineHeights(screen.getByText("First line"))).toEqual([VARIABLE]);
		expect(timelineLineHeights(screen.getByText("one").closest("li"))).toEqual([VARIABLE]);
		expect(timelineLineHeights(container.querySelector("blockquote"))).toEqual([VARIABLE]);
		expect(timelineLineHeights(container.querySelector("pre > code"))).toEqual([VARIABLE]);

		const heading = screen.getByText("Plan");
		expect(timelineLineHeights(heading)).toEqual([]);
		expect(heading).toHaveClass("leading-snug");
	});

	it("gives a streaming answer's code block the variable", () => {
		const { container } = inTimeline(<ChatMarkdown streaming text={"Working on it\n\n```ts\nconst x = 1;\n```\n"} />);

		expect(timelineLineHeights(container.querySelector('pre > [data-markdown="code"]'))).toEqual([VARIABLE]);
	});

	it("gives a Mermaid diagram's source the variable", async () => {
		const { container } = inTimeline(<ChatMarkdown text={"```mermaid\nflowchart TD\n  A --> B\n```"} />);

		await screen.findByText(/couldn't render this diagram/i);
		const source = container.querySelector("pre > code");
		expect(source).toHaveTextContent("flowchart TD");
		expect(timelineLineHeights(source)).toEqual([VARIABLE]);
	});

	it("leaves a tool's result box with its own line height", () => {
		inTimeline(
			<ActivityRow activity={{
				kind: "activity", id: "search", sequence: 1, revision: 1, createdAt: "2026-11-04T00:00:00Z",
				activityKind: "mcp_tool", status: "completed", summary: "Search files",
				detail: { result: { matches: 2 } },
			}} />,
		);
		fireEvent.click(screen.getByRole("button", { name: /Search files/ }));

		const result = document.querySelector("pre > code");
		expect(result).toHaveTextContent('"matches": 2');
		expect(timelineLineHeights(result)).toEqual([]);
		expect(result).toHaveClass("leading-normal");
	});

	it("leaves an answer outside the timeline at its own line height", () => {
		const { container } = render(<TooltipProvider><ChatMarkdown text={"Elsewhere\n\n```ts\nconst x = 1;\n```"} /></TooltipProvider>);

		expect(timelineLineHeights(container.querySelector(".chat-md"))).toEqual([]);
		expect(timelineLineHeights(container.querySelector("pre > code"))).toEqual([]);
	});

	it("draws a worker update in the reply bubble, which takes the variable, with no 1.58 left", () => {
		const workerUpdates = read("./WorkerUpdates.tsx");
		expect(workerUpdates).not.toMatch(/1\.58/);
		expect(workerUpdates).toMatch(/className=\{cn\(REPLY_BUBBLE_CLASS, "min-w-0"\)\} data-testid="agent-message"/);
		inTimeline(<div className={REPLY_BUBBLE_CLASS}>Update</div>);
		expect(timelineLineHeights(screen.getByText("Update"))).toEqual([VARIABLE]);
	});

	it("gives every message drawn in the bubble shape, a steer included, the variable", () => {
		inTimeline(<div className={CHAT_BUBBLE_SHAPE}>Steer</div>);
		expect(timelineLineHeights(screen.getByText("Steer"))).toEqual([VARIABLE]);
	});
});
