import { describe, expect, it } from "vitest";
import { createFullAppI18n } from "../i18n/all-messages";
import { APP_LOCALES } from "../../shared/ui-locale";
import { LadoApiError } from "./lado";
import {
	ladoCheckCommandProblemText,
	ladoErrorText,
	ladoMergeBlockerText,
	ladoModelRefusalText,
	ladoPlanProblemText,
	ladoPlanWaitingText,
	ladoPolicyProblemText,
	ladoProtectedPathProblemText,
	ladoProtectionPartText,
	ladoQueueErrorText,
	ladoReasonText,
	ladoSetupConflictText,
	ladoSetupKindLabel,
	ladoSetupReasonText,
	ladoSetupRestoreNoteText,
	ladoSetupRestoreStatusText,
	ladoSetupWarningText,
} from "./lado-errors";

// Every code the rules routes and the approval send (backend/internal/service/ladopolicy,
// ladotask and httpd/controllers/lado_rules.go).
const ruleCodes = [
	"LADO_RULE_NOT_FOUND",
	"LADO_RULE_NAME_REQUIRED",
	"LADO_RULE_NAME_TOO_LONG",
	"LADO_RULE_CATEGORY_TOO_LONG",
	"LADO_RULE_INSTRUCTION_REQUIRED",
	"LADO_RULE_INSTRUCTION_TOO_LONG",
	"LADO_RULE_CONFLICT_UNKNOWN",
	"LADO_RULE_CONFLICT_SELF",
	"LADO_RULE_CONFLICT_PROTECTED",
	"LADO_RULE_CONFLICTS_TOO_MANY",
	"LADO_RULE_UPDATE_EMPTY",
	"LADO_RULE_CEILING_INVALID",
	"LADO_RULE_CHANGED",
	"LADO_RULE_ARCHIVED",
	"LADO_RULE_PROTECTED",
	"LADO_RULE_BUILTIN",
	"LADO_RULE_REFERENCED",
	"LADO_BINDING_SCOPE_INVALID",
	"LADO_BINDING_STATE_INVALID",
	"LADO_SCOPE_NOT_FOUND",
	"LADO_EFFECTIVE_SCOPE_REQUIRED",
	"LADO_EFFECTIVE_SCOPE_INVALID",
	"LADO_POLICY_SHA_REQUIRED",
	"LADO_RULES_UNAVAILABLE",
	"LADO_RULES_CHANGED",
	"LADO_RULES_LOAD_FAILED",
	"LADO_RULES_SAVE_FAILED",
	"INVALID_QUERY",
];

const problemCodes = [
	"LADO_AGENT_NOT_CHOSEN",
	"LADO_AGENT_CAPABILITY_UNSUPPORTED",
	"LADO_AGENT_CAPABILITY_UNVERIFIED",
	"LADO_AGENT_CAPABILITY_DEGRADED",
	"LADO_CODEX_ASKS_APPROVAL",
	"LADO_RULES_CONFLICT",
	"LADO_AO_RULES_FILE_UNREADABLE",
	"LADO_CEILING_MISSING",
	"LADO_PLAN_CEILING_CLAMPED",
];

// LADO fork: rule errors and rules problems in the developer's language.
describe("LADO rule errors", () => {
	it("translates rule error codes", () => {
		const en = createFullAppI18n("en").t;
		const ko = createFullAppI18n("ko").t;
		const daemon = "The daemon's English text";
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			for (const code of ruleCodes) {
				const text = ladoErrorText(t, new LadoApiError(daemon, code));
				expect(text, `${locale} ${code}`).not.toBe(daemon);
				expect(text, `${locale} ${code}`).not.toMatch(/^lado\./);
			}
		}

		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_RULE_NAME_TOO_LONG", { max: 120 }))).toBe(
			"Keep the name within 120 characters.",
		);
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_RULE_CONFLICT_UNKNOWN", { rule: "team.gone" }))).toBe(
			"There is no rule team.gone.",
		);
		// The snapshot holds the local setup too, so the rules or the setup changed.
		expect(ladoErrorText(ko, new LadoApiError(daemon, "LADO_RULES_CHANGED"))).toBe(
			"승인하는 동안 규칙이나 로컬 설정이 바뀌었습니다. 다시 확인한 뒤 승인하세요.",
		);
		// The presence errors now also answer a permission ceiling change.
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_PRESENCE_REQUIRED"))).toBe(
			"Do this in the AO desktop app. It asks you to confirm first.",
		);
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_RULES_SAVE_FAILED"))).toBe(
			en("lado.error.internal"),
		);
	});

	it("words every rules problem with its details", () => {
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			for (const code of problemCodes) {
				const text = ladoPolicyProblemText(t, { code, rules: [], details: {} });
				expect(text, `${locale} ${code}`).not.toBe(code);
				expect(text, `${locale} ${code}`).not.toMatch(/^lado\./);
			}
		}

		const en = createFullAppI18n("en").t;
		expect(
			ladoPolicyProblemText(en, {
				code: "LADO_PLAN_CEILING_CLAMPED",
				rules: ["agent.permission.ceiling"],
				details: { plan: "bypass-permissions", ceiling: "auto" },
			}),
		).toBe("The plan asks for Bypass permissions; the permission ceiling lowers it to Auto.");
		expect(
			ladoPolicyProblemText(
				en,
				{ code: "LADO_AGENT_CAPABILITY_UNSUPPORTED", rules: ["team.review"], details: { agent: "cursor", capability: "prompt" } },
				{ agent: (harness) => (harness === "cursor" ? "Cursor" : harness) },
			),
		).toBe("Cursor cannot apply rule text, which these rules need: team.review.");
		expect(
			ladoPolicyProblemText(en, {
				code: "LADO_AO_RULES_FILE_UNREADABLE",
				details: { path: "docs/agents.md", reason: "file is larger than 4 MiB" },
			}),
		).toBe("LADO could not read the project's agent rules file docs/agents.md: file is larger than 4 MiB");
		// A code from a newer daemon shows as is.
		expect(ladoPolicyProblemText(en, { code: "LADO_SOMETHING_NEW" })).toBe("LADO_SOMETHING_NEW");
	});
});

// Every code the queue, run and dispatch settings routes, the gate's run
// checks and the mode switch send (backend/internal/service/ladotask,
// ladoproject, ladoqueue, ladogate), and the desktop app's own refusal.
const queueCodes = [
	"LADO_APPROVAL_ABOVE_CEILING",
	"LADO_EXECUTION_FIXED",
	"LADO_TASK_ALREADY_QUEUED",
	"LADO_TASK_RUNNING",
	"LADO_DISPATCH_SETTINGS_INVALID",
	"LADO_SETTINGS_EMPTY",
	"LADO_EXECUTION_NOT_FOUND",
	"LADO_TRACKER_INTAKE_ENABLED",
	"LADO_PROJECT_ID_INVALID",
	"LADO_QUEUE_LOAD_FAILED",
	"LADO_EXECUTION_LOAD_FAILED",
	"LADO_DISPATCH_SETTINGS_LOAD_FAILED",
	"LADO_DISPATCH_SETTINGS_UPDATE_FAILED",
	"LADO_SETTINGS_UPDATE_FAILED",
	"LADO_ISSUE_NOT_FOUND",
];

