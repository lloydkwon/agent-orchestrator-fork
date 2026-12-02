// LADO fork: query hooks for LADO's project settings, issue-backed tasks, plans,
// approvals, rules, runs, their verification and integration, branch
// protection, project knowledge, the dispatch settings, and the worker watch:
// usage, alerts and their settings, the production log watch (issue #87), and
// production database changes (issue #97).
// Rule changes
// that can reach approved tasks go through useLadoRuleChange (lib/lado-rules.ts).
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
	approveLadoIntegration,
	approveLadoPlan,
	cancelLadoTask,
	changeLadoProtectedPaths,
	claimLadoKnowledge,
	createLadoTask,
	deleteLadoRule,
	fetchLadoAccountLimits,
	fetchLadoAlerts,
	fetchLadoAttention,
	fetchLadoUnseenAlertCounts,
	fetchLadoCheckLog,
	fetchLadoDispatchSettings,
	fetchLadoEffective,
	fetchLadoExecution,
	fetchLadoKnowledge,
	fetchLadoPlan,
	fetchLadoProjectIssues,
	fetchLadoProjectRepositories,
	fetchLadoProjectSettings,
	fetchLadoProjectUsage,
	fetchLadoProtection,
	fetchLadoRule,
	fetchLadoRules,
	fetchLadoTasks,
	fetchLadoTaskParts,
	fetchLadoTaskRelays,
	fetchLadoRelay,
	confirmLadoRelay,
	rejectLadoRelay,
	fetchLadoTaskUsage,
	fetchLadoTaskView,
	fetchLadoWatchSettings,
	importLadoKnowledge,
	requestLadoKnowledgeGardenRun,
	restoreLadoKnowledgeArchive,
	updateLadoKnowledgeGarden,
	importLadoTasks,
	invalidateLadoRuleQueries,
	LadoApiError,
	ladoAccountLimitsQueryKey,
	ladoAlertsProjectQueryKey,
	ladoAttentionQueryKey,
	ladoAttentionQueryRoot,
	ladoAlertsQueryKey,
	ladoUnseenAlertCountsQueryKey,
	ladoCheckLogQueryKey,
	ladoDispatchSettingsQueryKey,
	ladoEffectiveQueryKey,
	ladoEffectiveQueryRoot,
	ladoExecutionQueryKey,
	ladoExecutionQueryRoot,
	ladoKnowledgeQueryKey,
	ladoPlanQueryKey,
	ladoPlanQueryRoot,
	ladoProjectIssuesQueryKey,
	ladoProjectRepositoriesQueryKey,
	ladoProjectSettingsQueryKey,
	ladoProjectUsageQueryKey,
	ladoProtectionQueryKey,
	ladoRuleQueryKey,
	ladoRulesQueryKey,
	ladoTasksQueryKey,
	ladoTaskPartsQueryKey,
	ladoTaskRelaysQueryKey,
	ladoRelayQueryKey,
	ladoTaskUsageQueryKey,
	ladoTaskViewQueryKey,
	ladoTasksQueryRoot,
	ladoTaskViewQueryRoot,
	ladoWatchSettingsQueryKey,
	ladoWatchSettingsQueryRoot,
	markLadoAlertSeen,
	planLadoTaskFromIssue,
	releaseLadoAccountLimit,
	mergeLadoIntegration,
	repostLadoIntegrationStatus,
	requestLadoPlan,
	runLadoChecks,
	setLadoMode,
	updateLadoCheckTimeout,
	updateLadoDispatchSettings,
	updateLadoProjectChecks,
	updateLadoProjectOverlap,
	updateLadoProjectSettings,
	updateLadoWatchSettings,
	type LadoAlertFilter,
	type LadoCheckCommand,
	type LadoDispatchSettingsInput,
	type LadoKnowledgeGardenSettings,
	type LadoKnowledgeImportInput,
	type LadoProjectOverlapInput,
	type LadoWatchSettingsValues,
} from "../lib/lado";
import {
	checkLadoLogSource,
	deleteLadoLogTLS,
	fetchLadoLogIncidents,
	fetchLadoLogWatch,
	importLadoLogCI,
	importLadoLogTLS,
	ladoLogIncidentsQueryKey,
	ladoLogWatchQueryKey,
	setLadoLogFingerprintIgnored,
	updateLadoLogWatch,
	type LadoLogTLSImport,
	type LadoLogWatchInput,
} from "../lib/lado-log-watch";
import {
	applyLadoDBChanges,
	fetchLadoDBChangeFile,
	fetchLadoDBChangeSettings,
	fetchLadoExecutionDBChanges,
	fetchLadoProjectDBChanges,
	ladoDBChangeExecutionQueryKey,
	ladoDBChangeFileQueryKey,
	ladoDBChangeSettingsQueryKey,
	ladoDBChangeSummariesQueryKey,
	updateLadoDBChangeSettings,
	type LadoDBChangePR,
	type LadoDBChangePhase,
	type LadoDBChangeSettingsInput,
} from "../lib/lado-db-changes";
import { sessionScmSummaryQueryKey } from "./useSessionScmSummary";
import { workspaceQueryKeyForHost } from "./useWorkspaceQuery";

