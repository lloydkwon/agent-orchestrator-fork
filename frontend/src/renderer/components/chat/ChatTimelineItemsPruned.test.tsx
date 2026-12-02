import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { TooltipProvider } from "../ui/tooltip";
import { ActivityRow } from "./ChatTimelineItems";
import type { ConversationActivity } from "../../types/conversation";

function show(overrides: Partial<ConversationActivity>) {
	render(
		<TooltipProvider>
			<ActivityRow
				activity={{
					kind: "activity", id: "a1", sequence: 1, revision: 1, activityKind: "command", status: "completed",
					summary: "what happened", createdAt: "2026-12-01T00:00:00Z", ...overrides,
				}}
			/>
		</TooltipProvider>,
	);
}

const OUTPUT = "This output passed the chat history retention period and was removed.";
const TYPED = "What the agent typed passed the chat history retention period and was removed.";
const PROGRESS = "The progress notes passed the chat history retention period and were removed.";
const PATCH = "The patch text passed the chat history retention period and was removed.";

describe("activity text removed by chat retention", () => {
	it("keeps a command row and says its output and keystrokes were removed", async () => {
		show({ detail: { command: "npm run build", outputPruned: true, terminalInputPruned: true } });
		expect(screen.queryByText(OUTPUT)).not.toBeInTheDocument();
		await userEvent.click(screen.getByRole("button", { name: /Ran command/ }));
		expect(screen.getByText("npm run build")).toBeInTheDocument();
		expect(screen.getByText(OUTPUT)).toBeInTheDocument();
		expect(screen.getByText(TYPED)).toBeInTheDocument();
	});

	it("opens a command that has nothing but the removal left", async () => {
		show({ detail: { outputPruned: true } });
		await userEvent.click(screen.getByRole("button", { name: /Ran command/ }));
		expect(screen.getByText(OUTPUT)).toBeInTheDocument();
		expect(screen.queryByText(TYPED)).not.toBeInTheDocument();
	});

	it("keeps a tool call row and says its progress was removed", async () => {
		show({ activityKind: "mcp_tool", detail: { toolName: "search", progressPruned: true } });
		await userEvent.click(screen.getByRole("button", { name: /search/ }));
		expect(screen.getByText(PROGRESS)).toBeInTheDocument();
	});

	it("keeps a file change row and says its patch was removed", async () => {
		show({
			activityKind: "file_change",
			detail: { files: [{ path: "src/a.ts", additions: 2, deletions: 1 }], patchOutputPruned: true },
		});
		expect(screen.getByText("a.ts")).toBeInTheDocument();
		await userEvent.click(screen.getByRole("button", { name: /a\.ts/ }));
		expect(screen.getByText(PATCH)).toBeInTheDocument();
	});

	it("does not call a patch removed while the change still carries its own", async () => {
		show({
			activityKind: "file_change",
			detail: { files: [{ path: "src/a.ts", additions: 1, deletions: 0, patch: "@@ -0,0 +1 @@\n+kept" }], patchOutputPruned: true },
		});
		await userEvent.click(screen.getByRole("button", { name: /a\.ts/ }));
		expect(screen.getByText("kept")).toBeInTheDocument();
		expect(screen.queryByText(PATCH)).not.toBeInTheDocument();
	});

	it("says it for other kinds that print output", async () => {
		show({ activityKind: "system", detail: { outputPruned: true } });
		await userEvent.click(screen.getByRole("button", { name: /what happened/ }));
		expect(screen.getByText(OUTPUT)).toBeInTheDocument();
	});

	it("still shows reasoning and a nested agent's response", async () => {
		show({ activityKind: "reasoning", detail: { text: "Because it failed." } });
		expect(screen.getByText("Because it failed.")).toBeInTheDocument();
		show({ activityKind: "mcp_tool", summary: "Subagent response", detail: { nestedAgent: true, progress: "Found the cause." } });
		await userEvent.click(screen.getByRole("button", { name: /Subagent response/ }));
		expect(screen.getAllByText("Found the cause.").length).toBeGreaterThan(0);
	});
});
