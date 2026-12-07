// LADO fork: Settings → Chat history (issue #110). How long the daemon keeps
// the parts of chats that only pile up, what a clean could free and the last
// results, making the database file smaller at the next start, and whether a
// chat folds the messages before its last /clear. What deletes for good, and
// what holds up the next start, is sent only after a confirmation.
import { useState } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { useLadoChatRetention, useLadoChatRetentionAction } from "../../hooks/useLadoChatRetention";
import {
	ladoBytesText,
	ladoChatRetentionDeletesMore,
	type LadoChatRetention,
	type LadoChatRetentionAction,
	type LadoChatRetentionChange,
	type LadoChatRetentionEstimate,
	type LadoChatRetentionJob,
	type LadoChatRetentionRun,
} from "../../lib/lado-chat-retention";
import { ladoErrorText } from "../../lib/lado-errors";
import { cn } from "../../lib/utils";
import { useUiStore } from "../../stores/ui-store";
import { ConfirmDialog } from "../ConfirmDialog";
import { SettingsOptionMenu, type SettingsOption } from "../settings/SettingsOptionMenu";
import { SettingsRow } from "../settings/SettingsRow";
import { SettingsSection } from "../settings/SettingsSection";
import { Button } from "../ui/button";
import { Switch } from "../ui/switch";

/** The periods on offer, in days; one saved outside them still shows as itself. */
const dayChoices = [7, 14, 30, 60, 90, 180, 365];

/** The row a change comes from, to put a refusal under it. */
type Period = "eventDays" | "outputDays";
type Setting = "enabled" | Period;

/** What waits for the developer's confirmation. */
type Confirmation = { kind: "enable" | "shorten"; setting: Setting; change: LadoChatRetentionChange } | { kind: "clean" } | { kind: "compact" };

export function LadoChatRetentionSection({ titleHidden }: { titleHidden?: boolean }) {
	const { t } = useTranslation();
	const retention = useLadoChatRetention();
	const state = retention.data;
	return (
		<>
			{state ? (
				<RetentionSettings state={state} readError={retention.error} titleHidden={titleHidden} />
			) : (
				<SettingsSection title={t("lado.chatRetention.title")} sectionId="chatHistory" titleHidden={titleHidden}>
					{retention.isPending ? (
						<p className="px-(--settings-row-inset) text-sm text-settings-muted" role="status">
							{t("common.loading")}
						</p>
					) : (
						<p className="px-(--settings-row-inset) text-xs text-error" role="alert">
							{ladoErrorText(t, retention.error)}
						</p>
					)}
				</SettingsSection>
			)}
			<ChatViewSettings />
		</>
	);
}

/** The app's own setting, which needs no daemon. */
function ChatViewSettings() {
	const { t } = useTranslation();
	const folded = useUiStore((state) => state.foldClearedChat);
	const setFolded = useUiStore((state) => state.setFoldClearedChat);
	return (
		<SettingsSection title={t("lado.chatRetention.chatView")} grouped testId="lado-chat-view-settings">
			<SettingsRow label={t("lado.chatRetention.fold")} description={t("lado.chatRetention.foldHint")}>
				<Switch aria-label={t("lado.chatRetention.fold")} checked={folded} onCheckedChange={setFolded} />
			</SettingsRow>
		</SettingsSection>
	);
}

