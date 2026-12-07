import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { aoBridge } from "../../lib/bridge";
import * as lado from "../../lib/lado";
import { LadoProjectKnowledgeCard } from "./LadoProjectKnowledgeCard";

vi.mock("../../lib/lado", async (original) => ({
	...(await original<typeof import("../../lib/lado")>()),
	fetchLadoKnowledge: vi.fn(),
	importLadoKnowledge: vi.fn(),
	claimLadoKnowledge: vi.fn(),
	restoreLadoKnowledgeArchive: vi.fn(),
	updateLadoKnowledgeGarden: vi.fn(),
	requestLadoKnowledgeGardenRun: vi.fn(),
	fetchLadoProjectSettings: vi.fn(),
}));

const dir = "/home/u/.ao/data/lado/knowledge/demo";

const note = (slug: string, state: lado.LadoKnowledgeNoteState, extra: Partial<lado.LadoKnowledgeNote> = {}): lado.LadoKnowledgeNote => ({
	slug,
	title: `Title of ${slug}`,
	kind: "pitfall",
	revision: 2,
	updatedAt: "2026-11-01T00:00:00Z",
	author: "ao-1",
	state,
	...extra,
});

const gardenSettings: lado.LadoKnowledgeGardenSettings = {
	enabled: true,
	noteRatio: 80,
	staleCount: 30,
	indexOverflow: true,
	maxChanges: 50,
	minIntervalHours: 24,
};

const counts = (extra: Partial<lado.LadoKnowledgeGardenCounts> = {}): lado.LadoKnowledgeGardenCounts => ({
	archive: 0,
	confirm: 0,
	merge: 0,
	restore: 0,
	update: 0,
	...extra,
});

const run = (id: string, extra: Partial<lado.LadoKnowledgeGardenRun> = {}): lado.LadoKnowledgeGardenRun => ({
	id,
	trigger: "index_overflow",
	state: "done",
	requestedAt: "2026-11-30T01:00:00Z",
	startedAt: "2026-11-30T01:01:00Z",
	endedAt: "2026-11-30T01:20:00Z",
	attempts: 1,
	maxChanges: 50,
	hasReport: true,
	counts: counts(),
	...extra,
});

const knowledge: lado.LadoKnowledge = {
	projectId: "demo",
	dir,
	foreign: false,
	notes: [note("a-fresh", "fresh", { kind: "map" }), note("b-stale", "stale"), note("c-plain", "unchecked", { kind: "custom" })],
	truncated: false,
	importable: [
		{ projectId: "old-demo", notes: 3, registered: false, ownerPath: "/home/u/old/demo" },
		{ projectId: "other", notes: 1, registered: true },
	],
	archived: [],
	garden: { settings: gardenSettings, runs: [] },
};

function renderCard() {
	const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
	return render(
		<QueryClientProvider client={client}>
			<LadoProjectKnowledgeCard projectId="demo" />
		</QueryClientProvider>,
	);
}

afterEach(() => {
	cleanup();
	vi.clearAllMocks();
	vi.restoreAllMocks();
});

const ladoSettings = (ladoMode: boolean) => ({ ladoMode }) as unknown as lado.LadoProjectSettings;

beforeEach(() => {
	vi.mocked(lado.fetchLadoKnowledge).mockResolvedValue(knowledge);
	vi.mocked(lado.fetchLadoProjectSettings).mockResolvedValue(ladoSettings(true));
});

