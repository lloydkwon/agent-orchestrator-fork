// LADO fork: a running worker's board card says when the orchestrator's
// instruction to it waits for the developer's Send, and opens it (issue #66).
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import * as lado from "../../lib/lado";
import * as dbChanges from "../../lib/lado-db-changes";
import { takeLadoTaskOpenRequest } from "../../lib/lado-alert-notifications";
import { createLadoEventBatch } from "../../lib/lado-events";
import * as logWatch from "../../lib/lado-log-watch";
import type { WorkspaceSession } from "../../types/workspace";
import { BoardSessionCardAdapter } from "../SessionsBoardAdapters";
import { TooltipProvider } from "../ui/tooltip";
import { LadoLanes } from "./LadoLanes";

vi.mock("@tanstack/react-router", async (original) => ({
	...await original<typeof import("@tanstack/react-router")>(),
	useNavigate: () => vi.fn(),
}));

vi.mock("../../lib/lado", async (original) => ({
	...await original<typeof import("../../lib/lado")>(),
	fetchLadoProjectSettings: vi.fn(),
	fetchLadoTasks: vi.fn(),
	fetchLadoProjectUsage: vi.fn(),
	fetchLadoUnseenAlertCounts: vi.fn(),
	fetchLadoAttention: vi.fn(),
	fetchLadoProjectRepositories: vi.fn(),
	fetchLadoTaskView: vi.fn(),
	fetchLadoTaskParts: vi.fn(),
	fetchLadoAccountLimits: vi.fn(),
	fetchLadoTaskRelays: vi.fn(),
	fetchLadoRelay: vi.fn(),
	confirmLadoRelay: vi.fn(),
	rejectLadoRelay: vi.fn(),
}));

vi.mock("../../lib/lado-db-changes", async (original) => ({
	...await original<typeof import("../../lib/lado-db-changes")>(),
	fetchLadoProjectDBChanges: vi.fn(),
}));

vi.mock("../../lib/lado-log-watch", async (original) => ({
	...await original<typeof import("../../lib/lado-log-watch")>(),
	fetchLadoLogIncidents: vi.fn(),
}));

// The card's PR facts come from the daemon; these cards have none.
vi.mock("../../hooks/useSessionScmSummary", async (original) => ({
	...await original<typeof import("../../hooks/useSessionScmSummary")>(),
	useSessionScmSummary: () => ({ data: undefined }),
}));

const minute = 60_000;

function session(id: string): WorkspaceSession {
	return {
		id,
		workspaceId: "demo",
		workspaceName: "Demo",
		title: `Session ${id}`,
		provider: "claude-code",
		kind: "worker",
		status: "working",
		updatedAt: "2026-12-02T03:00:00Z",
		prs: [],
	};
}

function runningTask(id: string, sessionId: string): lado.LadoTask {
	return {
		id,
		projectId: "demo",
		repository: "github:acme/demo",
		state: "running",
		issue: { ref: "github:acme/demo#12", number: 12, title: "Add login", state: "open", url: "https://github.com/acme/demo/issues/12", observedAt: "2026-12-02T02:00:00Z" },
		plan: { requestPending: false },
		createdAt: "2026-12-02T02:00:00Z",
		execution: {
			sessionId,
			planRevisionId: "lado-plan-3",
			planRevisionNumber: 3,
			policySha256: "1a2b3c4d".padEnd(64, "0"),
			startedAt: "2026-12-02T02:30:00Z",
			sessionEnded: false,
			timedOut: false,
		},
	};
}

/** A relay that waits for the developer as the attention lists name it; its deadline is confirmIn from now. */
function waiting(relayId: string, sessionId: string, confirmIn: number, taskId = "lado-task-1"): lado.LadoAttentionItem {
	return {
		kind: "relay_confirmation",
		label: "워커 지시 확인 대기",
		taskId,
		issue: { ref: "github:acme/demo#12", number: 12, title: "Add login" },
		prs: [],
		state: "running",
		action: "confirm_relay",
		actionText: "작업 창 «지시 전달» 탭에서 보내기 또는 거절",
		lane: "board",
		sessionId,
		relayId,
		since: new Date(Date.now() - minute).toISOString(),
		confirmBy: new Date(Date.now() + confirmIn).toISOString(),
	};
}

