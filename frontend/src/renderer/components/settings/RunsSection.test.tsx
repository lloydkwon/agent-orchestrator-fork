import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as lado from "../../lib/lado";
import { RunsSection } from "./RunsSection";

vi.mock("../../lib/lado", async (original) => ({
	...(await original<typeof import("../../lib/lado")>()),
	fetchLadoDispatchSettings: vi.fn(),
	updateLadoDispatchSettings: vi.fn(),
	fetchLadoWatchSettings: vi.fn(),
}));

/** The worker watch card below (issue #42), with nothing saved. */
const watchDefaults = { compactWindow: 200_000, taskCostCents: 100_00, sessionCostCents: 30_00, sessionCompactions: 3, stallMinutes: 120, wakeEnabled: true, awaitMinutes: 10, orchestratorCompactWindow: 200_000 };
const watchSettings: lado.LadoWatchSettings = {
	projectId: "",
	defaults: watchDefaults,
	inherited: watchDefaults,
	effective: watchDefaults,
	values: { compactWindow: null, taskCostCents: null, sessionCostCents: null, sessionCompactions: null, stallMinutes: null, wakeEnabled: null, awaitMinutes: null, orchestratorCompactWindow: null },
};

// What the daemon answers before anyone saved: 2 at once, 8 hours, hold on;
// 2 plan requests at once, and a review skipped for up to 3 paths; the heavy
// runs at once automatic, 2 on this computer.
const defaults: lado.LadoDispatchSettings = {
	maxConcurrent: 2,
	maxRunMinutes: 480,
	holdOnMemoryTight: true,
	maxPlanWorkers: 2,
	planReview: {
		skip: true,
		maxPaths: 3,
		patterns: { db_schema: ["**/migrations*/**", "**/*.sql"], external_api: ["**/openapi*"], auth: ["**/auth/**"], data_deletion: [] },
	},
	maxWorkers: 6,
	holdOnDiskLow: true,
	minFreeDiskGb: 10,
	restoreOnStart: true,
	maxHeavyRuns: -1,
	autoMaxHeavyRuns: 2,
};

/** What a save sends: every value, the plan worker ones too, but not what the daemon works out. */
function sent(change: Partial<lado.LadoDispatchSettings>): lado.LadoDispatchSettingsInput {
	const { autoMaxHeavyRuns: _auto, ...values } = defaults;
	return { ...values, ...change };
}

function renderSection() {
	const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
	return render(
		<QueryClientProvider client={client}>
			<RunsSection />
		</QueryClientProvider>,
	);
}

const concurrent = () => screen.getByRole("button", { name: "Concurrent tasks" });
const runTime = () => screen.getByRole("button", { name: "Maximum run time" });
const memory = () => screen.getByRole("switch", { name: "Wait while memory is tight" });
const rowOf = (control: HTMLElement) => control.closest<HTMLElement>(".settings-row-bar")!;

async function choose(trigger: HTMLElement, option: string) {
	const user = userEvent.setup();
	await user.click(trigger);
	await user.click(await screen.findByRole("menuitem", { name: option }));
}