// Every reason a task's stateReason or a queue entry's reason carries
// (backend/internal/domain/lado_queue.go).
const reasons = [
	"rules_changed",
	"issue_edited",
	"plan_superseded",
	"approved_before_queue",
	"blocking_snapshot",
	"base_ref_mismatch",
	"agent_unsupported",
	"attempts_exhausted",
	"timed_out",
	"ended_without_pr",
	// The worker reported a PR its session does not track (#71).
	"reported_pr_untracked",
	"slot_global",
	"slot_project",
	"memory_tight",
	"issue_unreadable",
	"retry",
	"lado_mode_off",
	"run_live",
	// The worker watch's holds (issue #42).
	"account_limited",
	"agent_unavailable",
	// Validating, Integrating and Completed (step 8).
	"verifying",
	"checks_pending",
	"checks_failed",
	"commands_running",
	"worktree_not_at_head",
	// At the head with uncommitted or untracked files (#22).
	"worktree_dirty",
	"commands_failed",
	"command_timed_out",
	"worktree_missing",
	"commit_messages_failed",
	"protected_path",
	// The PR is open in none of the workspace's child repositories (#59).
	"pr_repo_not_in_workspace",
	"pr_missing",
	"review_pending",
	"changes_requested",
	"status_not_posted",
	// Where LADO's merge of an approved head stands (#31).
	"merge_waiting",
	"merging",
	"merge_blocked",
	"merge_failed",
	"merged_without_approval",
];

// LADO fork: the queue's and the runs' errors and reasons in the developer's language.
describe("LADO plan problems", () => {
	// A plan's or part's path outside the plan's repos (#60, #64):
	// backend/internal/domain/lado_parts.go LadoPlanOutsideRepos.
	it("words a plan whose paths leave the plan's repos", () => {
		const problem = { code: "part_repo_outside", field: "parts", detail: "front: front/**" };
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			const text = ladoPlanProblemText(t, problem);
			expect(text, locale).not.toBe(problem.code);
			expect(text, locale).not.toMatch(/^lado\./);
		}
		expect(ladoPlanProblemText(createFullAppI18n("ko").t, problem)).toBe("계획 또는 파트의 경로가 계획 repos에 적은 저장소 밖에 있습니다.");
		expect(ladoPlanProblemText(createFullAppI18n("en").t, { code: "part_repo_outside", field: "affected_paths" })).toBe(
			"A path of the plan or of one of its parts is outside the repositories the plan's repos lists.",
		);
	});

	// A workspace plan's repos (#64): backend/internal/domain/lado_parts.go LadoPlanRepos.
	it("words the problems of a plan's repos in every language", () => {
		for (const code of ["repos_invalid", "repos_missing", "repo_unknown"]) {
			for (const locale of APP_LOCALES) {
				const text = ladoPlanProblemText(createFullAppI18n(locale).t, { code, field: "repos" });
				expect(text, `${locale} ${code}`).not.toBe(code);
				expect(text, `${locale} ${code}`).not.toMatch(/^lado\.|{{|}}/);
			}
		}
		expect(ladoPlanProblemText(createFullAppI18n("ko").t, { code: "repos_missing", field: "repos" })).toBe(
			"계획의 경로가 워크스페이스의 여러 저장소에 걸칩니다. PR이 병합될 순서대로 repos에 적으세요.",
		);
	});
});