/** A project's LADO settings: its mode and how many of its executions run at once. */
export function useLadoProjectSettings(projectId: string | undefined) {
	return useQuery({
		queryKey: ladoProjectSettingsQueryKey(projectId ?? ""),
		queryFn: () => fetchLadoProjectSettings(projectId ?? ""),
		enabled: Boolean(projectId),
		staleTime: 30_000,
		retry: false,
	});
}

/**
 * Whether a project is in LADO mode, and whether that is known yet. Pass no
 * project id for projects LADO never governs (remote hosts, cloud,
 * standalone); they read as off at once.
 */
export function useLadoModeState(projectId: string | undefined): { ladoMode: boolean; known: boolean; runDirectly: boolean } {
	const query = useLadoProjectSettings(projectId);
	// runDirectly: New Task starts with Run without plan review on.
	return { ladoMode: query.data?.ladoMode === true, known: !projectId || query.isFetched, runDirectly: query.data?.runDirectly === true };
}

/** Whether a project is in LADO mode; see useLadoModeState. */
export function useLadoMode(projectId: string | undefined): boolean {
	return useLadoModeState(projectId).ladoMode;
}

/**
 * Turns the project's LADO mode on or off. Resolves to null when the
 * developer cancelled the desktop confirmation of turning it off; nothing
 * changed then.
 */
export function useSetLadoMode(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: (on: boolean) => setLadoMode(projectId, on),
		onSuccess: (settings) => {
			if (!settings) return;
			queryClient.setQueryData(ladoProjectSettingsQueryKey(projectId), settings);
			// Queued work waits while the mode is off, and goes on when it is on again.
			void queryClient.invalidateQueries({ queryKey: ladoTasksQueryKey(projectId) });
		},
		retry: false,
	});
}

/** Changes how many executions run at once in the project, Run without plan review, or merge deploys. */
export function useUpdateLadoProjectSettings(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: (input: { maxConcurrent?: number; runDirectly?: boolean; mergeDeploys?: boolean }) => updateLadoProjectSettings(projectId, input),
		onSuccess: (settings) => queryClient.setQueryData(ladoProjectSettingsQueryKey(projectId), settings),
		retry: false,
	});
}

/** Changes the project's overlap wait or its globs whose overlap does not count. */
export function useUpdateLadoProjectOverlap(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: (input: LadoProjectOverlapInput) => updateLadoProjectOverlap(projectId, input),
		onSuccess: (settings) => queryClient.setQueryData(ladoProjectSettingsQueryKey(projectId), settings),
		retry: false,
	});
}

/**
 * Replaces the project's check commands. Resolves to null when the developer
 * cancelled the desktop confirmation; nothing changed then.
 */
export function useUpdateLadoProjectChecks(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		// base is the checkCommandsSha256 of the list the edit started from.
		mutationFn: ({ commands, base }: { commands: LadoCheckCommand[]; base: string }) => updateLadoProjectChecks(projectId, commands, base),
		onSuccess: (settings) => {
			if (!settings) return;
			queryClient.setQueryData(ladoProjectSettingsQueryKey(projectId), settings);
			// Runs check their current heads with the new commands.
			void queryClient.invalidateQueries({ queryKey: ladoExecutionQueryRoot });
			void queryClient.invalidateQueries({ queryKey: ladoTasksQueryKey(projectId) });
		},
		onError: (error) => {
			// The list moved on since the edit started: read the one LADO holds now.
			if (error instanceof LadoApiError && error.code === "LADO_CHECK_COMMANDS_CHANGED") {
				void queryClient.invalidateQueries({ queryKey: ladoProjectSettingsQueryKey(projectId) });
			}
		},
		retry: false,
	});
}

/** Changes how long each of the project's check commands may run, in minutes. */
export function useUpdateLadoCheckTimeout(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: (minutes: number) => updateLadoCheckTimeout(projectId, minutes),
		onSuccess: (settings) => queryClient.setQueryData(ladoProjectSettingsQueryKey(projectId), settings),
		retry: false,
	});
}

/**
 * Whether each of the project's repositories protects its base branch as
 * LADO needs. Nothing announces a change on the host, so it reads again when
 * stale; useRefreshLadoProtection asks the host at once.
 */
export function useLadoProtection(projectId: string | undefined, enabled = true) {
	return useQuery({
		queryKey: ladoProtectionQueryKey(projectId ?? ""),
		queryFn: () => fetchLadoProtection(projectId ?? ""),
		enabled: enabled && Boolean(projectId),
		staleTime: 60_000,
		retry: false,
	});
}

