// LADO human-presence approvals shared by Electron main, preload and the
// renderer (docs/LJY-PRD/adr/0002-human-presence-approval-channel.md). The
// renderer names the plan revision, the rule and mode or protected paths, the
// project and its mode or check commands, the setup entries to adopt, the
// adoption to restore, the setup change, the run whose integration to
// approve or whose approved pull request to merge (#31), the Claude in Chrome
// setting, the LADO worker tools setting (#67), or a repository's production
// database change settings and a pull request's SQL to apply (#97), or the
// relay of a terminal orchestrator to send to a worker (#41), and nothing
// else.
// Main reads the subject from the daemon, asks the human in a native dialog,
// and signs the request itself, so the renderer never holds the key.
import type { components } from "../api/schema";

export const LADO_PRESENCE_APPROVE_PLAN_CHANNEL = "lado:presence:approvePlan";
export const LADO_PRESENCE_CHANGE_RULE_CHANNEL = "lado:presence:changeRule";
export const LADO_PRESENCE_SET_LADO_MODE_CHANNEL = "lado:presence:setLadoMode";
export const LADO_PRESENCE_ADOPT_SETUP_CHANNEL = "lado:presence:adoptSetup";
export const LADO_PRESENCE_RESTORE_SETUP_CHANNEL = "lado:presence:restoreSetup";
export const LADO_PRESENCE_CHANGE_SETUP_CHANNEL = "lado:presence:changeSetup";
export const LADO_PRESENCE_APPROVE_INTEGRATION_CHANNEL = "lado:presence:approveIntegration";
export const LADO_PRESENCE_MERGE_INTEGRATION_CHANNEL = "lado:presence:mergeIntegration";
export const LADO_PRESENCE_CONFIRM_RELAY_CHANNEL = "lado:presence:confirmRelay";
export const LADO_PRESENCE_CHANGE_PROJECT_CHECKS_CHANNEL = "lado:presence:changeProjectChecks";
export const LADO_PRESENCE_CHANGE_CLAUDE_CHROME_CHANNEL = "lado:presence:changeClaudeChrome";
export const LADO_PRESENCE_CHANGE_WORKER_TOOLS_CHANNEL = "lado:presence:changeWorkerTools";
export const LADO_PRESENCE_CHANGE_DB_CHANGES_CHANNEL = "lado:presence:changeDbChanges";
export const LADO_PRESENCE_APPLY_DB_CHANGES_CHANNEL = "lado:presence:applyDbChanges";
export const LADO_PRESENCE_ENABLE_PHONE_APPROVAL_CHANNEL = "lado:presence:enablePhoneApproval";
export const LADO_PRESENCE_ENROLL_PHONE_PASSKEY_CHANNEL = "lado:presence:enrollPhonePasskey";

export type LadoPresenceApproveRequest = { revisionId: string };

export type LadoPresenceApproval = components["schemas"]["LadoPlanApprovalResponse"];

/** code and details come from the daemon's error envelope when it answered with one. */
export type LadoPresenceFailure = { status: "error"; code?: string; message: string; details?: Record<string, unknown> };

export type LadoPresenceApproveResult =
	| { status: "approved"; approval: LadoPresenceApproval }
	| { status: "cancelled" }
	| LadoPresenceFailure;

export type LadoCeilingMode = components["schemas"]["LadoRuleCeiling"]["mode"];

/** The permission ceiling's modes, lowest first; "default" is never a ceiling. */
export const LADO_CEILING_MODES: readonly LadoCeilingMode[] = ["accept-edits", "auto", "bypass-permissions"];

/** The protected paths' globs, which only the paths.protected rule has. */
export type LadoPresenceRulePaths = components["schemas"]["LadoRulePaths"];

/**
 * Only the permission ceiling's mode and the protected paths need the human;
 * every other rule change does not.
 */
export type LadoPresenceRuleChangeRequest =
	| { ruleId: string; ceiling: { mode: LadoCeilingMode } }
	| { ruleId: string; paths: LadoPresenceRulePaths };

export type LadoPresenceRule = components["schemas"]["LadoRuleResponse"];

export type LadoPresenceRuleChangeResult =
	| { status: "changed"; rule: LadoPresenceRule }
	| { status: "cancelled" }
	| LadoPresenceFailure;

/**
 * Only turning LADO mode off needs the human: main refuses ladoMode true,
 * which the renderer sends to the daemon itself.
 */
export type LadoPresenceModeRequest = { projectId: string; ladoMode: boolean };

export type LadoPresenceProjectSettings = components["schemas"]["LadoProjectSettingsResponse"];

