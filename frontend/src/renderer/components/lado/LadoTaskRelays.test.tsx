import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as lado from "../../lib/lado";
import { createLadoEventBatch } from "../../lib/lado-events";
import { TooltipProvider } from "../ui/tooltip";
import { LadoTaskDialog } from "./LadoTaskDialog";
import { LadoTaskRelays } from "./LadoTaskRelays";

vi.mock("../../lib/lado", async (original) => ({
	...(await original<typeof import("../../lib/lado")>()),
	fetchLadoTasks: vi.fn(),
	fetchLadoTaskView: vi.fn(),
	fetchLadoTaskRelays: vi.fn(),
	fetchLadoRelay: vi.fn(),
	confirmLadoRelay: vi.fn(),
	rejectLadoRelay: vi.fn(),
}));

function relay(change: Partial<lado.LadoRelay> = {}): lado.LadoRelay {
	return {
		id: "lado-relay-1",
		taskId: "lado-task-1",
		projectId: "demo",
		orchestratorSessionId: "demo-orchestrator",
		workerSessionId: "demo-7",
		instruction: "Fix the two follow-ups and push",
		evidence: "fix the two follow-ups and push",
		evidenceMessageId: "msg-1",
		evidenceAt: "2026-11-05T09:00:00Z",
		beyondEvidence: false,
		outsidePlan: false,
		outsidePlanReasons: [],
		state: "delivered",
		createdAt: "2026-11-05T09:01:00Z",
		deliveredAt: "2026-11-05T09:01:01Z",
		...change,
	};
}

function renderWithClient(node: React.ReactNode, client = new QueryClient({ defaultOptions: { queries: { retry: false } } })) {
	return {
		client,
		...render(
			<QueryClientProvider client={client}>
				<TooltipProvider delayDuration={0}>{node}</TooltipProvider>
			</QueryClientProvider>,
		),
	};
}

beforeEach(() => {
	vi.resetAllMocks();
});

afterEach(cleanup);