/** Check again: the daemon reads the branch rules from the host instead of its cache. */
export function useRefreshLadoProtection(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: () => fetchLadoProtection(projectId, true),
		onSuccess: (protection) => {
			queryClient.setQueryData(ladoProtectionQueryKey(projectId), protection);
			// The protection item of every run's verification reads the same rules.
			void queryClient.invalidateQueries({ queryKey: ladoExecutionQueryRoot });
		},
		retry: false,
	});
}

/**
 * A project's knowledge folder. Sessions write notes while they work, so the
 * card reads it again when it comes back into view.
 */
export function useLadoKnowledge(projectId: string | undefined, enabled = true) {
	return useQuery({
		queryKey: ladoKnowledgeQueryKey(projectId ?? ""),
		queryFn: () => fetchLadoKnowledge(projectId ?? ""),
		enabled: enabled && Boolean(projectId),
		staleTime: 15_000,
		// A gardener run changes notes while it goes; follow it until it ends.
		refetchInterval: (query) => (query.state.data?.garden?.active ? LADO_KNOWLEDGE_GARDEN_REFRESH_MS : false),
		retry: false,
	});
}

/** Copies notes in from Claude Code's memory or another knowledge folder, then reads the folder again. */
export function useImportLadoKnowledge(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: (input: LadoKnowledgeImportInput) => importLadoKnowledge(projectId, input),
		onSettled: () => queryClient.invalidateQueries({ queryKey: ladoKnowledgeQueryKey(projectId) }),
		retry: false,
	});
}

/** How often the knowledge card reads the folder again while a gardener run is active. */
export const LADO_KNOWLEDGE_GARDEN_REFRESH_MS = 15_000;

/** Restores an archived note as the developer, then reads the folder again. */
export function useRestoreLadoKnowledgeArchive(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: ({ slug, revision }: { slug: string; revision: number }) => restoreLadoKnowledgeArchive(projectId, slug, revision),
		onSettled: () => queryClient.invalidateQueries({ queryKey: ladoKnowledgeQueryKey(projectId) }),
		retry: false,
	});
}

/** Saves the knowledge gardener's settings, then reads the folder again. */
export function useUpdateLadoKnowledgeGarden(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: (settings: LadoKnowledgeGardenSettings) => updateLadoKnowledgeGarden(projectId, settings),
		onSettled: () => queryClient.invalidateQueries({ queryKey: ladoKnowledgeQueryKey(projectId) }),
		retry: false,
	});
}

/** Asks the knowledge gardener to tidy now, then reads the folder again for the run. */
export function useRequestLadoKnowledgeGardenRun(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: () => requestLadoKnowledgeGardenRun(projectId),
		onSettled: () => queryClient.invalidateQueries({ queryKey: ladoKnowledgeQueryKey(projectId) }),
		retry: false,
	});
}

/** Takes over a knowledge folder another repository wrote; the answer is the folder as it is now. */
export function useClaimLadoKnowledge(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: () => claimLadoKnowledge(projectId),
		onSuccess: (knowledge) => queryClient.setQueryData(ladoKnowledgeQueryKey(projectId), knowledge),
		onError: () => queryClient.invalidateQueries({ queryKey: ladoKnowledgeQueryKey(projectId) }),
		retry: false,
	});
}

export function useLadoTasks(projectId: string, enabled = true) {
	return useQuery({
		queryKey: ladoTasksQueryKey(projectId),
		queryFn: () => fetchLadoTasks(projectId),
		enabled: enabled && Boolean(projectId),
		retry: false,
	});
}

export function useLadoProjectIssues(projectId: string, enabled = true) {
	return useQuery({
		queryKey: ladoProjectIssuesQueryKey(projectId),
		queryFn: () => fetchLadoProjectIssues(projectId),
		enabled: enabled && Boolean(projectId),
		refetchOnMount: "always",
		retry: false,
	});
}

/** The repositories a project's issues can live in; more than one in a workspace. */
export function useLadoRepositories(projectId: string, enabled = true) {
	return useQuery({
		queryKey: ladoProjectRepositoriesQueryKey(projectId),
		queryFn: () => fetchLadoProjectRepositories(projectId),
		enabled: enabled && Boolean(projectId),
		staleTime: 30_000,
		retry: false,
	});
}

function useInvalidateLadoTasks(projectId: string) {
	const queryClient = useQueryClient();
	return () => {
		void queryClient.invalidateQueries({ queryKey: ladoTasksQueryKey(projectId) });
		void queryClient.invalidateQueries({ queryKey: ladoProjectIssuesQueryKey(projectId) });
	};
}

export function useCreateLadoTask(projectId: string) {
	const invalidate = useInvalidateLadoTasks(projectId);
	return useMutation({
		mutationFn: (input: { repository?: string; text: string; agent?: string; model?: string }) =>
			createLadoTask({ projectId, ...input }),
		onSuccess: invalidate,
		retry: false,
	});
}

export function useCancelLadoTask(projectId: string) {
	const invalidate = useInvalidateLadoTasks(projectId);
	return useMutation({
		mutationFn: (taskId: string) => cancelLadoTask(taskId),
		onSuccess: invalidate,
		retry: false,
	});
}

