// LADO fork: the knowledge gardener of a project (issue #113,
// docs/LJY-PRD/adr/0010-project-knowledge-store.md). When the notes reach
// one of the thresholds and there is something to tidy, LADO starts one
// read-only session that confirms, fixes, merges and archives notes, at most
// "changes per run" of them. The card edits the six settings in a draft that
// Save sends in one PUT, shows the active run (and why it waits) and the last
// finished one with what it changed, lists the last report's notes with what
// LADO recorded and the session's reason, and asks for a run now.
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useLadoProjectSettings, useRequestLadoKnowledgeGardenRun, useUpdateLadoKnowledgeGarden } from "../../hooks/useLado";
import type { MessageKey } from "../../i18n/messages";
import {
	LADO_KNOWLEDGE_MAX_NOTES,
	type LadoKnowledgeGarden as Garden,
	type LadoKnowledgeGardenAction,
	type LadoKnowledgeGardenReport,
	type LadoKnowledgeGardenRun,
	type LadoKnowledgeGardenRunState,
	type LadoKnowledgeGardenSettings,
	type LadoKnowledgeGardenTrigger,
} from "../../lib/lado";
import { ladoErrorText } from "../../lib/lado-errors";
import { cn } from "../../lib/utils";
import { SettingsOptionMenu, type SettingsOption } from "../settings/SettingsOptionMenu";
import { SettingsRow } from "../settings/SettingsRow";
import { SettingsSection } from "../settings/SettingsSection";
import { Button } from "../ui/button";
import { Switch } from "../ui/switch";

type NumberSetting = "noteRatio" | "staleCount" | "maxChanges" | "minIntervalHours";

/** The choices each number offers, inside the daemon's bounds; a value saved outside them still shows as itself. */
const choices: Record<NumberSetting, readonly number[]> = {
	noteRatio: [50, 60, 70, 80, 90, 100],
	staleCount: [5, 10, 20, 30, 50, 100, 200, 500],
	maxChanges: [10, 20, 30, 50, 100, 150, 200],
	minIntervalHours: [1, 6, 12, 24, 48, 72, 168],
};

const triggerKeys: Record<LadoKnowledgeGardenTrigger, MessageKey> = {
	note_count: "lado.knowledge.garden.trigger.note_count",
	stale_count: "lado.knowledge.garden.trigger.stale_count",
	index_overflow: "lado.knowledge.garden.trigger.index_overflow",
	manual: "lado.knowledge.garden.trigger.manual",
};

const stateKeys: Record<LadoKnowledgeGardenRunState, MessageKey> = {
	requested: "lado.knowledge.garden.state.requested",
	running: "lado.knowledge.garden.state.running",
	done: "lado.knowledge.garden.state.done",
	failed: "lado.knowledge.garden.state.failed",
	nothing_to_do: "lado.knowledge.garden.state.nothing_to_do",
};

const actionKeys: Record<LadoKnowledgeGardenAction, MessageKey> = {
	confirm: "lado.knowledge.garden.action.confirm",
	update: "lado.knowledge.garden.action.update",
	merge: "lado.knowledge.garden.action.merge",
	archive: "lado.knowledge.garden.action.archive",
	restore: "lado.knowledge.garden.action.restore",
	keep: "lado.knowledge.garden.action.keep",
};

// Why a run waits for its session (ladotask garden.go, the plan workers' reasons).
const waitingKeys: Partial<Record<string, MessageKey>> = {
	memory_tight: "lado.knowledge.garden.waiting.memory_tight",
	account_limited: "lado.knowledge.garden.waiting.account_limited",
	agent_unavailable: "lado.knowledge.garden.waiting.agent_unavailable",
	lado_mode_off: "lado.knowledge.garden.waiting.lado_mode_off",
	gardener_busy: "lado.knowledge.garden.waiting.gardener_busy",
};