describe("LadoTaskRelays", () => {
	it("shows each relay's worker, instruction, the developer's words and its state", async () => {
		vi.mocked(lado.fetchLadoTaskRelays).mockResolvedValue([
			relay({ id: "lado-relay-2", workerRole: "integration", workerSessionId: "demo-9" }),
			relay({ id: "lado-relay-1", workerRole: "part", partId: "ui", workerSessionId: "demo-8", state: "sending", deliveredAt: null }),
			relay({ id: "lado-relay-0" }),
		]);
		renderWithClient(<LadoTaskRelays taskId="lado-task-1" />);

		const rows = await screen.findAllByTestId("lado-relay");
		expect(lado.fetchLadoTaskRelays).toHaveBeenCalledWith("lado-task-1");
		expect(rows.map((row) => row.dataset.relayId)).toEqual(["lado-relay-2", "lado-relay-1", "lado-relay-0"]);
		expect(within(rows[0]).getByTestId("lado-relay-worker")).toHaveTextContent("Integration worker");
		expect(rows[0]).toHaveTextContent("demo-9");
		expect(within(rows[0]).getByTestId("lado-relay-state")).toHaveTextContent("Delivered");
		expect(within(rows[1]).getByTestId("lado-relay-worker")).toHaveTextContent("Part worker · part ui");
		expect(within(rows[1]).getByTestId("lado-relay-state")).toHaveTextContent("Sending");
		expect(within(rows[2]).getByTestId("lado-relay-worker")).toHaveTextContent("Worker");
		expect(within(rows[2]).getByTestId("lado-relay-instruction")).toHaveTextContent("Fix the two follow-ups and push");
		expect(within(rows[2]).getByTestId("lado-relay-evidence")).toHaveTextContent("fix the two follow-ups and push");
		expect(rows[2]).toHaveTextContent("Developer's words");
		expect(rows[2]).toHaveTextContent("Asked by orchestrator demo-orchestrator");
		// A relay within the developer's words and the plan carries no marks.
		expect(within(rows[2]).queryByTestId("lado-relay-beyond-evidence")).not.toBeInTheDocument();
		expect(within(rows[2]).queryByTestId("lado-relay-outside-plan")).not.toBeInTheDocument();
		expect(within(rows[2]).queryByTestId("lado-relay-failure")).not.toBeInTheDocument();
	});

	it("marks an instruction beyond the developer's words or outside the plan, and says why a relay failed", async () => {
		vi.mocked(lado.fetchLadoTaskRelays).mockResolvedValue([
			relay({
				id: "lado-relay-3",
				beyondEvidence: true,
				outsidePlan: true,
				outsidePlanReasons: ["오케스트레이터가 계획 밖으로 표시", "docs/other.md"],
				state: "failed",
				failure: "the worker is waiting for a decision",
				deliveredAt: null,
			}),
			relay({ id: "lado-relay-4", state: "failed", deliveredAt: null }),
		]);
		renderWithClient(<LadoTaskRelays taskId="lado-task-1" />);

		const [marked, bare] = await screen.findAllByTestId("lado-relay");
		expect(within(marked).getByTestId("lado-relay-beyond-evidence")).toHaveTextContent("Not the same as the developer's words");
		const outside = within(marked).getByTestId("lado-relay-outside-plan");
		expect(outside).toHaveTextContent("May leave the approved plan");
		expect(within(outside).getAllByRole("listitem").map((item) => item.textContent)).toEqual([
			"오케스트레이터가 계획 밖으로 표시",
			"docs/other.md",
		]);
		expect(within(marked).getByTestId("lado-relay-state")).toHaveTextContent("Not delivered");
		expect(within(marked).getByTestId("lado-relay-failure")).toHaveTextContent("Not delivered: the worker is waiting for a decision");
		expect(within(bare).getByTestId("lado-relay-failure")).toHaveTextContent("Not delivered.");
	});

	it("says so when LADO relayed nothing", async () => {
		vi.mocked(lado.fetchLadoTaskRelays).mockResolvedValue([]);
		renderWithClient(<LadoTaskRelays taskId="lado-task-1" />);

		expect(await screen.findByText("LADO has relayed no instruction to this task's workers.")).toBeInTheDocument();
		expect(screen.queryByTestId("lado-relay")).not.toBeInTheDocument();
	});

	it("shows why the relays could not be read", async () => {
		vi.mocked(lado.fetchLadoTaskRelays).mockRejectedValue(new lado.LadoApiError("No task", "LADO_TASK_NOT_FOUND"));
		renderWithClient(<LadoTaskRelays taskId="lado-task-1" />);

		expect(await screen.findByRole("alert")).toBeInTheDocument();
		expect(screen.queryByTestId("lado-task-relays")).not.toBeInTheDocument();
	});

	it("reads again when a task event names the task", async () => {
		vi.mocked(lado.fetchLadoTaskRelays).mockResolvedValueOnce([]).mockResolvedValue([relay()]);
		const { client } = renderWithClient(<LadoTaskRelays taskId="lado-task-1" />);
		await screen.findByText("LADO has relayed no instruction to this task's workers.");

		const batch = createLadoEventBatch(client);
		expect(batch.note({ kind: "lado_task", projectId: "demo", taskId: "lado-task-1" })).toBe(true);
		batch.flush((queryKey) => void client.invalidateQueries({ queryKey }));

		expect(await screen.findByTestId("lado-relay")).toBeInTheDocument();
		expect(lado.fetchLadoTaskRelays).toHaveBeenCalledTimes(2);
	});
});

// A terminal orchestrator's relay waits for the developer (issue #41).
function awaiting(change: Partial<lado.LadoRelay> = {}): lado.LadoRelay {
	return relay({
		id: "lado-relay-5",
		workerRole: "part",
		partId: "api",
		instruction: "Run the migration tests again\n  then push",
		evidence: "migration 테스트 다시 돌려",
		evidenceMessageId: "",
		evidenceAt: null,
		state: "awaiting_confirmation",
		confirmBy: "2026-11-05T09:31:00Z",
		deliveredAt: null,
		...change,
	});
}

