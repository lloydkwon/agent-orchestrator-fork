import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { LadoApiError } from "../../lib/lado";
import * as retention from "../../lib/lado-chat-retention";
import { useUiStore } from "../../stores/ui-store";
import { LadoChatRetentionSection } from "./LadoChatRetentionSection";

vi.mock("../../lib/lado-chat-retention", async (original) => ({
	...(await original<typeof import("../../lib/lado-chat-retention")>()),
	fetchLadoChatRetention: vi.fn(),
	runLadoChatRetentionAction: vi.fn(),
}));

const GB = 1024 ** 3;

const idle: retention.LadoChatRetention = {
	enabled: false,
	eventDays: 14,
	outputDays: 30,
	minDays: 7,
	maxDays: 365,
	database: { totalBytes: 12 * GB, liveBytes: 4 * GB, freeBytes: 8 * GB, shrinksItself: false },
	compact: { available: true, maxLiveBytes: 6 * GB, freeDiskBytes: 100 * GB, needDiskBytes: 9 * GB, timeoutSeconds: 600 },
};

const job: retention.LadoChatRetentionJob = {
	kind: "clean",
	startedBy: "manual",
	startedAt: "2026-12-01T00:00:00Z",
	stopping: false,
	conversations: 20,
	conversationsDone: 3,
	eventsDeleted: 10,
	eventsCleared: 0,
	outputsCleared: 0,
	freedBytes: GB,
};

const estimate: retention.LadoChatRetentionEstimate = {
	eventRows: 100,
	eventBytes: 5 * GB,
	outputRows: 50,
	outputBytes: GB,
	totalBytes: 6 * GB,
	detailBytes: 2 * GB,
	outcome: "completed",
	startedAt: "2026-12-01T00:00:00Z",
	finishedAt: "2026-12-01T00:01:00Z",
	stale: false,
};

const lastRun: retention.LadoChatRetentionRun = {
	startedBy: "manual",
	outcome: "completed",
	startedAt: "2026-12-01T00:00:00Z",
	finishedAt: "2026-12-01T00:05:00Z",
	eventsDeleted: 1200,
	eventsCleared: 34,
	outputsCleared: 56,
	freedBytes: 6 * GB,
	dbBytesBefore: 12 * GB,
	dbBytesAfter: 12 * GB,
};

const load = vi.mocked(retention.fetchLadoChatRetention);
const act = vi.mocked(retention.runLadoChatRetentionAction);

function show(state: Partial<retention.LadoChatRetention> = {}) {
	load.mockResolvedValue({ ...idle, ...state });
	const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
	return render(
		<QueryClientProvider client={client}>
			<LadoChatRetentionSection />
		</QueryClientProvider>,
	);
}

beforeEach(() => {
	vi.resetAllMocks();
	useUiStore.setState({ foldClearedChat: false });
});

afterEach(cleanup);

describe("the automatic clean", () => {
	it("is turned on only after the confirmation, which names the periods", async () => {
		const user = userEvent.setup();
		act.mockResolvedValue({ ...idle, enabled: true });
		show();
		const toggle = await screen.findByRole("switch", { name: "Automatic cleanup" });
		expect(toggle).not.toBeChecked();

		await user.click(toggle);
		let dialog = await screen.findByRole("dialog");
		expect(dialog).toHaveTextContent("Raw events older than 14 days and activity output older than 30 days are deleted for good.");
		expect(act).not.toHaveBeenCalled();
		await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
		expect(act).not.toHaveBeenCalled();
		expect(toggle).not.toBeChecked();

		await user.click(toggle);
		dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Turn on" }));
		await waitFor(() => expect(act.mock.calls[0]?.[0]).toEqual({ kind: "update", change: { enabled: true, confirm: true } }));
		await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
		expect(screen.getByRole("switch", { name: "Automatic cleanup" })).toBeChecked();
	});

	it("is turned off at once", async () => {
		const user = userEvent.setup();
		act.mockResolvedValue(idle);
		show({ enabled: true });
		await user.click(await screen.findByRole("switch", { name: "Automatic cleanup" }));
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
		expect(act.mock.calls[0]?.[0]).toEqual({ kind: "update", change: { enabled: false } });
	});

	it("keeps the dialog open with the daemon's refusal", async () => {
		const user = userEvent.setup();
		act.mockRejectedValue(new LadoApiError("save", "LADO_CHAT_RETENTION_SAVE_FAILED"));
		show();
		await user.click(await screen.findByRole("switch", { name: "Automatic cleanup" }));
		await user.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Turn on" }));
		expect(await within(screen.getByRole("dialog")).findByRole("alert")).toHaveTextContent("LADO could not read or save its data.");
		await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Cancel" }));
		await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
	});
});