// LADO fork: Settings → Runs (docs/LJY-PRD/TDD.md §5.3).
describe("RunsSection", () => {
	beforeEach(() => {
		vi.resetAllMocks();
		vi.mocked(lado.fetchLadoDispatchSettings).mockResolvedValue(defaults);
		vi.mocked(lado.fetchLadoWatchSettings).mockResolvedValue(watchSettings);
		vi.mocked(lado.updateLadoDispatchSettings).mockImplementation(async (input) => ({
			...input,
			maxPlanWorkers: input.maxPlanWorkers ?? defaults.maxPlanWorkers,
			planReview: input.planReview ?? defaults.planReview,
			maxWorkers: input.maxWorkers ?? defaults.maxWorkers,
			holdOnDiskLow: input.holdOnDiskLow ?? defaults.holdOnDiskLow,
			minFreeDiskGb: input.minFreeDiskGb ?? defaults.minFreeDiskGb,
			restoreOnStart: input.restoreOnStart ?? defaults.restoreOnStart,
			maxHeavyRuns: input.maxHeavyRuns ?? defaults.maxHeavyRuns,
			autoMaxHeavyRuns: defaults.autoMaxHeavyRuns,
			updatedAt: "2026-10-23T10:00:00Z",
		}));
	});

	afterEach(cleanup);

	it("shows the saved settings, the daemon's defaults before any save", async () => {
		renderSection();

		expect(await screen.findByRole("button", { name: "Concurrent tasks" })).toHaveTextContent("2");
		expect(runTime()).toHaveTextContent("8 hours");
		expect(memory()).toBeChecked();
		expect(screen.getByText("These apply only to approved tasks in projects with LADO mode on.")).toBeInTheDocument();
		expect(screen.getByText("Queued tasks wait to start while the computer is low on memory.")).toBeInTheDocument();
	});

	it("offers 1 to 8 runs at once and the run times from off to 24 hours", async () => {
		const user = userEvent.setup();
		renderSection();

		await user.click(await screen.findByRole("button", { name: "Concurrent tasks" }));
		expect((await screen.findAllByRole("menuitem")).map((item) => item.textContent)).toEqual(["1", "2", "3", "4", "5", "6", "7", "8"]);
		await user.keyboard("{Escape}");

		await user.click(runTime());
		expect((await screen.findAllByRole("menuitem")).map((item) => item.textContent)).toEqual([
			"Off",
			"1 hour",
			"2 hours",
			"4 hours",
			"8 hours",
			"12 hours",
			"24 hours",
		]);
	});

	it("saves all the settings together whenever one of them changes", async () => {
		const user = userEvent.setup();
		renderSection();

		await choose(await screen.findByRole("button", { name: "Concurrent tasks" }), "4");
		await waitFor(() => expect(concurrent()).toHaveTextContent("4"));
		expect(lado.updateLadoDispatchSettings).toHaveBeenLastCalledWith(sent({ maxConcurrent: 4 }));

		await waitFor(() => expect(runTime()).toBeEnabled());
		await choose(runTime(), "Off");
		await waitFor(() => expect(runTime()).toHaveTextContent("Off"));
		expect(lado.updateLadoDispatchSettings).toHaveBeenLastCalledWith(sent({ maxConcurrent: 4, maxRunMinutes: 0 }));

		await waitFor(() => expect(memory()).toBeEnabled());
		await user.click(memory());
		await waitFor(() => expect(memory()).not.toBeChecked());
		expect(lado.updateLadoDispatchSettings).toHaveBeenLastCalledWith(sent({ maxConcurrent: 4, maxRunMinutes: 0, holdOnMemoryTight: false }));

		await waitFor(() => expect(runTime()).toBeEnabled());
		await choose(runTime(), "24 hours");
		await waitFor(() =>
			expect(lado.updateLadoDispatchSettings).toHaveBeenLastCalledWith(sent({ maxConcurrent: 4, maxRunMinutes: 1440, holdOnMemoryTight: false })),
		);
		expect(lado.updateLadoDispatchSettings).toHaveBeenCalledTimes(4);
	});

	it("saves the worker cap and the disk wait with the other settings", async () => {
		const user = userEvent.setup();
		renderSection();
		const workers = await screen.findByRole("button", { name: "Concurrent workers" });
		expect(workers).toHaveTextContent("6");
		expect(screen.getByText(/Part, merge and integration workers count/)).toBeInTheDocument();
		await choose(workers, "9");
		await waitFor(() => expect(lado.updateLadoDispatchSettings).toHaveBeenLastCalledWith(sent({ maxWorkers: 9 })));

		const disk = () => screen.getByRole("button", { name: "Free disk space" });
		await waitFor(() => expect(disk()).toBeEnabled());
		expect(disk()).toHaveTextContent("10 GB");
		await choose(disk(), "20 GB");
		await waitFor(() => expect(lado.updateLadoDispatchSettings).toHaveBeenLastCalledWith(sent({ maxWorkers: 9, minFreeDiskGb: 20 })));

		const wait = () => screen.getByRole("switch", { name: "Wait while the disk is low" });
		await waitFor(() => expect(wait()).toBeEnabled());
		await user.click(wait());
		await waitFor(() => expect(lado.updateLadoDispatchSettings).toHaveBeenLastCalledWith(sent({ maxWorkers: 9, minFreeDiskGb: 20, holdOnDiskLow: false })));
		// Without the wait the threshold does not count.
		await waitFor(() => expect(disk()).toBeDisabled());
	});

	it("saves the heavy runs at once as automatic, off or a number with the other settings", async () => {
		const user = userEvent.setup();
		renderSection();
		const heavy = () => screen.getByRole("button", { name: "Heavy runs at once" });
		await waitFor(() => expect(heavy()).toHaveTextContent("Automatic (2)"));
		expect(screen.getByText(/the rest wait their turn/)).toBeInTheDocument();

		await user.click(heavy());
		expect((await screen.findAllByRole("menuitem")).map((item) => item.textContent)).toEqual([
			"Automatic (2)",
			"Off",
			...["1", "2", "3", "4", "5", "6", "7", "8"],
		]);
		await user.click(screen.getByRole("menuitem", { name: "3" }));
		await waitFor(() => expect(lado.updateLadoDispatchSettings).toHaveBeenLastCalledWith(sent({ maxHeavyRuns: 3 })));
		await waitFor(() => expect(heavy()).toHaveTextContent("3"));

		await waitFor(() => expect(heavy()).toBeEnabled());
		await choose(heavy(), "Off");
		await waitFor(() => expect(lado.updateLadoDispatchSettings).toHaveBeenLastCalledWith(sent({ maxHeavyRuns: 0 })));
		await waitFor(() => expect(heavy()).toHaveTextContent("Off"));

		await waitFor(() => expect(heavy()).toBeEnabled());
		await choose(heavy(), "Automatic (2)");
		await waitFor(() => expect(lado.updateLadoDispatchSettings).toHaveBeenLastCalledWith(sent({ maxHeavyRuns: -1 })));
		await waitFor(() => expect(heavy()).toHaveTextContent("Automatic (2)"));
	});

	it("restores sessions after a restart until the switch is turned off", async () => {
		const user = userEvent.setup();
		renderSection();

		const restore = () => screen.getByRole("switch", { name: "Restore sessions after a restart" });
		await waitFor(() => expect(restore()).toBeChecked());
		expect(screen.getByText(/start again in their own conversations/)).toBeInTheDocument();

		await user.click(restore());
		await waitFor(() => expect(lado.updateLadoDispatchSettings).toHaveBeenLastCalledWith(sent({ restoreOnStart: false })));
		await waitFor(() => expect(restore()).not.toBeChecked());
	});

	it("does not save a value that is already set", async () => {
		renderSection();

		await choose(await screen.findByRole("button", { name: "Concurrent tasks" }), "2");
		await choose(runTime(), "8 hours");
		expect(lado.updateLadoDispatchSettings).not.toHaveBeenCalled();
	});

	it("shows the daemon's refusal under the row that changed and keeps the saved value", async () => {
		vi.mocked(lado.updateLadoDispatchSettings).mockRejectedValue(
			new lado.LadoApiError("maxRunMinutes must be one of the offered values", "LADO_DISPATCH_SETTINGS_INVALID", { min: 1, max: 8 }),
		);
		renderSection();

		await choose(await screen.findByRole("button", { name: "Maximum run time" }), "12 hours");
		const alert = await screen.findByRole("alert");
		expect(alert).toHaveTextContent("Choose 1 to 8 concurrent runs and a maximum run time from the list.");
		expect(rowOf(runTime())).toContainElement(alert);
		expect(runTime()).toHaveTextContent("8 hours");
		expect(runTime()).toBeEnabled();

		// A switch row keeps its own line and adds the refusal under it.
		vi.mocked(lado.updateLadoDispatchSettings).mockRejectedValue(new lado.LadoApiError("internal", "LADO_DISPATCH_SETTINGS_UPDATE_FAILED"));
		await userEvent.setup().click(memory());
		await waitFor(() => expect(rowOf(memory())).toContainElement(screen.getByRole("alert")));
		expect(screen.getAllByRole("alert")).toHaveLength(1);
		expect(rowOf(memory())).toHaveTextContent("Queued tasks wait to start while the computer is low on memory.");
		expect(memory()).toBeChecked();
	});

	it("turns the controls off while a change saves", async () => {
		let finish: (settings: lado.LadoDispatchSettings) => void = () => undefined;
		vi.mocked(lado.updateLadoDispatchSettings).mockImplementation(
			() => new Promise<lado.LadoDispatchSettings>((resolve) => { finish = resolve; }),
		);
		const user = userEvent.setup();
		renderSection();

		await user.click(await screen.findByRole("switch", { name: "Wait while memory is tight" }));
		// The change shows at once, and nothing else can change until it is saved.
		await waitFor(() => expect(memory()).toBeDisabled());
		expect(memory()).not.toBeChecked();
		expect(concurrent()).toBeDisabled();
		expect(runTime()).toBeDisabled();

		finish({ ...defaults, holdOnMemoryTight: false });
		await waitFor(() => expect(memory()).toBeEnabled());
		expect(memory()).not.toBeChecked();
		expect(concurrent()).toBeEnabled();
		expect(runTime()).toBeEnabled();
		expect(screen.queryByRole("alert")).not.toBeInTheDocument();
	});

	it("saves the plan workers' cap and when a small plan skips its review with the rest", async () => {
		const user = userEvent.setup();
		renderSection();

		const card = await screen.findByTestId("lado-plan-worker-settings");
		expect(card).toHaveTextContent("Plan workers");
		expect(card).toHaveTextContent("A request's designer and critic count as one, apart from runs.");
		const planWorkers = () => within(card).getByRole("button", { name: "Concurrent plan requests" });
		const skip = () => within(card).getByRole("switch", { name: "Skip the review of small plans" });
		const maxPaths = () => within(card).getByRole("button", { name: "Affected paths of a small plan" });
		expect(planWorkers()).toHaveTextContent("2");
		expect(skip()).toBeChecked();
		expect(maxPaths()).toHaveTextContent("Up to 3");

		await choose(planWorkers(), "3");
		await waitFor(() => expect(lado.updateLadoDispatchSettings).toHaveBeenLastCalledWith(sent({ maxPlanWorkers: 3 })));

		await waitFor(() => expect(maxPaths()).toBeEnabled());
		await choose(maxPaths(), "Up to 5");
		await waitFor(() =>
			expect(lado.updateLadoDispatchSettings).toHaveBeenLastCalledWith(
				sent({ maxPlanWorkers: 3, planReview: { ...defaults.planReview, maxPaths: 5 } }),
			),
		);

		// Without the skip every draft is reviewed, so its size and paths do not count.
		await waitFor(() => expect(skip()).toBeEnabled());
		await user.click(skip());
		await waitFor(() =>
			expect(lado.updateLadoDispatchSettings).toHaveBeenLastCalledWith(
				sent({ maxPlanWorkers: 3, planReview: { ...defaults.planReview, maxPaths: 5, skip: false } }),
			),
		);
		await waitFor(() => expect(skip()).not.toBeChecked());
		expect(maxPaths()).toBeDisabled();
		expect(within(card).getByRole("button", { name: "Changes by path" })).toBeDisabled();
	});

	it("edits the patterns of each change kind and names a line LADO would refuse", async () => {
		const user = userEvent.setup();
		renderSection();

		await user.click(await screen.findByRole("button", { name: "Changes by path" }));
		const dialog = await screen.findByTestId("lado-review-patterns");
		const field = (kind: string) => within(dialog).getByTestId(`lado-review-patterns-${kind}`);
		expect(field("db_schema")).toHaveValue("**/migrations*/**\n**/*.sql");
		expect(field("data_deletion")).toHaveValue("");
		const save = within(dialog).getByRole("button", { name: "Save" });
		expect(save).toBeDisabled();

		await user.type(field("data_deletion"), "../outside");
		expect(within(dialog).getByText("Data deletion, line 1: LADO cannot use this pattern.")).toBeInTheDocument();
		expect(save).toBeDisabled();

		await user.clear(field("data_deletion"));
		await user.type(field("data_deletion"), "**/purge/**");
		await user.click(save);
		// The dialog leaves the heavy runs out, and the daemon keeps the stored value.
		await waitFor(() =>
			expect(lado.updateLadoDispatchSettings).toHaveBeenLastCalledWith(
				sent({
					planReview: { ...defaults.planReview, patterns: { ...defaults.planReview.patterns, data_deletion: ["**/purge/**"] } },
					maxHeavyRuns: undefined,
				}),
			),
		);
		await waitFor(() => expect(screen.queryByTestId("lado-review-patterns")).not.toBeInTheDocument());
	});

	it("explains settings it could not load", async () => {
		vi.mocked(lado.fetchLadoDispatchSettings).mockRejectedValue(new lado.LadoApiError("internal", "LADO_DISPATCH_SETTINGS_LOAD_FAILED"));
		renderSection();

		expect(await screen.findByRole("alert")).toHaveTextContent("LADO could not read or save its data.");
		expect(screen.queryByRole("switch")).not.toBeInTheDocument();
		expect(within(document.body).queryByRole("button", { name: "Concurrent tasks" })).not.toBeInTheDocument();
	});
});