describe("LADO queue errors and reasons", () => {
	it("translates the queue, run and dispatch settings codes", () => {
		const daemon = "The daemon's English text";
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			for (const code of queueCodes) {
				const text = ladoErrorText(t, new LadoApiError(daemon, code, { min: 1, max: 8, ceiling: "auto" }));
				expect(text, `${locale} ${code}`).not.toBe(daemon);
				expect(text, `${locale} ${code}`).not.toMatch(/^lado\./);
				expect(text, `${locale} ${code}`).not.toMatch(/{{/);
			}
		}

		const en = createFullAppI18n("en").t;
		const ko = createFullAppI18n("ko").t;
		// The ceiling reads as AO's project settings name the mode.
		expect(
			ladoErrorText(en, new LadoApiError(daemon, "LADO_APPROVAL_ABOVE_CEILING", { sessionId: "demo-7", mode: "default", ceiling: "auto" })),
		).toBe("This worker runs an approved task: its permission mode cannot go above the permission ceiling, Auto.");
		expect(
			ladoErrorText(ko, new LadoApiError(daemon, "LADO_APPROVAL_ABOVE_CEILING", { sessionId: "demo-7", mode: "default", ceiling: "accept-edits" })),
		).toBe("승인한 작업을 실행하는 워커입니다. 권한 모드는 권한 상한을 넘을 수 없습니다(상한: 편집 수락).");
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_DISPATCH_SETTINGS_INVALID", { min: 1, max: 8, runMinutes: [0, 60] }))).toBe(
			"Choose 1 to 8 concurrent runs and a maximum run time from the list.",
		);
		expect(ladoErrorText(ko, new LadoApiError(daemon, "LADO_TASK_ALREADY_QUEUED", { taskId: "lado-task-1", state: "queued" }))).toBe(
			"이 계획은 승인되어 워커를 기다리고 있습니다. 새 리비전만 이 승인을 대신할 수 있습니다.",
		);
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_PROJECT_ID_INVALID"))).toBe(en("lado.error.projectNotFound"));
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_QUEUE_LOAD_FAILED"))).toBe(en("lado.error.internal"));
	});

	it("says a run's model is fixed when the daemon refused a model change (#111)", () => {
		const refused = (details: Record<string, unknown>) => ({ code: "LADO_EXECUTION_FIXED", message: "The daemon's English text", details });
		const texts = APP_LOCALES.map((locale) => ladoModelRefusalText(createFullAppI18n(locale).t, refused({ sessionId: "demo-7", change: "model" })));
		expect(texts[APP_LOCALES.indexOf("en")]).toBe("This worker runs an approved task, so its model can't change. It keeps the model the task started with.");
		expect(new Set(texts).size).toBe(APP_LOCALES.length);
		const en = createFullAppI18n("en").t;
		for (const other of [refused({ sessionId: "demo-7" }), { ...refused({ change: "model" }), code: "LADO_APPROVAL_ABOVE_CEILING" }, new Error("boom"), undefined]) {
			expect(ladoModelRefusalText(en, other)).toBeUndefined();
		}
	});

	// LADO_EXECUTION_FIXED also refuses restoring a run LADO stopped for good
	// (backend/internal/service/ladogate AuthorizeRestore); its reason picks the words.
	it("says why a stopped run cannot be restored", () => {
		const daemon = "The daemon's English text";
		const restore = (reason?: string) => new LadoApiError(daemon, "LADO_EXECUTION_FIXED", { sessionId: "demo-7", ...(reason ? { reason } : {}) });
		const en = createFullAppI18n("en").t;
		expect(ladoErrorText(en, restore("timed_out"))).toBe("LADO stopped this run at its maximum run time, so its session cannot be restored.");
		expect(ladoErrorText(en, restore("task_cancelled"))).toBe("This run's task was cancelled, so its session cannot be restored.");
		// An agent or interface change carries no reason.
		expect(ladoErrorText(en, restore())).toBe(en("lado.error.executionFixed"));
		// A reason from a newer daemon still reads as the run's fixed setup.
		expect(ladoErrorText(en, restore("something_new"))).toBe(en("lado.error.executionFixed"));
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			for (const reason of ["timed_out", "task_cancelled"]) {
				const text = ladoErrorText(t, restore(reason));
				expect(text, `${locale} ${reason}`).not.toBe(daemon);
				expect(text, `${locale} ${reason}`).not.toMatch(/^lado\./);
				expect(text, `${locale} ${reason}`).not.toBe(ladoErrorText(t, restore()));
			}
		}
	});

	// A failed entry's error is the daemon's cleaned-up text; LADO's own
	// "the issue is gone" reads in the developer's language.
	it("words a queue entry's error when LADO wrote it", () => {
		const gone = "LADO_ISSUE_NOT_FOUND: the issue no longer exists on the tracker";
		const en = createFullAppI18n("en").t;
		expect(ladoQueueErrorText(en, gone)).toBe("The issue no longer exists on the tracker.");
		expect(ladoQueueErrorText(createFullAppI18n("ko").t, gone)).toBe("트래커에 이 이슈가 더 이상 없습니다.");
		for (const locale of APP_LOCALES) {
			const text = ladoQueueErrorText(createFullAppI18n(locale).t, gone);
			expect(text, locale).not.toBe(gone);
			expect(text, locale).not.toMatch(/^lado\./);
		}
		// Other codes and plain sentences show as the daemon wrote them.
		for (const error of ["LADO_ISSUE_READ_FAILED: tracker said 502", "another session holds the attempt's client request id"]) {
			expect(ladoQueueErrorText(en, error)).toBe(error);
		}
	});

	it("words every reason in every language", () => {
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			for (const reason of reasons) {
				const text = ladoReasonText(t, reason);
				expect(text, `${locale} ${reason}`).not.toBe(reason);
				expect(text, `${locale} ${reason}`).not.toMatch(/^lado\./);
				expect(text.length, `${locale} ${reason}`).toBeGreaterThan(0);
			}
		}

		const en = createFullAppI18n("en").t;
		const ko = createFullAppI18n("ko").t;
		// Also when the queue entry was cancelled or replaced, not only before step 6.
		expect(ladoReasonText(en, "approved_before_queue")).toBe("Not in the queue — approve again to queue it");
		expect(ladoReasonText(ko, "approved_before_queue")).toBe("대기열에 없음 — 다시 승인하면 대기열에 듭니다");
		expect(ladoReasonText(ko, "slot_project")).toBe("이 프로젝트의 빈 실행 자리를 기다리는 중");
		// Review is needed again when the rules or the local setup in the snapshot changed.
		expect(ladoReasonText(en, "rules_changed")).toBe("Rules or local setup changed since approval");
		expect(ladoReasonText(ko, "rules_changed")).toBe("승인 뒤 규칙이나 로컬 설정이 바뀜");
		expect(ladoReasonText(en, "timed_out")).toBe("Stopped at the maximum run time");
		expect(ladoReasonText(ko, "run_live")).toBe("이 작업의 이전 실행이 아직 돌고 있음");
		expect(ladoReasonText(ko, "account_limited")).toBe("계정 사용 한도가 풀릴 때까지 대기");
		expect(ladoReasonText(en, "pr_repo_not_in_workspace")).toBe("The PR is open in a repository outside this workspace");
		expect(ladoReasonText(ko, "pr_repo_not_in_workspace")).toBe("PR이 이 워크스페이스 밖의 저장소에 열려 있음");
		expect(ladoReasonText(ko, "reported_pr_untracked")).toBe("보고된 PR/MR 이 추적되지 않음");
		expect(ladoReasonText(en, "reported_pr_untracked")).toBe("The reported pull request is not tracked");
		// A plan worker request waits for the same two holds.
		expect(ladoPlanWaitingText(ko, "account_limited")).toBe("계정이 사용 한도에 걸려 있습니다");
		expect(ladoPlanWaitingText(en, "agent_unavailable")).toBe("The agent cannot start");
		// No reason reads empty; one from a newer daemon shows as is.
		expect(ladoReasonText(en, undefined)).toBe("");
		expect(ladoReasonText(en, "something_new")).toBe("something_new");
	});

	it("names the run states in every language", () => {
		const states = ["queued", "dispatching", "running", "failed", "completed"] as const;
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			for (const state of states) {
				const key = `lado.task.state.${state}` as const;
				expect(t(key), `${locale} ${state}`).not.toBe(key);
			}
		}
		const ko = createFullAppI18n("ko").t;
		expect(states.map((state) => ko(`lado.task.state.${state}` as const))).toEqual(["대기 중", "시작하는 중", "실행 중", "실패", "완료"]);
	});
});

// Every code the local setup routes, the session launches and the desktop
// app's main process send (backend/internal/service/ladosetup, ladopolicy and
// httpd/controllers/lado_setup.go; src/main/lado-presence.ts).
const setupCodes = [
	"LADO_SETUP_UNAVAILABLE",
	"LADO_SETUP_NOT_FOUND",
	"LADO_SETUP_SCOPE_INVALID",
	"LADO_SETUP_ADOPTION_INVALID",
	"LADO_SETUP_NOT_ADOPTABLE",
	"LADO_SETUP_CHANGED",
	"LADO_SETUP_OS_UNVERIFIED",
	"LADO_SETUP_TOOL_RUNNING",
	"LADO_SETUP_ADOPTION_FAILED",
	"LADO_SETUP_HOOK_PATH_MOVED",
	"LADO_SETUP_ALREADY_RESTORED",
	"LADO_SETUP_RESTORE_FAILED",
	"LADO_SETUP_DRIFT_UNREADABLE",
	"LADO_SETUP_ITEM_CHANGED",
	"LADO_SETUP_CHANGE_INVALID",
	"LADO_SETUP_CONTENT_INVALID",
	"LADO_SETUP_LOGIN_KEY",
	"LADO_SETUP_ITEM_EXISTS",
	"LADO_SETUP_FOLDER_ITEM",
	"LADO_SETUP_CONFLICT_NOT_FOUND",
	"LADO_SETUP_CONFLICT_NOT_ACCEPTABLE",
	"LADO_SETUP_HOME_FAILED",
	"LADO_SETUP_CODEX_FAILED",
	"LADO_SETUP_LOAD_FAILED",
	"LADO_SETUP_ADOPTION_ID_INVALID",
	"INVALID_JSON",
	"LADO_SETUP_DRIFT_PENDING",
	"LADO_SETUP_PATH_USED_IN_PLACE",
	"LADO_SETUP_PAIR_REQUIRED",
	"LADO_SETUP_ROOT_IS_LINK",
	"LADO_PRESENCE_ANSWER_UNREADABLE",
];

// Why the inventory does not adopt an entry (backend/internal/domain/lado_setup.go)
// and why an adoption or a change refuses one (ladosetup adopt.go, changes.go).
const setupReasons = [
	"credentials",
	"login_key",
	"app_state",
	"plugins_stay",
	"tool_state",
	"no_tui_path",
	"deprecated",
	"inline_table",
	"literal_credentials",
	"name_unsupported",
	"unknown_location",
	"worktrees_do_not_load",
	"ao_sets_per_session",
	"repo_tracked",
	"managed_settings",
	"symlink",
	"unreadable",
	"not_found",
	"already_managed",
	"unknown",
	"missing",
	"not_taken",
	"invalid",
	"not_for_tool",
	"not_created",
	"not_text",
	"too_large",
	"not_json",
	"not_object",
	"front_matter",
	"server_shape",
	"root_is_link",
	"provider_login_env",
];