export function useImportLadoTasks(projectId: string) {
	const invalidate = useInvalidateLadoTasks(projectId);
	return useMutation({
		mutationFn: (issueRefs: string[]) => importLadoTasks(projectId, issueRefs),
		onSuccess: invalidate,
		retry: false,
	});
}

/** The task view. It reads the issue again, so it refetches when it opens. */
export function useLadoTaskView(taskId: string | null) {
	return useQuery({
		queryKey: ladoTaskViewQueryKey(taskId ?? ""),
		queryFn: () => fetchLadoTaskView(taskId ?? ""),
		enabled: Boolean(taskId),
		refetchOnMount: "always",
		retry: false,
	});
}

/** The parts run of a task split into parts; LADO's task events refresh it. */
export function useLadoTaskParts(taskId: string | null, enabled: boolean) {
	return useQuery({
		queryKey: ladoTaskPartsQueryKey(taskId ?? ""),
		queryFn: () => fetchLadoTaskParts(taskId ?? ""),
		enabled: Boolean(taskId) && enabled,
		retry: false,
	});
}

/** One pinned plan revision with its content. */
export function useLadoPlan(revisionId: string | null) {
	return useQuery({
		queryKey: ladoPlanQueryKey(revisionId ?? ""),
		queryFn: () => fetchLadoPlan(revisionId ?? ""),
		enabled: Boolean(revisionId),
		retry: false,
	});
}

function useInvalidateLadoTask(projectId: string, taskId: string) {
	const queryClient = useQueryClient();
	return () => {
		void queryClient.invalidateQueries({ queryKey: ladoTasksQueryKey(projectId) });
		void queryClient.invalidateQueries({ queryKey: ladoTaskViewQueryKey(taskId) });
		void queryClient.invalidateQueries({ queryKey: ladoPlanQueryRoot });
	};
}

export function useRequestLadoPlan(projectId: string, taskId: string) {
	const invalidate = useInvalidateLadoTask(projectId, taskId);
	return useMutation({
		mutationFn: (input: { sourceCommentId?: string; note?: string }) => requestLadoPlan(taskId, input),
		onSuccess: invalidate,
		retry: false,
	});
}

/**
 * Runs a task straight from its issue: LADO writes the plan from the issue
 * text the developer read (issueSha256) without a plan worker, and the
 * developer approves it at once through the desktop confirmation. Resolves to
 * null when the developer cancelled that confirmation; the plan then waits in
 * the task view like any other.
 */
export function useRunLadoTaskFromIssue(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: async ({ taskId, issueSha256 }: { taskId: string; issueSha256: string }) => {
			const revision = await planLadoTaskFromIssue(taskId, issueSha256);
			// The approval fixes the rules that apply now; the desktop app reads
			// and signs them itself, and the hash is what a browser sends.
			const rules = await queryClient.fetchQuery({
				queryKey: ladoEffectiveQueryKey(projectId, taskId),
				queryFn: () => fetchLadoEffective(projectId, taskId),
				staleTime: 0,
			});
			return approveLadoPlan(revision.id, revision.sha256, rules.snapshotSha256);
		},
		// A plan may be pinned even when the approval did not happen.
		onSettled: (_approval, _error, { taskId }) => {
			void queryClient.invalidateQueries({ queryKey: ladoTasksQueryKey(projectId) });
			void queryClient.invalidateQueries({ queryKey: ladoTaskViewQueryKey(taskId) });
			void queryClient.invalidateQueries({ queryKey: ladoPlanQueryRoot });
			void queryClient.invalidateQueries({ queryKey: ladoEffectiveQueryKey(projectId, taskId) });
		},
		retry: false,
	});
}

/**
 * Resolves to null when the developer cancelled the desktop confirmation.
 * policySha256 is the effective rules' snapshotSha256; the desktop app reads
 * and shows the rules itself, so only a browser needs it.
 */
export function useApproveLadoPlan(projectId: string, taskId: string) {
	const invalidate = useInvalidateLadoTask(projectId, taskId);
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: (input: { revisionId: string; sha256: string; policySha256?: string }) =>
			approveLadoPlan(input.revisionId, input.sha256, input.policySha256 ?? ""),
		onSuccess: (approval) => {
			if (!approval) return;
			invalidate();
			// The task view compares the approved rules with the rules now.
			void queryClient.invalidateQueries({ queryKey: ladoEffectiveQueryKey(projectId, taskId) });
		},
		retry: false,
	});
}

/** Every rule, oldest first; archived ones only when asked. */
export function useLadoRules(includeArchived = false, enabled = true) {
	return useQuery({
		queryKey: ladoRulesQueryKey(includeArchived),
		queryFn: () => fetchLadoRules(includeArchived),
		enabled,
		retry: false,
	});
}

