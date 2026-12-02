import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import * as lado from "../../lib/lado";
import * as dbChanges from "../../lib/lado-db-changes";
import { subscribeLadoTaskOpenRequests, takeLadoTaskOpenRequest } from "../../lib/lado-alert-notifications";
import { STANDALONE_WORKSPACE_ID, type WorkspaceSession } from "../../types/workspace";
import { BoardSessionCardAdapter } from "../SessionsBoardAdapters";
import { TooltipProvider } from "../ui/tooltip";
import { LadoSessionLine } from "./LadoSessionLine";

vi.mock("../../lib/lado", async (original) => ({
	...await original<typeof import("../../lib/lado")>(),
	fetchLadoProjectSettings: vi.fn(),
	fetchLadoTasks: vi.fn(),
	fetchLadoProjectUsage: vi.fn(),
	fetchLadoUnseenAlertCounts: vi.fn(),
	// The relays that wait for the developer (issue #66, LadoCardRelays.test.tsx).
	fetchLadoAttention: vi.fn(),
}));

// The project's production SQL that waits or failed (issue #97).
vi.mock("../../lib/lado-db-changes", async (original) => ({
	...await original<typeof import("../../lib/lado-db-changes")>(),
	fetchLadoProjectDBChanges: vi.fn(),
}));

// The card's PR facts come from the daemon; these cards have none.
vi.mock("../../hooks/useSessionScmSummary", async (original) => ({
	...await original<typeof import("../../hooks/useSessionScmSummary")>(),
	useSessionScmSummary: () => ({ data: undefined }),
}));

function session(id: string, fields: Partial<WorkspaceSession> = {}): WorkspaceSession {
	return {
		id,
		workspaceId: "demo",
		workspaceName: "Demo",
		title: `Session ${id}`,
		provider: "claude-code",
		kind: "worker",
		status: "working",
		updatedAt: "2026-10-23T09:00:00Z",
		prs: [],
		...fields,
	};
}

const execution: lado.LadoTaskExecution = {
	sessionId: "demo-7",
	planRevisionId: "lado-plan-3",
	planRevisionNumber: 3,
	policySha256: "1a2b3c4d".padEnd(64, "0"),
	startedAt: "2026-10-23T08:00:00Z",
	sessionEnded: false,
	timedOut: false,
};

const task: lado.LadoTask = {
	id: "lado-task-1",
	projectId: "demo",
	repository: "github:acme/demo",
	state: "running",
	issue: { ref: "github:acme/demo#12", number: 12, title: "Add login", state: "open", url: "https://github.com/acme/demo/issues/12", observedAt: "2026-10-23T07:00:00Z" },
	plan: { requestPending: false },
	createdAt: "2026-10-23T07:00:00Z",
	execution,
};

function renderWith(children: React.ReactNode) {
	const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={client}>
			<TooltipProvider delayDuration={0}>{children}</TooltipProvider>
		</QueryClientProvider>,
	);
}

beforeEach(() => {
	vi.resetAllMocks();
	vi.mocked(lado.fetchLadoProjectSettings).mockResolvedValue({ projectId: "demo", ladoMode: true, maxConcurrent: 1, checkCommands: [], checkCommandsSha256: "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945", checkTimeoutMinutes: 30, overlapWait: true, overlapIgnore: [], overlapIgnoreIsDefault: true, runDirectly: true, mergeDeploys: false });
	vi.mocked(lado.fetchLadoTasks).mockResolvedValue([task, { ...task, id: "lado-task-2", state: "queued", execution: undefined }]);
	vi.mocked(lado.fetchLadoProjectUsage).mockResolvedValue({ projectId: "demo", tasks: [] });
	vi.mocked(lado.fetchLadoUnseenAlertCounts).mockResolvedValue({ tasks: [] });
	vi.mocked(lado.fetchLadoAttention).mockResolvedValue({ projectId: "demo", computedAt: "2026-10-23T09:00:00Z", archived: false, ladoMode: true, human: [], inProgress: [], recent: [], lanes: { plan: 0, planReview: 0, queued: 0, board: 1 }, statusLine: "" });
	vi.mocked(dbChanges.fetchLadoProjectDBChanges).mockResolvedValue([]);
});