describe("the periods", () => {
	it("save at once while the automatic clean is off", async () => {
		const user = userEvent.setup();
		act.mockResolvedValue({ ...idle, eventDays: 7 });
		show();
		await user.click(await screen.findByRole("button", { name: "Keep raw events" }));
		await user.click(await screen.findByRole("menuitem", { name: "7 days" }));
		await waitFor(() => expect(act.mock.calls[0]?.[0]).toEqual({ kind: "update", change: { eventDays: 7 } }));
		await waitFor(() => expect(screen.getByRole("button", { name: "Keep raw events" })).toHaveTextContent("7 days"));
	});

	it("are shortened only after the confirmation while it is on, and lengthened at once", async () => {
		const user = userEvent.setup();
		act.mockResolvedValue({ ...idle, enabled: true });
		show({ enabled: true });
		await user.click(await screen.findByRole("button", { name: "Keep activity output" }));
		await user.click(await screen.findByRole("menuitem", { name: "14 days" }));
		const dialog = await screen.findByRole("dialog");
		expect(dialog).toHaveTextContent("activity output older than 14 days");
		expect(act).not.toHaveBeenCalled();
		await user.click(within(dialog).getByRole("button", { name: "Shorten" }));
		await waitFor(() => expect(act.mock.calls[0]?.[0]).toEqual({ kind: "update", change: { outputDays: 14, confirm: true } }));
		await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

		await user.click(screen.getByRole("button", { name: "Keep activity output" }));
		await user.click(await screen.findByRole("menuitem", { name: "60 days" }));
		await waitFor(() => expect(act.mock.calls[1]?.[0]).toEqual({ kind: "update", change: { outputDays: 60 } }));
	});

	it("show a value set elsewhere and a refusal under its row", async () => {
		const user = userEvent.setup();
		act.mockRejectedValue(new LadoApiError("range", "LADO_CHAT_RETENTION_INVALID", { minDays: 7, maxDays: 365 }));
		show({ eventDays: 21 });
		const menu = await screen.findByRole("button", { name: "Keep raw events" });
		expect(menu).toHaveTextContent("21 days");
		await user.click(menu);
		await user.click(await screen.findByRole("menuitem", { name: "365 days" }));
		expect(await screen.findByRole("alert")).toHaveTextContent("A period must be 7 to 365 days.");
	});
});