export type LadoPresenceModeResult =
	| { status: "changed"; settings: LadoPresenceProjectSettings }
	| { status: "cancelled" }
	| LadoPresenceFailure;

/** An inventory entry to adopt, and whether it moves or stays where it is. */
export type LadoPresenceSetupEntry = components["schemas"]["LadoSetupAdoptEntryRequest"];

/** Main previews the adoption of these entries itself and signs that plan. */
export type LadoPresenceAdoptSetupRequest = { entries: LadoPresenceSetupEntry[] };

export type LadoPresenceSetupAdoption = components["schemas"]["LadoSetupAdoptResponse"];

export type LadoPresenceAdoptSetupResult =
	| { status: "adopted"; adoption: LadoPresenceSetupAdoption }
	| { status: "cancelled" }
	| LadoPresenceFailure;

export type LadoPresenceRestoreSetupRequest = { adoptionId: string };

export type LadoPresenceSetupRestore = components["schemas"]["LadoSetupRestoreResponse"];

export type LadoPresenceRestoreSetupResult =
	| { status: "restored"; restore: LadoPresenceSetupRestore }
	| { status: "cancelled" }
	| LadoPresenceFailure;

/**
 * A setup change that can need the human: creating, editing or deleting an
 * item, setting where it applies, or keeping its drift. The body is the
 * route's request without dryRun, and empty for a delete; main checks the
 * route and the fields, previews the change itself and signs exactly this
 * request.
 */
export type LadoPresenceSetupChangeRequest = {
	method: "POST" | "PATCH" | "DELETE" | "PUT";
	path: string;
	body: Record<string, unknown>;
};

export type LadoPresenceSetupChange = components["schemas"]["LadoSetupChangeResponse"];

export type LadoPresenceSetupChangeResult =
	| { status: "changed"; change: LadoPresenceSetupChange }
	| { status: "cancelled" }
	| LadoPresenceFailure;

/**
 * The run whose pull request head to approve for integration. Main reads the
 * run, sends the dry run itself and signs what that dry run verified. A
 * workspace task with an open pull request in each of several repositories
 * (#64) approves them all at once: one dry run, one confirmation listing
 * each, one signed request naming each head in prs.
 */
export type LadoPresenceIntegrationRequest = { sessionId: string };

export type LadoPresenceIntegration = components["schemas"]["LadoIntegrationApproveResponse"];

export type LadoPresenceIntegrationResult =
	| { status: "approved"; integration: LadoPresenceIntegration }
	| { status: "cancelled" }
	| LadoPresenceFailure;

/**
 * The pull request of a run whose approved head waits for the Merge button
 * (#31, docs/LJY-PRD/adr/0015-merge-on-integration-approval.md): approved
 * only, or one whose merge LADO stopped. Main reads the run for the head,
 * sends LADO's check before the merge as a dry run, asks the developer, then
 * signs the merge of that head; LADO merges it through AO's merge route.
 */
export type LadoPresenceMergeRequest = { sessionId: string; prUrl: string };

export type LadoPresenceMerge = components["schemas"]["ControllersLadoIntegrationMergeResponse"];

export type LadoPresenceMergeResult =
	| { status: "queued"; merge: LadoPresenceMerge }
	| { status: "cancelled" }
	| LadoPresenceFailure;

/**
 * A terminal orchestrator's relay that waits for the developer (#41,
 * docs/LJY-PRD/adr/0011-worker-relay.md). Main reads the relay itself, shows
 * its task, worker, whole instruction, the developer's sentence the
 * orchestrator quoted and the outside-plan reasons, then signs the worker and
 * the sha256 of the instruction it showed; LADO sends it to the worker.
 */
export type LadoPresenceRelayRequest = { relayId: string };

export type LadoPresenceRelay = components["schemas"]["LadoRelayResponse"];

export type LadoPresenceRelayResult =
	| { status: "sent"; relay: LadoPresenceRelay }
	| { status: "cancelled" }
	| LadoPresenceFailure;

export type LadoPresenceCheckCommand = components["schemas"]["LadoCheckCommandBody"];

/**
 * The project's check commands as they should be, in order. The daemon runs
 * them outside any agent sandbox, so changing them needs the human; the time
 * limit does not.
 */
export type LadoPresenceChecksRequest = { projectId: string; commands: LadoPresenceCheckCommand[] };

export type LadoPresenceChecksResult = LadoPresenceModeResult;

/**
 * The Claude in Chrome setting as it should be (issue #40). Turning either
 * part on lets agents control the Chrome the developer is signed in to, so it
 * needs the human; turning parts off does not, and the renderer sends that to
 * the daemon itself.
 */