/** One rule with its version history. */
export function useLadoRule(ruleId: string | null) {
	return useQuery({
		queryKey: ladoRuleQueryKey(ruleId ?? ""),
		queryFn: () => fetchLadoRule(ruleId ?? ""),
		enabled: Boolean(ruleId),
		retry: false,
	});
}

/**
 * The rules that apply to a project, or to one of its tasks when taskId is
 * given. The task view refetches it when it opens: an AO project setting can
 * change what applies without a rule change.
 */
export function useLadoEffective(projectId: string, taskId?: string | null, enabled = true) {
	return useQuery({
		queryKey: ladoEffectiveQueryKey(projectId, taskId ?? ""),
		queryFn: () => fetchLadoEffective(projectId, taskId ?? undefined),
		enabled: enabled && Boolean(projectId),
		refetchOnMount: "always",
		retry: false,
	});
}

/** Deletes a user rule that no approval used, so no approval needs review because of it. */
export function useDeleteLadoRule() {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: (ruleId: string) => deleteLadoRule(ruleId),
		onSuccess: () => invalidateLadoRuleQueries(queryClient),
		retry: false,
	});
}

/** The execution a worker session runs; null for a session LADO did not start. */
export function useLadoExecution(sessionId: string | null | undefined, enabled = true) {
	return useQuery({
		queryKey: ladoExecutionQueryKey(sessionId ?? ""),
		queryFn: () => fetchLadoExecution(sessionId ?? ""),
		enabled: enabled && Boolean(sessionId),
		retry: false,
	});
}

/**
 * A check command run's output, read when its log opens. The run's status is
 * part of the key: output read while the command ran is never what it ended
 * with, and a finished run's output does not change.
 */
export function useLadoCheckLog(sessionId: string, checkRunId: string | null | undefined, status: string | undefined, enabled = true) {
	return useQuery({
		queryKey: ladoCheckLogQueryKey(sessionId, checkRunId ?? "", status ?? ""),
		queryFn: () => fetchLadoCheckLog(sessionId, checkRunId ?? ""),
		enabled: enabled && Boolean(sessionId && checkRunId),
		staleTime: Number.POSITIVE_INFINITY,
		retry: false,
	});
}

// What an integration approval, a merge or a new check run moves: the run's
// panel, its task's lanes and the open task view; a merge also moves AO's PR
// views of the session.
function useInvalidateLadoRun(projectId: string, sessionId: string) {
	const queryClient = useQueryClient();
	return (merged = false) => {
		void queryClient.invalidateQueries({ queryKey: ladoExecutionQueryKey(sessionId) });
		void queryClient.invalidateQueries({ queryKey: ladoTasksQueryKey(projectId) });
		void queryClient.invalidateQueries({ queryKey: ladoTaskViewQueryRoot });
		if (merged) {
			void queryClient.invalidateQueries({ queryKey: sessionScmSummaryQueryKey(sessionId) });
			void queryClient.invalidateQueries({ queryKey: workspaceQueryKeyForHost() });
		}
	};
}

/**
 * Approves the integration of the run's current pull request head. Resolves
 * to null when the developer cancelled the desktop confirmation.
 */
export function useApproveLadoIntegration(projectId: string, sessionId: string) {
	const invalidate = useInvalidateLadoRun(projectId, sessionId);
	return useMutation({
		mutationFn: () => approveLadoIntegration(sessionId),
		onSuccess: (result) => {
			if (result) invalidate();
		},
		// A refusal, as for a head approved meanwhile, means the panel is out of date.
		onError: () => invalidate(),
		retry: false,
	});
}

/**
 * Posts the approved head's lado/integration status again, its attempts
 * started over: of the PR prUrl names, else of the run's first open PR.
 */
export function useRepostLadoIntegrationStatus(projectId: string, sessionId: string) {
	const invalidate = useInvalidateLadoRun(projectId, sessionId);
	return useMutation({
		mutationFn: (prUrl?: string) => (prUrl ? repostLadoIntegrationStatus(sessionId, prUrl) : repostLadoIntegrationStatus(sessionId)),
		onSettled: () => invalidate(),
		retry: false,
	});
}

/** Runs the project's check commands again for the run's current head. */
export function useRunLadoChecks(projectId: string, sessionId: string) {
	const invalidate = useInvalidateLadoRun(projectId, sessionId);
	return useMutation({
		mutationFn: () => runLadoChecks(sessionId),
		onSuccess: () => invalidate(),
		retry: false,
	});
}

/**
 * The Merge button of the run's pull request whose approved head waits for
 * it (#31): LADO checks the head again and merges it through AO's merge
 * route. Resolves to null when the developer cancelled the desktop
 * confirmation.
 */
export function useMergeLadoIntegration(projectId: string, sessionId: string) {
	const invalidate = useInvalidateLadoRun(projectId, sessionId);
	return useMutation({
		mutationFn: (pr: { url: string; headSha: string }) => mergeLadoIntegration(sessionId, pr),
		onSuccess: (merge) => {
			if (merge) invalidate(true);
		},
		// LADO's check refused: what the panel shows is out of date.
		onError: () => invalidate(),
		retry: false,
	});
}

