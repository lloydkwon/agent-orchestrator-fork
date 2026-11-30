import { beforeEach, describe, expect, it, vi } from "vitest";
import { apiClient } from "./api-client";
import {
	approveLadoIntegration,
	changeLadoProtectedPaths,
	fetchLadoCheckLog,
	fetchLadoProtection,
	LadoApiError,
	mergeLadoIntegration,
	runLadoChecks,
	updateLadoCheckTimeout,
	updateLadoProjectChecks,
	type LadoExecution,
	type LadoIntegrationResult,
	type LadoProjectSettings,
	type LadoRule,
} from "./lado";

const { approveIntegrationMock, changeProjectChecksMock, changeRuleMock, mergeIntegrationMock } = vi.hoisted(() => ({
	approveIntegrationMock: vi.fn(),
	changeProjectChecksMock: vi.fn(),
	changeRuleMock: vi.fn(),
	mergeIntegrationMock: vi.fn(),
}));

vi.mock("./api-client", () => ({
	apiClient: { POST: vi.fn(), GET: vi.fn(), PATCH: vi.fn(), PUT: vi.fn() },
	apiErrorCode: (error: unknown) => (error as { code?: string } | undefined)?.code,
	apiErrorDetails: (error: unknown) => (error as { details?: Record<string, unknown> } | undefined)?.details,
	apiErrorMessage: (error: unknown, fallback: string) => (error as { message?: string } | undefined)?.message ?? fallback,
}));

vi.mock("./bridge", () => ({
	aoBridge: {
		lado: {
			presence: {
				approveIntegration: approveIntegrationMock,
				changeProjectChecks: changeProjectChecksMock,
				changeRule: changeRuleMock,
				mergeIntegration: mergeIntegrationMock,
			},
		},
	},
}));

const post = apiClient.POST as unknown as ReturnType<typeof vi.fn>;
const get = apiClient.GET as unknown as ReturnType<typeof vi.fn>;
const patch = apiClient.PATCH as unknown as ReturnType<typeof vi.fn>;
const put = apiClient.PUT as unknown as ReturnType<typeof vi.fn>;

const HEAD = "1234567890abcdef1234567890abcdef12345678";
const VERIFY_SHA = "9".repeat(64);
const PR_URL = "https://github.com/acme/demo/pull/7";

const preview: LadoIntegrationResult = {
	confirm: ["outside_plan"],
	// #31: a browser approves as LADO recommends; it has no window to choose in.
	recommendation: { mode: "approve_only", fixed: false, reasons: [{ code: "merge_deploys" }] },
	verification: {
		computedAt: "2026-10-27T00:05:00Z",
		evidence: [],
		headSha: HEAD,
		items: [{ kind: "paths", outcome: "confirm", code: "outside_plan", details: { outsidePlan: ["docs/a.md"], outsideCount: 1 } }],
		outcome: "confirm",
		prUrl: PR_URL,
		sha256: VERIFY_SHA,
	},
	verificationSha256: VERIFY_SHA,
};
const approved: LadoIntegrationResult = {
	...preview,
	approval: {
		acknowledged: ["outside_plan"],
		actor: "human:dev-presence",
		approvedAt: "2026-10-27T00:06:00Z",
		headSha: HEAD,
		id: "lado-integration-1",
		targetBranch: "main",
		statusAttempts: 0,
		statusState: "pending",
		verificationSha256: VERIFY_SHA,
	},
};
const execution = {
	sessionId: "demo-7",
	pr: { closed: false, merged: false, number: 7, url: PR_URL, headSha: HEAD, targetBranch: "main" },
} as unknown as LadoExecution;
const settings: LadoProjectSettings = {
	projectId: "demo",
	ladoMode: true,
	maxConcurrent: 1,
	checkCommands: [{ name: "test", command: "npm test" }],
	checkCommandsSha256: "0".repeat(64),
	checkTimeoutMinutes: 30,
	overlapWait: true,
	overlapIgnore: [],
	overlapIgnoreIsDefault: true, runDirectly: true, mergeDeploys: false,
};

beforeEach(() => {
	vi.clearAllMocks();
});