// The conflict checks (backend/internal/service/ladosetup/conflicts.go).
const setupConflicts = [
	"LADO_SETUP_ALLOWS_PROTECTED",
	"LADO_SETUP_MCP_NAME_TAKEN",
	"LADO_SETUP_SKILL_NAME_TAKEN",
	"LADO_SETUP_ENV_RESERVED",
	"LADO_SETUP_DENIES_AO",
	"LADO_SETUP_HOOK_PATH_MOVED",
	"LADO_SETUP_DENIES_GIT",
	"LADO_SETUP_HOOK_MAY_BLOCK_TOOLS",
	"LADO_SETUP_HOOK_ADDS_PROMPT_TEXT",
	"LADO_SETUP_DEFAULT_MODE_ABOVE_CEILING",
	"LADO_SETUP_HOOK_SHARES_AO_EVENT",
	"LADO_SETUP_PROJECT_OVERRIDES",
	"LADO_SETUP_PLUGIN_HOOKS_UNREADABLE",
	"LADO_SETUP_PATH_USED_IN_PLACE",
];

const setupKinds = ["instructions", "setting", "skill", "agent", "command", "output_style", "hook_script", "mcp_server"];
const restoreStatuses = ["restored", "restored_beside", "key_kept", "failed", "skipped_deleted"];
const setupWarnings = [
	"LADO_SETUP_DIRECT_USE_STOPS",
	"LADO_SETUP_BASELINE_FAILED",
	"LADO_SETUP_MANAGED_WRITE_FAILED",
	"LADO_SETUP_PREVIEW_INCOMPLETE",
];

// Every detail a setup message can name, so no placeholder stays unfilled.
const setupDetails = {
	tool: "claude-code",
	kind: "mcp_server",
	name: "search",
	reason: "literal_credentials",
	stage: "items",
	item: "item-1",
	key: "apiKeyHelper",
	path: "hooks/check.sh",
	field: "baseVersion",
	limit: 1048576,
	sessions: [{ id: "demo-7", tool: "claude-code" }],
	processes: [{ pid: 4242, name: "codex", tool: "codex" }],
	tools: ["claude-code", "codex"],
	pair: "AGENTS.override.md",
};