describe("LadoProjectKnowledgeCard", () => {
	it("shows the folder, the counts and the notes with the ones to check first", async () => {
		const user = userEvent.setup();
		const writeText = vi.spyOn(aoBridge.clipboard, "writeText").mockResolvedValue(undefined);
		renderCard();
		expect(await screen.findByTestId("lado-knowledge-dir")).toHaveTextContent(dir);
		expect(lado.fetchLadoKnowledge).toHaveBeenCalledWith("demo");
		expect(screen.getByTestId("lado-knowledge-counts")).toHaveTextContent("3 notes · 1 to check");

		const rows = screen.getAllByTestId("lado-knowledge-note");
		expect(rows.map((row) => row.getAttribute("data-state"))).toEqual(["stale", "fresh", "unchecked"]);
		expect(rows[0]).toHaveTextContent("Title of b-stale");
		expect(rows[0]).toHaveTextContent("b-stale · Pitfall · rev 2");
		expect(rows[0]).toHaveTextContent("Check first");
		expect(rows[1]).toHaveTextContent("Code map");
		expect(rows[1]).toHaveTextContent("Current");
		expect(rows[2]).toHaveTextContent("custom");
		expect(rows[2]).toHaveTextContent("No sources");

		await user.click(screen.getByRole("button", { name: "Copy the folder path" }));
		expect(writeText).toHaveBeenCalledWith(dir);
		expect(await screen.findByText("Copied")).toBeInTheDocument();
	});

	it("lists ten notes until asked for all", async () => {
		const user = userEvent.setup();
		const notes = Array.from({ length: 12 }, (_, index) => note(`n-${String(index).padStart(2, "0")}`, "fresh"));
		vi.mocked(lado.fetchLadoKnowledge).mockResolvedValue({ ...knowledge, notes });
		renderCard();
		await screen.findByTestId("lado-knowledge-dir");
		expect(screen.getAllByTestId("lado-knowledge-note")).toHaveLength(10);
		expect(screen.getByText("2 more notes")).toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Show all" }));
		expect(screen.getAllByTestId("lado-knowledge-note")).toHaveLength(12);
	});

	it("shows the empty state and turns the folder import off without other folders", async () => {
		vi.mocked(lado.fetchLadoKnowledge).mockResolvedValue({ ...knowledge, notes: [], importable: [], truncated: true });
		renderCard();
		expect(await screen.findByText("No notes yet")).toBeInTheDocument();
		expect(screen.getByTestId("lado-knowledge-counts")).toHaveTextContent("0 notes");
		expect(screen.getByTestId("lado-knowledge-counts")).not.toHaveTextContent("to check");
		expect(screen.getByText("The list is long, so sessions get only part of it.")).toBeInTheDocument();
		expect(screen.queryAllByTestId("lado-knowledge-note")).toHaveLength(0);
		expect(screen.getByText("There is no other knowledge folder.")).toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Import from another knowledge folder" })).toBeDisabled();
		expect(screen.getByRole("button", { name: "Import Claude Code memory" })).toBeEnabled();
	});

	it("shows why the knowledge could not be read", async () => {
		vi.mocked(lado.fetchLadoKnowledge).mockRejectedValue(new lado.LadoApiError("no project", "LADO_KNOWLEDGE_PROJECT_NOT_FOUND"));
		renderCard();
		expect(await screen.findByRole("alert")).toHaveTextContent("This project no longer exists.");
		expect(screen.queryByTestId("lado-knowledge-dir")).not.toBeInTheDocument();
		expect(screen.queryByTestId("lado-knowledge-import")).not.toBeInTheDocument();
	});

	it("warns about another repository's folder and continues it here after a confirmation", async () => {
		const user = userEvent.setup();
		const foreign: lado.LadoKnowledge = {
			...knowledge,
			foreign: true,
			notes: [],
			owner: { projectId: "demo", path: "/home/u/elsewhere/demo", claimedAt: "2026-10-01T00:00:00Z" },
		};
		vi.mocked(lado.fetchLadoKnowledge).mockResolvedValue(foreign);
		vi.mocked(lado.claimLadoKnowledge).mockResolvedValue(knowledge);
		renderCard();
		const warning = await screen.findByTestId("lado-knowledge-foreign");
		expect(warning).toHaveTextContent("Knowledge from another repository");
		expect(warning).toHaveTextContent("/home/u/elsewhere/demo");
		expect(screen.queryByTestId("lado-knowledge-counts")).not.toBeInTheDocument();
		expect(screen.queryByTestId("lado-knowledge-import")).not.toBeInTheDocument();

		await user.click(within(warning).getByRole("button", { name: "Continue here" }));
		const dialog = await screen.findByRole("dialog");
		expect(dialog).toHaveTextContent("/home/u/elsewhere/demo");
		expect(lado.claimLadoKnowledge).not.toHaveBeenCalled();
		await user.click(within(dialog).getByRole("button", { name: "Continue" }));
		await waitFor(() => expect(lado.claimLadoKnowledge).toHaveBeenCalledWith("demo"));
		await waitFor(() => expect(screen.queryByTestId("lado-knowledge-foreign")).not.toBeInTheDocument());
		expect(screen.getAllByTestId("lado-knowledge-note")).toHaveLength(3);
		expect(screen.getByTestId("lado-knowledge-import")).toBeInTheDocument();
	});

	it("imports Claude Code memory from this project's folder or a given path and shows the result", async () => {
		const user = userEvent.setup();
		vi.mocked(lado.importLadoKnowledge)
			.mockResolvedValueOnce({
				imported: ["setup", "pitfalls"],
				skipped: [
					{ name: "a-note", reason: "exists" },
					{ name: "key", reason: "secret" },
				],
			})
			.mockResolvedValueOnce({ imported: [], skipped: [{ name: "-home-u-old", reason: "claude_memory_not_found" }] });
		renderCard();
		await screen.findByTestId("lado-knowledge-dir");

		await user.click(screen.getByRole("button", { name: "Import Claude Code memory" }));
		const dialog = await screen.findByTestId("lado-knowledge-import-dialog");
		const field = within(dialog).getByRole("textbox", { name: "Project folder (optional)" });
		expect(field).toHaveFocus();
		await user.click(within(dialog).getByRole("button", { name: "Import" }));
		await waitFor(() => expect(lado.importLadoKnowledge).toHaveBeenCalledWith("demo", { source: "claude_memory", path: "" }));
		const result = await screen.findByTestId("lado-knowledge-import-result");
		expect(screen.queryByTestId("lado-knowledge-import-dialog")).not.toBeInTheDocument();
		expect(result).toHaveTextContent("Imported 2 notes: setup, pitfalls");
		expect(result).toHaveTextContent("Skipped 2:");
		const skips = within(result).getAllByTestId("lado-knowledge-skip");
		expect(skips[0]).toHaveTextContent("a-note — a note with this name exists");
		expect(skips[1]).toHaveTextContent("key — looks like it holds a secret");

		await user.click(screen.getByRole("button", { name: "Import Claude Code memory" }));
		expect(screen.queryByTestId("lado-knowledge-import-result")).not.toBeInTheDocument();
		const again = await screen.findByTestId("lado-knowledge-import-dialog");
		await user.type(within(again).getByRole("textbox", { name: "Project folder (optional)" }), "/home/u/old");
		await user.click(within(again).getByRole("button", { name: "Import" }));
		await waitFor(() => expect(lado.importLadoKnowledge).toHaveBeenLastCalledWith("demo", { source: "claude_memory", path: "/home/u/old" }));
		const second = await screen.findByTestId("lado-knowledge-import-result");
		expect(second).toHaveTextContent("No notes were imported.");
		expect(second).toHaveTextContent("-home-u-old — Claude Code has no memory for this folder");
	});

	it("imports from a folder that is not registered and keeps the dialog open on an error", async () => {
		const user = userEvent.setup();
		vi.mocked(lado.importLadoKnowledge)
			.mockRejectedValueOnce(new lado.LadoApiError("gone", "LADO_KNOWLEDGE_IMPORT_NOT_FOUND"))
			.mockResolvedValueOnce({ imported: ["one"], skipped: [] });
		renderCard();
		await screen.findByTestId("lado-knowledge-dir");

		await user.click(screen.getByRole("button", { name: "Import from another knowledge folder" }));
		const dialog = await screen.findByTestId("lado-knowledge-import-dialog");
		expect(within(dialog).getByTestId("lado-knowledge-import-owner")).toHaveTextContent("/home/u/old/demo");
		await user.click(within(dialog).getByRole("button", { name: "Import" }));
		await waitFor(() => expect(lado.importLadoKnowledge).toHaveBeenCalledWith("demo", { source: "project", fromProjectId: "old-demo" }));
		expect(await within(dialog).findByRole("alert")).toHaveTextContent("That knowledge folder no longer exists.");

		await user.click(within(dialog).getByRole("button", { name: "Knowledge folder" }));
		expect(screen.getByText("Not registered")).toBeInTheDocument();
		expect(screen.getByText("Registered projects")).toBeInTheDocument();
		await user.click(screen.getByRole("menuitem", { name: "other · 1 note" }));
		expect(within(dialog).queryByRole("alert")).not.toBeInTheDocument();
		expect(within(dialog).queryByTestId("lado-knowledge-import-owner")).not.toBeInTheDocument();
		await user.click(within(dialog).getByRole("button", { name: "Import" }));
		await waitFor(() => expect(lado.importLadoKnowledge).toHaveBeenLastCalledWith("demo", { source: "project", fromProjectId: "other" }));
		expect(await screen.findByTestId("lado-knowledge-import-result")).toHaveTextContent("Imported 1 note: one");
		expect(screen.queryByTestId("lado-knowledge-skip")).not.toBeInTheDocument();
	});

	it("keeps archived notes collapsed and restores one after a confirmation", async () => {
		const user = userEvent.setup();
		vi.mocked(lado.fetchLadoKnowledge).mockResolvedValue({
			...knowledge,
			archived: [
				{
					slug: "old-map",
					title: "Old map",
					kind: "map",
					revision: 3,
					archivedAt: "2026-11-20T00:00:00Z",
					archivedBy: "ao-7",
					reason: "Merged into the area note.",
					supersededBy: "area-map",
				},
				{ slug: "gone", revision: 1, archivedAt: "2026-11-28T00:00:00Z", archivedBy: "ao-8", reason: "The sources are gone." },
			],
		});
		vi.mocked(lado.restoreLadoKnowledgeArchive)
			.mockRejectedValueOnce(new lado.LadoApiError("exists", "LADO_KNOWLEDGE_EXISTS"))
			.mockResolvedValueOnce(note("old-map", "fresh", { revision: 4 }));
		renderCard();
		const toggle = await screen.findByRole("button", { name: /Archived notes/ });
		expect(toggle).toHaveTextContent("2");
		expect(toggle).toHaveAttribute("aria-expanded", "false");
		expect(screen.queryAllByTestId("lado-knowledge-archived-note")).toHaveLength(0);

		await user.click(toggle);
		const rows = screen.getAllByTestId("lado-knowledge-archived-note");
		// Latest archived first.
		expect(rows[0]).toHaveTextContent("gone · rev 1");
		expect(rows[0]).toHaveTextContent("The sources are gone.");
		expect(rows[0]).not.toHaveTextContent("Replaced by");
		expect(rows[1]).toHaveTextContent("Old map");
		expect(rows[1]).toHaveTextContent("old-map · rev 3 · archived");
		expect(rows[1]).toHaveTextContent("Replaced by area-map");
		expect(rows[1]).toHaveTextContent("Merged into the area note.");

		await user.click(within(rows[1]).getByRole("button", { name: "Restore old-map" }));
		const dialog = await screen.findByRole("dialog");
		expect(dialog).toHaveTextContent("old-map goes back among the notes sessions read, as rev 4.");
		expect(lado.restoreLadoKnowledgeArchive).not.toHaveBeenCalled();
		await user.click(within(dialog).getByRole("button", { name: "Restore" }));
		await waitFor(() => expect(lado.restoreLadoKnowledgeArchive).toHaveBeenCalledWith("demo", "old-map", 3));
		expect(await within(dialog).findByRole("alert")).toHaveTextContent("A note with this name exists");

		const reads = vi.mocked(lado.fetchLadoKnowledge).mock.calls.length;
		await user.click(within(dialog).getByRole("button", { name: "Restore" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
		expect(lado.restoreLadoKnowledgeArchive).toHaveBeenCalledTimes(2);
		// The folder is read again for the restored note.
		await waitFor(() => expect(vi.mocked(lado.fetchLadoKnowledge).mock.calls.length).toBeGreaterThan(reads));
	});

	it("shows no archive group without archived notes", async () => {
		renderCard();
		await screen.findByTestId("lado-knowledge-dir");
		expect(screen.queryByTestId("lado-knowledge-archive")).not.toBeInTheDocument();
		expect(screen.getByTestId("lado-knowledge-garden")).toHaveTextContent("Not run yet");
	});

	it("saves the tidying settings in one request", async () => {
		const user = userEvent.setup();
		vi.mocked(lado.updateLadoKnowledgeGarden)
			.mockRejectedValueOnce(new lado.LadoApiError("maxChanges is 10 to 200", "LADO_KNOWLEDGE_INVALID_GARDEN"))
			.mockImplementation(async (_projectId, settings) => settings);
		renderCard();
		const garden = await screen.findByTestId("lado-knowledge-garden");
		const save = within(garden).getByTestId("lado-knowledge-garden-save");
		expect(save).toBeDisabled();

		await user.click(within(garden).getByRole("switch", { name: "Index too long" }));
		await user.click(within(garden).getByRole("button", { name: "Changes per run" }));
		await user.click(screen.getByRole("menuitem", { name: "Up to 100 notes" }));
		await user.click(within(garden).getByRole("button", { name: "Note count" }));
		await user.click(screen.getByRole("menuitem", { name: "90% (450 notes)" }));
		expect(within(garden).getByText("Unsaved changes")).toBeInTheDocument();
		await user.click(save);
		const sent = { ...gardenSettings, indexOverflow: false, maxChanges: 100, noteRatio: 90 };
		await waitFor(() => expect(lado.updateLadoKnowledgeGarden).toHaveBeenCalledWith("demo", sent));
		expect(await within(garden).findByRole("alert")).toHaveTextContent("maxChanges is 10 to 200");

		await user.click(save);
		await waitFor(() => expect(lado.updateLadoKnowledgeGarden).toHaveBeenCalledTimes(2));
		await waitFor(() => expect(within(garden).queryByRole("alert")).not.toBeInTheDocument());
		expect(lado.updateLadoKnowledgeGarden).toHaveBeenLastCalledWith("demo", sent);
	});

	it("turns the thresholds off with the switch and keeps the change cap", async () => {
		const user = userEvent.setup();
		renderCard();
		const garden = await screen.findByTestId("lado-knowledge-garden");
		await user.click(within(garden).getByRole("switch", { name: "Tidy automatically" }));
		expect(within(garden).getByRole("button", { name: "Note count" })).toBeDisabled();
		expect(within(garden).getByRole("switch", { name: "Index too long" })).toBeDisabled();
		expect(within(garden).getByRole("button", { name: "Changes per run" })).toBeEnabled();
	});

	it("shows the active run, the last run and the last report", async () => {
		vi.mocked(lado.fetchLadoKnowledge).mockResolvedValue({
			...knowledge,
			garden: {
				settings: gardenSettings,
				active: run("r3", {
					state: "requested",
					trigger: "manual",
					startedAt: undefined,
					endedAt: undefined,
					hasReport: false,
					waitingReason: "gardener_busy",
				}),
				runs: [
					run("r2", { counts: counts({ archive: 2, merge: 1, update: 3, confirm: 4 }) }),
					run("r1", { state: "nothing_to_do" }),
				],
				lastReport: {
					runId: "r2",
					state: "done",
					at: "2026-11-30T01:20:00Z",
					summary: "Merged the part maps into area notes.",
					notes: [
						{ note: "part-a-map", action: "merge", into: "area-map", reason: "Same area as area-map." },
						{ note: "old-pitfall", action: "archive" },
						{ note: "setup", action: "confirm", reason: "Still matches the code." },
					],
				},
			},
		});
		renderCard();
		const active = await screen.findByTestId("lado-knowledge-garden-active");
		expect(active).toHaveTextContent("Current run");
		expect(active).toHaveTextContent("Tidy now · Waiting to start");
		expect(active).toHaveTextContent("Waiting while another project is being tidied");
		expect(within(active).queryByTestId("lado-knowledge-garden-counts")).not.toBeInTheDocument();
		// One run at a time.
		expect(screen.getByTestId("lado-knowledge-garden-run")).toBeDisabled();

		const last = screen.getByTestId("lado-knowledge-garden-last");
		expect(last).toHaveAttribute("data-state", "done");
		expect(last).toHaveTextContent("Index too long · Done");
		expect(last).toHaveTextContent("2 archived · 1 merged · 3 updated · 4 confirmed");
		expect(last).not.toHaveTextContent("restored");

		const report = screen.getByTestId("lado-knowledge-garden-report");
		expect(report).toHaveTextContent("Merged the part maps into area notes.");
		const notes = within(report).getAllByTestId("lado-knowledge-garden-report-note");
		expect(notes[0]).toHaveTextContent("part-a-map · Merged → area-map — Same area as area-map.");
		expect(notes[1]).toHaveTextContent("old-pitfall · Archived — no reason given");
		expect(notes[2]).toHaveTextContent("setup · Confirmed — Still matches the code.");
	});

	it("shows why the last run failed", async () => {
		vi.mocked(lado.fetchLadoKnowledge).mockResolvedValue({
			...knowledge,
			garden: {
				settings: gardenSettings,
				runs: [run("r1", { state: "failed", failureCode: "timed_out", hasReport: false, counts: counts({ restore: 1 }) })],
			},
		});
		renderCard();
		const last = await screen.findByTestId("lado-knowledge-garden-last");
		expect(last).toHaveTextContent("Failed — ran over 60 minutes");
		expect(last).toHaveTextContent("0 archived · 0 merged · 0 updated · 0 confirmed · 1 restored");
		expect(screen.queryByTestId("lado-knowledge-garden-report")).not.toBeInTheDocument();
	});

	it("does not offer to tidy a project out of LADO mode, and names a run that ended for it", async () => {
		vi.mocked(lado.fetchLadoProjectSettings).mockResolvedValue(ladoSettings(false));
		vi.mocked(lado.fetchLadoKnowledge).mockResolvedValue({
			...knowledge,
			garden: { settings: gardenSettings, runs: [run("r3", { state: "failed", failureCode: "lado_mode_off", hasReport: false, startedAt: undefined })] },
		});
		renderCard();
		expect(await screen.findByTestId("lado-knowledge-garden-mode-off")).toHaveTextContent("Turn LADO mode on first.");
		expect(screen.getByTestId("lado-knowledge-garden-run")).toBeDisabled();
		expect(screen.getByTestId("lado-knowledge-garden-last")).toHaveTextContent("LADO mode was off before the session started");
		expect(lado.requestLadoKnowledgeGardenRun).not.toHaveBeenCalled();
	});

	it("tidies now and says when there was nothing to do", async () => {
		const user = userEvent.setup();
		vi.mocked(lado.requestLadoKnowledgeGardenRun)
			.mockRejectedValueOnce(new lado.LadoApiError("another repository", "LADO_KNOWLEDGE_FOREIGN"))
			.mockResolvedValueOnce(run("r9", { trigger: "manual", state: "nothing_to_do", hasReport: false }));
		renderCard();
		const button = await screen.findByTestId("lado-knowledge-garden-run");
		await user.click(button);
		await waitFor(() => expect(lado.requestLadoKnowledgeGardenRun).toHaveBeenCalledWith("demo"));
		expect(await screen.findByTestId("lado-knowledge-garden-run-result")).toHaveAttribute("role", "alert");

		await user.click(button);
		await waitFor(() => expect(lado.requestLadoKnowledgeGardenRun).toHaveBeenCalledTimes(2));
		const result = await screen.findByText("There was nothing to tidy, so no session started.");
		expect(result).toHaveAttribute("role", "status");
	});

	it("leaves the archive and the tidying out of another repository's folder", async () => {
		vi.mocked(lado.fetchLadoKnowledge).mockResolvedValue({
			...knowledge,
			foreign: true,
			archived: [{ slug: "x", revision: 1, archivedAt: "2026-11-20T00:00:00Z", archivedBy: "ao-1", reason: "r" }],
			owner: { projectId: "demo", path: "/elsewhere", claimedAt: "2026-10-01T00:00:00Z" },
		});
		renderCard();
		await screen.findByTestId("lado-knowledge-foreign");
		expect(screen.queryByTestId("lado-knowledge-archive")).not.toBeInTheDocument();
		expect(screen.queryByTestId("lado-knowledge-garden")).not.toBeInTheDocument();
	});
});