// Why the loop ended a run (ladotask garden.go).
const failureKeys: Partial<Record<string, MessageKey>> = {
	spawn_failed: "lado.knowledge.garden.failure.spawn_failed",
	agent_unsupported: "lado.knowledge.garden.failure.agent_unsupported",
	timed_out: "lado.knowledge.garden.failure.timed_out",
	ended_without_report: "lado.knowledge.garden.failure.ended_without_report",
	no_report: "lado.knowledge.garden.failure.no_report",
	empty_worklist: "lado.knowledge.garden.failure.empty_worklist",
	lado_mode_off: "lado.knowledge.garden.failure.lado_mode_off",
};

function sameSettings(a: LadoKnowledgeGardenSettings, b: LadoKnowledgeGardenSettings): boolean {
	return (
		a.enabled === b.enabled &&
		a.noteRatio === b.noteRatio &&
		a.staleCount === b.staleCount &&
		a.indexOverflow === b.indexOverflow &&
		a.maxChanges === b.maxChanges &&
		a.minIntervalHours === b.minIntervalHours
	);
}

export function LadoKnowledgeGarden({ projectId, garden }: { projectId: string; garden: Garden }) {
	const { t } = useTranslation();
	const request = useRequestLadoKnowledgeGardenRun(projectId);
	// The daemon refuses a run of a project out of LADO mode, whose gardener
	// could write nothing; the button says so before it is pressed.
	const modeOff = useLadoProjectSettings(projectId).data?.ladoMode === false;
	const active = garden.active;
	const last = garden.runs[0];
	const tidyNow = () => {
		if (request.isPending) return;
		request.mutate();
	};
	// The answer of the last "Tidy now" when it ended at once.
	const nothingToDo = request.isSuccess && request.data.state === "nothing_to_do";
	return (
		<SettingsSection
			title={t("lado.knowledge.garden.title")}
			grouped
			testId="lado-knowledge-garden"
			toolbar={
				<p className="px-(--settings-row-inset) pb-(--size-settings-section-inner-gap) text-control leading-4 text-settings-muted">
					{t("lado.knowledge.garden.description")}
				</p>
			}
			action={
				<Button
					type="button"
					variant="ghost"
					size="sm"
					className="text-settings-muted hover:text-settings-label"
					disabled={request.isPending || Boolean(active) || modeOff}
					title={modeOff ? t("lado.knowledge.garden.needsLadoMode") : undefined}
					data-testid="lado-knowledge-garden-run"
					onClick={tidyNow}
				>
					<span className="text-sm">{request.isPending ? t("lado.knowledge.garden.requesting") : t("lado.knowledge.garden.runNow")}</span>
				</Button>
			}
		>
			<GardenSettingsForm projectId={projectId} saved={garden.settings} />
			{modeOff ? (
				<p className="settings-content-row text-caption leading-4 text-settings-muted" role="status" data-testid="lado-knowledge-garden-mode-off">
					{t("lado.knowledge.garden.needsLadoMode")}
				</p>
			) : null}
			{request.isError || nothingToDo ? (
				<p
					role={request.isError ? "alert" : "status"}
					className={cn("settings-content-row text-caption leading-4", request.isError ? "text-error" : "text-settings-muted")}
					data-testid="lado-knowledge-garden-run-result"
				>
					{request.isError ? ladoErrorText(t, request.error) : t("lado.knowledge.garden.nothingToDo")}
				</p>
			) : null}
			{active ? <RunRow label={t("lado.knowledge.garden.active")} run={active} testId="lado-knowledge-garden-active" /> : null}
			{last ? (
				<RunRow label={t("lado.knowledge.garden.last")} run={last} testId="lado-knowledge-garden-last" />
			) : active ? null : (
				<SettingsRow label={t("lado.knowledge.garden.last")} description={t("lado.knowledge.garden.neverRun")} />
			)}
			{garden.lastReport ? <ReportRows report={garden.lastReport} /> : null}
		</SettingsSection>
	);
}