// LADO fork: local setup's errors, reasons, conflicts and warnings in the
// developer's language (step 7).
describe("LADO local setup errors", () => {
	const daemon = "The daemon's English text";
	const en = createFullAppI18n("en").t;
	const ko = createFullAppI18n("ko").t;

	it("translates every setup code in every language", () => {
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			for (const code of setupCodes) {
				const text = ladoErrorText(t, new LadoApiError(daemon, code, setupDetails));
				expect(text, `${locale} ${code}`).not.toBe(daemon);
				expect(text, `${locale} ${code}`).not.toMatch(/^lado\./);
				expect(text, `${locale} ${code}`).not.toMatch(/{{|}}/);
			}
		}
		expect(ladoErrorText(en, new LadoApiError(daemon, "INVALID_JSON"))).toBe(en("lado.error.internal"));
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_SETUP_ADOPTION_ID_INVALID"))).toBe(en("lado.error.setupNotFound"));
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_SETUP_PAIR_REQUIRED", { name: "AGENTS.md", pair: "AGENTS.override.md" }))).toBe(
			"Codex reads AGENTS.md and AGENTS.override.md together, so adopt both with the same action.",
		);
		expect(
			ladoErrorText(en, new LadoApiError(daemon, "LADO_SETUP_PATH_USED_IN_PLACE", { key: "env.HELPER", path: "~/.claude/bin/helper.sh", origin: "x" })),
		).toBe("env.HELPER stays where it is and names ~/.claude/bin/helper.sh, which would move. Move it too, or keep the file in place.");
		// A code from a newer daemon shows the daemon's own words.
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_SETUP_SOMETHING_NEW"))).toBe(daemon);
	});

	it("names the sessions and programs to close as one line", () => {
		const running = new LadoApiError(daemon, "LADO_SETUP_TOOL_RUNNING", {
			sessions: [
				{ id: "demo-7", tool: "claude-code" },
				{ id: "demo-9", tool: "codex" },
			],
			processes: [{ pid: 4242, name: "claude", tool: "claude-code" }],
		});
		expect(ladoErrorText(en, running)).toBe(
			"Close these Claude Code and Codex sessions and programs, then try again: demo-7 (Claude Code), demo-9 (Codex), claude (PID 4242)",
		);
		expect(ladoErrorText(ko, running)).toBe(
			"다음 Claude Code·Codex 세션과 프로그램을 닫은 뒤 다시 시도하세요: demo-7 (Claude Code), demo-9 (Codex), claude (PID 4242)",
		);
		// Entries that are not objects are left out.
		expect(
			ladoErrorText(en, new LadoApiError(daemon, "LADO_SETUP_TOOL_RUNNING", { sessions: ["demo-7"], processes: [{ pid: 7, name: "codex" }] })),
		).toBe("Close these Claude Code and Codex sessions and programs, then try again: codex (PID 7)");
	});

	it("says why an entry or a change is refused, with the field and limit it names", () => {
		expect(
			ladoErrorText(en, new LadoApiError(daemon, "LADO_SETUP_NOT_ADOPTABLE", { tool: "codex", kind: "mcp_server", name: "search", reason: "literal_credentials" })),
		).toBe("LADO cannot adopt search. It holds a secret in plain text, which would end up on a command line.");
		expect(ladoErrorText(ko, new LadoApiError(daemon, "LADO_SETUP_NOT_ADOPTABLE", { name: "review", reason: "already_managed" }))).toBe(
			"LADO가 review 항목을 채택할 수 없습니다. LADO가 이미 같은 이름의 항목을 관리합니다.",
		);
		expect(
			ladoErrorText(en, new LadoApiError(daemon, "LADO_SETUP_CHANGE_INVALID", { op: "edit", field: "baseVersion", reason: "missing" })),
		).toBe("LADO cannot make this setup change. baseVersion is missing.");
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_SETUP_CONTENT_INVALID", { reason: "too_large", limit: 1048576 }))).toBe(
			"This content does not fit the item. The content is larger than 1048576 bytes.",
		);
		// The desktop app refuses a change without details: no reason, no trailing space.
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_SETUP_CHANGE_INVALID"))).toBe("LADO cannot make this setup change.");
		// A reason from a newer daemon shows as is.
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_SETUP_CONTENT_INVALID", { reason: "something_new" }))).toBe(
			"This content does not fit the item. something_new",
		);
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_SETUP_LOGIN_KEY", { key: "apiKeyHelper" }))).toBe(
			"Logins stay where Claude Code keeps them, so LADO does not manage apiKeyHelper.",
		);
		// Other codes' reasons stay the daemon's words.
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_ISSUE_CREATE_FAILED", { reason: "missing" }))).toBe(
			"Could not create the issue: missing",
		);
	});

	it("says by its stage what a stopped adoption or restore did with the files", () => {
		const adoption = (details: Record<string, unknown>) => ladoErrorText(en, new LadoApiError(daemon, "LADO_SETUP_ADOPTION_FAILED", details));
		expect(adoption({ stage: "copy", adoption: "adoption-1" })).toBe(
			"The adoption stopped before anything was removed. Your files are where they were.",
		);
		expect(adoption({ stage: "remove", adoption: "adoption-1", state: "partial", root: "claude_dir", path: "skills/review" })).toBe(
			"The adoption stopped while removing the originals. What was moved is managed now, and Restore puts it back.",
		);
		expect(adoption({ stage: "record", adoption: "adoption-1" })).toBe(
			"LADO could not record the adoption, so it put back what it had removed.",
		);
		const restore = (details: Record<string, unknown>) => ladoErrorText(en, new LadoApiError(daemon, "LADO_SETUP_RESTORE_FAILED", details));
		expect(restore({ stage: "manifest", adoption: "adoption-1" })).toBe(
			"LADO cannot read this adoption's backup as it was written, so it restored nothing.",
		);
		expect(restore({ stage: "put_back", path: "CLAUDE.md" })).toBe(
			"LADO could not put back CLAUDE.md. What it put back stays where it is; restore again to finish the rest.",
		);
		expect(restore({ stage: "record" })).toBe("LADO put back the originals but could not record the restore. Restore again to record it.");
		// What LADO could not put back after it failed to record is named, with the way back.
		expect(adoption({ stage: "record", state: "partial", putBackFailed: ["skills/review", ".claude.json#mcpServers.search"] })).toBe(
			"LADO could not record the adoption and could not put these back: skills/review, .claude.json#mcpServers.search. Restore the adoption under Adoptions.",
		);
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			const texts = [
				ladoErrorText(t, new LadoApiError(daemon, "LADO_SETUP_ADOPTION_FAILED", { stage: "copy" })),
				ladoErrorText(t, new LadoApiError(daemon, "LADO_SETUP_ADOPTION_FAILED", { stage: "remove", state: "partial" })),
				ladoErrorText(t, new LadoApiError(daemon, "LADO_SETUP_ADOPTION_FAILED", { stage: "record" })),
			];
			expect(new Set(texts).size, locale).toBe(3);
		}
	});

	it("words every reason, kind, restore status and warning in every language", () => {
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			for (const reason of setupReasons) {
				const text = ladoSetupReasonText(t, reason, { field: "name", limit: 1048576 });
				expect(text, `${locale} ${reason}`).not.toBe(reason);
				expect(text, `${locale} ${reason}`).not.toMatch(/^lado\.|{{/);
			}
			for (const [values, label] of [
				[setupKinds, ladoSetupKindLabel],
				[restoreStatuses, ladoSetupRestoreStatusText],
				[setupWarnings, ladoSetupWarningText],
			] as const) {
				for (const value of values) {
					const text = label(t, value);
					expect(text, `${locale} ${value}`).not.toBe(value);
					expect(text, `${locale} ${value}`).not.toMatch(/^lado\./);
				}
			}
		}
		expect(ladoSetupReasonText(en, "worktrees_do_not_load")).toBe("AO worktrees do not load this file.");
		expect(ladoSetupReasonText(ko, "plugins_stay")).toBe(
			"플러그인은 Claude Code가 설치한 곳에 그대로 둡니다. 어떤 플러그인을 켤지는 enabledPlugins 설정을 채택해 관리하세요.",
		);
		expect(ladoSetupKindLabel(ko, "hook_script")).toBe("hook 스크립트");
		expect(ladoSetupRestoreStatusText(en, "restored_beside")).toBe("Put beside what is there now");
		expect(ladoSetupRestoreStatusText(en, "skipped_deleted")).toBe("Deleted in LADO, not put back");
		expect(ladoSetupRestoreNoteText(ko, "kept_in_lado")).toBe("이후 버전은 LADO에 남음");
		expect(ladoSetupRestoreNoteText(en, "")).toBe("");
		expect(ladoSetupReasonText(en, "root_is_link")).toBe(
			"Its tool folder or settings file is a symbolic link, and LADO never adopts through a link.",
		);
		expect(ladoSetupWarningText(ko, "LADO_SETUP_DIRECT_USE_STOPS")).toBe(
			"이 앱 밖에서 쓰는 Claude Code와 Codex는 옮긴 항목을 더 이상 불러오지 않습니다.",
		);
		// None reads empty; values from a newer daemon show as is.
		expect(ladoSetupReasonText(en, undefined)).toBe("");
		expect(ladoSetupReasonText(en, "something_new")).toBe("something_new");
		expect(ladoSetupKindLabel(en, "something_new")).toBe("something_new");
		expect(ladoSetupRestoreStatusText(en, "something_new")).toBe("something_new");
		expect(ladoSetupWarningText(en, "LADO_SETUP_SOMETHING_NEW")).toBe("LADO_SETUP_SOMETHING_NEW");
	});

	it("words every conflict with what it names, and the plugin whose hook it is", () => {
		const details = {
			key: "AO_SESSION",
			rule: "Bash(git push:*)",
			event: "PreToolUse",
			matcher: "Bash",
			path: "hooks/check.sh",
			plugin: "",
			mode: "bypassPermissions",
			ceiling: "auto",
			item: "item-1",
			commands: "git push, git reset",
		};
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			for (const code of setupConflicts) {
				const text = ladoSetupConflictText(t, { code, details });
				expect(text, `${locale} ${code}`).not.toBe(code);
				expect(text, `${locale} ${code}`).not.toMatch(/^lado\.|{{/);
			}
		}
		expect(ladoSetupConflictText(en, { code: "LADO_SETUP_DEFAULT_MODE_ABOVE_CEILING", details })).toBe(
			"The default permission mode, Bypass permissions, is above the permission ceiling, Auto.",
		);
		expect(ladoSetupConflictText(en, { code: "LADO_SETUP_DENIES_GIT", details: { rule: "Bash(git push:*)", item: "item-1" } })).toBe(
			"The permission rule Bash(git push:*) denies git or gh, which workers need for branches and pull requests.",
		);
		expect(
			ladoSetupConflictText(en, { code: "LADO_SETUP_HOOK_SHARES_AO_EVENT", details: { event: "Stop", plugin: "acme@market", item: "item-1" } }),
		).toBe("A hook runs on Stop, where AO runs its own hook too. From the plugin acme@market.");
		expect(ladoSetupConflictText(en, { code: "LADO_SETUP_PLUGIN_HOOKS_UNREADABLE", details: { plugin: "acme@market" } })).toBe(
			"LADO could not read the hooks of the plugin acme@market, so it did not check them.",
		);
		expect(ladoSetupConflictText(ko, { code: "LADO_SETUP_ENV_RESERVED", details: { key: "AO_SESSION" } })).toBe(
			"env 설정이 AO가 세션마다 정하는 AO_SESSION 변수를 설정합니다.",
		);
		expect(
			ladoSetupConflictText(en, {
				code: "LADO_SETUP_ALLOWS_PROTECTED",
				details: { rule: "Bash(git:*)", commands: "git push, git update-ref, git merge, git reset", item: "item-1" },
			}),
		).toBe(
			"The allow rule Bash(git:*) lets workers run git push, git update-ref, git merge, git reset, which LADO's protected rules forbid. " +
				"LADO enforces those rules elsewhere, so you can accept it.",
		);
		expect(ladoSetupConflictText(ko, { code: "LADO_SETUP_ALLOWS_PROTECTED", details: { rule: "Bash(*)", commands: "gh pr merge" } })).toBe(
			"허용 규칙(Bash(*))이 LADO의 보호 규칙이 금지하는 명령을 허용합니다: gh pr merge. LADO가 다른 곳에서 막으므로 수락할 수 있습니다.",
		);
		// A code from a newer daemon shows as is.
		expect(ladoSetupConflictText(en, { code: "LADO_SETUP_SOMETHING_NEW" })).toBe("LADO_SETUP_SOMETHING_NEW");
		// The rules that apply list setup conflicts among their problems.
		expect(ladoPolicyProblemText(en, { code: "LADO_SETUP_MCP_NAME_TAKEN", rules: [], details: { item: "item-1" } })).toBe(
			"An MCP server named ao takes the name of AO's own tool server.",
		);
	});
});