describe("the storage", () => {
	it("shows the size and starts a count without a confirmation", async () => {
		const user = userEvent.setup();
		const counting = { ...job, kind: "count" as const };
		act.mockResolvedValueOnce({ ...idle, job: counting, estimate: { ...estimate, outcome: "running", finishedAt: undefined } });
		show();
		const storage = await screen.findByTestId("lado-chat-retention-storage");
		expect(storage).toHaveTextContent("4 GB of data, 8 GB free inside the file. New data uses the free part again");
		const row = screen.getByTestId("lado-chat-retention-estimate");
		expect(row).toHaveTextContent("Not counted yet.");
		await user.click(within(row).getByRole("button", { name: "Count" }));
		expect(act.mock.calls[0]?.[0]).toEqual({ kind: "count" });
		expect(await within(row).findByText(/Counted 3 of 20 conversations so far\./)).toBeInTheDocument();
		expect(row).toHaveTextContent("6 GB");
		// One job at a time.
		expect(screen.getByRole("button", { name: "Clean up now" })).toBeDisabled();

		act.mockResolvedValueOnce({ ...idle, job: { ...counting, stopping: true }, estimate });
		await user.click(within(row).getByRole("button", { name: "Stop the count" }));
		expect(act.mock.calls[1]?.[0]).toEqual({ kind: "stop" });
		await waitFor(() => expect(within(row).getByRole("button", { name: "Stop the count" })).toBeDisabled());
	});

	it("says what the count found, what a clean keeps, and that it is old or partial", async () => {
		show({ estimate: { ...estimate, outcome: "limited", stale: true } });
		const row = await screen.findByTestId("lado-chat-retention-estimate");
		expect(row).toHaveTextContent("Only part was counted: the count reached 10 minutes at");
		expect(row).toHaveTextContent("Raw events 5 GB, activity output 1 GB.");
		expect(row).toHaveTextContent("Activity details a cleanup keeps: 2 GB.");
		expect(row).toHaveTextContent("Out of date");
	});

	it("cleans only after the confirmation, then shows the progress and stops it", async () => {
		const user = userEvent.setup();
		act.mockResolvedValueOnce({ ...idle, job });
		show();
		const row = await screen.findByTestId("lado-chat-retention-clean");
		await user.click(within(row).getByRole("button", { name: "Clean up now" }));
		const dialog = await screen.findByRole("dialog");
		expect(dialog).toHaveTextContent("Messages, activity summaries, running turns and each chat's last turn stay.");
		expect(act).not.toHaveBeenCalled();
		await user.click(within(dialog).getByRole("button", { name: "Clean up now" }));
		await waitFor(() => expect(act.mock.calls[0]?.[0]).toEqual({ kind: "clean" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
		expect(row).toHaveTextContent("Cleaned 3 of 20 conversations, 1 GB removed.");
		expect(within(row).queryByRole("button", { name: "Clean up now" })).not.toBeInTheDocument();
		expect(screen.getByTestId("lado-chat-retention-last-clean")).toHaveTextContent("Running now");

		act.mockRejectedValueOnce(new LadoApiError("ending", "LADO_CHAT_RETENTION_STOPPING"));
		load.mockResolvedValue({ ...idle, job });
		await user.click(within(row).getByRole("button", { name: "Stop the cleanup" }));
		expect(act.mock.calls[1]?.[0]).toEqual({ kind: "stop" });
		expect(await within(row).findByRole("alert")).toHaveTextContent("The daemon is starting or ending.");
	});

	it("lets the developer's clean and count take over from the automatic one", async () => {
		show({ enabled: true, job: { ...job, startedBy: "auto" } });
		const row = await screen.findByTestId("lado-chat-retention-clean");
		expect(row).toHaveTextContent("Automatic cleanup is running.");
		expect(within(row).getByRole("button", { name: "Stop the cleanup" })).toBeEnabled();
		expect(within(row).getByRole("button", { name: "Clean up now" })).toBeEnabled();
		expect(screen.getByRole("button", { name: "Count" })).toBeEnabled();
	});

	it("shows how the last runs ended", async () => {
		show({
			lastClean: { ...lastRun, startedBy: "auto", outcome: "limited" },
			lastCompact: { ...lastRun, startedBy: "startup", dbBytesAfter: 4 * GB },
		});
		const clean = await screen.findByTestId("lado-chat-retention-last-clean");
		expect(clean).toHaveTextContent("Automatic · Reached the limit of one run; the next one goes on.");
		expect(clean).toHaveTextContent("Raw events 1,234, activity outputs 56, 6 GB removed.");
		expect(screen.getByTestId("lado-chat-retention-last-compact")).toHaveTextContent("At the daemon's start · Finished. 12 GB → 4 GB");
	});

	it("shows why a run was refused or failed", async () => {
		show({
			lastClean: { ...lastRun, outcome: "failed", reason: "disk I/O error" },
			lastCompact: { ...lastRun, startedBy: "startup", outcome: "refused", reason: "disk_low" },
		});
		expect(await screen.findByTestId("lado-chat-retention-last-clean")).toHaveTextContent("Failed: disk I/O error");
		expect(screen.getByTestId("lado-chat-retention-last-compact")).toHaveTextContent("Not run: the disk had too little free space.");
	});

	it("says that a shrink AO's end stopped is asked for again", async () => {
		show({ lastCompact: { ...lastRun, startedBy: "startup", outcome: "stopped" } });
		expect(await screen.findByTestId("lado-chat-retention-last-compact")).toHaveTextContent("Stopped. Ask for it again to shrink the file.");
	});

	it("leaves the hint out once it is asked for again", async () => {
		show({
			lastCompact: { ...lastRun, startedBy: "startup", outcome: "interrupted" },
			compact: { ...idle.compact, requestedAt: "2026-12-01T00:00:00Z" },
		});
		const row = await screen.findByTestId("lado-chat-retention-last-compact");
		expect(row).toHaveTextContent("The daemon ended in the middle.");
		expect(row).not.toHaveTextContent("Ask for it again");
	});
});

describe("making the file smaller", () => {
	it("is asked for only after the confirmation and can be cancelled", async () => {
		const user = userEvent.setup();
		const requested = { ...idle, compact: { ...idle.compact, requestedAt: "2026-12-01T00:00:00Z" } };
		act.mockResolvedValueOnce(requested).mockResolvedValueOnce(idle);
		show();
		const row = await screen.findByTestId("lado-chat-retention-compact");
		await user.click(within(row).getByRole("button", { name: "Shrink at next start" }));
		const dialog = await screen.findByRole("dialog");
		expect(dialog).toHaveTextContent("The daemon rewrites 4 GB of data before it starts, and the app shows as starting until then.");
		expect(dialog).toHaveTextContent("after 10 minutes it stops");
		expect(dialog).toHaveTextContent("An automatic update that restarts the app runs it too.");
		expect(dialog).toHaveTextContent("Closing the app meanwhile stops it, leaves the file as it was and ends AO; ask for it again then.");
		expect(act).not.toHaveBeenCalled();
		await user.click(within(dialog).getByRole("button", { name: "Shrink at next start" }));
		await waitFor(() => expect(act.mock.calls[0]?.[0]).toEqual({ kind: "compact" }));

		await user.click(await within(row).findByRole("button", { name: "Cancel" }));
		expect(act.mock.calls[1]?.[0]).toEqual({ kind: "cancelCompact" });
		expect(await within(row).findByRole("button", { name: "Shrink at next start" })).toBeEnabled();
	});

	it.each([
		["too_large", "The database still holds 4 GB and the limit is 6 GB. Clean up first."],
		["disk_low", "It needs 9 GB of free disk space; 100 GB is free."],
		["disk_unknown", "The free disk space could not be read."],
	] as const)("says why it cannot be asked for: %s", async (reason, text) => {
		show({ compact: { ...idle.compact, available: false, reason } });
		const row = await screen.findByTestId("lado-chat-retention-compact");
		expect(row).toHaveTextContent(text);
		expect(within(row).getByRole("button", { name: "Shrink at next start" })).toBeDisabled();
	});
});

describe("the chat view", () => {
	it("folds the messages before /clear, also when the daemon does not answer", async () => {
		const user = userEvent.setup();
		const view = show();
		load.mockRejectedValue(new LadoApiError("load", "LADO_CHAT_RETENTION_LOAD_FAILED"));
		view.unmount();
		render(
			<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
				<LadoChatRetentionSection />
			</QueryClientProvider>,
		);
		expect(await screen.findByRole("alert")).toHaveTextContent("LADO could not read or save its data.");
		const fold = screen.getByRole("switch", { name: "Fold messages before /clear" });
		expect(fold).not.toBeChecked();
		await user.click(fold);
		expect(useUiStore.getState().foldClearedChat).toBe(true);
	});
});