function RetentionSettings({
	state,
	readError,
	titleHidden,
}: {
	state: LadoChatRetention;
	/** Why the last read failed; the state is then the one read before. */
	readError: Error | null;
	titleHidden?: boolean;
}) {
	const { t, i18n } = useTranslation();
	const action = useLadoChatRetentionAction();
	// The dialog keeps what it asks while it closes.
	const [confirmation, setConfirmation] = useState<{ open: boolean; what: Confirmation }>({ open: false, what: { kind: "clean" } });
	// The row whose change failed shows the daemon's answer under it.
	const [changed, setChanged] = useState<Setting | null>(null);
	const bytes = (value: number) => ladoBytesText(value, i18n.language);
	const time = (iso: string) => new Date(iso).toLocaleString(i18n.language, { dateStyle: "medium", timeStyle: "short" });

	const pendingChange = action.isPending && action.variables.kind === "update" ? action.variables.change : undefined;
	const shown = {
		enabled: pendingChange?.enabled ?? state.enabled,
		eventDays: pendingChange?.eventDays ?? state.eventDays,
		outputDays: pendingChange?.outputDays ?? state.outputDays,
	};

	const run = (next: LadoChatRetentionAction) => {
		if (!action.isPending) action.mutate(next);
	};
	const confirm = (what: Confirmation) => {
		if (action.isPending) return;
		action.reset();
		setConfirmation({ open: true, what });
	};
	const change = (setting: Setting, next: LadoChatRetentionChange) => {
		setChanged(setting);
		if (ladoChatRetentionDeletesMore(state, next)) {
			confirm({ kind: setting === "enabled" ? "enable" : "shorten", setting, change: next });
		} else {
			run({ kind: "update", change: next });
		}
	};
	const changeDays = (period: Period, days: number) => {
		if (days !== state[period]) change(period, { [period]: days });
	};
	const confirmed = () => {
		const { what } = confirmation;
		if (action.isPending) return;
		action.mutate(
			what.kind === "clean" || what.kind === "compact" ? { kind: what.kind } : { kind: "update", change: { ...what.change, confirm: true } },
			{ onSuccess: () => setConfirmation((current) => ({ ...current, open: false })) },
		);
	};

	/** The daemon's refusal of these actions, under their row; the dialog shows that of a confirmed one. */
	const failure = (...kinds: LadoChatRetentionAction["kind"][]) =>
		action.isError && !confirmation.open && kinds.includes(action.variables.kind) ? (
			<span role="alert" className="block text-error">
				{ladoErrorText(t, action.error)}
			</span>
		) : null;
	const settingFailure = (setting: Setting) => (changed === setting ? failure("update") : null);

	const dayOptions = (days: number): SettingsOption<string>[] =>
		[...new Set([...dayChoices, days])]
			.filter((choice) => choice >= state.minDays && choice <= state.maxDays)
			.sort((a, b) => a - b)
			.map((choice) => ({ value: String(choice), label: t("lado.chatRetention.days", { days: choice }) }));

	const periodRow = (period: Period, label: string, hint: string) => (
		<SettingsRow
			label={label}
			description={
				<>
					{hint}
					{settingFailure(period)}
				</>
			}
		>
			<SettingsOptionMenu
				aria-label={label}
				value={String(shown[period])}
				options={dayOptions(shown[period])}
				disabled={action.isPending}
				onChange={(value) => changeDays(period, Number(value))}
			/>
		</SettingsRow>
	);

	const { job, estimate, compact, lastClean, lastCompact } = state;
	const cleaning = job?.kind === "clean" ? job : undefined;
	const counting = job?.kind === "count" ? job : undefined;
	// The automatic clean gives way to the developer's clean or count.
	const ownJob = job?.startedBy === "manual";

	const stopButton = (running: LadoChatRetentionJob) => (
		<RowButton
			label={t(running.kind === "count" ? "lado.chatRetention.stopCount" : "lado.chatRetention.stopClean")}
			text={t(running.stopping ? "lado.chatRetention.stopping" : "lado.chatRetention.stop")}
			disabled={action.isPending || running.stopping}
			onClick={() => run({ kind: "stop" })}
		/>
	);

	return (
		<>
			<SettingsSection
				title={t("lado.chatRetention.title")}
				sectionId="chatHistory"
				titleHidden={titleHidden}
				grouped
				toolbar={
					<p className="px-(--settings-row-inset) pb-(--size-settings-section-inner-gap) text-control leading-4 text-settings-muted">
						{t("lado.chatRetention.note")}
						{readError ? (
							<span role="alert" className="block text-error">
								{ladoErrorText(t, readError)}
							</span>
						) : null}
					</p>
				}
			>
				<SettingsRow
					label={t("lado.chatRetention.auto")}
					description={
						<>
							{t("lado.chatRetention.autoHint")}
							{settingFailure("enabled")}
						</>
					}
				>
					<Switch
						aria-label={t("lado.chatRetention.auto")}
						checked={shown.enabled}
						disabled={action.isPending}
						onCheckedChange={(enabled) => change("enabled", { enabled })}
					/>
				</SettingsRow>
				{periodRow("eventDays", t("lado.chatRetention.eventDays"), t("lado.chatRetention.eventDaysHint"))}
				{periodRow("outputDays", t("lado.chatRetention.outputDays"), t("lado.chatRetention.outputDaysHint"))}
			</SettingsSection>

			<SettingsSection title={t("lado.chatRetention.storage")} grouped testId="lado-chat-retention-storage">
				<SettingsRow
					label={t("lado.chatRetention.dbSize")}
					description={sentences(
						t("lado.chatRetention.dbSizeDetail", { live: bytes(state.database.liveBytes), free: bytes(state.database.freeBytes) }),
						t(state.database.shrinksItself ? "lado.chatRetention.dbShrinks" : "lado.chatRetention.dbReuses"),
					)}
				>
					<RowValue>{bytes(state.database.totalBytes)}</RowValue>
				</SettingsRow>
				<SettingsRow
					data-testid="lado-chat-retention-estimate"
					label={t("lado.chatRetention.reclaimable")}
					description={
						<>
							{estimateText(t, estimate, counting, bytes, time)}
							{failure("count")}
							{counting ? failure("stop") : null}
						</>
					}
				>
					<div className="flex items-center gap-2">
						{estimate ? <RowValue muted={estimate.stale}>{bytes(estimate.totalBytes)}</RowValue> : null}
						{counting ? (
							stopButton(counting)
						) : (
							<RowButton
								text={t(estimate ? "lado.chatRetention.countAgain" : "lado.chatRetention.count")}
								disabled={action.isPending || ownJob}
								onClick={() => run({ kind: "count" })}
							/>
						)}
					</div>
				</SettingsRow>
				<SettingsRow
					data-testid="lado-chat-retention-clean"
					label={t("lado.chatRetention.clean")}
					description={
						<>
							{cleaning ? cleaningText(t, cleaning, bytes) : t("lado.chatRetention.cleanHint")}
							{counting ? null : failure("stop")}
						</>
					}
				>
					<div className="flex items-center gap-2">
						{cleaning ? stopButton(cleaning) : null}
						{cleaning?.startedBy === "manual" ? null : (
							<RowButton
								text={t("lado.chatRetention.cleanNow")}
								destructive
								disabled={action.isPending || ownJob}
								onClick={() => confirm({ kind: "clean" })}
							/>
						)}
					</div>
				</SettingsRow>
				<SettingsRow
					data-testid="lado-chat-retention-compact"
					label={t("lado.chatRetention.compact")}
					description={
						<>
							{compactText(t, state, bytes, time)}
							{failure("cancelCompact")}
						</>
					}
				>
					{compact.requestedAt ? (
						<RowButton
							text={t("lado.chatRetention.compactCancel")}
							disabled={action.isPending}
							onClick={() => run({ kind: "cancelCompact" })}
						/>
					) : (
						<RowButton
							text={t("lado.chatRetention.compactRequest")}
							disabled={action.isPending || !compact.available}
							onClick={() => confirm({ kind: "compact" })}
						/>
					)}
				</SettingsRow>
				<SettingsRow
					data-testid="lado-chat-retention-last-clean"
					label={t("lado.chatRetention.lastClean")}
					description={
						lastClean
							? sentences(
									runText(t, lastClean, time),
									t("lado.chatRetention.cleanCounts", {
										events: (lastClean.eventsDeleted + lastClean.eventsCleared).toLocaleString(i18n.language),
										outputs: lastClean.outputsCleared.toLocaleString(i18n.language),
										size: bytes(lastClean.freedBytes),
									}),
								)
							: t(cleaning ? "lado.chatRetention.runningNow" : "lado.chatRetention.none")
					}
				/>
				{lastCompact ? (
					<SettingsRow
						data-testid="lado-chat-retention-last-compact"
						label={t("lado.chatRetention.lastCompact")}
						description={sentences(
							runText(t, lastCompact, time),
							lastCompact.outcome === "completed"
								? t("lado.chatRetention.compactSizes", { before: bytes(lastCompact.dbBytesBefore), after: bytes(lastCompact.dbBytesAfter) })
								: "",
							// The request was taken before the work: one that AO's end stopped is
							// not tried again by itself.
							(lastCompact.outcome === "stopped" || lastCompact.outcome === "interrupted") && !compact.requestedAt
								? t("lado.chatRetention.compactAskAgain")
								: "",
						)}
					/>
				) : null}
			</SettingsSection>

			<ConfirmDialog
				open={confirmation.open}
				{...confirmationText(t, confirmation.what, state, bytes)}
				destructive={confirmation.what.kind !== "compact"}
				busy={action.isPending}
				error={confirmation.open && action.isError ? ladoErrorText(t, action.error) : null}
				onConfirm={confirmed}
				onOpenChange={(open) => {
					if (!open) action.reset();
					setConfirmation((current) => ({ ...current, open }));
				}}
			/>
		</>
	);
}