// Every code the verification, integration and protected paths routes, the
// merge gate and the desktop app's main process send (backend/internal/service/ladoverify,
// ladoproject, ladopolicy and httpd/controllers/lado_verify.go; src/main/lado-presence.ts).
const verifyCodes = [
	"LADO_INTEGRATION_NOT_READY",
	"LADO_INTEGRATION_HEAD_CHANGED",
	"LADO_VERIFICATION_CHANGED",
	"LADO_INTEGRATION_ALREADY_APPROVED",
	"LADO_INTEGRATION_ACK_MISMATCH",
	"LADO_VERIFY_UNAVAILABLE",
	"LADO_VERIFY_FAILED",
	"LADO_EXECUTION_NO_PR",
	"LADO_CHECK_RUN_NOT_FOUND",
	"LADO_CHECK_COMMANDS_INVALID",
	"LADO_PROTECTED_PATHS_INVALID",
	"LADO_INTEGRATION_APPROVAL_REQUIRED",
	"LADO_MERGE_GATE_FAILED",
	"LADO_SESSION_ID_INVALID",
	// The review fixes of #15.
	"LADO_INTEGRATION_TARGET_CHANGED",
	"LADO_INTEGRATION_NOT_APPROVED",
	"LADO_CHECK_COMMANDS_CHANGED",
	// A workspace task's pull requests across repositories (#64).
	"LADO_INTEGRATION_PRS_CHANGED",
	"LADO_INTEGRATION_MERGE_ORDER",
	// AO's merge route, with or without the blockers (#21).
	"PR_PRECONDITIONS_UNMET",
	// The integration approval's choice and the Merge button (#31):
	// backend/internal/service/ladomerge/request.go.
	"LADO_INTEGRATION_MERGE_MODE_REQUIRED",
	"LADO_INTEGRATION_MERGE_MODE_FIXED",
	"LADO_INTEGRATION_DB_CHANGE_UNREADABLE",
	"LADO_MERGE_NOT_FOUND",
	"LADO_MERGE_NOT_REQUESTABLE",
	"LADO_MERGE_PREFLIGHT_BLOCKED",
	"LADO_MERGE_HEAD_CHANGED",
	"LADO_MERGE_PREFLIGHT_UNAVAILABLE",
];

// LADO fork: verification, check commands, protected paths, the integration
// approval and the merge gate in the developer's language (step 8).
describe("LADO verification errors", () => {
	const daemon = "The daemon's English text";
	const en = createFullAppI18n("en").t;
	const ko = createFullAppI18n("ko").t;
	const details = {
		reasons: ["checks_pending", "commands_failed"],
		headSha: "a".repeat(40),
		currentHeadSha: "1234567890abcdef1234567890abcdef12345678",
		index: 1,
		field: "name",
		reason: "duplicate",
		required: ["outside_plan"],
		given: [],
		sessionId: "demo-7",
	};

	it("translates every verification code in every language", () => {
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			for (const code of verifyCodes) {
				const text = ladoErrorText(t, new LadoApiError(daemon, code, code === "LADO_PROTECTED_PATHS_INVALID" ? { index: 1, reason: "invalid" } : details));
				expect(text, `${locale} ${code}`).not.toBe(daemon);
				expect(text, `${locale} ${code}`).not.toMatch(/^lado\.|{{|}}/);
			}
		}
	});

	it("names what holds an integration back, the new head, and the merge gate's refusal", () => {
		const notReady = new LadoApiError(daemon, "LADO_INTEGRATION_NOT_READY", { reasons: ["checks_pending", "commands_failed"] });
		expect(ladoErrorText(en, notReady)).toBe("LADO cannot approve this integration yet: Waiting for required checks; A check command failed.");
		expect(ladoErrorText(ko, notReady)).toBe("아직 통합을 승인할 수 없습니다: 필수 검사를 기다리는 중; 검사 명령이 실패함.");
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_INTEGRATION_HEAD_CHANGED", details))).toBe(
			"The pull request has a new head, 1234567. LADO verifies it before you approve.",
		);
		expect(ladoErrorText(ko, new LadoApiError(daemon, "LADO_INTEGRATION_APPROVAL_REQUIRED", { prUrl: "x", headSha: "y", sessionId: "demo-7" }))).toBe(
			"병합하기 전에 LADO에서 이 head의 통합을 승인하세요.",
		);
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_EXECUTION_NO_PR", { sessionId: "demo-7" }))).toBe(
			"This run has no open pull request to integrate.",
		);
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_VERIFY_FAILED"))).toBe(en("lado.error.internal"));
		// The review fixes of #15: a base changed on the host and a list that moved on.
		expect(
			ladoErrorText(en, new LadoApiError(daemon, "LADO_INTEGRATION_TARGET_CHANGED", { approvedTarget: "main", currentTarget: "release" })),
		).toBe("The pull request now merges into release, not main. Review it again, then approve its integration.");
		expect(ladoErrorText(ko, new LadoApiError(daemon, "LADO_CHECK_COMMANDS_CHANGED", { checkCommandsSha256: "a".repeat(64) }))).toBe(
			"검사 명령을 연 뒤에 목록이 바뀌었습니다. 지금 목록을 확인한 뒤 다시 바꾸세요.",
		);
		expect(ladoErrorText(en, new LadoApiError(daemon, "LADO_SESSION_ID_INVALID"))).toBe(en("lado.error.executionNotFound"));
	});

	it("names the check command row and its problem, or the problem of the whole list", () => {
		const invalid = (problem: Record<string, unknown>) => new LadoApiError(daemon, "LADO_CHECK_COMMANDS_INVALID", problem);
		expect(ladoErrorText(en, invalid({ index: 1, field: "name", reason: "duplicate" }))).toBe("Check command 2: Another command has this name.");
		expect(ladoErrorText(ko, invalid({ index: 0, field: "command", reason: "required" }))).toBe("검사 명령 1: 실행할 명령을 입력하세요.");
		expect(ladoErrorText(en, invalid({ index: 10, field: "", reason: "too_many" }))).toBe("Add at most 10 check commands.");
		// A command is one line (S2 of #15): the problem names the character and where it stands.
		expect(ladoErrorText(en, invalid({ index: 1, field: "command", reason: "control_character", position: 14, character: "U+000A" }))).toBe(
			"Check command 2: The command has a control character (U+000A, character 14). Write it on one line.",
		);
		expect(ladoErrorText(ko, invalid({ index: 0, field: "command", reason: "bidi_control", position: 9, character: "U+202E" }))).toBe(
			"검사 명령 1: 명령에 글자 방향 제어 문자가 있습니다(U+202E, 9번째 글자). 실행할 내용을 숨길 수 있으니 지우세요.",
		);
		expect(ladoErrorText(en, invalid({ index: -1, field: "checkTimeoutMinutes", reason: "invalid" }))).toBe(
			"Choose a time limit between 5 and 120 minutes.",
		);
		// A problem from a newer daemon shows the daemon's own words.
		expect(ladoErrorText(en, invalid({ index: 0, field: "name", reason: "something_new" }))).toBe(daemon);
		const problems = [
			["name", "required"],
			["name", "too_long"],
			["name", "invalid"],
			["name", "duplicate"],
			["command", "required"],
			["command", "too_long"],
			["command", "invalid"],
			["command", "control_character"],
			["command", "bidi_control"],
			["", "too_many"],
			["checkTimeoutMinutes", "invalid"],
		];
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			const texts = problems.map(([field, reason]) => ladoCheckCommandProblemText(t, { field, reason }));
			for (const text of texts) expect(text, locale).not.toMatch(/^lado\.|^$/);
			expect(new Set(texts).size, locale).toBe(problems.length);
		}
		expect(ladoCheckCommandProblemText(en, { field: "name", reason: "something_new" })).toBe("");
	});

	it("names the protected path and its problem, or a rule that takes no paths", () => {
		const invalid = (problem: Record<string, unknown>) => new LadoApiError(daemon, "LADO_PROTECTED_PATHS_INVALID", problem);
		expect(ladoErrorText(en, invalid({ index: 2, reason: "invalid" }))).toBe(
			"Protected path 3: Use a relative path or pattern, without .., a leading / or a backslash.",
		);
		expect(ladoErrorText(ko, invalid({ index: 0, reason: "required" }))).toBe("보호 경로 1: 경로나 패턴을 입력하세요.");
		expect(ladoErrorText(en, invalid({ index: 50, reason: "too_many" }))).toBe("Use at most 50 protected paths.");
		expect(ladoErrorText(en, invalid({ rule: "agent.permission.ceiling" }))).toBe("Only the Protected paths rule takes paths.");
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			for (const reason of ["required", "too_many", "invalid"]) {
				expect(ladoProtectedPathProblemText(t, { reason }), `${locale} ${reason}`).not.toMatch(/^lado\.|^$/);
			}
		}
	});

	it("words the verification reasons in Korean and English", () => {
		expect(ladoReasonText(en, "verifying")).toBe("LADO is verifying the pull request's head");
		expect(ladoReasonText(ko, "verifying")).toBe("LADO가 풀 리퀘스트 head를 검증하는 중");
		expect(ladoReasonText(en, "worktree_not_at_head")).toBe("Waiting for the worktree to match the PR head");
		expect(ladoReasonText(ko, "worktree_dirty")).toBe("워크트리의 커밋 안 된 파일이 정리되기를 기다리는 중");
		expect(ladoReasonText(ko, "commit_messages_failed")).toBe("커밋 메시지가 한국어가 아님");
		expect(ladoReasonText(en, "merged_without_approval")).toBe("Merged without an integration approval");
		expect(ladoReasonText(ko, "status_not_posted")).toBe("LADO가 아직 통합 상태를 게시하지 못함");
		// A refused plan approval also names verification and integration.
		expect(en("lado.error.taskRunning")).toContain("verifying or integrating");
	});
});