function attention(...human: lado.LadoAttentionItem[]): lado.LadoAttention {
	return {
		projectId: "demo",
		computedAt: new Date().toISOString(),
		archived: false,
		ladoMode: true,
		human,
		inProgress: [],
		recent: [],
		lanes: { plan: 0, planReview: 0, queued: 0, board: 2 },
		statusLine: "",
	};
}

/** The relay the task's Relays tab and its confirm dialog read. */
function relay(id: string): lado.LadoRelay {
	return {
		id,
		taskId: "lado-task-1",
		projectId: "demo",
		orchestratorSessionId: "demo-orchestrator",
		workerSessionId: "demo-7",
		instruction: `Instruction of ${id}`,
		evidence: "다시 돌려",
		evidenceMessageId: "",
		evidenceAt: null,
		beyondEvidence: false,
		outsidePlan: false,
		outsidePlanReasons: [],
		state: "awaiting_confirmation",
		createdAt: new Date(Date.now() - minute).toISOString(),
		confirmBy: new Date(Date.now() + 10 * minute).toISOString(),
		deliveredAt: null,
	};
}

function renderBoard(children: React.ReactNode) {
	const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
	return {
		client,
		...render(
			<QueryClientProvider client={client}>
				<TooltipProvider delayDuration={0}>{children}</TooltipProvider>
			</QueryClientProvider>,
		),
	};
}

function card(id: string, onOpen: () => void = () => undefined) {
	return <BoardSessionCardAdapter key={id} onOpen={onOpen} onOpenArtifact={() => undefined} session={session(id)} />;
}

function cardOf(sessionId: string): HTMLElement {
	const found = screen.getAllByTestId("board-session-card").find((element) => element.dataset.sessionId === sessionId);
	if (!found) throw new Error(`no card of ${sessionId}`);
	return found;
}

/** Hands a change event to the board as the event transport does. */
function deliver(client: QueryClient, payload: Parameters<ReturnType<typeof createLadoEventBatch>["note"]>[0]) {
	const batch = createLadoEventBatch(client);
	batch.note(payload);
	act(() => batch.flush((queryKey) => void client.invalidateQueries({ queryKey })));
}

beforeEach(() => {
	vi.resetAllMocks();
	vi.mocked(lado.fetchLadoProjectSettings).mockResolvedValue({ projectId: "demo", ladoMode: true, maxConcurrent: 1, checkCommands: [], checkCommandsSha256: "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945", checkTimeoutMinutes: 30, overlapWait: true, overlapIgnore: [], overlapIgnoreIsDefault: true, runDirectly: true, mergeDeploys: false });
	vi.mocked(lado.fetchLadoTasks).mockResolvedValue([runningTask("lado-task-1", "demo-7"), runningTask("lado-task-2", "demo-9")]);
	vi.mocked(lado.fetchLadoProjectUsage).mockResolvedValue({ projectId: "demo", tasks: [] });
	vi.mocked(lado.fetchLadoUnseenAlertCounts).mockResolvedValue({ tasks: [] });
	vi.mocked(lado.fetchLadoAttention).mockResolvedValue(attention());
	vi.mocked(lado.fetchLadoProjectRepositories).mockResolvedValue([]);
	vi.mocked(lado.fetchLadoTaskParts).mockResolvedValue({ parts: [] });
	vi.mocked(dbChanges.fetchLadoProjectDBChanges).mockResolvedValue([]);
	vi.mocked(logWatch.fetchLadoLogIncidents).mockResolvedValue([]);
});

afterEach(() => {
	cleanup();
	// A click no board took leaves its request; the next test starts without it.
	takeLadoTaskOpenRequest("demo");
	window.location.hash = "";
});