/**
 * Replaces the protected paths' globs. Resolves to null when the developer
 * cancelled the desktop confirmation. A change reaches every approval's
 * rules, like the ceiling's.
 */
export function useChangeLadoProtectedPaths() {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: (globs: string[]) => changeLadoProtectedPaths(globs),
		onSuccess: (rule) => {
			if (rule) invalidateLadoRuleQueries(queryClient);
		},
		retry: false,
	});
}

/** The cap on running executions, their maximum run time and the memory hold. */
export function useLadoDispatchSettings(enabled = true) {
	return useQuery({
		queryKey: ladoDispatchSettingsQueryKey,
		queryFn: fetchLadoDispatchSettings,
		enabled,
		retry: false,
	});
}

/** Saves all three dispatch settings together. */
export function useUpdateLadoDispatchSettings() {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: (input: LadoDispatchSettingsInput) => updateLadoDispatchSettings(input),
		onSuccess: (settings) => queryClient.setQueryData(ladoDispatchSettingsQueryKey, settings),
		retry: false,
	});
}

/** How often an open usage view reads again; the watch loop counts once a minute. */
export const LADO_USAGE_REFRESH_MS = 60_000;

/**
 * A task's usage. It reads again every minute while a view shows it, and on
 * the task's watch and alert events (lado-events.ts).
 */
export function useLadoTaskUsage(taskId: string, enabled = true) {
	return useQuery({
		queryKey: ladoTaskUsageQueryKey(taskId),
		queryFn: () => fetchLadoTaskUsage(taskId),
		enabled: enabled && Boolean(taskId),
		refetchOnMount: "always",
		refetchInterval: LADO_USAGE_REFRESH_MS,
		retry: false,
	});
}

/**
 * The developer instructions LADO relayed to a task's workers (issue #49).
 * The task's events refresh it (lado-events.ts), so an open tab shows a relay
 * as it is delivered or fails.
 */
export function useLadoTaskRelays(taskId: string, enabled = true) {
	return useQuery({
		queryKey: ladoTaskRelaysQueryKey(taskId),
		queryFn: () => fetchLadoTaskRelays(taskId),
		enabled: enabled && Boolean(taskId),
		refetchOnMount: "always",
		retry: false,
	});
}

/** One relay with its task's issue, read fresh each time the confirm dialog opens (issue #41). */
export function useLadoRelay(relayId: string, enabled = true) {
	return useQuery({
		queryKey: ladoRelayQueryKey(relayId),
		queryFn: () => fetchLadoRelay(relayId),
		enabled: enabled && Boolean(relayId),
		refetchOnMount: "always",
		retry: false,
	});
}

/**
 * Sends or rejects a terminal orchestrator's relay that awaits the developer
 * (issue #41). Sending resolves to null when the developer cancelled the
 * desktop confirmation; nothing was sent then. Either way the task's relays
 * and the relay are read again, since a refusal may mean it closed meanwhile.
 */
export function useDecideLadoRelay(taskId: string, relayId: string) {
	const queryClient = useQueryClient();
	const refresh = () => {
		void queryClient.invalidateQueries({ queryKey: ladoTaskRelaysQueryKey(taskId) });
		void queryClient.invalidateQueries({ queryKey: ladoRelayQueryKey(relayId) });
		// The board's session card stops saying the relay waits (issue #66).
		void queryClient.invalidateQueries({ queryKey: ladoAttentionQueryRoot });
	};
	return useMutation({
		mutationFn: (decision: "send" | "reject") => (decision === "send" ? confirmLadoRelay(relayId) : rejectLadoRelay(relayId)),
		onSettled: refresh,
		retry: false,
	});
}

/**
 * How often the board reads its costs again. The daemon adds up every task of
 * the project for it, so it reads less often than an open Usage tab; a raised
 * or seen alert and a watch change refresh it at once.
 */
export const LADO_BOARD_USAGE_REFRESH_MS = 5 * 60_000;

/** Each task's usage totals for a project's board; its watch and alert events refresh it. */
export function useLadoProjectUsage(projectId: string, enabled = true) {
	return useQuery({
		queryKey: ladoProjectUsageQueryKey(projectId),
		queryFn: () => fetchLadoProjectUsage(projectId),
		enabled: enabled && Boolean(projectId),
		refetchInterval: LADO_BOARD_USAGE_REFRESH_MS,
		retry: false,
	});
}

/**
 * A project's attention lists, for the relays that wait for the developer on
 * the board's session cards (issue #66). The daemon works them out from every
 * task of the project, so they are read once for all the cards and again only
 * when a relay starts or stops waiting (lado-events.ts).
 */
export function useLadoProjectAttention(projectId: string, enabled = true) {
	return useQuery({
		queryKey: ladoAttentionQueryKey(projectId),
		queryFn: () => fetchLadoAttention(projectId),
		enabled: enabled && Boolean(projectId),
		retry: false,
	});
}