// LADO's merge of an approved head (#31).
describe("LADO merge errors", () => {
	it("names why LADO's check before the merge stopped it", () => {
		const error = new LadoApiError("blocked", "LADO_MERGE_PREFLIGHT_BLOCKED", {
			reasons: ["head_changed", "LADO_INTEGRATION_REVOKED", "something_new"],
		});
		expect(ladoErrorText(createFullAppI18n("en").t, error)).toBe(
			"LADO did not merge: The pull request has another head now. Approve the new head first; " +
				"LADO revoked the integration approval of this head because the base moved under it. Approve a new head; something_new.",
		);
		expect(ladoErrorText(createFullAppI18n("ko").t, new LadoApiError("blocked", "LADO_MERGE_PREFLIGHT_BLOCKED", { reasons: ["head_changed"] }))).toBe(
			"병합 전 확인이 어긋나 병합하지 않았습니다: PR의 head가 바뀌었습니다. 새 head를 먼저 승인하세요.",
		);
	});

	it("reads where LADO's merge stands as the run's reason", () => {
		const ko = createFullAppI18n("ko").t;
		expect(ladoReasonText(ko, "merge_waiting")).toBe("승인됨 · 병합 대기");
		expect(ladoReasonText(ko, "merge_failed")).toBe("LADO의 병합 실패");
		expect(ladoReasonText(createFullAppI18n("en").t, "merging")).toBe("LADO is merging");
	});
});

// A workspace task's pull requests across repositories (#64).
describe("LADO multi-repository errors", () => {
	it("names the PRs a merge waits for by number", () => {
		const error = new LadoApiError("merge them in order", "LADO_INTEGRATION_MERGE_ORDER", {
			prUrl: "https://github.com/acme/front/pull/5",
			waitingFor: ["https://github.com/acme/back/pull/3", "https://gitlab.example.com/gitlab/group/api/-/merge_requests/12"],
		});
		expect(ladoErrorText(createFullAppI18n("en").t, error)).toBe("The plan merges the task's pull requests in order: merge #3, #12 first.");
		expect(ladoErrorText(createFullAppI18n("ko").t, error)).toBe("계획이 정한 순서대로 작업의 PR을 병합합니다. #3, #12을(를) 먼저 병합하세요.");
	});

	it("says a task's PRs changed since the developer saw them", () => {
		const error = new LadoApiError("changed", "LADO_INTEGRATION_PRS_CHANGED", { prUrls: [], currentPrUrls: [] });
		expect(ladoErrorText(createFullAppI18n("en").t, error)).toBe(
			"The task's pull requests changed. Review them again, then approve the task's integration.",
		);
	});

	it("reads pr_missing as a reason that holds the task", () => {
		expect(ladoReasonText(createFullAppI18n("en").t, "pr_missing")).toBe("Waiting for a pull request in each repository");
		expect(ladoReasonText(createFullAppI18n("ko").t, "pr_missing")).toBe("저장소별 PR 대기");
		const notReady = new LadoApiError("not ready", "LADO_INTEGRATION_NOT_READY", { reasons: ["pr_missing"] });
		expect(ladoErrorText(createFullAppI18n("en").t, notReady)).toBe(
			"LADO cannot approve this integration yet: Waiting for a pull request in each repository.",
		);
	});
});