test("a worker's card says the instructions to it that wait for the developer, counted when more than one waits", async () => {
	vi.mocked(lado.fetchLadoAttention).mockResolvedValue(
		attention(
			waiting("lado-relay-late", "demo-7", 20 * minute),
			waiting("lado-relay-other", "demo-9", 5 * minute, "lado-task-2"),
			waiting("lado-relay-early", "demo-7", 10 * minute),
		),
	);
	renderBoard(<div role="list">{[card("demo-7"), card("demo-9"), card("demo-8")]}</div>);

	const mine = await within(cardOf("demo-7")).findByTestId("lado-card-relays");
	expect(within(cardOf("demo-7")).getByTestId("lado-session-line")).toContainElement(mine);
	expect(mine).toHaveTextContent("Instruction awaits you");
	expect(within(mine).getByTestId("lado-card-relays-count")).toHaveTextContent("2");
	expect(mine).toHaveAccessibleName("Instructions awaiting you: 2. Click to send or reject.");
	// The needs-you color: the developer's turn.
	expect(mine.querySelector("[aria-hidden='true']")).toHaveClass("bg-[var(--color-status-needs-you)]");
	// The one whose deadline comes first opens.
	expect(mine).toHaveAttribute("data-relay-id", "lado-relay-early");

	const other = within(cardOf("demo-9")).getByTestId("lado-card-relays");
	expect(other).toHaveAttribute("data-relay-id", "lado-relay-other");
	expect(within(other).queryByTestId("lado-card-relays-count")).not.toBeInTheDocument();
	expect(other).toHaveAccessibleName("Instructions awaiting you: 1. Click to send or reject.");
	expect(within(cardOf("demo-8")).queryByTestId("lado-card-relays")).not.toBeInTheDocument();
	// One read of the project's lists for all its cards.
	expect(lado.fetchLadoAttention).toHaveBeenCalledTimes(1);
	expect(lado.fetchLadoAttention).toHaveBeenCalledWith("demo");
});

test("no mark without an instruction that waits for this worker", async () => {
	for (const human of [
		[],
		// Its deadline passed: LADO expires it.
		[waiting("lado-relay-expired", "demo-7", -minute)],
		// It goes to another worker of the project.
		[waiting("lado-relay-other", "demo-9", 5 * minute, "lado-task-2")],
	]) {
		vi.mocked(lado.fetchLadoAttention).mockResolvedValue(attention(...human));
		renderBoard(<div role="list">{card("demo-7")}</div>);
		await screen.findByTestId("lado-session-line");
		await waitFor(() => expect(lado.fetchLadoAttention).toHaveBeenCalled());
		await new Promise((resolve) => setTimeout(resolve, 20));
		expect(screen.queryByTestId("lado-card-relays")).not.toBeInTheDocument();
		cleanup();
		vi.mocked(lado.fetchLadoAttention).mockClear();
	}
});

test("a click opens the earliest instruction's task on the Relays tab with its confirm dialog, and rejecting it takes it off the card", async () => {
	const user = userEvent.setup();
	vi.mocked(lado.fetchLadoAttention).mockResolvedValue(
		attention(waiting("lado-relay-late", "demo-7", 20 * minute), waiting("lado-relay-early", "demo-7", 10 * minute)),
	);
	const task = runningTask("lado-task-1", "demo-7");
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue({
		task,
		issue: { title: "Add login", body: "Body", state: "open", url: task.issue.url },
		comments: [],
		issueChangedSincePlan: false,
		history: { requests: [], revisions: [], approvals: [], critiques: [] },
	});
	vi.mocked(lado.fetchLadoTaskRelays).mockResolvedValue([relay("lado-relay-late"), relay("lado-relay-early")]);
	vi.mocked(lado.fetchLadoRelay).mockImplementation(async (relayId) => ({ relay: relay(relayId), issueRef: "github:acme/demo#12", issueTitle: "Add login" }));
	vi.mocked(lado.rejectLadoRelay).mockResolvedValue({ ...relay("lado-relay-early"), state: "rejected" });
	const opened = vi.fn();
	renderBoard(
		<>
			<LadoLanes projectId="demo" />
			<div role="list">{card("demo-7", opened)}</div>
		</>,
	);

	await user.click(await screen.findByRole("button", { name: "Instructions awaiting you: 2. Click to send or reject." }));
	// The card does not open the session too, and the board is the relay's project's.
	expect(opened).not.toHaveBeenCalled();
	expect(window.location.hash).toBe("#/projects/demo");
	const confirm = await screen.findByTestId("lado-relay-confirm");
	expect(await within(confirm).findByTestId("lado-relay-confirm-instruction")).toHaveTextContent("Instruction of lado-relay-early");
	expect(lado.fetchLadoRelay).toHaveBeenCalledWith("lado-relay-early");
	expect(within(screen.getByTestId("lado-task-dialog")).getByRole("tab", { name: "Relays", hidden: true })).toHaveAttribute("aria-selected", "true");

	// Rejected, the developer's other instruction is the only one left.
	vi.mocked(lado.fetchLadoAttention).mockResolvedValue(attention(waiting("lado-relay-late", "demo-7", 20 * minute)));
	await user.click(within(confirm).getByRole("button", { name: "Reject" }));
	expect(lado.rejectLadoRelay).toHaveBeenCalledWith("lado-relay-early");
	expect(lado.confirmLadoRelay).not.toHaveBeenCalled();
	await waitFor(() => expect(screen.queryByTestId("lado-relay-confirm")).not.toBeInTheDocument());
	await waitFor(() => expect(screen.getByTestId("lado-card-relays")).toHaveAttribute("data-relay-id", "lado-relay-late"));
	expect(screen.queryByTestId("lado-card-relays-count")).not.toBeInTheDocument();
});