export type LadoPresenceClaudeChromeRequest = { chatSessions: boolean; ladoWorkers: boolean };

export type LadoPresenceClaudeChromeSettings = components["schemas"]["LadoClaudeChromeSettingsResponse"];

export type LadoPresenceClaudeChromeResult =
	| { status: "changed"; settings: LadoPresenceClaudeChromeSettings }
	| { status: "cancelled" }
	| LadoPresenceFailure;

/**
 * The LADO worker tools setting as it should be (#67): whether LADO's Claude
 * Code workers start with only AO's own MCP server and the listed ones, and
 * that list. Workers use what they get without asking, so adding a name or
 * turning trim off needs the human; removing names does not, and the
 * renderer sends that to the daemon itself. Plain types rather than
 * schema.ts: the two fields are all that crosses, and all main reads back.
 */
export type LadoPresenceWorkerToolsRequest = { trim: boolean; mcpServers: string[] };

export type LadoPresenceWorkerToolsSettings = { trim: boolean; mcpServers: string[] };

export type LadoPresenceWorkerToolsResult =
	| { status: "changed"; settings: LadoPresenceWorkerToolsSettings }
	| { status: "cancelled" }
	| LadoPresenceFailure;

/**
 * One repository's production database change settings as they should be
 * (#97, docs/LJY-PRD/adr/0013-db-changes-with-integration-approval.md): the
 * command runs outside any agent sandbox with the secrets against the
 * production database, so every change needs the human. Main reads the
 * settings from the daemon, names only what changes, never shows a secret's
 * value, and signs the change against the settings it read. secrets.set holds
 * new values by name and secrets.remove the names whose stored values go.
 */
export type LadoPresenceDbChangesRequest = {
	projectId: string;
	repo: string;
	enabled: boolean;
	paths: string[];
	command: string;
	timeoutMinutes: number;
	secretNames: string[];
	secrets?: { set?: Record<string, string>; remove?: string[] };
};

export type LadoPresenceDbChangeSettings = components["schemas"]["LadoDBChangeSettingsResponse"];

export type LadoPresenceDbChangesResult =
	| { status: "changed"; settings: LadoPresenceDbChangeSettings }
	| { status: "cancelled" }
	| LadoPresenceFailure;

export type LadoPresenceDbChangePhase = components["schemas"]["LadoDBChangeFileRefBody"]["phase"];

/**
 * A pull request's SQL of one phase to apply by hand: a retry after a failed
 * or held pre-merge run, the pre-merge SQL of a pull request merged outside
 * LADO, or the after-deploy SQL. Main reads the run's database changes from
 * the daemon, names the head and each file with whether it runs, and signs
 * the files it read.
 */
export type LadoPresenceApplyDbChangesRequest = { sessionId: string; prUrl: string; phase: LadoPresenceDbChangePhase };

export type LadoPresenceDbChangeRun = components["schemas"]["LadoDBChangeRunResponse"];

export type LadoPresenceApplyDbChangesResult =
	| { status: "queued"; run: LadoPresenceDbChangeRun }
	| { status: "cancelled" }
	| LadoPresenceFailure;

export type LadoPresencePhoneStatus = components["schemas"]["LadoPhoneStatusResponse"];

/**
 * Turning phone approval on (ADR 0014): plans and integrations can then be
 * approved with a passkey on the phone, so only the human may turn it on.
 * Nothing crosses; main reads the state from the daemon and signs "{}".
 */
export type LadoPresencePhoneApprovalResult =
	| { status: "enabled"; phone: LadoPresencePhoneStatus }
	| { status: "cancelled" }
	| LadoPresenceFailure;

/** The code a phone shows after it made a passkey; only it crosses. */
export type LadoPresencePhonePasskeyRequest = { code: string };

export type LadoPresencePhonePasskey = components["schemas"]["LadoPhonePasskeyResponse"];

export type LadoPresencePhonePasskeyResult =
	| { status: "enrolled"; passkey: LadoPresencePhonePasskey }
	| { status: "cancelled" }
	| LadoPresenceFailure;

// The code is eight digits; people may type it with spaces or dashes.
const PHONE_CODE_SEPARATORS = /[\s-]+/g;
const PHONE_CODE = /^[0-9]{8}$/;

/** The phone's code as eight digits, or null when it is anything else. */
export function normalizeLadoPhoneCode(input: unknown): string | null {
	if (typeof input !== "string" || input.length > 32) return null;
	const digits = input.replace(PHONE_CODE_SEPARATORS, "");
	return PHONE_CODE.test(digits) ? digits : null;
}