function detail(change: Partial<lado.LadoRelay> = {}): lado.LadoRelayDetail {
	return { relay: awaiting(change), issueRef: "gitlab:si/water_ai#41@gitlab.example.com", issueTitle: "Relay from a terminal" };
}

describe("a relay awaiting the developer", () => {
	it("says it waits until its deadline and offers to review it, and names who closed the others", async () => {
		vi.mocked(lado.fetchLadoTaskRelays).mockResolvedValue([
			awaiting(),
			relay({ id: "lado-relay-6", evidenceMessageId: "", evidenceAt: null, confirmedAt: "2026-11-05T09:10:00Z", confirmedBy: "human:passkey:ab12" }),
			awaiting({ id: "lado-relay-7", state: "rejected", closedAt: "2026-11-05T09:12:00Z", closedBy: "api" }),
			awaiting({ id: "lado-relay-8", state: "expired", closedAt: "2026-11-05T09:31:00Z", closedBy: "lado" }),
		]);
		renderWithClient(<LadoTaskRelays taskId="lado-task-1" />);

		const [waiting, confirmed, rejected, expired] = await screen.findAllByTestId("lado-relay");
		expect(within(waiting).getByTestId("lado-relay-state")).toHaveTextContent("Awaiting confirmation");
		expect(within(waiting).getByTestId("lado-relay-awaiting")).toHaveTextContent("Reaches the worker only when you press Send in the app. Expires unconfirmed at");
		expect(within(waiting).getByRole("button", { name: "Review" })).toBeInTheDocument();
		// An awaiting relay quotes the orchestrator's words; no message is behind it yet.
		expect(waiting).toHaveTextContent("The developer's words, as the orchestrator quoted them");
		expect(within(waiting).queryByTestId("lado-relay-closure")).not.toBeInTheDocument();

		expect(within(confirmed).getByTestId("lado-relay-closure")).toHaveTextContent("Confirmed in the app (human:passkey:ab12)");
		expect(within(confirmed).queryByRole("button", { name: "Review" })).not.toBeInTheDocument();
		expect(within(rejected).getByTestId("lado-relay-state")).toHaveTextContent("Rejected");
		expect(within(rejected).getByTestId("lado-relay-closure")).toHaveTextContent("Rejected (api)");
		expect(within(rejected).getByTestId("lado-relay-closure")).toHaveTextContent("nothing was sent");
		expect(within(expired).getByTestId("lado-relay-state")).toHaveTextContent("Expired");
		expect(within(expired).getByTestId("lado-relay-closure")).toHaveTextContent("Nobody confirmed it in time");
		for (const row of [rejected, expired]) expect(within(row).queryByTestId("lado-relay-awaiting")).not.toBeInTheDocument();
	});

	it("opens the confirm dialog with the task, the worker, the whole instruction and the quoted words, and sends it", async () => {
		const user = userEvent.setup();
		vi.mocked(lado.fetchLadoTaskRelays).mockResolvedValueOnce([awaiting()]).mockResolvedValue([awaiting({ state: "delivered", confirmedAt: "2026-11-05T09:10:00Z", confirmedBy: "human" })]);
		vi.mocked(lado.fetchLadoRelay).mockResolvedValue(detail({ outsidePlan: true, outsidePlanReasons: ["docs/other.md"] }));
		vi.mocked(lado.confirmLadoRelay).mockResolvedValue(awaiting({ state: "delivered" }));
		renderWithClient(<LadoTaskRelays taskId="lado-task-1" />);

		await user.click(await screen.findByRole("button", { name: "Review" }));
		const dialog = await screen.findByTestId("lado-relay-confirm");
		expect(within(dialog).getByText("Send this instruction to the worker?")).toBeInTheDocument();
		expect(await within(dialog).findByTestId("lado-relay-confirm-task")).toHaveTextContent("si/water_ai#41 Relay from a terminal");
		expect(within(dialog).getByTestId("lado-relay-confirm-worker")).toHaveTextContent("Part worker · part api");
		expect(within(dialog).getByTestId("lado-relay-confirm-worker")).toHaveTextContent("demo-7");
		expect(within(dialog).getByTestId("lado-relay-confirm-instruction").textContent).toBe("Run the migration tests again\n  then push");
		expect(within(dialog).getByTestId("lado-relay-confirm-evidence")).toHaveTextContent("migration 테스트 다시 돌려");
		expect(within(dialog).getByTestId("lado-relay-confirm-outside-plan")).toHaveTextContent("docs/other.md");
		expect(within(dialog).getByTestId("lado-relay-confirm-deadline")).toHaveTextContent("Expires unconfirmed at");
		expect(lado.fetchLadoRelay).toHaveBeenCalledWith("lado-relay-5");

		await user.click(within(dialog).getByRole("button", { name: "Send" }));
		expect(lado.confirmLadoRelay).toHaveBeenCalledWith("lado-relay-5");
		expect(lado.rejectLadoRelay).not.toHaveBeenCalled();
		await waitFor(() => expect(screen.queryByTestId("lado-relay-confirm")).not.toBeInTheDocument());
		// The tab reads the relays again and shows it confirmed.
		expect(await screen.findByTestId("lado-relay-closure")).toHaveTextContent("Confirmed in the app (human)");
	});

	it("stays open when the developer cancels the desktop confirmation, and shows a refusal in place", async () => {
		const user = userEvent.setup();
		vi.mocked(lado.fetchLadoTaskRelays).mockResolvedValue([awaiting()]);
		vi.mocked(lado.fetchLadoRelay).mockResolvedValue(detail());
		vi.mocked(lado.confirmLadoRelay)
			.mockResolvedValueOnce(null)
			.mockRejectedValueOnce(new lado.LadoApiError("The worker ended.", "LADO_RELAY_NO_WORKER"));
		renderWithClient(<LadoTaskRelays taskId="lado-task-1" />);

		await user.click(await screen.findByRole("button", { name: "Review" }));
		const dialog = await screen.findByTestId("lado-relay-confirm");
		await within(dialog).findByTestId("lado-relay-confirm-instruction");
		await user.click(within(dialog).getByRole("button", { name: "Send" }));
		await waitFor(() => expect(lado.confirmLadoRelay).toHaveBeenCalledTimes(1));
		expect(screen.getByTestId("lado-relay-confirm")).toBeInTheDocument();
		expect(within(dialog).queryByRole("alert")).not.toBeInTheDocument();

		await user.click(within(dialog).getByRole("button", { name: "Send" }));
		expect(await within(dialog).findByTestId("lado-relay-confirm-error")).toHaveTextContent(
			"The worker ended while the instruction waited, so LADO did not send it.",
		);
		expect(screen.getByTestId("lado-relay-confirm")).toBeInTheDocument();
	});

	it("rejects it without sending anything", async () => {
		const user = userEvent.setup();
		vi.mocked(lado.fetchLadoTaskRelays).mockResolvedValue([awaiting()]);
		vi.mocked(lado.fetchLadoRelay).mockResolvedValue(detail());
		vi.mocked(lado.rejectLadoRelay).mockResolvedValue(awaiting({ state: "rejected" }));
		renderWithClient(<LadoTaskRelays taskId="lado-task-1" />);

		await user.click(await screen.findByRole("button", { name: "Review" }));
		const dialog = await screen.findByTestId("lado-relay-confirm");
		await within(dialog).findByTestId("lado-relay-confirm-instruction");
		await user.click(within(dialog).getByRole("button", { name: "Reject" }));
		expect(lado.rejectLadoRelay).toHaveBeenCalledWith("lado-relay-5");
		expect(lado.confirmLadoRelay).not.toHaveBeenCalled();
		await waitFor(() => expect(screen.queryByTestId("lado-relay-confirm")).not.toBeInTheDocument());
	});

	it("offers no decision on a relay that no longer waits", async () => {
		vi.mocked(lado.fetchLadoTaskRelays).mockResolvedValue([]);
		vi.mocked(lado.fetchLadoRelay).mockResolvedValue(detail({ state: "expired", closedAt: "2026-11-05T09:31:00Z" }));
		// The notification opens it even when the list no longer shows it waiting.
		renderWithClient(<LadoTaskRelays taskId="lado-task-1" openRelayId="lado-relay-5" />);

		const dialog = await screen.findByTestId("lado-relay-confirm");
		expect(await within(dialog).findByTestId("lado-relay-confirm-closed")).toHaveTextContent("This instruction was sent, rejected or expired already.");
		expect(within(dialog).getByRole("button", { name: "Send" })).toBeDisabled();
		expect(within(dialog).getByRole("button", { name: "Reject" })).toBeDisabled();
		expect(within(dialog).queryByTestId("lado-relay-confirm-deadline")).not.toBeInTheDocument();
	});
});