// LADO fork: the integration approval goes through the desktop app's
// confirmation (docs/LJY-PRD/adr/0002-human-presence-approval-channel.md).
describe("approveLadoIntegration", () => {
	it("returns what the desktop app approved after the developer confirmed", async () => {
		approveIntegrationMock.mockResolvedValue({ status: "approved", integration: approved });
		await expect(approveLadoIntegration("demo-7")).resolves.toEqual(approved);
		// Main reads the run and the dry run itself; only the session id crosses.
		expect(approveIntegrationMock).toHaveBeenCalledWith("demo-7");
		expect(get).not.toHaveBeenCalled();
		expect(post).not.toHaveBeenCalled();
	});

	it("resolves to null when cancelled and keeps a refusal's code", async () => {
		approveIntegrationMock.mockResolvedValue({ status: "cancelled" });
		await expect(approveLadoIntegration("demo-7")).resolves.toBeNull();

		approveIntegrationMock.mockResolvedValue({
			status: "error",
			code: "LADO_INTEGRATION_NOT_READY",
			message: "LADO is still verifying this head.",
			details: { reasons: ["checks_pending"] },
		});
		const error = await approveLadoIntegration("demo-7").catch((caught: unknown) => caught);
		expect(error).toBeInstanceOf(LadoApiError);
		expect(error).toMatchObject({ code: "LADO_INTEGRATION_NOT_READY", details: { reasons: ["checks_pending"] } });
		expect(post).not.toHaveBeenCalled();
	});

	it("sends the dry run, then the approval with its values, in a browser", async () => {
		approveIntegrationMock.mockResolvedValue(null);
		get.mockResolvedValue({ data: execution, error: undefined });
		post.mockResolvedValueOnce({ data: preview, error: undefined }).mockResolvedValueOnce({ data: approved, error: undefined });
		await expect(approveLadoIntegration("demo-7")).resolves.toEqual(approved);
		expect(get).toHaveBeenCalledWith("/api/v1/lado/executions/{sessionId}", { params: { path: { sessionId: "demo-7" } } });
		expect(post.mock.calls).toEqual([
			[
				"/api/v1/lado/executions/{sessionId}/integration-approve",
				{ params: { path: { sessionId: "demo-7" } }, body: { prUrl: PR_URL, headSha: HEAD, dryRun: true } },
			],
			[
				"/api/v1/lado/executions/{sessionId}/integration-approve",
				{
					params: { path: { sessionId: "demo-7" } },
					body: { prUrl: PR_URL, headSha: HEAD, verificationSha256: VERIFY_SHA, acknowledge: ["outside_plan"], mergeMode: "approve_only" },
				},
			],
		]);
	});

	// #64: a workspace task's pull requests are approved together.
	it("names every open tracked PR in one dry run and one approval, in a browser", async () => {
		const BACK = "https://github.com/acme/back/pull/3";
		const FRONT = "https://github.com/acme/front/pull/5";
		const tracked = (url: string, position: number, headSha: string, fields = {}) => ({
			url, position, headSha, number: position + 3, repo: position === 0 ? "back" : "front", merged: false, closed: false, settled: false,
			state: "integration_pending", integration: { headApproved: false }, ...fields,
		});
		const run = {
			...execution,
			trackedPrs: [tracked(FRONT, 1, "c".repeat(40)), tracked(BACK, 0, "b".repeat(40)), tracked("https://github.com/acme/docs/pull/9", 2, "d".repeat(40), { merged: true })],
		} as unknown as LadoExecution;
		const answer = (prUrl: string, headSha: string, sum: string) => ({ prUrl, confirm: ["outside_plan"], verificationSha256: sum, verification: { ...preview.verification, prUrl, headSha } });
		approveIntegrationMock.mockResolvedValue(null);
		get.mockResolvedValue({ data: run, error: undefined });
		post
			.mockResolvedValueOnce({ data: { ...preview, prs: [answer(BACK, "b".repeat(40), "1".repeat(64)), answer(FRONT, "c".repeat(40), "2".repeat(64))] }, error: undefined })
			.mockResolvedValueOnce({ data: approved, error: undefined });
		await expect(approveLadoIntegration("demo-7")).resolves.toEqual(approved);
		expect(post.mock.calls.map((call) => call[1].body)).toEqual([
			{ prs: [{ prUrl: BACK, headSha: "b".repeat(40) }, { prUrl: FRONT, headSha: "c".repeat(40) }], dryRun: true },
			{
				prs: [
					{ prUrl: BACK, headSha: "b".repeat(40), verificationSha256: "1".repeat(64), acknowledge: ["outside_plan"] },
					{ prUrl: FRONT, headSha: "c".repeat(40), verificationSha256: "2".repeat(64), acknowledge: ["outside_plan"] },
				],
				mergeMode: "approve_only",
			},
		]);
	});

	it("says a run has no pull request to integrate before it asks the daemon, in a browser", async () => {
		approveIntegrationMock.mockResolvedValue(null);
		get.mockResolvedValue({ data: { ...execution, pr: { ...execution.pr, merged: true } }, error: undefined });
		await expect(approveLadoIntegration("demo-7")).rejects.toMatchObject({ code: "LADO_EXECUTION_NO_PR" });
		get.mockResolvedValue({ data: undefined, error: { code: "LADO_EXECUTION_NOT_FOUND" } });
		await expect(approveLadoIntegration("demo-7")).rejects.toMatchObject({ code: "LADO_EXECUTION_NOT_FOUND" });
		expect(post).not.toHaveBeenCalled();
	});
});