type BytesText = (bytes: number) => string;
type TimeText = (iso: string) => string;

/** The sentences there are, as one text. */
function sentences(...texts: string[]): string {
	return texts.filter(Boolean).join(" ");
}

/** The row's figure; muted, it no longer holds. */
function RowValue({ muted, children }: { muted?: boolean; children: string }) {
	return <span className={cn("text-sm tabular-nums", muted ? "text-settings-muted" : "text-settings-label")}>{children}</span>;
}

function RowButton({
	text,
	label,
	destructive,
	disabled,
	onClick,
}: {
	text: string;
	/** Its accessible name, when the text alone does not say what it acts on. */
	label?: string;
	destructive?: boolean;
	disabled: boolean;
	onClick: () => void;
}) {
	return (
		<Button
			type="button"
			variant="ghost"
			size="sm"
			aria-label={label}
			className={destructive ? "text-destructive" : "text-settings-muted hover:text-settings-label"}
			disabled={disabled}
			onClick={onClick}
		>
			<span className="text-sm">{text}</span>
		</Button>
	);
}

/** What is known of what a clean could free. */
function estimateText(
	t: TFunction,
	estimate: LadoChatRetentionEstimate | undefined,
	counting: LadoChatRetentionJob | undefined,
	bytes: BytesText,
	time: TimeText,
): string {
	if (!estimate) return t(counting ? "lado.chatRetention.countingStart" : "lado.chatRetention.countNone");
	const progress = counting
		? counting.conversations > 0
			? t("lado.chatRetention.counting", { done: counting.conversationsDone, total: counting.conversations })
			: t("lado.chatRetention.countingStart")
		: countedText(t, estimate, time);
	return sentences(
		estimate.stale ? t("lado.chatRetention.countStale") : "",
		progress,
		t("lado.chatRetention.breakdown", { events: bytes(estimate.eventBytes), outputs: bytes(estimate.outputBytes) }),
		t("lado.chatRetention.detailsKept", { size: bytes(estimate.detailBytes) }),
	);
}