function GardenSettingsForm({ projectId, saved }: { projectId: string; saved: LadoKnowledgeGardenSettings }) {
	const { t } = useTranslation();
	const update = useUpdateLadoKnowledgeGarden(projectId);
	const [draft, setDraft] = useState(saved);
	// The settings the draft started from. A refresh that changed them (another
	// window, a save) moves the draft too unless the developer has edits.
	const [base, setBase] = useState(saved);
	if (!sameSettings(saved, base)) {
		setBase(saved);
		if (sameSettings(draft, base)) setDraft(saved);
	}
	const busy = update.isPending;
	const dirty = !sameSettings(draft, saved);
	const set = <K extends keyof LadoKnowledgeGardenSettings>(key: K, value: LadoKnowledgeGardenSettings[K]) => {
		update.reset();
		setDraft((current) => ({ ...current, [key]: value }));
	};
	const save = () => {
		if (!dirty || busy) return;
		update.mutate(draft, {
			onSuccess: (result) => {
				setBase(result);
				setDraft(result);
			},
		});
	};
	const numberRow = (setting: NumberSetting, label: string, hint: string, text: (value: number) => string, disabled = false) => {
		const options: SettingsOption<string>[] = [...new Set([...choices[setting], draft[setting]])]
			.sort((a, b) => a - b)
			.map((value) => ({ value: String(value), label: text(value) }));
		return (
			<SettingsRow label={label} description={hint}>
				<SettingsOptionMenu
					aria-label={label}
					value={String(draft[setting])}
					options={options}
					disabled={busy || disabled}
					onChange={(value) => set(setting, Number(value))}
				/>
			</SettingsRow>
		);
	};
	const off = !draft.enabled;
	return (
		<>
			<SettingsRow label={t("lado.knowledge.garden.enabled")} description={t("lado.knowledge.garden.enabledHint")}>
				<Switch
					aria-label={t("lado.knowledge.garden.enabled")}
					checked={draft.enabled}
					disabled={busy}
					onCheckedChange={(on) => set("enabled", on)}
				/>
			</SettingsRow>
			{numberRow(
				"noteRatio",
				t("lado.knowledge.garden.noteRatio"),
				t("lado.knowledge.garden.noteRatioHint", { max: LADO_KNOWLEDGE_MAX_NOTES }),
				(percent) =>
					t("lado.knowledge.garden.percentOfMax", { percent, notes: Math.ceil((LADO_KNOWLEDGE_MAX_NOTES * percent) / 100) }),
				off,
			)}
			{numberRow(
				"staleCount",
				t("lado.knowledge.garden.staleCount"),
				t("lado.knowledge.garden.staleCountHint"),
				(count) => t("lado.knowledge.garden.notesAtLeast", { count }),
				off,
			)}
			<SettingsRow label={t("lado.knowledge.garden.indexOverflow")} description={t("lado.knowledge.garden.indexOverflowHint")}>
				<Switch
					aria-label={t("lado.knowledge.garden.indexOverflow")}
					checked={draft.indexOverflow}
					disabled={busy || off}
					onCheckedChange={(on) => set("indexOverflow", on)}
				/>
			</SettingsRow>
			{numberRow(
				"maxChanges",
				t("lado.knowledge.garden.maxChanges"),
				t("lado.knowledge.garden.maxChangesHint"),
				(count) => t("lado.knowledge.garden.notesUpTo", { count }),
			)}
			{numberRow(
				"minIntervalHours",
				t("lado.knowledge.garden.minInterval"),
				t("lado.knowledge.garden.minIntervalHint"),
				(count) => t("lado.knowledge.garden.hours", { count }),
				off,
			)}
			<div className="settings-content-row flex flex-col gap-1.5">
				<div className="flex items-center justify-end gap-3">
					{dirty ? <span className="text-caption leading-4 text-settings-muted">{t("lado.knowledge.garden.unsaved")}</span> : null}
					<Button type="button" size="sm" disabled={busy || !dirty} data-testid="lado-knowledge-garden-save" onClick={save}>
						<span className="text-control">{busy ? t("lado.knowledge.garden.saving") : t("lado.knowledge.garden.save")}</span>
					</Button>
				</div>
				{update.isError ? (
					<p role="alert" className="text-caption leading-4 text-error">
						{ladoErrorText(t, update.error)}
					</p>
				) : null}
			</div>
		</>
	);
}

