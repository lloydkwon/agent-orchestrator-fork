import { beforeEach, describe, expect, it, vi } from "vitest";
import { apiClient } from "./api-client";
import { LadoApiError } from "./lado";
import {
	fetchLadoWorkerTools,
	ladoWorkerToolsNameProblem,
	ladoWorkerToolsQueryKey,
	ladoWorkerToolsWidens,
	updateLadoWorkerTools,
} from "./lado-worker-tools";

const { changeWorkerToolsMock } = vi.hoisted(() => ({ changeWorkerToolsMock: vi.fn() }));

vi.mock("./api-client", () => ({
	apiClient: { GET: vi.fn(), PUT: vi.fn() },
	apiErrorCode: (error: unknown) => (error as { code?: string } | undefined)?.code,
	apiErrorDetails: (error: unknown) => (error as { details?: Record<string, unknown> } | undefined)?.details,
	apiErrorMessage: (error: unknown, fallback: string) => (error as { message?: string } | undefined)?.message ?? fallback,
}));

vi.mock("./bridge", () => ({
	aoBridge: { lado: { presence: { changeWorkerTools: changeWorkerToolsMock } } },
}));

const get = apiClient.GET as unknown as ReturnType<typeof vi.fn>;
const put = apiClient.PUT as unknown as ReturnType<typeof vi.fn>;
const defaults = { trim: true, mcpServers: ["atuin", "claude-in-chrome", "cua-driver"] };
const narrowed = { trim: true, mcpServers: ["atuin", "cua-driver"] };
const added = { trim: true, mcpServers: ["atuin", "claude-in-chrome", "cua-driver", "rea"] };
const trimOff = { trim: false, mcpServers: defaults.mcpServers };