describe("LadoTaskDialog Relays tab", () => {
	it("reads the task's relays only once the tab opens", async () => {
		const user = userEvent.setup();
		const task: lado.LadoTask = {
			id: "lado-task-1",
			projectId: "demo",
			repository: "github:acme/demo",
			state: "draft",
			issue: { ref: "github:acme/demo#12", number: 12, title: "Add login", state: "open", url: "https://github.com/acme/demo/issues/12", observedAt: "2026-10-20T09:00:00Z" },
			plan: { requestPending: false },
			createdAt: "2026-10-20T09:00:00Z",
		};
		vi.mocked(lado.fetchLadoTasks).mockResolvedValue([]);
		vi.mocked(lado.fetchLadoTaskView).mockResolvedValue({
			task,
			issue: { title: "Add login", body: "Body", state: "open", url: task.issue.url },
			comments: [],
			issueChangedSincePlan: false,
			history: { requests: [], revisions: [], approvals: [], critiques: [] },
		});
		vi.mocked(lado.fetchLadoTaskRelays).mockResolvedValue([relay({ beyondEvidence: true })]);
		renderWithClient(<LadoTaskDialog projectId="demo" taskId="lado-task-1" repositories={[]} onOpenChange={() => undefined} />);

		const dialog = await screen.findByTestId("lado-task-dialog");
		await within(dialog).findByText("Body");
		expect(lado.fetchLadoTaskRelays).not.toHaveBeenCalled();

		await user.click(within(dialog).getByRole("tab", { name: "Relays" }));
		expect(await within(dialog).findByTestId("lado-task-relays")).toBeInTheDocument();
		expect(within(dialog).getByTestId("lado-relay-beyond-evidence")).toBeInTheDocument();
		expect(lado.fetchLadoTaskRelays).toHaveBeenCalledWith("lado-task-1");
	});

	it("opens on the Relays tab with a relay's confirm dialog when a notification asks for it", async () => {
		const task: lado.LadoTask = {
			id: "lado-task-1",
			projectId: "demo",
			repository: "github:acme/demo",
			state: "draft",
			issue: { ref: "github:acme/demo#12", number: 12, title: "Add login", state: "open", url: "https://github.com/acme/demo/issues/12", observedAt: "2026-10-20T09:00:00Z" },
			plan: { requestPending: false },
			createdAt: "2026-10-20T09:00:00Z",
		};
		vi.mocked(lado.fetchLadoTasks).mockResolvedValue([]);
		vi.mocked(lado.fetchLadoTaskView).mockResolvedValue({
			task,
			issue: { title: "Add login", body: "Body", state: "open", url: task.issue.url },
			comments: [],
			issueChangedSincePlan: false,
			history: { requests: [], revisions: [], approvals: [], critiques: [] },
		});
		vi.mocked(lado.fetchLadoTaskRelays).mockResolvedValue([awaiting()]);
		vi.mocked(lado.fetchLadoRelay).mockResolvedValue(detail());
		renderWithClient(
			<LadoTaskDialog projectId="demo" taskId="lado-task-1" initialTab="relays" openRelayId="lado-relay-5" repositories={[]} onOpenChange={() => undefined} />,
		);

		const confirm = await screen.findByTestId("lado-relay-confirm");
		expect(await within(confirm).findByTestId("lado-relay-confirm-instruction")).toBeInTheDocument();
		expect(within(screen.getByTestId("lado-task-dialog")).getByRole("tab", { name: "Relays", hidden: true })).toHaveAttribute("aria-selected", "true");
	});
});