describe("check commands", () => {
	const BASE = "1".repeat(64);

	it("changes the commands through the desktop app, and directly in a browser", async () => {
		const commands = [{ name: "lint", command: "npm run lint" }];
		changeProjectChecksMock.mockResolvedValue({ status: "changed", settings });
		await expect(updateLadoProjectChecks("demo", commands, BASE)).resolves.toEqual(settings);
		expect(changeProjectChecksMock).toHaveBeenCalledWith("demo", commands);
		expect(put).not.toHaveBeenCalled();

		changeProjectChecksMock.mockResolvedValue({ status: "cancelled" });
		await expect(updateLadoProjectChecks("demo", commands, BASE)).resolves.toBeNull();
		changeProjectChecksMock.mockResolvedValue({
			status: "error",
			code: "LADO_CHECK_COMMANDS_INVALID",
			message: "Invalid.",
			details: { index: 0, field: "name", reason: "invalid" },
		});
		await expect(updateLadoProjectChecks("demo", commands, BASE)).rejects.toMatchObject({
			code: "LADO_CHECK_COMMANDS_INVALID",
			details: { index: 0, field: "name", reason: "invalid" },
		});

		changeProjectChecksMock.mockResolvedValue(null);
		put.mockResolvedValue({ data: settings, error: undefined });
		await expect(updateLadoProjectChecks("demo", commands, BASE)).resolves.toEqual(settings);
		expect(put).toHaveBeenCalledWith("/api/v1/lado/projects/{projectId}/settings", {
			params: { path: { projectId: "demo" } },
			// The change names the list the card started from (U7 of #15).
			body: { checkCommands: commands, checkCommandsBase: BASE },
		});
	});

	it("changes the time limit without the desktop confirmation", async () => {
		put.mockResolvedValue({ data: { ...settings, checkTimeoutMinutes: 45 }, error: undefined });
		await expect(updateLadoCheckTimeout("demo", 45)).resolves.toMatchObject({ checkTimeoutMinutes: 45 });
		expect(put).toHaveBeenCalledWith("/api/v1/lado/projects/{projectId}/settings", {
			params: { path: { projectId: "demo" } },
			body: { checkTimeoutMinutes: 45 },
		});
		expect(changeProjectChecksMock).not.toHaveBeenCalled();
	});

	it("runs the checks again and reads a run's output as text", async () => {
		post.mockResolvedValue({ data: { headSha: HEAD, commands: ["test"] }, error: undefined });
		await expect(runLadoChecks("demo-7")).resolves.toEqual({ headSha: HEAD, commands: ["test"] });
		expect(post).toHaveBeenCalledWith("/api/v1/lado/executions/{sessionId}/checks/run", { params: { path: { sessionId: "demo-7" } } });

		get.mockResolvedValue({ data: "ok 12 tests\n", error: undefined });
		await expect(fetchLadoCheckLog("demo-7", "lado-check-1")).resolves.toBe("ok 12 tests\n");
		expect(get).toHaveBeenCalledWith("/api/v1/lado/executions/{sessionId}/checks/{checkRunId}/log", {
			params: { path: { sessionId: "demo-7", checkRunId: "lado-check-1" } },
			parseAs: "text",
		});
		get.mockResolvedValue({ data: "", error: undefined });
		await expect(fetchLadoCheckLog("demo-7", "lado-check-2")).resolves.toBe("");
		get.mockResolvedValue({ data: undefined, error: { code: "LADO_CHECK_RUN_NOT_FOUND", message: "No such run." } });
		await expect(fetchLadoCheckLog("demo-7", "missing")).rejects.toMatchObject({ code: "LADO_CHECK_RUN_NOT_FOUND" });
	});
});

