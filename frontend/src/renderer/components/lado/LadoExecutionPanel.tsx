// LADO fork: a LADO run's active snapshot in its session's inspector
// (docs/LJY-PRD/HARNESS.md §12, PRD HAR-005). It shows what the approval
// fixed, never the rules now: the agent and the mode it started in, the
// permission ceiling, the rules that were on and the text the worker got, the
// local setup items its session got, the plan revision, how far the base
// moved, when LADO stops the run, and the resolve worker LADO started for
// the run's PR once it conflicted after the worker's session ended. Once the
// worker opened a PR, the Verification section under it shows what LADO
// verified on the PR's head.
import { agentLabel, InspectorSection } from "@aoagents/product-ui";
import { ChevronDown } from "@/components/app-icons";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { useLadoExecution } from "../../hooks/useLado";
import { formatTimeCompact } from "../../lib/format-time";
import { LADO_MAX_RESOLVE_ATTEMPTS, LadoApiError, type LadoExecution, type LadoExecutionResolve } from "../../lib/lado";
import { ladoErrorText, ladoReasonText, ladoSetupKindLabel } from "../../lib/lado-errors";
import { ladoRuleName } from "../../lib/lado-rules";
import { useNavigateToSession } from "../../lib/navigate-to-session";
import { cn } from "../../lib/utils";
import type { WorkspaceSession } from "../../types/workspace";
import { formatResetTime } from "../../lib/lado-format";
import { ladoCeilingModeLabel } from "./LadoRuleRows";
import { ladoSessionProjectId } from "./LadoSessionLine";
import { LadoVerificationSection } from "./LadoVerificationSection";
import { Pressable } from "../ui/pressable";

export function LadoExecutionPanel({ session, hostId }: { session: WorkspaceSession; hostId?: string }) {
	const { t } = useTranslation();
	const projectId = ladoSessionProjectId(session, hostId);
	const execution = useLadoExecution(session.id, projectId !== undefined);
	// Every run has its snapshot; an answer without one is not a run to show.
	if (execution.data?.snapshot && projectId) {
		return (
			<>
				<ExecutionSnapshot execution={execution.data} projectId={projectId} />
				<LadoVerificationSection execution={execution.data} projectId={projectId} />
			</>
		);
	}
	// Most sessions are not LADO runs, so nothing shows while the run loads or
	// when the daemon cannot be reached; a daemon that answers for the run
	// with an error says why.
	if (execution.error instanceof LadoApiError && execution.error.code) {
		return (
			<InspectorSection title={t("lado.run.title")}>
				<p className="text-xs leading-normal text-error" role="alert">
					{ladoErrorText(t, execution.error)}
				</p>
			</InspectorSection>
		);
	}
	return null;
}

function ExecutionSnapshot({ execution, projectId }: { execution: LadoExecution; projectId: string }) {
	const { t, i18n } = useTranslation();
	const { snapshot, plan, base } = execution;
	const rules = snapshot.rules.map((rule) => ladoRuleName(t, rule.id, rule.name));
	// An unknown count reads as no move.
	const ahead = base.commitsAhead ?? 0;
	// Once the session ended without LADO stopping it, the deadline is moot.
	// LADO stops no run whose worker opened a PR. The clock time stays true in
	// a panel nobody refreshes, where "in 5 hr." would not.
	const until = execution.deadlineAt && !execution.sessionEnded ? formatResetTime(execution.deadlineAt, i18n.language) : null;
	const deadline = execution.timedOutAt
		? ladoReasonText(t, "timed_out")
		: !until
			? null
			: execution.pr
				? t("lado.run.prOpen")
				: t("lado.run.stops", { time: until.visible });
	return (
		<InspectorSection title={t("lado.run.title")}>
			<div className="flex flex-col gap-2.5" data-testid="lado-execution-panel">
				<dl className="grid grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-4 gap-y-1.5 text-sm">
					<Fact label={t("lado.run.agent")}>
						{agentLabel(snapshot.agent)}
						{snapshot.model ? (
							<>
								{" "}
								<span className="font-mono text-xs text-muted-foreground">{snapshot.model}</span>
							</>
						) : null}
					</Fact>
					<Fact label={t("lado.run.mode")}>{ladoCeilingModeLabel(t, snapshot.permissionMode)}</Fact>
					<Fact label={t("lado.view.permission")}>{ladoCeilingModeLabel(t, snapshot.permissionCeiling)}</Fact>
					<Fact label={t("lado.view.plan")}>
						{t("lado.run.revisionApproved", { number: plan.number, time: formatTimeCompact(plan.approvedAt) })}
					</Fact>
					<Fact label={t("lado.rules.title")}>
						{rules.length > 0 ? rules.join(", ") : t("lado.run.noRules")}
						{/* The hash the run's board card names. */}
						<span className="block font-mono text-xs text-muted-foreground">{snapshot.sha256.slice(0, 7)}</span>
					</Fact>
					{snapshot.setup.length > 0 ? (
						<Fact label={t("lado.run.setup")}>
							<SetupItems items={snapshot.setup} />
						</Fact>
					) : null}
					{ahead > 0 ? <Fact label={t("lado.run.base")}>{t("lado.run.baseAhead", { count: ahead })}</Fact> : null}
					{deadline ? <Fact label={t("lado.run.deadline")}>{deadline}</Fact> : null}
					{execution.resolve ? (
						<Fact label={t("lado.run.resolveWorker")}>
							<ResolveWorker resolve={execution.resolve} projectId={projectId} />
						</Fact>
					) : null}
				</dl>
				<WorkerText prompt={snapshot.prompt} />
			</div>
		</InspectorSection>
	);
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
	return (
		<>
			<dt className="text-muted-foreground">{label}</dt>
			<dd className="min-w-0 break-words text-foreground">{children}</dd>
		</>
	);
}

