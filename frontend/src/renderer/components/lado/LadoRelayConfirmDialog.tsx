// LADO fork: the developer's confirmation of a terminal orchestrator's relay
// (issue #41, docs/LJY-PRD/adr/0011-worker-relay.md). LADO cannot tell what
// the developer typed in a terminal orchestrator from what AO pasted there,
// so it records such a relay as awaiting confirmation and sends nothing until
// the developer reads it here. The dialog shows the task, the worker, the
// whole instruction, the developer's words the orchestrator quoted, whether it
// may leave the approved plan and the deadline. «Send» goes through the
// desktop app's main process, which reads the relay again, asks natively and
// signs the worker and the instruction it showed; «Reject» sends nothing and
// needs no presence. The relays tab and the awaiting-relay notification open it.
import type { ReactNode } from "react";
import { X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useRestoreFocusOnClose } from "../../hooks/useRestoreFocusOnClose";
import { useDecideLadoRelay, useLadoRelay } from "../../hooks/useLado";
import type { LadoRelayDetail } from "../../lib/lado";
import { ladoErrorText } from "../../lib/lado-errors";
import { cn } from "../../lib/utils";
import { Button } from "../ui/button";
import {
	Dialog,
	DialogClose,
	DialogContent,
	DialogDescription,
	DialogTitle,
	settingsDialogBodyClass,
	settingsDialogContentClass,
	settingsDialogFooterClass,
	settingsDialogHeaderClass,
} from "../ui/dialog";
import { roleKeys } from "./LadoTaskTimings";

const compactButtonClass = "h-8 rounded-[10px] px-4 text-sm";