// LADO fork: why AO refuses a merge and what a GitLab branch lacks (#21).
describe("LADO merge refusals and GitLab protection", () => {
	const daemon = "PR merge preconditions are not met";
	const en = createFullAppI18n("en").t;
	const ko = createFullAppI18n("ko").t;
	const refused = (blockers?: unknown) => new LadoApiError(daemon, "PR_PRECONDITIONS_UNMET", blockers === undefined ? undefined : { blockers });
	const blockerNames = [
		"merged",
		"closed",
		"draft",
		"ci_failing",
		"ci_pending",
		"ci_unknown",
		"ci_no_pipeline",
		"changes_requested",
		"unresolved_comments",
		"not_mergeable",
		"head_mismatch",
		"review_partial",
	];
	const gitlabParts = ["protected_branch", "push_access", "force_push", "pipeline_must_succeed", "skipped_pipeline", "integration_status"];

	it("says a head without a CI pipeline and without LADO's approval cannot merge", () => {
		expect(ladoErrorText(en, refused(["ci_no_pipeline"]))).toBe(
			"This commit has no CI pipeline and no integration approval in LADO, so it cannot be merged.",
		);
		expect(ladoErrorText(ko, refused(["ci_no_pipeline"]))).toBe("이 커밋에는 CI 파이프라인이 없고 LADO 통합 승인도 없어 병합할 수 없습니다.");
	});

	it("names every blocker, and the host's own refusal", () => {
		expect(ladoErrorText(en, refused(["not_mergeable"]))).toBe("The pull request cannot be merged yet: the host is blocking the merge.");
		expect(ladoErrorText(ko, refused(["not_mergeable"]))).toBe("아직 PR을 병합할 수 없습니다: 호스트가 병합을 막고 있음.");
		// A missing pipeline with another blocker is no longer the pipeline's alone.
		expect(ladoErrorText(en, refused(["ci_no_pipeline", "not_mergeable"]))).toBe(
			"The pull request cannot be merged yet: this commit has no CI pipeline; the host is blocking the merge.",
		);
		expect(ladoErrorText(en, refused(["ci_failing", "unresolved_comments"]))).toBe(
			"The pull request cannot be merged yet: CI failed; review comments are unresolved.",
		);
		// A blocker from a newer daemon reads as the daemon names it.
		expect(ladoErrorText(en, refused(["ci_pending", "new_blocker"]))).toBe("The pull request cannot be merged yet: CI is still running; new_blocker.");
	});

	it("words a refusal without blockers on its own", () => {
		for (const blockers of [undefined, [], "ci_no_pipeline", [1, null]]) {
			expect(ladoErrorText(en, refused(blockers))).toBe("The pull request's merge conditions are not met yet.");
		}
	});

	it("words every blocker and GitLab part in every language", () => {
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			for (const blocker of blockerNames) {
				const text = ladoMergeBlockerText(t, blocker);
				expect(text, `${locale} ${blocker}`).not.toBe(blocker);
				expect(text, `${locale} ${blocker}`).not.toMatch(/^lado\.|{{|}}/);
				expect(ladoErrorText(t, refused([blocker])), `${locale} ${blocker}`).not.toMatch(/^lado\.|{{|}}|^PR merge/);
			}
			for (const part of gitlabParts) {
				const text = ladoProtectionPartText(t, part);
				expect(text, `${locale} ${part}`).not.toBe(part);
				expect(text, `${locale} ${part}`).not.toMatch(/^lado\./);
			}
			expect(t("lado.protection.guideGitlab"), locale).toContain("<code>api</code>");
			expect(t("lado.verify.protection.unprotectedGitlab", { missing: "X" }), locale).toContain("X");
		}
	});

	it("names what a GitLab branch lacks", () => {
		expect(gitlabParts.map((part) => ladoProtectionPartText(en, part))).toEqual([
			"Protected branch",
			"Pushes allowed to no one",
			"Force pushes blocked",
			"Pipelines must succeed",
			"Skipped pipelines not counted as successful",
			"LADO's lado/integration status",
		]);
		expect(ladoProtectionPartText(ko, "integration_status")).toBe("LADO의 lado/integration 상태 게시");
	});
});

describe("LADO account limit errors", () => {
	it("translates the release refusals in every language", () => {
		const daemon = "The daemon's English text";
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			for (const code of ["LADO_ACCOUNT_LIMIT_NOT_FOUND", "LADO_ACCOUNT_LIMIT_NOT_ACTIVE"]) {
				const text = ladoErrorText(t, new LadoApiError(daemon, code));
				expect(text, `${locale} ${code}`).not.toBe(daemon);
				expect(text, `${locale} ${code}`).not.toMatch(/^lado\.|{{|}}/);
			}
		}
		const ko = createFullAppI18n("ko").t;
		expect(ladoErrorText(ko, new LadoApiError(daemon, "LADO_ACCOUNT_LIMIT_NOT_FOUND"))).toBe("LADO 에 이 계정의 사용 한도 기록이 없습니다.");
		expect(ladoErrorText(ko, new LadoApiError(daemon, "LADO_ACCOUNT_LIMIT_NOT_ACTIVE"))).toBe("이 계정의 사용 한도는 이미 풀렸거나 리셋 시각이 지났습니다.");
	});
});

// Every code phone approval's loopback routes send
// (backend/internal/service/ladophone, httpd/controllers/lado_phone.go), and
// the one the desktop app's main process sends before it reaches the daemon.
const phoneCodes = [
	"LADO_PHONE_CODE_INVALID",
	"LADO_PHONE_CREDENTIAL_INVALID",
	"LADO_PHONE_ENROLL_CLOSED",
	"LADO_PHONE_FUNNEL_ON",
	"LADO_PHONE_NOT_LISTENING",
	"LADO_PHONE_OFF",
	"LADO_PHONE_PAIRING_CODE_WRONG",
	"LADO_PHONE_PAIRING_LOCKED",
	"LADO_PHONE_PAIRING_NOT_FOUND",
	"LADO_PHONE_PASSKEY_EXISTS",
	"LADO_PHONE_PASSKEY_NOT_FOUND",
	"LADO_PHONE_PORT_TAKEN",
	"LADO_PHONE_PROOF_REFUSED",
	"LADO_PHONE_READ_FAILED",
	"LADO_PHONE_SAVE_FAILED",
	"LADO_PHONE_SERVE_FAILED",
	"LADO_PHONE_SOCKET_FAILED",
	"LADO_PHONE_TAILSCALED_SAME_USER",
	"LADO_PHONE_TAILSCALE_UNAVAILABLE",
	"LADO_PHONE_UNSUPPORTED",
];

describe("LADO phone approval errors", () => {
	it("translates every phone approval code in every language", () => {
		const daemon = "The daemon's English text";
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			for (const code of phoneCodes) {
				const text = ladoErrorText(t, new LadoApiError(daemon, code, { port: 8444, remaining: 3 }));
				expect(text, `${locale} ${code}`).not.toBe(daemon);
				expect(text, `${locale} ${code}`).not.toMatch(/^lado\.|{{|}}/);
			}
		}
	});

	it("names the serve port the daemon could not use", () => {
		const ko = createFullAppI18n("ko").t;
		const en = createFullAppI18n("en").t;
		expect(ladoErrorText(en, new LadoApiError("x", "LADO_PHONE_PORT_TAKEN", { port: 8444 }))).toContain("8444");
		expect(ladoErrorText(ko, new LadoApiError("x", "LADO_PHONE_FUNNEL_ON", { port: 8444 }))).toBe(
			"포트 8444 에 Tailscale Funnel 이 켜져 있습니다. 먼저 끄세요.",
		);
	});
});

describe("LADO chat retention errors (issue #110)", () => {
	it("words every refusal in each language with the range it names", () => {
		const daemon = "The daemon's English text";
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			for (const code of ["INVALID", "CONFIRM_REQUIRED", "BUSY", "STOPPING", "COMPACT_TOO_LARGE", "COMPACT_DISK_LOW", "LOAD_FAILED", "SAVE_FAILED"]) {
				const text = ladoErrorText(t, new LadoApiError(daemon, `LADO_CHAT_RETENTION_${code}`, { minDays: 7, maxDays: 365 }));
				expect(text, `${locale} ${code}`).not.toBe(daemon);
				expect(text, `${locale} ${code}`).not.toMatch(/^lado\.|{{|}}/);
			}
		}
		const ko = createFullAppI18n("ko").t;
		expect(ladoErrorText(ko, new LadoApiError(daemon, "LADO_CHAT_RETENTION_INVALID", { minDays: 7, maxDays: 365 }))).toBe(
			"보관 기간은 7일에서 365일 사이여야 합니다.",
		);
	});
});
