// LADO fork: the task view's Relays tab (issue #49): the developer
// instructions LADO relayed from the project's orchestrator to the task's
// running workers, newest first. Each relay shows when it was asked, the worker
// it went to (role and part), what the worker was told, the developer's own
// words it rests on, whether the instruction goes beyond those words or may
// leave the approved plan, and why a failed relay was not delivered. The
// evidence proves only that the developer wrote those words, not that the
// instruction says the same (docs/LJY-PRD/adr/0011-worker-relay.md); the
// beyond-evidence mark says when it does not. A terminal orchestrator's relay
// waits for the developer instead (issue #41): its row says so until its
// deadline and opens the confirm dialog, and a confirmed, rejected or expired
// one says who closed it and when. The task's events refresh the tab
// (lado-events.ts), so a relay shows as LADO records, delivers or fails it.
import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useLadoTaskRelays } from "../../hooks/useLado";
import type { LadoRelay, LadoRelayState } from "../../lib/lado";
import { ladoErrorText } from "../../lib/lado-errors";
import { cn } from "../../lib/utils";
import { Button } from "../ui/button";
import { LadoRelayConfirmDialog } from "./LadoRelayConfirmDialog";
import { roleKeys } from "./LadoTaskTimings";

const stateKeys = {
	sending: "lado.relays.state.sending",
	delivered: "lado.relays.state.delivered",
	failed: "lado.relays.state.failed",
	awaiting_confirmation: "lado.relays.state.awaitingConfirmation",
	rejected: "lado.relays.state.rejected",
	expired: "lado.relays.state.expired",
} as const satisfies Record<LadoRelayState, string>;

const stateDotClass = {
	sending: "bg-[var(--color-status-working)]",
	delivered: "bg-[var(--color-status-ready)]",
	failed: "bg-[var(--color-status-needs-you)]",
	awaiting_confirmation: "bg-[var(--color-status-needs-you)]",
	rejected: "bg-[var(--color-status-idle)]",
	expired: "bg-[var(--color-status-idle)]",
} as const satisfies Record<LadoRelayState, string>;

/** openRelayId opens that relay's confirm dialog: its awaiting notification's. */
export function LadoTaskRelays({ taskId, openRelayId }: { taskId: string; openRelayId?: string }) {
	const { t } = useTranslation();
	const relays = useLadoTaskRelays(taskId);
	const [confirming, setConfirming] = useState<string | null>(openRelayId ?? null);
	if (relays.isPending) {
		return <p className="text-control text-settings-muted" role="status">{t("common.loading")}</p>;
	}
	if (relays.isError) {
		return <p className="text-caption leading-4 text-error" role="alert">{ladoErrorText(t, relays.error)}</p>;
	}
	return (
		<section className="flex flex-col gap-2" aria-label={t("lado.relays.title")} data-testid="lado-task-relays">
			<p className="text-caption leading-4 text-settings-muted">{t("lado.relays.note")}</p>
			{relays.data.length === 0 ? (
				<p className="text-xs text-muted-foreground">{t("lado.relays.none")}</p>
			) : (
				<ul className="flex flex-col divide-y divide-[var(--color-border-settings-dialog)] overflow-hidden rounded-md border border-[var(--color-border-settings-dialog)]">
					{relays.data.map((relay) => (
						<RelayRow key={relay.id} relay={relay} onConfirm={() => setConfirming(relay.id)} />
					))}
				</ul>
			)}
			<LadoRelayConfirmDialog taskId={taskId} relayId={confirming} onClose={() => setConfirming(null)} />
		</section>
	);
}