test("sending it from the confirm dialog takes the mark off the card", async () => {
	const user = userEvent.setup();
	vi.mocked(lado.fetchLadoAttention).mockResolvedValue(attention(waiting("lado-relay-1", "demo-7", 10 * minute)));
	const task = runningTask("lado-task-1", "demo-7");
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue({
		task,
		issue: { title: "Add login", body: "Body", state: "open", url: task.issue.url },
		comments: [],
		issueChangedSincePlan: false,
		history: { requests: [], revisions: [], approvals: [], critiques: [] },
	});
	vi.mocked(lado.fetchLadoTaskRelays).mockResolvedValue([relay("lado-relay-1")]);
	vi.mocked(lado.fetchLadoRelay).mockResolvedValue({ relay: relay("lado-relay-1"), issueRef: "github:acme/demo#12", issueTitle: "Add login" });
	vi.mocked(lado.confirmLadoRelay).mockResolvedValue({ ...relay("lado-relay-1"), state: "delivered" });
	renderBoard(
		<>
			<LadoLanes projectId="demo" />
			<div role="list">{card("demo-7")}</div>
		</>,
	);

	await user.click(await screen.findByTestId("lado-card-relays"));
	const confirm = await screen.findByTestId("lado-relay-confirm");
	await within(confirm).findByTestId("lado-relay-confirm-instruction");
	vi.mocked(lado.fetchLadoAttention).mockResolvedValue(attention());
	await user.click(within(confirm).getByRole("button", { name: "Send" }));
	expect(lado.confirmLadoRelay).toHaveBeenCalledWith("lado-relay-1");
	await waitFor(() => expect(screen.queryByTestId("lado-card-relays")).not.toBeInTheDocument());
});

test("the mark follows LADO's relay events without a reload", async () => {
	const { client } = renderBoard(<div role="list">{card("demo-7")}</div>);
	await screen.findByTestId("lado-session-line");
	await waitFor(() => expect(lado.fetchLadoAttention).toHaveBeenCalledTimes(1));
	expect(screen.queryByTestId("lado-card-relays")).not.toBeInTheDocument();

	// The orchestrator asks: the relay's awaiting event.
	vi.mocked(lado.fetchLadoAttention).mockResolvedValue(attention(waiting("lado-relay-1", "demo-7", 10 * minute)));
	deliver(client, { kind: "lado_relay", op: "awaiting", relayId: "lado-relay-1", taskId: "lado-task-1", projectId: "demo" });
	expect(await screen.findByTestId("lado-card-relays")).toHaveAttribute("data-relay-id", "lado-relay-1");

	// Sent from the phone, rejected or expired by LADO: only the task's change.
	vi.mocked(lado.fetchLadoAttention).mockResolvedValue(attention());
	deliver(client, { kind: "lado_task", projectId: "demo", taskId: "lado-task-1" });
	await waitFor(() => expect(screen.queryByTestId("lado-card-relays")).not.toBeInTheDocument());
	expect(lado.fetchLadoAttention).toHaveBeenCalledTimes(3);
});

test("the mark goes at the relay's deadline, before LADO expires it", async () => {
	vi.mocked(lado.fetchLadoAttention).mockResolvedValue(attention(waiting("lado-relay-1", "demo-7", 400)));
	renderBoard(<div role="list">{card("demo-7")}</div>);

	expect(await screen.findByTestId("lado-card-relays")).toBeInTheDocument();
	await waitFor(() => expect(screen.queryByTestId("lado-card-relays")).not.toBeInTheDocument(), { timeout: 3000 });
	// Nothing was read again: the card counted the deadline itself.
	expect(lado.fetchLadoAttention).toHaveBeenCalledTimes(1);
});