/** Each task's unseen alerts, counted by the daemon over all of them, for the board's badges. */
export function useLadoUnseenAlertCounts(projectId: string, enabled = true) {
	return useQuery({
		queryKey: ladoUnseenAlertCountsQueryKey(projectId),
		queryFn: () => fetchLadoUnseenAlertCounts(projectId),
		enabled: enabled && Boolean(projectId),
		retry: false,
	});
}

/** A project's alerts: one task's, or the unseen ones. */
export function useLadoAlerts(projectId: string, filter: LadoAlertFilter, enabled = true) {
	return useQuery({
		queryKey: ladoAlertsQueryKey(projectId, filter),
		queryFn: () => fetchLadoAlerts(projectId, filter),
		enabled: enabled && Boolean(projectId),
		retry: false,
	});
}

/** Marks alerts seen; the project's lists read again here and, by the seen event, in other windows. */
export function useMarkLadoAlertsSeen(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: async (alertIds: readonly number[]) => {
			for (const alertId of alertIds) await markLadoAlertSeen(alertId);
		},
		onSettled: () => queryClient.invalidateQueries({ queryKey: ladoAlertsProjectQueryKey(projectId) }),
		retry: false,
	});
}

/** How often the account limits read again while something waits on one (issue #92). */
export const LADO_ACCOUNT_LIMITS_REFRESH_MS = 30_000;

/**
 * The account usage limits LADO recorded. Only a view showing something that
 * waits on a limit reads them, every 30 seconds while it does, since LADO
 * releases a limit at its reset or when the account changed.
 */
export function useLadoAccountLimits(enabled = true) {
	return useQuery({
		queryKey: ladoAccountLimitsQueryKey,
		queryFn: fetchLadoAccountLimits,
		enabled,
		refetchInterval: enabled ? LADO_ACCOUNT_LIMITS_REFRESH_MS : false,
		retry: false,
	});
}

/**
 * Releases an active account limit by hand. The limits and the tasks read
 * again: the waits on it start on the dispatcher's next pass.
 */
export function useReleaseLadoAccountLimit() {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: ({ accountKey, reason }: { accountKey: string; reason: string }) => releaseLadoAccountLimit(accountKey, reason),
		onSettled: () => {
			// A 404 or 409 means the limits changed under the view, so they read again then too.
			void queryClient.invalidateQueries({ queryKey: ladoAccountLimitsQueryKey });
		},
		onSuccess: () => {
			void queryClient.invalidateQueries({ queryKey: ladoTasksQueryRoot });
			void queryClient.invalidateQueries({ queryKey: ladoTaskViewQueryRoot });
		},
		retry: false,
	});
}

/** The global watch settings without a project; a project's over them with one. */
export function useLadoWatchSettings(projectId?: string, enabled = true) {
	return useQuery({
		queryKey: ladoWatchSettingsQueryKey(projectId),
		queryFn: () => fetchLadoWatchSettings(projectId),
		enabled,
		retry: false,
	});
}

/**
 * Saves the scope's whole row. A global change moves what every project
 * inherits, and the compact window shows in the effective views.
 */
export function useUpdateLadoWatchSettings(projectId?: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: (values: LadoWatchSettingsValues) => updateLadoWatchSettings(projectId, values),
		onSuccess: (settings) => {
			if (!projectId) void queryClient.invalidateQueries({ queryKey: ladoWatchSettingsQueryRoot });
			queryClient.setQueryData(ladoWatchSettingsQueryKey(projectId), settings);
			void queryClient.invalidateQueries({ queryKey: ladoEffectiveQueryRoot });
		},
		retry: false,
	});
}

/**
 * A project's log watch. The open settings card passes a refresh interval:
 * the sources' states live in the daemon's memory, so no event moves them.
 */
export function useLadoLogWatch(projectId: string, options: { enabled?: boolean; refetchInterval?: number } = {}) {
	return useQuery({
		queryKey: ladoLogWatchQueryKey(projectId),
		queryFn: () => fetchLadoLogWatch(projectId),
		enabled: (options.enabled ?? true) && Boolean(projectId),
		refetchInterval: options.refetchInterval,
		retry: false,
	});
}

/** Saves the project's whole log watch; the card shows what the daemon kept. */
export function useUpdateLadoLogWatch(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: (input: LadoLogWatchInput) => updateLadoLogWatch(projectId, input),
		onSuccess: (watch) => queryClient.setQueryData(ladoLogWatchQueryKey(projectId), watch),
		retry: false,
	});
}

/** Copies a saved source's TLS files under ~/.ao. */
export function useImportLadoLogTLS(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: ({ sourceId, input }: { sourceId: string; input: LadoLogTLSImport }) => importLadoLogTLS(projectId, sourceId, input),
		onSuccess: (watch) => queryClient.setQueryData(ladoLogWatchQueryKey(projectId), watch),
		retry: false,
	});
}