function countedText(t: TFunction, estimate: LadoChatRetentionEstimate, time: TimeText): string {
	const at = { time: time(estimate.finishedAt ?? estimate.startedAt) };
	switch (estimate.outcome) {
		case "completed":
			return t("lado.chatRetention.counted", at);
		case "limited":
			return t("lado.chatRetention.countLimited", at);
		case "stopped":
			return t("lado.chatRetention.countStopped", at);
		case "failed":
			return t("lado.chatRetention.countFailed", at);
		// The job that ran it ended just now, and the next read says how.
		case "running":
			return t("lado.chatRetention.countingStart");
	}
}

function cleaningText(t: TFunction, job: LadoChatRetentionJob, bytes: BytesText): string {
	return sentences(
		job.startedBy === "auto" ? t("lado.chatRetention.cleaningAuto") : "",
		job.conversations > 0
			? t("lado.chatRetention.cleaning", { done: job.conversationsDone, total: job.conversations, size: bytes(job.freedBytes) })
			: t("lado.chatRetention.cleaningStart"),
	);
}

/** That the file is asked to be made smaller, or whether it can be. */
function compactText(t: TFunction, { compact, database }: LadoChatRetention, bytes: BytesText, time: TimeText): string {
	const refusal = compact.available ? "" : compactRefusalText(t, compact.reason, database.liveBytes, compact, bytes);
	// The start checks again, so a request the state refuses by now says so.
	if (compact.requestedAt) return sentences(t("lado.chatRetention.compactRequested", { time: time(compact.requestedAt) }), refusal);
	return refusal || t("lado.chatRetention.compactHint");
}