function RunRow({ label, run, testId }: { label: string; run: LadoKnowledgeGardenRun; testId: string }) {
	const { t, i18n } = useTranslation();
	const time = (iso: string) => new Date(iso).toLocaleString(i18n.language, { dateStyle: "medium", timeStyle: "short" });
	const when = run.endedAt ?? run.startedAt ?? run.requestedAt;
	const waitingKey = run.waitingReason ? waitingKeys[run.waitingReason] : undefined;
	const failureKey = run.failureCode ? failureKeys[run.failureCode] : undefined;
	const failed = run.state === "failed";
	const showCounts = run.state !== "nothing_to_do" && run.state !== "requested";
	// The run's changes as LADO counted them: the four the developer asked about, restores only when there were any.
	const counts = [
		t("lado.knowledge.garden.count.archive", { count: run.counts.archive }),
		t("lado.knowledge.garden.count.merge", { count: run.counts.merge }),
		t("lado.knowledge.garden.count.update", { count: run.counts.update }),
		t("lado.knowledge.garden.count.confirm", { count: run.counts.confirm }),
	];
	if (run.counts.restore > 0) counts.push(t("lado.knowledge.garden.count.restore", { count: run.counts.restore }));
	return (
		<SettingsRow
			data-testid={testId}
			data-state={run.state}
			label={label}
			description={
				<>
					<span className="block">
						<span className="tabular-nums">{time(when)}</span>
						{" · "}
						{t(triggerKeys[run.trigger])}
						{" · "}
						<span className={cn(failed && "text-[var(--color-status-needs-you)]")}>{t(stateKeys[run.state])}</span>
						{failed && run.failureCode ? (
							<span title={run.failureDetail || undefined}>
								{" — "}
								{failureKey ? t(failureKey) : run.failureCode}
							</span>
						) : null}
					</span>
					{run.waitingReason ? (
						<span className="block" data-testid="lado-knowledge-garden-waiting">
							{waitingKey ? t(waitingKey) : run.waitingReason}
						</span>
					) : null}
					{showCounts ? (
						<span className="block tabular-nums" data-testid="lado-knowledge-garden-counts">
							{counts.join(" · ")}
						</span>
					) : null}
				</>
			}
		/>
	);
}

/** The last report: its summary, then each note with what LADO recorded and the session's reason. */
function ReportRows({ report }: { report: LadoKnowledgeGardenReport }) {
	const { t, i18n } = useTranslation();
	const time = new Date(report.at).toLocaleString(i18n.language, { dateStyle: "medium", timeStyle: "short" });
	return (
		<div className="settings-content-row flex flex-col gap-1.5" data-testid="lado-knowledge-garden-report">
			<span className="text-sm text-settings-label">
				<span className="font-medium">{t("lado.knowledge.garden.report")}</span>
				<span className="tabular-nums text-settings-muted">{` · ${time}`}</span>
			</span>
			{report.summary ? <p className="text-control leading-4 text-settings-label">{report.summary}</p> : null}
			{report.notes.length === 0 ? (
				<p className="text-caption leading-4 text-settings-muted">{t("lado.knowledge.garden.reportEmpty")}</p>
			) : (
				<ul className="flex flex-col gap-1">
					{report.notes.map((note, index) => (
						<li
							// A note can appear twice (fixed, then merged).
							key={`${note.note}\n${note.action}\n${index}`}
							className="text-caption leading-4 text-settings-muted"
							data-testid="lado-knowledge-garden-report-note"
						>
							<span className="font-mono text-settings-label">{note.note}</span>
							{" · "}
							{t(actionKeys[note.action])}
							{note.into ? (
								<>
									{" → "}
									<span className="font-mono">{note.into}</span>
								</>
							) : null}
							{" — "}
							{note.reason ? <span className="break-words">{note.reason}</span> : t("lado.knowledge.garden.noReason")}
						</li>
					))}
				</ul>
			)}
		</div>
	);
}