/** Deletes LADO's copies of a source's TLS files. */
export function useDeleteLadoLogTLS(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: (sourceId: string) => deleteLadoLogTLS(projectId, sourceId),
		onSuccess: (watch) => queryClient.setQueryData(ladoLogWatchQueryKey(projectId), watch),
		retry: false,
	});
}

/** Checks a saved source: its Engine version and the containers each target matches. */
export function useCheckLadoLogSource(projectId: string) {
	return useMutation({ mutationFn: (sourceId: string) => checkLadoLogSource(projectId, sourceId), retry: false });
}

/** Reads candidates from the project's .gitlab-ci.yml; it saves nothing. */
export function useImportLadoLogCI(projectId: string) {
	return useMutation({ mutationFn: () => importLadoLogCI(projectId), retry: false });
}

/** The project's log incidents; the log watch events refresh them. */
export function useLadoLogIncidents(projectId: string, enabled = true) {
	return useQuery({
		queryKey: ladoLogIncidentsQueryKey(projectId),
		queryFn: () => fetchLadoLogIncidents(projectId),
		enabled: enabled && Boolean(projectId),
		retry: false,
	});
}

/** Ignores a fingerprint or stops ignoring it; the incidents read again. */
export function useSetLadoLogFingerprintIgnored(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: ({ fingerprintId, ignored }: { fingerprintId: number; ignored: boolean }) =>
			setLadoLogFingerprintIgnored(projectId, fingerprintId, ignored),
		onSettled: () => queryClient.invalidateQueries({ queryKey: ladoLogIncidentsQueryKey(projectId) }),
		retry: false,
	});
}

/** Every repository's production database change settings. */
export function useLadoDBChangeSettings(projectId: string, enabled = true) {
	return useQuery({
		queryKey: ladoDBChangeSettingsQueryKey(projectId),
		queryFn: () => fetchLadoDBChangeSettings(projectId),
		enabled: enabled && Boolean(projectId),
		retry: false,
	});
}

/**
 * Saves one repository's settings, which the desktop app confirms. Resolves
 * to null when the developer cancelled; the card then keeps the edits.
 */
export function useUpdateLadoDBChangeSettings(projectId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: (input: LadoDBChangeSettingsInput) => updateLadoDBChangeSettings(projectId, input),
		onSuccess: (settings) => {
			if (settings) queryClient.setQueryData(ladoDBChangeSettingsQueryKey(projectId), settings);
		},
		// The settings moved on since the card read them: read them again, so
		// the card shows what LADO holds now.
		onError: (error) => {
			if (error instanceof LadoApiError && error.code === "LADO_DB_CHANGE_SETTINGS_CHANGED") {
				void queryClient.invalidateQueries({ queryKey: ladoDBChangeSettingsQueryKey(projectId) });
			}
		},
		retry: false,
	});
}

/** The project's pull requests whose SQL waits or failed; read only for a project in LADO mode. */
export function useLadoProjectDBChanges(projectId: string, enabled = true) {
	return useQuery({
		queryKey: ladoDBChangeSummariesQueryKey(projectId),
		queryFn: () => fetchLadoProjectDBChanges(projectId),
		enabled: enabled && Boolean(projectId),
		staleTime: 30_000,
		retry: false,
	});
}

/** A run's SQL files with their state; database change events refresh them. */
export function useLadoExecutionDBChanges(sessionId: string, enabled = true) {
	return useQuery({
		queryKey: ladoDBChangeExecutionQueryKey(sessionId),
		queryFn: () => fetchLadoExecutionDBChanges(sessionId),
		enabled: enabled && Boolean(sessionId),
		retry: false,
	});
}

/** One SQL file's approved content; a blob never changes, so it is read once. */
export function useLadoDBChangeFile(sessionId: string, prUrl: string, blobSha: string, enabled: boolean) {
	return useQuery({
		queryKey: ladoDBChangeFileQueryKey(sessionId, prUrl, blobSha),
		queryFn: () => fetchLadoDBChangeFile(sessionId, prUrl, blobSha),
		enabled: enabled && Boolean(sessionId && prUrl && blobSha),
		staleTime: Number.POSITIVE_INFINITY,
		retry: false,
	});
}

/**
 * Applies a pull request's SQL of one phase, which the desktop app confirms.
 * Resolves to null when the developer cancelled. The run's SQL files and the
 * project's summary read again either way.
 */
export function useApplyLadoDBChanges(projectId: string, sessionId: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: ({ pr, phase }: { pr: Pick<LadoDBChangePR, "prUrl" | "headSha" | "files">; phase: LadoDBChangePhase }) =>
			applyLadoDBChanges(sessionId, pr, phase),
		onSettled: () => {
			void queryClient.invalidateQueries({ queryKey: ladoDBChangeExecutionQueryKey(sessionId) });
			void queryClient.invalidateQueries({ queryKey: ladoDBChangeSummariesQueryKey(projectId) });
		},
		retry: false,
	});
}
