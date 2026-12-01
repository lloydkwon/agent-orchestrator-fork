// LADO fork: the task view (docs/LJY-PRD/TDD.md §3.3, §5.1 and §5.2): the
// issue and its comments as they are now, the pinned plan revisions, and the
// developer's decisions on them: request a plan, use a comment as the plan,
// request changes, approve. Approving goes through the desktop app's native
// confirmation (docs/LJY-PRD/adr/0002-human-presence-approval-channel.md)
// and fixes the rules that apply at that moment; the Rules tab shows them.
// Once approved, the footer follows the queue and the run: what the queued
// plan waits for, then the worker's session and PR, or why the run failed,
// and once LADO verified the PR's head, its integration approval and merge.
// A workspace task with a pull request in each of several repositories (#64)
// lists them, and one approval names them all.
// The Timings tab shows how long each stage took; the Usage tab what its
// sessions spend and the alerts LADO raised (issue #42). The Relays tab lists
// the developer instructions LADO relayed to the task's workers (issue #49).
// A task the production log watch created leads its Plan tab with the
// incident: how often and where LADO saw it, and the action that ignores it
// (issue #87). A task or part that waits on an account usage limit offers to
// release it, for a developer who switched accounts (issue #92).
import { useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { X } from "lucide-react";
import { Fragment, useEffect, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	useApproveLadoPlan,
	useLadoPlan,
	useLadoTaskParts,
	useLadoTasks,
	useLadoTaskView,
	useRequestLadoPlan,
	useRunLadoTaskFromIssue,
} from "../../hooks/useLado";
import { formatTimeCompact } from "../../lib/format-time";
import {
	fetchLadoEffective,
	LadoApiError,
	ladoEffectiveQueryKey,
	ladoIssueLabel,
	ladoMergeRequestable,
	type LadoIssueComment,
	type LadoPlan,
	type LadoRepository,
	type LadoTask,
	type LadoTaskView,
} from "../../lib/lado";
import { ladoChangeKindLabel, ladoErrorText, ladoPlanProblemText, ladoQueueErrorText, ladoReasonText } from "../../lib/lado-errors";
import { useNavigateToSession } from "../../lib/navigate-to-session";
import { cn } from "../../lib/utils";
import { ChatMarkdown } from "../chat/ChatMarkdown";
import { ProductExternalLink } from "../ProductExternalLink";
import { Button } from "../ui/button";
import {
	Dialog,
	DialogClose,
	DialogContent,
	DialogTitle,
	settingsDialogContentClass,
	settingsDialogFooterClass,
	settingsDialogHeaderClass,
} from "../ui/dialog";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "../ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "../ui/tabs";
import {
	ladoMergeable,
	ladoMissingPRRepos,
	ladoOpenPlanWorker,
	ladoTaskReason,
	ladoTaskStatus,
	ladoTaskToneDotClass,
	ladoTrackedPRs,
	ladoTrackedPRStatus,
} from "./lado-task-status";
import { LadoAccountLimitRelease, ladoTaskAccountLimited } from "./LadoAccountLimitRelease";
import { LadoTaskLogIncident } from "./LadoCardLogIncident";
import { LadoPartsProgress, LadoPlanParts } from "./LadoParts";
import { LadoPlanReview } from "./LadoPlanReview";
import { LadoPlanWorkerStatus } from "./LadoPlanWorkerStatus";
import { LadoTaskRelays } from "./LadoTaskRelays";
import { LadoTaskRules } from "./LadoTaskRules";
import { LadoTaskTimings } from "./LadoTaskTimings";
import { LadoTaskUsage } from "./LadoTaskUsage";
import { LadoIntegrationAction, LadoRepostStatus } from "./LadoVerificationSection";

const compactButtonClass = "h-8 rounded-[10px] px-4 text-sm";

/** The states of a task whose worker runs, or whose PR LADO verifies, integrates or saw merged. */
const runStates = new Set<LadoTask["state"]>(["running", "validating", "integration_pending", "integrating", "completed"]);

/** The daemon refused an approval because the rules changed after they were read. */
function rulesChanged(error: unknown): boolean {
	return error instanceof LadoApiError && error.code === "LADO_RULES_CHANGED";
}

/** The task view's tabs. */
export type LadoTaskTab = "plan" | "rules" | "relays" | "timings" | "usage";

export function LadoTaskDialog({
	projectId,
	taskId,
	repositories,
	initialTab = "plan",
	openRelayId,
	onOpenChange,
}: {
	projectId: string;
	taskId: string | null;
	repositories: readonly LadoRepository[];
	/** The tab the view opens on: a LADO alert's notification opens Usage. */
	initialTab?: LadoTaskTab;
	/** A relay whose confirm dialog opens over the Relays tab: its awaiting notification's (issue #41). */
	openRelayId?: string;
	onOpenChange: (open: boolean) => void;
}) {
	const { t } = useTranslation();
	const view = useLadoTaskView(taskId);
	const data = view.data;
	const title = data?.task.issue.title ?? "";
	const issueLabel = data ? ladoIssueLabel(data.task.issue.number, data.task.repository, repositories) : "";
	return (
		<Dialog open={taskId !== null} onOpenChange={onOpenChange}>
			<DialogContent
				showCloseButton={false}
				aria-describedby={undefined}
				className={cn(settingsDialogContentClass, "h-[min(780px,calc(100svh-48px))] w-[min(1080px,calc(100vw-24px))]")}
				data-testid="lado-task-dialog"
			>
				<DialogClose asChild>
					<button type="button" className="settings-dialog-close-button settings-close-button" aria-label={t("lado.view.close")}>
						<X className="size-4" aria-hidden="true" />
					</button>
				</DialogClose>
				<div className={cn(settingsDialogHeaderClass, "gap-1 p-5 pr-12")}>
					{data ? (
						<ProductExternalLink
							href={data.task.issue.url}
							ariaLabel={t("lado.task.openIssue", { issue: issueLabel })}
							className="w-fit font-mono text-2xs text-muted-foreground hover:text-foreground"
						>
							{issueLabel}
						</ProductExternalLink>
					) : null}
					<DialogTitle className="settings-dialog-title text-base">{title}</DialogTitle>
				</div>
				{view.isPending ? (
					<p className="p-5 text-control text-settings-muted" role="status">{t("common.loading")}</p>
				) : view.isError || !data || !taskId ? (
					<p className="p-5 text-caption leading-4 text-error" role="alert">{ladoErrorText(t, view.error)}</p>
				) : (
					<TaskViewBody
						key={`${taskId}:${initialTab}:${openRelayId ?? ""}`}
						projectId={projectId}
						taskId={taskId}
						view={data}
						initialTab={initialTab}
						openRelayId={openRelayId}
						onClose={() => onOpenChange(false)}
					/>
				)}
			</DialogContent>
		</Dialog>
	);
}

function TaskViewBody({
	projectId,
	taskId,
	view,
	initialTab,
	openRelayId,
	onClose,
}: {
	projectId: string;
	taskId: string;
	view: LadoTaskView;
	initialTab: LadoTaskTab;
	openRelayId?: string;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const queryClient = useQueryClient();
	const requestPlan = useRequestLadoPlan(projectId, taskId);
	const approve = useApproveLadoPlan(projectId, taskId);
	const runFromIssue = useRunLadoTaskFromIssue(projectId);
	const [tab, setTab] = useState<string>(initialTab);
	const [readingRules, setReadingRules] = useState(false);
	const [rulesReadError, setRulesReadError] = useState<unknown>(null);
	const revisions = view.history.revisions;
	const latest = revisions.at(-1);
	const [selected, setSelected] = useState<string | null>(latest?.id ?? null);
	// A new revision arriving while the view is open becomes the one shown.
	useEffect(() => {
		setSelected(latest?.id ?? null);
	}, [latest?.id]);
	const plan = useLadoPlan(selected);
	const [changing, setChanging] = useState(false);
	const [note, setNote] = useState("");
	const noteId = useId();
	// The project's task list follows the worker's session and PR, which do
	// not refresh the view; the view reads the issue again only when it opens.
	const listed = useLadoTasks(projectId).data?.find((candidate) => candidate.id === taskId);
	const task = listed ?? view.task;
	const open = task.state !== "cancelled" && task.state !== "closed_unmerged";
	// A plan worker stays open while it fixes the problems of the revision it
	// pinned, so a new plan is still on its way then.
	const worker = task.plan.worker;
	const workerShown = ladoOpenPlanWorker(task) ?? (worker?.phase === "failed" ? worker : undefined);
	const pending = task.plan.requestPending || ladoOpenPlanWorker(task) !== undefined;
	const shown = plan.data;
	// The parts progress reads the same parts; a part can wait on an account limit too.
	const parts = useLadoTaskParts(taskId, Boolean(task.parts));
	const accountLimited = open && ladoTaskAccountLimited(task, parts.data?.parts);
	// An approved plan is approved again when the rules or the issue changed
	// since, or when its run failed. When the rules it was approved with block
	// the run, approving again would sign the same rules; fixing the problems
	// (agent or rules) changes them, and the task then needs review, so a
	// blocked plan is neither ready nor approvable.
	const reapprove = task.state === "review_required" || task.state === "failed";
	const blocked = task.state === "blocked";
	const queueing = task.state === "queued" || task.state === "dispatching";
	// LADO runs one worker per task: while its session lives, while LADO
	// verifies or integrates its PR, or once its work merged, the daemon
	// approves no plan of the task. That holds for the session of an older
	// approval's run too, which comes as previousExecution.
	const runHolds =
		runStates.has(task.state) ||
		(task.execution !== undefined && !task.execution.sessionEnded) ||
		(task.previousExecution !== undefined && !task.previousExecution.sessionEnded);
	const approving = readingRules || approve.isPending;
	const approvable = open && !pending && shown !== undefined && shown.latest && shown.revision.valid && (!shown.approved || reapprove);
	const canApprove = approvable && !runHolds && !approving;
	const runLine = task.state === "failed" || (task.execution !== undefined && (runStates.has(task.state) || task.state === "closed_unmerged"));
	const notice = approvalNotice(task, view, t);
	const mutationError = requestPlan.error ?? approve.error ?? runFromIssue.error ?? rulesReadError;
	const staleRules = rulesChanged(approve.error) || rulesChanged(runFromIssue.error);
	// The issue text the view shows; a plan from the issue is made only from it.
	const issueSha256 = view.issue?.sha256;

	// The approval fixes the rules that apply now, so they are read again here
	// rather than taken from the Rules tab. The desktop app's main process reads
	// and signs them itself; the hash is what a browser sends.
	const approvePlan = async (target: LadoPlan) => {
		approve.reset();
		runFromIssue.reset();
		setRulesReadError(null);
		setReadingRules(true);
		let policySha256: string;
		try {
			const rules = await queryClient.fetchQuery({
				queryKey: ladoEffectiveQueryKey(projectId, taskId),
				queryFn: () => fetchLadoEffective(projectId, taskId),
				staleTime: 0,
			});
			policySha256 = rules.snapshotSha256;
		} catch (error) {
			setRulesReadError(error);
			return;
		} finally {
			setReadingRules(false);
		}
		approve.mutate(
			{ revisionId: target.revision.id, sha256: target.revision.sha256, policySha256 },
			{
				onError: (error) => {
					// Read the rules as they are now, for the developer to check again.
					if (rulesChanged(error)) {
						void queryClient.invalidateQueries({ queryKey: ladoEffectiveQueryKey(projectId, taskId), refetchType: "all" });
					}
				},
			},
		);
	};

	const sendChanges = () => {
		const text = note.trim();
		if (!text) return;
		requestPlan.mutate(
			{ note: text },
			{
				onSuccess: () => {
					setChanging(false);
					setNote("");
				},
			},
		);
	};

	return (
		<>
			<div className="grid min-h-0 flex-1 grid-cols-1 border-t border-[var(--color-border-settings-dialog)] md:grid-cols-2 md:divide-x md:divide-[var(--color-border-settings-dialog)]">
				<IssuePane
					view={view}
					canUseComments={open}
					busy={requestPlan.isPending}
					onUseAsPlan={(comment) => requestPlan.mutate({ sourceCommentId: comment.id })}
				/>
				<Tabs value={tab} onValueChange={setTab} asChild>
					<section className="settings-thin-scrollbar flex min-h-0 flex-col gap-4 overflow-y-auto p-5">
						<div className="flex min-w-0 items-center gap-3">
							<TabsList className="h-8 shrink-0">
								{/* The app styles buttons outside Tailwind's layers, so the type sits on the span. */}
								<TabsTrigger value="plan">
									<span className="text-xs font-medium">{t("lado.view.plan")}</span>
								</TabsTrigger>
								<TabsTrigger value="rules">
									<span className="text-xs font-medium">{t("lado.rules.title")}</span>
								</TabsTrigger>
								<TabsTrigger value="relays">
									<span className="text-xs font-medium">{t("lado.relays.title")}</span>
								</TabsTrigger>
								<TabsTrigger value="timings">
									<span className="text-xs font-medium">{t("lado.timings.title")}</span>
								</TabsTrigger>
								<TabsTrigger value="usage">
									<span className="text-xs font-medium">{t("lado.usage.title")}</span>
								</TabsTrigger>
							</TabsList>
							{tab !== "plan" ? null : revisions.length > 1 ? (
								<Select value={selected ?? undefined} onValueChange={setSelected}>
									<SelectTrigger size="sm" className="ml-auto min-w-0 px-2.5 text-xs" aria-label={t("lado.view.plan")}>
										<SelectValue />
									</SelectTrigger>
									<SelectContent>
										{[...revisions].reverse().map((revision) => (
											<SelectItem key={revision.id} value={revision.id}>
												{revision.id === latest?.id
													? t("lado.view.revisionLatest", { number: revision.number })
													: t("lado.view.revision", { number: revision.number })}
											</SelectItem>
										))}
									</SelectContent>
								</Select>
							) : latest ? (
								<span className="ml-auto text-xs text-muted-foreground">{t("lado.view.revision", { number: latest.number })}</span>
							) : null}
						</div>
						<TabsContent value="plan" className="flex flex-none flex-col gap-4">
							<LadoTaskLogIncident projectId={projectId} task={task} />
							{view.task.state === "cancelled" ? (
								<p className="text-control text-settings-muted">{t("lado.view.cancelled")}</p>
							) : null}
							{notice ? (
								<p className="text-caption leading-4 text-[var(--color-status-needs-you)]" role="status">{notice}</p>
							) : null}
							{approvable && runHolds ? (
								<p className="text-caption leading-4 text-settings-muted" role="status">{t("lado.error.taskRunning")}</p>
							) : null}
							{view.issueChangedSincePlan ? (
								<p className="text-caption leading-4 text-[var(--color-status-needs-you)]" role="status">{t("lado.view.issueChanged")}</p>
							) : null}
							{workerShown ? (
								<LadoPlanWorkerStatus task={task} worker={workerShown} onClose={onClose} />
							) : pending ? (
								<p className="text-control text-settings-muted" role="status">{t("lado.view.waitingForPlan")}</p>
							) : task.plan.requestError ? (
								<p className="text-caption leading-4 text-error" role="alert">
									{t("lado.view.requestFailed", { reason: task.plan.requestError })}
								</p>
							) : null}
							{shown && !shown.latest ? (
								<p className="text-caption leading-4 text-settings-muted">{t("lado.error.planSuperseded")}</p>
							) : null}
							{accountLimited ? (
								<div className="flex">
									<LadoAccountLimitRelease className="-ml-2" />
								</div>
							) : null}
							{task.parts ? <LadoPartsProgress task={task} onClose={onClose} /> : null}
							{!latest ? (
								// While a plan is on its way, the line above says so.
								pending ? null : <p className="text-control text-settings-muted">{t("lado.view.noPlan")}</p>
							) : plan.isError ? (
								<p className="text-caption leading-4 text-error" role="alert">{ladoErrorText(t, plan.error)}</p>
							) : shown ? (
								<PlanContent plan={shown} approvals={view.history.approvals} />
							) : null}
							{changing ? (
								<div className="flex flex-col gap-2">
									<label htmlFor={noteId} className="text-xs font-medium text-foreground">{t("lado.view.changeNote")}</label>
									<textarea
										id={noteId}
										value={note}
										onChange={(event) => setNote(event.target.value)}
										placeholder={t("lado.view.changeNotePlaceholder")}
										className="settings-field-control min-h-(--size-textarea-min) resize-none rounded-md! py-2.5"
										disabled={requestPlan.isPending}
									/>
								</div>
							) : null}
						</TabsContent>
						<TabsContent value="rules" className="flex-none">
							<LadoTaskRules projectId={projectId} task={task} />
						</TabsContent>
						<TabsContent value="relays" className="flex-none">
							<LadoTaskRelays taskId={taskId} openRelayId={openRelayId} />
						</TabsContent>
						<TabsContent value="timings" className="flex-none">
							<LadoTaskTimings taskId={taskId} />
						</TabsContent>
						<TabsContent value="usage" className="flex-none">
							<LadoTaskUsage projectId={projectId} taskId={taskId} />
						</TabsContent>
					</section>
				</Tabs>
			</div>
			<div className={cn(settingsDialogFooterClass, "gap-2 p-4")}>
				{runLine ? <RunStatus task={task} onClose={onClose} /> : null}
				{staleRules ? (
					<p role="status" className="mr-auto text-caption leading-4 text-[var(--color-status-needs-you)]">{t("lado.view.rulesJustChanged")}</p>
				) : mutationError ? (
					<p role="alert" className="mr-auto text-caption leading-4 text-error">{ladoErrorText(t, mutationError)}</p>
				) : null}
				{!open ? null : changing ? (
					<>
						<Button type="button" variant="footer" className={compactButtonClass} disabled={requestPlan.isPending} onClick={() => setChanging(false)}>
							{t("lado.view.cancelChanges")}
						</Button>
						<Button type="button" variant="footer-primary" className={compactButtonClass} disabled={!note.trim() || requestPlan.isPending} onClick={sendChanges}>
							{requestPlan.isPending ? t("lado.view.requestingPlan") : t("lado.view.sendChanges")}
						</Button>
					</>
				) : !latest ? (
					<>
						<Button
							type="button"
							variant="footer"
							className={compactButtonClass}
							title={t("lado.task.runDirectlyHint")}
							disabled={!issueSha256 || pending || requestPlan.isPending || runFromIssue.isPending}
							onClick={() => {
								if (!issueSha256) return;
								requestPlan.reset();
								runFromIssue.mutate({ taskId, issueSha256 });
							}}
						>
							{runFromIssue.isPending ? t("lado.view.runningFromIssue") : t("lado.view.runFromIssue")}
						</Button>
						<Button
							type="button"
							variant="footer-primary"
							className={compactButtonClass}
							disabled={pending || requestPlan.isPending || runFromIssue.isPending}
							onClick={() => {
								runFromIssue.reset();
								requestPlan.mutate({});
							}}
						>
							{requestPlan.isPending ? t("lado.view.requestingPlan") : t("lado.view.requestPlan")}
						</Button>
					</>
				) : (
					<>
						<Button
							type="button"
							variant="footer"
							className={compactButtonClass}
							disabled={pending || requestPlan.isPending}
							onClick={() => {
								setChanging(true);
								setTab("plan");
							}}
						>
							{t("lado.view.requestChanges")}
						</Button>
						{queueing ? (
							<QueueStatus task={task} />
						) : shown?.approved && !reapprove && !blocked ? (
							<span className="text-control font-medium text-[var(--color-status-ready)]">{t("lado.view.approved")}</span>
						) : (
							<Button
								type="button"
								variant="footer-primary"
								className={compactButtonClass}
								disabled={!canApprove}
								onClick={() => shown && void approvePlan(shown)}
							>
								{approving ? t("lado.view.approving") : t("lado.view.approve")}
							</Button>
						)}
					</>
				)}
			</div>
		</>
	);
}

/**
 * Why an approved plan needs the developer again. Changed rules and rules that
 * block the run point to the Rules tab, and a base workers cannot start from
 * to Request changes, since only a new plan fixes it; the queue's other
 * reasons say themselves, except an edited issue, which the view already
 * reports.
 */
function approvalNotice(task: LadoTask, view: LadoTaskView, t: TFunction): string | null {
	const reason = task.stateReason;
	if (task.state === "review_required") {
		if (!reason || reason === "rules_changed") return t("lado.view.rulesNeedReview");
		return reason === "issue_edited" && view.issueChangedSincePlan ? null : ladoReasonText(t, reason);
	}
	if (task.state === "blocked") {
		if (!reason || reason === "blocking_snapshot") return t("lado.view.rulesBlocked");
		return reason === "base_ref_mismatch" ? t("lado.view.baseRefMismatch") : ladoReasonText(t, reason);
	}
	return null;
}

/** Where an approved plan waits, in place of the approval it already has. */
function QueueStatus({ task }: { task: LadoTask }) {
	const { t, i18n } = useTranslation();
	const status = ladoTaskStatus(task, t);
	const reason = ladoTaskReason(task, t, i18n.language);
	return (
		<span className="flex min-w-0 items-center gap-2 text-control" role="status" data-testid="lado-queue-status">
			<span className={cn("size-1.5 shrink-0 rounded-full", ladoTaskToneDotClass[status.tone])} aria-hidden="true" />
			<span className="shrink-0 font-medium text-foreground">{status.label}</span>
			{reason ? (
				<>
					{/* Spaces for the text read aloud; the flex gap lays the row out. */}
					{" "}
					<span aria-hidden="true" className="text-passive">·</span>{" "}
					<span className="min-w-0 truncate text-settings-muted">{reason}</span>
				</>
			) : null}
		</span>
	);
}

/**
 * The run above the footer's actions: its state and why (it failed, what
 * LADO's verification of the PR waits for or found, or that the work merged
 * without approval), the worker's session and PR, and the decision on the
 * PR's head (approve its integration, then merge it), with what the last
 * attempt ran into, or that the approved head has no status yet, under it.
 * Opening the session leaves the board for it.
 */
function RunStatus({ task, onClose }: { task: LadoTask; onClose: () => void }) {
	const { t, i18n } = useTranslation();
	const navigateToSession = useNavigateToSession();
	// The run's own state, also while a new plan for the task is on its way.
	const failed = task.state === "failed";
	const status = failed ? { label: t("lado.task.state.failed"), tone: "attention" as const } : ladoTaskStatus(task, t);
	// An approved head whose status LADO could not post yet gets its own line.
	const notPosted = task.state === "integrating" && task.stateReason === "status_not_posted";
	const reason = failed ? ladoReasonText(t, task.stateReason) : notPosted ? "" : (ladoTaskReason(task, t, i18n.language) ?? "");
	const error = failed && task.queue?.error ? ladoQueueErrorText(t, task.queue.error) : "";
	const execution = task.execution;
	const tracked = execution ? ladoTrackedPRs(execution) : [];
	const many = tracked.length > 1;
	const missing = execution ? ladoMissingPRRepos(execution, task.stateReason) : [];
	// The task's PRs approve together; the next in merge order merges.
	const next = many && execution ? tracked.find((one) => ladoMergeable(execution, one)) : undefined;
	const firstOpen = tracked.find((one) => !one.merged && !one.closed);
	const pr = many
		? task.state === "integration_pending"
			? firstOpen
			: next
		: execution?.pr && !execution.pr.merged && !execution.pr.closed
			? execution.pr
			: undefined;
	// The Merge button only for a head that waits for it (#31); LADO merges the others.
	const waitsForMerge = many ? next !== undefined : ladoMergeRequestable(tracked.find((one) => one.url === pr?.url)?.integration.mergeState);
	const action = !pr ? null : task.state === "integration_pending" ? "approve" : task.state === "integrating" && waitsForMerge ? "merge" : null;
	// The open PR whose approved head's status LADO could not post.
	const notPostedPR = tracked.find((one) => !one.merged && !one.closed && one.integration.statusState === "failed");
	// Spaces for the text read aloud; the flex gap lays the row out.
	const separator = (
		<>
			{" "}
			<span aria-hidden="true" className="text-passive">·</span>{" "}
		</>
	);
	return (
		<div className="flex min-w-0 basis-full flex-col gap-1 text-caption leading-4" data-testid="lado-run-status">
			<div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
				{/* Only the state is announced; the session and the PR are controls. */}
				<span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1" role="status">
					<span className={cn("size-1.5 shrink-0 rounded-full", ladoTaskToneDotClass[status.tone])} aria-hidden="true" />
					<span className="font-medium text-foreground">{status.label}</span>
					{reason ? (
						<>
							{separator}
							<span className="text-settings-muted">{reason}</span>
						</>
					) : null}
				</span>
				{execution ? (
					<>
						{separator}
						<button
							type="button"
							className="rounded-sm text-foreground underline-offset-2 outline-none hover:underline focus-visible:outline-2 focus-visible:outline-ring"
							onClick={() => {
								onClose();
								navigateToSession(task.projectId, execution.sessionId);
							}}
						>
							{/* The app styles buttons outside Tailwind's layers, so the type sits on the span. */}
							<span className="text-caption leading-4">{t("lado.view.openSession")}</span>
						</button>
					</>
				) : null}
				{execution?.pr && !many ? (
					<>
						{separator}
						<ProductExternalLink
							href={execution.pr.url}
							ariaLabel={t("lado.view.openPR", { number: execution.pr.number })}
							className="font-mono text-settings-muted hover:text-foreground"
						>
							{t("lado.view.prNumber", { number: execution.pr.number })}
						</ProductExternalLink>
					</>
				) : null}
				{/* The session's other open PRs, which LADO neither tracks nor verifies (#59); read by their text. */}
				{(execution?.untrackedPrs ?? []).map((untracked) => (
					<Fragment key={untracked.url}>
						{separator}
						<ProductExternalLink
							href={untracked.url}
							className="font-mono text-settings-muted hover:text-foreground"
						>
							{t("lado.view.untrackedPR", { number: untracked.number })}
						</ProductExternalLink>
					</Fragment>
				))}
				{execution && pr && action ? (
					<span className="ml-auto">
						<LadoIntegrationAction
							projectId={task.projectId}
							sessionId={execution.sessionId}
							action={action}
							pr={pr}
							headSha={pr.headSha}
							task={many && action === "approve"}
							variant="footer-primary"
							className={compactButtonClass}
						/>
					</span>
				) : null}
			</div>
			{many || missing.length > 0 ? (
				<ul className="flex min-w-0 flex-col gap-0.5 pl-3.5" data-testid="lado-run-prs">
					{(many ? tracked : []).map((one) => {
						const prStatus = ladoTrackedPRStatus(one, t);
						return (
							<li key={one.url} className="flex min-w-0 flex-wrap items-center gap-x-2" data-testid="lado-run-pr" data-repo={one.repo}>
								<span className={cn("size-1.5 shrink-0 rounded-full", ladoTaskToneDotClass[prStatus.tone])} aria-hidden="true" />
								{one.repo ? <span className="font-mono text-foreground">{one.repo}</span> : null}
								<ProductExternalLink
									href={one.url}
									ariaLabel={t("lado.view.openPR", { number: one.number })}
									className="font-mono text-settings-muted hover:text-foreground"
								>
									{t("lado.view.prNumber", { number: one.number })}
								</ProductExternalLink>
								{separator}
								<span className="text-foreground">{prStatus.label}</span>
								{one.stateReason ? (
									<>
										{separator}
										<span className="text-settings-muted">{ladoReasonText(t, one.stateReason)}</span>
									</>
								) : null}
							</li>
						);
					})}
					{missing.map((repo) => (
						<li key={`missing:${repo}`} className="flex min-w-0 flex-wrap items-center gap-x-2" data-testid="lado-run-pr-missing" data-repo={repo}>
							<span className={cn("size-1.5 shrink-0 rounded-full", ladoTaskToneDotClass.muted)} aria-hidden="true" />
							<span className="font-mono text-foreground">{repo}</span>
							<span className="text-settings-muted">{t("lado.view.noPR")}</span>
						</li>
					))}
				</ul>
			) : null}
			{notPosted ? (
				<div className="flex min-w-0 flex-col items-start gap-0.5 pl-3.5">
					<p className="text-[var(--color-status-in-review)]" data-testid="lado-run-not-posted">
						{ladoReasonText(t, "status_not_posted")}
					</p>
					{execution && (many ? notPostedPR : pr) ? (
						<LadoRepostStatus projectId={task.projectId} sessionId={execution.sessionId} prUrl={many ? notPostedPR?.url : undefined} />
					) : null}
				</div>
			) : null}
			{/* Under the label, past the dot and its gap; the whole text on hover. */}
			{error ? (
				<p className="truncate pl-3.5 text-settings-muted" title={error} data-testid="lado-run-error">
					{error}
				</p>
			) : null}
		</div>
	);
}

function IssuePane({
	view,
	canUseComments,
	busy,
	onUseAsPlan,
}: {
	view: LadoTaskView;
	canUseComments: boolean;
	busy: boolean;
	onUseAsPlan: (comment: LadoIssueComment) => void;
}) {
	const { t } = useTranslation();
	return (
		<section aria-label={t("lado.view.issue")} className="settings-thin-scrollbar flex min-h-0 flex-col gap-4 overflow-y-auto p-5">
			{view.issueReadError ? (
				<p className="text-caption leading-4 text-error" role="alert">
					{t("lado.view.issueReadFailed", { reason: view.issueReadError })}
				</p>
			) : view.issue ? (
				view.issue.body.trim() ? (
					<ChatMarkdown text={view.issue.body} safeOrigin />
				) : (
					<p className="text-control text-settings-muted">{t("lado.view.noBody")}</p>
				)
			) : null}
			<div className="flex flex-col gap-2">
				<h3 className="text-sm font-semibold text-foreground">
					{t("lado.view.comments")} <span className="tabular-nums font-normal text-passive">{view.comments.length}</span>
				</h3>
				{view.comments.length === 0 ? (
					<p className="text-control text-settings-muted">{t("lado.view.noComments")}</p>
				) : (
					<ul className="overflow-hidden rounded-md border border-[var(--color-border-settings-dialog)]">
						{view.comments.map((comment) => (
							<li
								key={comment.id}
								className="flex flex-col gap-2 border-b border-[var(--color-border-settings-dialog)] px-3 py-2.5 last:border-b-0"
								data-testid="lado-issue-comment"
								data-comment-id={comment.id}
							>
								<div className="flex min-w-0 items-center gap-2 text-2xs text-muted-foreground">
									<span className="truncate font-medium text-foreground">{comment.author}</span>
									<span className="shrink-0 tabular-nums">{formatTimeCompact(comment.createdAt)}</span>
									{comment.included && canUseComments ? (
										<Button
											type="button"
											variant="ghost"
											size="sm"
											className="ml-auto h-6 px-2 text-2xs"
											disabled={busy}
											onClick={() => onUseAsPlan(comment)}
										>
											{t("lado.view.useAsPlan")}
										</Button>
									) : null}
								</div>
								<div className={cn(!comment.included && "opacity-70")}>
									<ChatMarkdown text={comment.body} safeOrigin muted={!comment.included} />
								</div>
								<CommentNote comment={comment} />
							</li>
						))}
					</ul>
				)}
			</div>
		</section>
	);
}

// Why a comment is left out of plan requests, if it is.
function CommentNote({ comment }: { comment: LadoIssueComment }) {
	const { t } = useTranslation();
	const note = comment.byLado
		? t("lado.view.commentByLado")
		: !comment.authorTrusted
			? t("lado.view.commentUntrusted")
			: !comment.included
				? t("lado.view.commentOmitted")
				: null;
	return note ? <p className="text-2xs text-passive">{note}</p> : null;
}

const riskKeys = {
	low: "lado.view.risk.low",
	medium: "lado.view.risk.medium",
	high: "lado.view.risk.high",
} as const;

function PlanContent({ plan, approvals }: { plan: LadoPlan; approvals: LadoTaskView["history"]["approvals"] }) {
	const { t } = useTranslation();
	const { revision, plan: content } = plan;
	// A plan LADO wrote from the issue itself had no plan worker or review.
	const source = revision.source === "issue"
		? t("lado.view.revisionFromIssue")
		: content.planSource?.startsWith("comment:")
			? t("lado.view.sourceComment", { comment: content.planSource.slice("comment:".length) })
			: content.planSource === "issue"
				? t("lado.view.sourceIssue")
				: null;
	const olderApproved = plan.latest && !plan.approved && approvals.some((approval) => approval.revisionId !== revision.id);
	const riskKey = content.risk ? riskKeys[content.risk as keyof typeof riskKeys] : undefined;
	const risk = riskKey ? t(riskKey) : content.risk;
	return (
		<div className="flex flex-col gap-4" data-testid="lado-plan" data-revision-id={revision.id}>
			{source || revision.source === "user" ? (
				<p className="text-2xs text-muted-foreground">
					{[source, revision.source === "user" ? t("lado.view.revisionEdited") : null].filter(Boolean).join(" · ")}
				</p>
			) : null}
			{olderApproved ? <p className="text-caption leading-4 text-settings-muted">{t("lado.view.approvedOlder")}</p> : null}
			{!revision.valid ? (
				<div className="flex flex-col gap-1.5" role="alert">
					<h4 className="text-xs font-semibold text-[var(--color-status-needs-you)]">{t("lado.view.problems")}</h4>
					<ul className="flex flex-col gap-1 text-caption leading-4 text-foreground">
						{revision.problems.map((problem, index) => (
							<li key={`${problem.code}-${problem.field ?? ""}-${index}`}>
								{ladoPlanProblemText(t, problem)}
								{problem.detail ? <span className="ml-1.5 break-all font-mono text-muted-foreground">{problem.detail}</span> : null}
							</li>
						))}
					</ul>
				</div>
			) : null}
			<dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 text-xs">
				{content.baseRef ? <PlanFact label={t("lado.view.baseRef")} value={content.baseRef} mono /> : null}
				{risk ? <PlanFact label={t("lado.view.risk")} value={risk} /> : null}
				{content.permissionCeiling ? <PlanFact label={t("lado.view.permission")} value={content.permissionCeiling} mono /> : null}
				{content.changeKinds.length > 0 ? (
					<PlanFact label={t("lado.view.changeKinds")} value={content.changeKinds.map((kind) => ladoChangeKindLabel(t, kind)).join(", ")} />
				) : null}
				<PlanFact
					label={t("lado.view.review")}
					value={
						content.reviewRequired
							? content.reviewer
								? t("lado.view.reviewRequiredBy", { reviewer: content.reviewer })
								: t("lado.view.reviewRequired")
							: t("lado.view.reviewNotRequired")
					}
				/>
			</dl>
			<PlanList title={t("lado.view.steps")} items={content.steps} ordered />
			<LadoPlanParts content={content} />
			<PlanList title={t("lado.view.acceptance")} items={content.acceptanceCriteria} />
			<PlanList title={t("lado.view.affectedPaths")} items={content.affectedPaths} mono />
			<PlanList title={t("lado.view.testCommands")} items={content.testCommands} mono empty={t("lado.view.noTestCommands")} />
			<LadoPlanReview plan={plan} />
			{content.body ? <ChatMarkdown text={content.body} safeOrigin /> : null}
		</div>
	);
}

function PlanFact({ label, value, mono = false }: { label: string; value: string; mono?: boolean }) {
	return (
		<>
			<dt className="text-muted-foreground">{label}</dt>
			<dd className={cn("min-w-0 break-words text-foreground", mono && "font-mono")}>{value}</dd>
		</>
	);
}

function PlanList({
	title,
	items,
	ordered = false,
	mono = false,
	empty,
}: {
	title: string;
	items: string[];
	ordered?: boolean;
	mono?: boolean;
	empty?: string;
}) {
	if (items.length === 0 && !empty) return null;
	const List = ordered ? "ol" : "ul";
	return (
		<div className="flex flex-col gap-1.5">
			<h4 className="text-xs font-semibold text-foreground">{title}</h4>
			{items.length === 0 ? (
				<p className="text-xs text-muted-foreground">{empty}</p>
			) : (
				<List className={cn("flex flex-col gap-1 pl-5 text-xs leading-5 text-foreground", ordered ? "list-decimal" : "list-disc", mono && "font-mono")}>
					{items.map((item, index) => (
						<li key={`${index}-${item}`} className="break-words">{item}</li>
					))}
				</List>
			)}
		</div>
	);
}