// LADO fork: the LADO worker tools setting (issue #67).
describe("lado-worker-tools", () => {
	beforeEach(() => {
		vi.clearAllMocks();
	});

	it("keys the setting under LADO", () => {
		expect(ladoWorkerToolsQueryKey).toEqual(["lado", "worker-tools", "settings"]);
	});

	it("reads the setting", async () => {
		get.mockResolvedValue({ data: defaults, error: undefined });
		await expect(fetchLadoWorkerTools()).resolves.toEqual(defaults);
		expect(get).toHaveBeenCalledWith("/api/v1/lado/worker-tools");
	});

	it("keeps the code of a failed read", async () => {
		get.mockResolvedValue({ data: undefined, error: { code: "NOT_IMPLEMENTED", message: "Not implemented" } });
		await expect(fetchLadoWorkerTools()).rejects.toMatchObject({ code: "NOT_IMPLEMENTED" });
	});

	it("widens on an added name or trimming turned off, as the daemon does", () => {
		expect(ladoWorkerToolsWidens(defaults, added)).toBe(true);
		expect(ladoWorkerToolsWidens(defaults, trimOff)).toBe(true);
		expect(ladoWorkerToolsWidens(defaults, narrowed)).toBe(false);
		expect(ladoWorkerToolsWidens(defaults, defaults)).toBe(false);
		// Reordering adds nothing.
		expect(ladoWorkerToolsWidens(defaults, { trim: true, mcpServers: ["cua-driver", "atuin", "claude-in-chrome"] })).toBe(false);
		// Turning trimming back on narrows.
		expect(ladoWorkerToolsWidens(trimOff, defaults)).toBe(false);
		// Names compare exactly: a new spelling is a new name.
		expect(ladoWorkerToolsWidens(defaults, { trim: true, mcpServers: ["Atuin"] })).toBe(true);
		// Removing one name and adding another still adds.
		expect(ladoWorkerToolsWidens(defaults, { trim: true, mcpServers: ["atuin", "rea"] })).toBe(true);
	});

	it("checks a name with the daemon's rule before it is sent", () => {
		const servers = defaults.mcpServers;
		expect(ladoWorkerToolsNameProblem("rea", servers)).toBeNull();
		expect(ladoWorkerToolsNameProblem("my_server-2", servers)).toBeNull();
		expect(ladoWorkerToolsNameProblem("9lives", servers)).toBeNull();
		expect(ladoWorkerToolsNameProblem("a".repeat(64), servers)).toBeNull();
		expect(ladoWorkerToolsNameProblem("a".repeat(65), servers)).toBe("invalidName");
		expect(ladoWorkerToolsNameProblem("", servers)).toBe("invalidName");
		expect(ladoWorkerToolsNameProblem("-lead", servers)).toBe("invalidName");
		expect(ladoWorkerToolsNameProblem("_lead", servers)).toBe("invalidName");
		expect(ladoWorkerToolsNameProblem("has space", servers)).toBe("invalidName");
		expect(ladoWorkerToolsNameProblem("dot.name", servers)).toBe("invalidName");
		expect(ladoWorkerToolsNameProblem("이름", servers)).toBe("invalidName");
		// AO's own server is always attached.
		expect(ladoWorkerToolsNameProblem("ao", servers)).toBe("invalidName");
		expect(ladoWorkerToolsNameProblem("AO", servers)).toBe("invalidName");
		expect(ladoWorkerToolsNameProblem("aos", servers)).toBeNull();
		// The daemon refuses names that repeat ignoring case.
		expect(ladoWorkerToolsNameProblem("atuin", servers)).toBe("duplicate");
		expect(ladoWorkerToolsNameProblem("ATUIN", servers)).toBe("duplicate");
	});

	it("narrows with a plain call", async () => {
		put.mockResolvedValue({ data: narrowed, error: undefined });
		await expect(updateLadoWorkerTools(defaults, narrowed)).resolves.toEqual(narrowed);
		expect(put).toHaveBeenCalledWith("/api/v1/lado/worker-tools", { body: narrowed });
		expect(changeWorkerToolsMock).not.toHaveBeenCalled();
	});

	it("widens through the desktop app", async () => {
		changeWorkerToolsMock.mockResolvedValue({ status: "changed", settings: added });
		await expect(updateLadoWorkerTools(defaults, added)).resolves.toEqual(added);
		// Only the two fields cross.
		expect(changeWorkerToolsMock).toHaveBeenCalledWith(added);
		expect(put).not.toHaveBeenCalled();
	});

	it("turns trimming off through the desktop app", async () => {
		changeWorkerToolsMock.mockResolvedValue({ status: "changed", settings: trimOff });
		await expect(updateLadoWorkerTools(defaults, trimOff)).resolves.toEqual(trimOff);
		expect(changeWorkerToolsMock).toHaveBeenCalledWith(trimOff);
		expect(put).not.toHaveBeenCalled();
	});

	it("changes nothing when the developer cancels", async () => {
		changeWorkerToolsMock.mockResolvedValue({ status: "cancelled" });
		await expect(updateLadoWorkerTools(defaults, added)).resolves.toBeNull();
		expect(put).not.toHaveBeenCalled();
	});

	it("keeps the code of a refusal from the desktop app", async () => {
		changeWorkerToolsMock.mockResolvedValue({
			status: "error",
			code: "LADO_PRESENCE_REPLAYED",
			message: "This confirmation was already used.",
		});
		const error = await updateLadoWorkerTools(defaults, added).catch((caught: unknown) => caught);
		expect(error).toBeInstanceOf(LadoApiError);
		expect(error).toMatchObject({ code: "LADO_PRESENCE_REPLAYED" });
		expect(put).not.toHaveBeenCalled();
	});

	it("widens directly in a browser", async () => {
		changeWorkerToolsMock.mockResolvedValue(null);
		put.mockResolvedValue({ data: added, error: undefined });
		await expect(updateLadoWorkerTools(defaults, added)).resolves.toEqual(added);
		expect(put).toHaveBeenCalledWith("/api/v1/lado/worker-tools", { body: added });
	});

	it("keeps the daemon's refusal of a plain call", async () => {
		changeWorkerToolsMock.mockResolvedValue(null);
		put.mockResolvedValue({
			data: undefined,
			error: { code: "LADO_PRESENCE_REQUIRED", message: "Confirm it in the AO desktop app." },
		});
		await expect(updateLadoWorkerTools(defaults, added)).rejects.toMatchObject({ code: "LADO_PRESENCE_REQUIRED" });
	});
});