function RelayRow({ relay, onConfirm }: { relay: LadoRelay; onConfirm: () => void }) {
	const { t, i18n } = useTranslation();
	const time = (iso: string) => new Date(iso).toLocaleString(i18n.language, { dateStyle: "medium", timeStyle: "short" });
	const role = t(roleKeys[relay.workerRole ?? "worker"]);
	return (
		<li
			className="flex min-w-0 flex-col gap-2 px-3 py-2.5 text-xs leading-5"
			data-testid="lado-relay"
			data-relay-id={relay.id}
			data-state={relay.state}
		>
			<div className="flex min-w-0 items-baseline gap-2">
				<span className="shrink-0 font-medium text-foreground" data-testid="lado-relay-worker">
					{relay.partId ? t("lado.relays.workerPart", { role, part: relay.partId }) : role}
				</span>
				<span className="min-w-0 truncate font-mono text-caption text-passive" title={relay.workerSessionId}>
					{relay.workerSessionId}
				</span>
				<span className="ml-auto flex shrink-0 items-center gap-1.5 text-caption text-muted-foreground" data-testid="lado-relay-state">
					<span className={cn("size-1.5 rounded-full", stateDotClass[relay.state])} aria-hidden="true" />
					{t(stateKeys[relay.state])}
				</span>
				<span className="shrink-0 tabular-nums text-caption text-muted-foreground">{time(relay.createdAt)}</span>
			</div>
			<Field label={t("lado.relays.instruction")}>
				<p className="whitespace-pre-wrap break-words text-foreground" data-testid="lado-relay-instruction">
					{relay.instruction}
				</p>
			</Field>
			<Field label={relay.evidenceAt ? t("lado.relays.evidence", { time: time(relay.evidenceAt) }) : t("lado.relays.evidenceQuoted")}>
				<blockquote
					className="whitespace-pre-wrap break-words border-l-2 border-[var(--color-border-settings-dialog)] pl-2 text-muted-foreground"
					data-testid="lado-relay-evidence"
				>
					{relay.evidence}
				</blockquote>
			</Field>
			{relay.beyondEvidence ? (
				<p className="text-caption leading-4 text-[var(--color-status-in-review)]" data-testid="lado-relay-beyond-evidence">
					{t("lado.relays.beyondEvidence")}
				</p>
			) : null}
			{relay.outsidePlan ? (
				<div className="flex flex-col gap-0.5 text-caption leading-4 text-[var(--color-status-in-review)]" data-testid="lado-relay-outside-plan">
					<p>{t("lado.relays.outsidePlan")}</p>
					{relay.outsidePlanReasons.length > 0 ? (
						<ul className="list-disc pl-4">
							{relay.outsidePlanReasons.map((reason) => (
								<li key={reason} className="break-words">{reason}</li>
							))}
						</ul>
					) : null}
				</div>
			) : null}
			{relay.state === "awaiting_confirmation" ? (
				<div className="flex min-w-0 items-center gap-3" data-testid="lado-relay-awaiting">
					<p className="min-w-0 flex-1 text-caption leading-4 text-[var(--color-status-needs-you)]">
						{t("lado.relays.awaiting", { time: relay.confirmBy ? time(relay.confirmBy) : "—" })}
					</p>
					<Button type="button" size="sm" className="shrink-0" onClick={onConfirm} data-testid="lado-relay-confirm-open">
						{t("lado.relays.confirm")}
					</Button>
				</div>
			) : null}
			<RelayClosure relay={relay} time={time} />
			{relay.state === "failed" ? (
				<p className="break-words text-caption leading-4 text-error" data-testid="lado-relay-failure">
					{relay.failure ? t("lado.relays.failure", { reason: relay.failure }) : t("lado.relays.failureUnknown")}
				</p>
			) : null}
			<p className="min-w-0 truncate text-caption text-passive" title={relay.orchestratorSessionId}>
				{t("lado.relays.orchestrator", { session: relay.orchestratorSessionId })}
			</p>
		</li>
	);
}

/** Who confirmed, rejected or let a relay that waited for the developer expire, and when. */
function RelayClosure({ relay, time }: { relay: LadoRelay; time: (iso: string) => string }) {
	const { t } = useTranslation();
	let line: string | null = null;
	if (relay.confirmedAt && relay.confirmedBy) {
		line = t("lado.relays.confirmedBy", { actor: relay.confirmedBy, time: time(relay.confirmedAt) });
	} else if (relay.state === "rejected" && relay.closedAt) {
		line = t("lado.relays.rejectedBy", { actor: relay.closedBy || "—", time: time(relay.closedAt) });
	} else if (relay.state === "expired" && relay.closedAt) {
		line = t("lado.relays.expiredAt", { time: time(relay.closedAt) });
	}
	if (!line) return null;
	return (
		<p className="break-words text-caption leading-4 text-muted-foreground" data-testid="lado-relay-closure">
			{line}
		</p>
	);
}

function Field({ label, children }: { label: string; children: ReactNode }) {
	return (
		<div className="flex min-w-0 flex-col gap-0.5">
			<span className="text-caption font-medium text-muted-foreground">{label}</span>
			{children}
		</div>
	);
}