describe("protection and merge", () => {
	it("reads the protection, from the host again only when asked", async () => {
		const protection = { projectId: "demo", repositories: [] };
		get.mockResolvedValue({ data: protection, error: undefined });
		await expect(fetchLadoProtection("demo")).resolves.toEqual(protection);
		await fetchLadoProtection("demo", true);
		expect(get.mock.calls).toEqual([
			["/api/v1/lado/projects/{projectId}/protection", { params: { path: { projectId: "demo" }, query: {} } }],
			["/api/v1/lado/projects/{projectId}/protection", { params: { path: { projectId: "demo" }, query: { refresh: true } } }],
		]);
	});

	// #31: the Merge button asks LADO to merge a head approved only.
	const merge = { attempts: 0, headSha: HEAD, mode: "approve_only", prUrl: PR_URL, reasons: [], state: "queued", updatedAt: "2026-10-27T00:07:00Z" };

	it("asks the desktop app to merge an approved head, naming only the session and the PR", async () => {
		mergeIntegrationMock.mockResolvedValue({ status: "queued", merge });
		await expect(mergeLadoIntegration("demo-7", { url: PR_URL, headSha: HEAD })).resolves.toEqual(merge);
		expect(mergeIntegrationMock).toHaveBeenCalledWith({ sessionId: "demo-7", prUrl: PR_URL });
		expect(post).not.toHaveBeenCalled();

		mergeIntegrationMock.mockResolvedValue({ status: "cancelled" });
		await expect(mergeLadoIntegration("demo-7", { url: PR_URL, headSha: HEAD })).resolves.toBeNull();

		mergeIntegrationMock.mockResolvedValue({
			status: "error",
			code: "LADO_MERGE_PREFLIGHT_BLOCKED",
			message: "LADO did not merge.",
			details: { reasons: ["head_changed"] },
		});
		await expect(mergeLadoIntegration("demo-7", { url: PR_URL, headSha: HEAD })).rejects.toMatchObject({
			code: "LADO_MERGE_PREFLIGHT_BLOCKED",
			details: { reasons: ["head_changed"] },
		});
		expect(post).not.toHaveBeenCalled();
	});

	it("sends LADO's check before the merge, then the merge, in a browser, and stops at a refusal", async () => {
		mergeIntegrationMock.mockResolvedValue(null);
		post.mockResolvedValueOnce({ data: { ...merge, state: "waiting" }, error: undefined }).mockResolvedValueOnce({ data: merge, error: undefined });
		await expect(mergeLadoIntegration("demo-7", { url: PR_URL, headSha: HEAD })).resolves.toEqual(merge);
		expect(post.mock.calls).toEqual([
			["/api/v1/lado/executions/{sessionId}/integration-merge", { params: { path: { sessionId: "demo-7" } }, body: { prUrl: PR_URL, headSha: HEAD, dryRun: true } }],
			["/api/v1/lado/executions/{sessionId}/integration-merge", { params: { path: { sessionId: "demo-7" } }, body: { prUrl: PR_URL, headSha: HEAD } }],
		]);

		post.mockReset();
		post.mockResolvedValue({ data: undefined, error: { code: "LADO_MERGE_NOT_REQUESTABLE", message: "LADO merges this head itself.", details: { mergeState: "queued" } } });
		await expect(mergeLadoIntegration("demo-7", { url: PR_URL, headSha: HEAD })).rejects.toMatchObject({ code: "LADO_MERGE_NOT_REQUESTABLE" });
		expect(post).toHaveBeenCalledTimes(1);
	});
});

describe("changeLadoProtectedPaths", () => {
	const rule = { id: "paths.protected", version: 2, paths: { globs: [".github/**"] } } as unknown as LadoRule;

	it("changes the globs through the desktop app", async () => {
		changeRuleMock.mockResolvedValue({ status: "changed", rule });
		await expect(changeLadoProtectedPaths([".github/**", "infra/**"])).resolves.toEqual(rule);
		expect(changeRuleMock).toHaveBeenCalledWith("paths.protected", { globs: [".github/**", "infra/**"] });
		changeRuleMock.mockResolvedValue({ status: "cancelled" });
		await expect(changeLadoProtectedPaths(["infra/**"])).resolves.toBeNull();
		expect(patch).not.toHaveBeenCalled();
	});

	it("patches the active version directly in a browser", async () => {
		changeRuleMock.mockResolvedValue(null);
		get.mockResolvedValue({ data: { rule, versions: [] }, error: undefined });
		patch.mockResolvedValue({ data: { applied: true, impact: { projects: [], tasks: [] }, rule }, error: undefined });
		await expect(changeLadoProtectedPaths(["infra/**"])).resolves.toEqual(rule);
		expect(patch).toHaveBeenCalledWith("/api/v1/lado/rules/{ruleId}", {
			params: { path: { ruleId: "paths.protected" } },
			body: { baseVersion: 2, paths: { globs: ["infra/**"] } },
		});
	});
});