/**
 * The resolve worker of the run's PR: where it stands, how many workers in a
 * row failed, a link to the newest one's session and the last failure. A
 * resolve that gave up needs the developer, so it reads in the error color.
 */
function ResolveWorker({ resolve, projectId }: { resolve: LadoExecutionResolve; projectId: string }) {
	const { t } = useTranslation();
	const navigateToSession = useNavigateToSession();
	const state =
		resolve.state === "resolving"
			? t("lado.run.resolveResolving")
			: resolve.state === "needs_human"
				? t("lado.run.resolveNeedsHuman")
				: resolve.attempts === 0 && resolve.sessionId
					? t("lado.run.resolveResolved")
					: null;
	return (
		<span className="flex flex-col gap-0.5" data-testid="lado-resolve-worker">
			<span className={cn(resolve.state === "needs_human" && "text-error")}>
				{[state, resolve.attempts > 0 ? t("lado.run.resolveFailed", { count: resolve.attempts, max: LADO_MAX_RESOLVE_ATTEMPTS }) : null]
					.filter(Boolean)
					.join(" · ")}
			</span>
			{resolve.sessionId ? (
				<Pressable
					className="self-start rounded-sm text-foreground underline-offset-2 outline-none hover:underline focus-visible:outline-2 focus-visible:outline-ring"
					onClick={() => navigateToSession(projectId, resolve.sessionId ?? "")}
				>
					{/* The app styles buttons outside Tailwind's layers, so the type sits on the span. */}
					<span className="text-xs leading-5">{t("lado.view.openSession")}</span>
				</Pressable>
			) : null}
			{resolve.error ? <span className="break-words text-xs text-muted-foreground">{resolve.error}</span> : null}
		</span>
	);
}

/** The local setup items the worker's session got, by name: collapsed until asked for. */
function SetupItems({ items }: { items: LadoExecution["snapshot"]["setup"] }) {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	return (
		<div className="flex flex-col gap-1">
			<Pressable
				aria-expanded={open}
				onClick={() => setOpen((current) => !current)}
				className="flex w-fit items-center gap-1.5 rounded-sm text-foreground outline-none hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
			>
				{/* The app styles buttons outside Tailwind's layers, so the type sits on the span. */}
				<span className="text-sm">{t("lado.setup.adoptions.items", { count: items.length })}</span>
				<ChevronDown aria-hidden="true" className={cn("size-icon-xs text-muted-foreground transition-transform duration-fast", open && "rotate-180")} />
			</Pressable>
			{open ? (
				<ul className="flex flex-col gap-0.5" data-testid="lado-run-setup">
					{items.map((item) => (
						<li key={item.itemId} className="break-words text-sm">
							{item.name}
							<span className="text-xs text-muted-foreground"> · {ladoSetupKindLabel(t, item.kind)}</span>
						</li>
					))}
				</ul>
			) : null}
		</div>
	);
}

/** The rule text the worker's system prompt got: collapsed until asked for. */
function WorkerText({ prompt }: { prompt: string }) {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	return (
		<div className="flex flex-col gap-1.5">
			<Pressable
				aria-expanded={open}
				onClick={() => setOpen((current) => !current)}
				className="flex h-6 w-fit items-center gap-1.5 rounded-sm text-muted-foreground outline-none hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
			>
				{/* The app styles buttons outside Tailwind's layers, so the type sits on the span. */}
				<span className="text-sm">{t("lado.task.rules.workerText")}</span>
				<ChevronDown aria-hidden="true" className={cn("size-icon-xs transition-transform duration-fast", open && "rotate-180")} />
			</Pressable>
			{open ? (
				prompt ? (
					<div
						className="whitespace-pre-wrap break-words rounded-md bg-(--color-bg-secondary) px-3 py-2 text-xs leading-5 text-foreground"
						data-testid="lado-run-worker-text"
					>
						{prompt}
					</div>
				) : (
					<p className="text-xs text-muted-foreground">{t("lado.task.rules.noWorkerText")}</p>
				)
			) : null}
		</div>
	);
}