function compactRefusalText(
	t: TFunction,
	reason: string | undefined,
	liveBytes: number,
	compact: LadoChatRetention["compact"],
	bytes: BytesText,
): string {
	switch (reason) {
		case "too_large":
			return t("lado.chatRetention.compactTooLarge", { live: bytes(liveBytes), max: bytes(compact.maxLiveBytes) });
		case "disk_low":
			return t("lado.chatRetention.compactDiskLow", { need: bytes(compact.needDiskBytes), free: bytes(compact.freeDiskBytes) });
		default:
			return t("lado.chatRetention.compactDiskUnknown");
	}
}

const starterKeys = {
	auto: "lado.chatRetention.startedBy.auto",
	manual: "lado.chatRetention.startedBy.manual",
	startup: "lado.chatRetention.startedBy.startup",
} as const satisfies Record<LadoChatRetentionRun["startedBy"], string>;

const outcomeKeys = {
	completed: "lado.chatRetention.outcome.completed",
	limited: "lado.chatRetention.outcome.limited",
	stopped: "lado.chatRetention.outcome.stopped",
	timed_out: "lado.chatRetention.outcome.timedOut",
	failed: "lado.chatRetention.outcome.failed",
	interrupted: "lado.chatRetention.outcome.interrupted",
} as const satisfies Record<Exclude<LadoChatRetentionRun["outcome"], "refused">, string>;

/** When the run was, who started it and how it ended. */
function runText(t: TFunction, run: LadoChatRetentionRun, time: TimeText): string {
	let outcome: string;
	if (run.outcome === "refused") {
		outcome = t(run.reason === "too_large" ? "lado.chatRetention.outcome.refusedTooLarge" : "lado.chatRetention.outcome.refusedDiskLow");
	} else {
		outcome = t(outcomeKeys[run.outcome]);
		// A failure's reason is the error's own text.
		if (run.outcome === "failed" && run.reason) outcome = `${outcome} ${run.reason}`;
	}
	return [time(run.finishedAt), t(starterKeys[run.startedBy]), outcome].join(" · ");
}

/** What the dialog asks, with the periods that the confirmed change leaves. */
function confirmationText(t: TFunction, what: Confirmation, state: LadoChatRetention, bytes: BytesText) {
	const deletes = (change: LadoChatRetentionChange = {}) =>
		t("lado.chatRetention.confirm.deletes", {
			eventDays: change.eventDays ?? state.eventDays,
			outputDays: change.outputDays ?? state.outputDays,
		});
	switch (what.kind) {
		case "enable":
			return {
				title: t("lado.chatRetention.confirm.enableTitle"),
				description: sentences(deletes(what.change), t("lado.chatRetention.confirm.repeats")),
				confirmLabel: t("lado.chatRetention.confirm.enable"),
			};
		case "shorten":
			return {
				title: t("lado.chatRetention.confirm.shortenTitle"),
				description: sentences(deletes(what.change), t("lado.chatRetention.confirm.repeats")),
				confirmLabel: t("lado.chatRetention.confirm.shorten"),
			};
		case "clean":
			return {
				title: t("lado.chatRetention.confirm.cleanTitle"),
				description: deletes(),
				confirmLabel: t("lado.chatRetention.cleanNow"),
			};
		case "compact":
			return {
				title: t("lado.chatRetention.confirm.compactTitle"),
				description: t("lado.chatRetention.confirm.compact", {
					live: bytes(state.database.liveBytes),
					minutes: Math.round(state.compact.timeoutSeconds / 60),
				}),
				confirmLabel: t("lado.chatRetention.compactRequest"),
			};
	}
}