afterEach(cleanup);

test("only a LADO run's board card gets the LADO line", async () => {
	renderWith(
		<div role="list">
			<BoardSessionCardAdapter onOpen={() => undefined} onOpenArtifact={() => undefined} session={session("demo-7")} />
			<BoardSessionCardAdapter onOpen={() => undefined} onOpenArtifact={() => undefined} session={session("demo-8")} />
		</div>,
	);

	const line = await screen.findByTestId("lado-session-line");
	expect(line).toHaveTextContent("LADO · plan r3 · rules 1a2b3c4");
	expect(within(line).getByText("1a2b3c4")).toHaveClass("font-mono");
	expect(line).toHaveClass("text-muted-foreground");
	const [run, other] = screen.getAllByTestId("board-session-card");
	expect(run).toHaveAttribute("data-session-id", "demo-7");
	expect(within(run).getByTestId("lado-session-line")).toBe(line);
	expect(within(other).queryByTestId("lado-session-line")).not.toBeInTheDocument();
	// Above the card's status line.
	expect(line.compareDocumentPosition(within(run).getByTestId("session-status")) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
	// Every card reads the one task list the board loads.
	expect(lado.fetchLadoTasks).toHaveBeenCalledTimes(1);
	expect(lado.fetchLadoTasks).toHaveBeenCalledWith("demo");
});

test("leaves out what the task list omits", async () => {
	vi.mocked(lado.fetchLadoTasks).mockResolvedValue([{ ...task, execution: { ...execution, planRevisionNumber: undefined, policySha256: undefined } }]);
	renderWith(<LadoSessionLine session={session("demo-7")} />);

	const line = await screen.findByTestId("lado-session-line");
	expect(line).toHaveTextContent(/^LADO$/);
});

test("a project out of LADO mode shows no line and reads no tasks", async () => {
	vi.mocked(lado.fetchLadoProjectSettings).mockResolvedValue({ projectId: "demo", ladoMode: false, maxConcurrent: 1, checkCommands: [], checkCommandsSha256: "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945", checkTimeoutMinutes: 30, overlapWait: true, overlapIgnore: [], overlapIgnoreIsDefault: true, runDirectly: true, mergeDeploys: false });
	const { container } = renderWith(<LadoSessionLine session={session("demo-7")} />);

	await waitFor(() => expect(lado.fetchLadoProjectSettings).toHaveBeenCalledWith("demo"));
	await new Promise((resolve) => setTimeout(resolve, 20));
	expect(lado.fetchLadoTasks).not.toHaveBeenCalled();
	// Nor the relays that wait (issue #75): every card of a LADO project reads them.
	expect(lado.fetchLadoAttention).not.toHaveBeenCalled();
	expect(container).toBeEmptyDOMElement();
});

test("another computer's, cloud, standalone and orchestrator sessions ask nothing", async () => {
	const { container } = renderWith(
		<>
			<LadoSessionLine session={session("demo-7", { hostId: "host-2" })} />
			<LadoSessionLine session={session("demo-9", { cloud: { orgId: "org-1" } })} />
			<LadoSessionLine session={session("solo-1", { workspaceId: STANDALONE_WORKSPACE_ID })} />
			<LadoSessionLine session={session("demo-orchestrator", { kind: "orchestrator" })} />
		</>,
	);

	await new Promise((resolve) => setTimeout(resolve, 20));
	expect(lado.fetchLadoProjectSettings).not.toHaveBeenCalled();
	expect(lado.fetchLadoTasks).not.toHaveBeenCalled();
	expect(lado.fetchLadoAttention).not.toHaveBeenCalled();
	expect(container).toBeEmptyDOMElement();
});

test("adds where LADO's verification and integration of the PR stand, only while that is news", async () => {
	const named: [Partial<lado.LadoTask>, string][] = [
		[{ state: "validating", stateReason: "checks_pending" }, "Validating"],
		[{ state: "integration_pending" }, "Integration pending"],
		[{ state: "integrating", stateReason: "status_not_posted" }, "Integrating"],
		[{ state: "completed", stateReason: "merged_without_approval" }, "Merged without an integration approval"],
	];
	for (const [fields, word] of named) {
		vi.mocked(lado.fetchLadoTasks).mockResolvedValue([{ ...task, ...fields }]);
		renderWith(<LadoSessionLine session={session("demo-7")} />);
		const line = await screen.findByTestId("lado-session-line");
		expect(line).toHaveTextContent(`LADO · plan r3 · rules 1a2b3c4 · ${word}`);
		// Still one muted line; only the integration approval is the human's turn.
		expect(line.tagName).toBe("P");
		expect(line).toHaveClass("truncate", "text-muted-foreground");
		const dot = within(line).queryByTestId("lado-session-line-dot");
		if (fields.state === "integration_pending") expect(dot).toHaveClass("bg-[var(--color-status-needs-you)]");
		else expect(dot).not.toBeInTheDocument();
		cleanup();
	}

	// The card's own status says the rest: a running worker, work merged with
	// an approval, work closed without a merge.
	for (const fields of [{ state: "running" }, { state: "completed" }, { state: "closed_unmerged" }] as Partial<lado.LadoTask>[]) {
		vi.mocked(lado.fetchLadoTasks).mockResolvedValue([{ ...task, ...fields }]);
		renderWith(<LadoSessionLine session={session("demo-7")} />);
		const line = await screen.findByTestId("lado-session-line");
		expect(line).toHaveTextContent(/^LADO · plan r3 · rules 1a2b3c4$/);
		expect(within(line).queryByTestId("lado-session-line-dot")).not.toBeInTheDocument();
		cleanup();
	}
});

// A running task has no lane card, so its alerts badge on the run's card is
// the way to them: a click asks the board to open the task on its Usage tab,
// and does not open the session too.
test("the run's alerts badge opens its task on the Usage tab", async () => {
	const user = userEvent.setup();
	vi.mocked(lado.fetchLadoUnseenAlertCounts).mockResolvedValue({ tasks: [{ taskId: "lado-task-1", unseen: 3 }] });
	const opened = vi.fn();
	const requests: unknown[] = [];
	const unsubscribe = subscribeLadoTaskOpenRequests(() => requests.push(takeLadoTaskOpenRequest("demo")));
	renderWith(
		<div role="list">
			<BoardSessionCardAdapter onOpen={opened} onOpenArtifact={() => undefined} session={session("demo-7")} />
		</div>,
	);
	await user.click(await screen.findByRole("button", { name: "Unseen alerts: 3" }));
	unsubscribe();
	expect(requests).toEqual([{ projectId: "demo", taskId: "lado-task-1", tab: "usage" }]);
	expect(opened).not.toHaveBeenCalled();
});

test("a run whose production SQL waits says so on its card's LADO line (issue #97)", async () => {
	vi.mocked(dbChanges.fetchLadoProjectDBChanges).mockResolvedValue([
		{ taskId: "lado-task-1", sessionId: "demo-7", prUrl: "https://github.com/acme/demo/pull/45", repo: "", state: "merged_unapplied", pending: 2, failed: 0 },
	]);
	renderWith(<LadoSessionLine session={session("demo-7")} />);

	const line = await screen.findByTestId("lado-session-line");
	expect(await within(line).findByTestId("lado-card-db-change")).toHaveTextContent("SQL not applied");
	expect(dbChanges.fetchLadoProjectDBChanges).toHaveBeenCalledWith("demo");
});
