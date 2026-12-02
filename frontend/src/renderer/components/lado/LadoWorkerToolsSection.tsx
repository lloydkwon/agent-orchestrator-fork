import { Trash2 } from "@/components/app-icons";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { ladoClaudeChromeQueryRoot } from "../../lib/lado-chrome";
import { ladoErrorText } from "../../lib/lado-errors";
import {
	fetchLadoWorkerTools,
	ladoWorkerToolsNameProblem,
	ladoWorkerToolsQueryKey,
	updateLadoWorkerTools,
	type LadoWorkerToolsNameProblem,
	type LadoWorkerToolsSettings,
} from "../../lib/lado-worker-tools";
import { SettingsRow } from "../settings/SettingsRow";
import { SettingsSection } from "../settings/SettingsSection";
import { Button } from "../ui/button";
import { Input } from "../ui/input";
import { Switch } from "../ui/switch";
import { Tooltip, TooltipContent, TooltipTrigger } from "../ui/tooltip";

// The row a failed change shows its answer under.
type WorkerToolsRow = "trim" | "servers";

type WorkerToolsChange = {
	current: LadoWorkerToolsSettings;
	next: LadoWorkerToolsSettings;
	// The name the change adds, so the field empties once it is listed.
	added?: string;
};

/**
 * LADO fork: Settings > General > LADO worker tools (issue #67). Whether the
 * Claude Code workers LADO starts leave out unused MCP servers and tools, and
 * the MCP servers they keep. Removing a name is a plain call; adding one or
 * turning trimming off goes through the desktop app's native confirmation.
 * The switch and the list show only what the daemon holds, so a cancelled
 * confirmation changes neither. A change applies to the next worker start.
 * Nothing shows while the setting loads or when it cannot be read; the app
 * reports a daemon that is down elsewhere.
 */
export function LadoWorkerToolsSection() {
	const { t } = useTranslation();
	const queryClient = useQueryClient();
	const settings = useQuery({
		queryKey: ladoWorkerToolsQueryKey,
		queryFn: fetchLadoWorkerTools,
		retry: false,
	});
	const [draft, setDraft] = useState("");
	const [nameProblem, setNameProblem] = useState<LadoWorkerToolsNameProblem | null>(null);
	const [changed, setChanged] = useState<WorkerToolsRow | null>(null);
	const update = useMutation({
		mutationFn: ({ current, next }: WorkerToolsChange) => updateLadoWorkerTools(current, next),
		onSuccess: (result, { added }) => {
			// null: the developer cancelled and nothing changed.
			if (!result) return;
			queryClient.setQueryData(ladoWorkerToolsQueryKey, result);
			if (added && result.mcpServers.includes(added)) setDraft("");
			// The list caps whether workers get Claude in Chrome, so the
			// sessions' Claude in Chrome state may read differently now.
			void queryClient.invalidateQueries({ queryKey: ladoClaudeChromeQueryRoot });
		},
	});
	const saved = settings.data;
	if (!saved) return null;

	const current: LadoWorkerToolsSettings = { trim: saved.trim, mcpServers: [...saved.mcpServers] };
	const listLocked = update.isPending || !saved.trim;

	const save = (row: WorkerToolsRow, next: LadoWorkerToolsSettings, added?: string) => {
		if (update.isPending) return;
		setChanged(row);
		update.mutate({ current, next, added });
	};

	const setTrim = (on: boolean) => {
		if (on === saved.trim) return;
		save("trim", { ...current, trim: on });
	};

	const remove = (name: string) => {
		if (listLocked) return;
		setNameProblem(null);
		save("servers", { ...current, mcpServers: current.mcpServers.filter((server) => server !== name) });
	};

	const add = (event: FormEvent<HTMLFormElement>) => {
		event.preventDefault();
		if (listLocked) return;
		const name = draft.trim();
		const problem = ladoWorkerToolsNameProblem(name, current.mcpServers);
		setNameProblem(problem);
		if (problem) return;
		save("servers", { ...current, mcpServers: [...current.mcpServers, name] }, name);
	};

	const failure = (row: WorkerToolsRow) =>
		update.isError && changed === row ? (
			<span role="alert" className="mt-0.5 block text-error">
				{ladoErrorText(t, update.error)}
			</span>
		) : null;

	return (
		<SettingsSection
			title={t("lado.settings.workerTools.title")}
			sectionId="lado-worker-tools"
			grouped
			toolbar={
				<p className="px-(--settings-row-inset) pb-(--size-settings-section-inner-gap) text-control leading-4 text-settings-muted">
					{t("lado.settings.workerTools.note")}
				</p>
			}
		>
			<SettingsRow
				label={t("lado.settings.workerTools.trim")}
				description={
					<>
						{t("lado.settings.workerTools.trimHint")}
						{failure("trim")}
					</>
				}
			>
				<Switch
					aria-label={t("lado.settings.workerTools.trim")}
					checked={saved.trim}
					disabled={update.isPending}
					onCheckedChange={setTrim}
				/>
			</SettingsRow>
			<SettingsRow
				label={t("lado.settings.workerTools.servers")}
				description={
					<>
						{t("lado.settings.workerTools.serversHint")}
						{nameProblem ? (
							<span role="alert" className="mt-0.5 block text-error">
								{t(`lado.settings.workerTools.${nameProblem}`)}
							</span>
						) : null}
						{failure("servers")}
					</>
				}
			>
				<form className="flex items-center gap-1" onSubmit={add}>
					<Input
						aria-label={t("lado.settings.workerTools.servers")}
						aria-invalid={nameProblem ? true : undefined}
						autoComplete="off"
						className="w-48 max-w-full"
						disabled={listLocked}
						maxLength={64}
						onChange={(event) => {
							setDraft(event.target.value);
							setNameProblem(null);
						}}
						placeholder={t("lado.settings.workerTools.addPlaceholder")}
						spellCheck={false}
						value={draft}
					/>
					<Button disabled={listLocked || !draft.trim()} size="sm" type="submit" variant="quiet">
						{t("lado.settings.workerTools.add")}
					</Button>
				</form>
			</SettingsRow>
			{saved.mcpServers.length === 0 ? (
				<div className="settings-row-bar text-pretty text-sm text-settings-muted">
					{t("lado.settings.workerTools.serversEmpty")}
				</div>
			) : (
				saved.mcpServers.map((name) => {
					const removeLabel = t("lado.settings.workerTools.remove", { name });
					return (
						<SettingsRow key={name} label={name}>
							<Tooltip>
								<TooltipTrigger asChild>
									<Button
										aria-label={removeLabel}
										disabled={listLocked}
										onClick={() => remove(name)}
										size="icon-sm"
										type="button"
										variant="destructive-ghost"
									>
										<Trash2 aria-hidden="true" className="size-icon-base" />
									</Button>
								</TooltipTrigger>
								<TooltipContent>{removeLabel}</TooltipContent>
							</Tooltip>
						</SettingsRow>
					);
				})
			)}
		</SettingsSection>
	);
}