/** "acme/demo#41" from "github:acme/demo#41" or "gitlab:group/app#41@gitlab.example.com". */
function issueLabel(issueRef: string): string {
	return issueRef.slice(issueRef.indexOf(":") + 1).replace(/@[^#]*$/, "");
}

/** Open while relayId is set; closing, Escape or a decision calls onClose. */
export function LadoRelayConfirmDialog({ taskId, relayId, onClose }: { taskId: string; relayId: string | null; onClose: () => void }) {
	const { t } = useTranslation();
	const open = relayId !== null;
	const relay = useLadoRelay(relayId ?? "", open);
	const decide = useDecideLadoRelay(taskId, relayId ?? "");
	const restoreFocusOnClose = useRestoreFocusOnClose(open);
	const busy = decide.isPending;
	const awaiting = relay.data?.relay.state === "awaiting_confirmation";

	const choose = (decision: "send" | "reject") => {
		decide.mutate(decision, {
			// null: the developer cancelled the native confirmation; nothing was sent.
			onSuccess: (result) => {
				if (result) onClose();
			},
		});
	};

	return (
		<Dialog
			open={open}
			onOpenChange={(next) => {
				if (busy || next) return;
				decide.reset();
				onClose();
			}}
		>
			<DialogContent
				showCloseButton={false}
				className={cn(settingsDialogContentClass, "w-[min(560px,calc(100vw-24px))]")}
				onClick={(event) => event.stopPropagation()}
				onCloseAutoFocus={restoreFocusOnClose}
				data-testid="lado-relay-confirm"
			>
				<DialogClose asChild>
					<button
						type="button"
						disabled={busy}
						tabIndex={-1}
						className="settings-dialog-close-button settings-close-button"
						aria-label={t("confirm.close")}
						title={t("confirm.closeEsc")}
					>
						<X className="size-4" aria-hidden="true" />
					</button>
				</DialogClose>

				<div className={cn(settingsDialogHeaderClass, "border-b-0 p-5 pr-12")}>
					<DialogTitle className="settings-dialog-title text-base">{t("lado.relayConfirm.title")}</DialogTitle>
					<DialogDescription className="text-control leading-5 text-settings-muted">{t("lado.relayConfirm.description")}</DialogDescription>
				</div>

				<div className={cn(settingsDialogBodyClass, "gap-3 px-5 pt-0 pb-3")}>
					{relay.isPending ? (
						<p className="text-control text-settings-muted" role="status">{t("common.loading")}</p>
					) : relay.isError ? (
						<p className="text-caption leading-4 text-error" role="alert">{ladoErrorText(t, relay.error)}</p>
					) : (
						<RelayFacts detail={relay.data} />
					)}
					{relay.data && !awaiting ? (
						<p className="text-caption leading-4 text-settings-muted" role="status" data-testid="lado-relay-confirm-closed">
							{t("lado.error.relayNotAwaiting")}
						</p>
					) : null}
					{decide.isError ? (
						<p className="text-caption leading-4 text-error" role="alert" data-testid="lado-relay-confirm-error">
							{ladoErrorText(t, decide.error)}
						</p>
					) : null}
				</div>

				<div className={cn(settingsDialogFooterClass, "gap-2 border-t-0 p-4 pt-1")}>
					<Button
						type="button"
						variant="footer"
						className={compactButtonClass}
						disabled={busy || !awaiting}
						onClick={() => choose("reject")}
						data-testid="lado-relay-reject"
					>
						{t("lado.relayConfirm.reject")}
					</Button>
					<Button
						type="button"
						variant="footer-primary"
						className={compactButtonClass}
						disabled={busy || !awaiting}
						onClick={() => choose("send")}
						data-testid="lado-relay-send"
					>
						{busy ? t("lado.relayConfirm.working") : t("lado.relayConfirm.send")}
					</Button>
				</div>
			</DialogContent>
		</Dialog>
	);
}

function RelayFacts({ detail }: { detail: LadoRelayDetail }) {
	const { t, i18n } = useTranslation();
	const { relay } = detail;
	const time = (iso: string) => new Date(iso).toLocaleString(i18n.language, { dateStyle: "medium", timeStyle: "short" });
	const role = t(roleKeys[relay.workerRole ?? "worker"]);
	return (
		<div className="flex min-w-0 flex-col gap-3 text-xs leading-5">
			<Fact label={t("lado.relayConfirm.task")}>
				<p className="min-w-0 break-words text-foreground" data-testid="lado-relay-confirm-task">
					<span className="font-mono text-muted-foreground">{issueLabel(detail.issueRef)}</span> {detail.issueTitle}
				</p>
			</Fact>
			<Fact label={t("lado.relayConfirm.worker")}>
				<p className="flex min-w-0 items-baseline gap-2" data-testid="lado-relay-confirm-worker">
					<span className="shrink-0 font-medium text-foreground">
						{relay.partId ? t("lado.relays.workerPart", { role, part: relay.partId }) : role}
					</span>
					<span className="min-w-0 truncate font-mono text-2xs text-passive" title={relay.workerSessionId}>
						{relay.workerSessionId}
					</span>
				</p>
			</Fact>
			<Fact label={t("lado.relayConfirm.instruction")}>
				<p
					className="max-h-48 overflow-y-auto whitespace-pre-wrap break-words text-foreground settings-thin-scrollbar"
					data-testid="lado-relay-confirm-instruction"
				>
					{relay.instruction}
				</p>
			</Fact>
			<Fact label={t("lado.relayConfirm.evidence")}>
				<blockquote
					className="whitespace-pre-wrap break-words border-l-2 border-[var(--color-border-settings-dialog)] pl-2 text-muted-foreground"
					data-testid="lado-relay-confirm-evidence"
				>
					{relay.evidence}
				</blockquote>
			</Fact>
			{relay.outsidePlan ? (
				<div className="flex flex-col gap-0.5 text-caption leading-4 text-[var(--color-status-in-review)]" data-testid="lado-relay-confirm-outside-plan">
					<p>{t("lado.relayConfirm.outsidePlan")}</p>
					{relay.outsidePlanReasons.length > 0 ? (
						<ul className="list-disc pl-4">
							{relay.outsidePlanReasons.map((reason) => (
								<li key={reason} className="break-words">{reason}</li>
							))}
						</ul>
					) : null}
				</div>
			) : null}
			{relay.confirmBy && relay.state === "awaiting_confirmation" ? (
				<p className="text-caption leading-4 text-settings-muted" data-testid="lado-relay-confirm-deadline">
					{t("lado.relayConfirm.confirmBy", { time: time(relay.confirmBy) })}
				</p>
			) : null}
		</div>
	);
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
	return (
		<div className="flex min-w-0 flex-col gap-0.5">
			<span className="text-2xs font-medium text-muted-foreground">{label}</span>
			{children}
		</div>
	);
}
