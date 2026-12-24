// LADO fork: one tool's card in Settings → Local setup (docs/LJY-PRD/HARNESS.md
// §9). What LADO manages and what it can or cannot adopt is grouped by kind,
// each entry with its state in one line and where it lives. A managed item
// has its Global switch, which the desktop app confirms for a kind that can
// run commands, and a menu: Edit, History, the review of a copy changed by
// hand, and Delete. The files projects' repositories track, which reach
// workers through the worktree, and what LADO never adopts or leaves to the
// tool wait in their own collapsed groups under the card.
import { agentLabel } from "@aoagents/product-ui";
import { ChevronDown, FileDiff, History, MoreHorizontal, Pencil, Trash2 } from "@/components/app-icons";
import { useId, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ladoErrorText } from "../../../lib/lado-errors";
import {
	useLadoSetupChange,
	type LadoSetupChangeRequest,
	type LadoSetupDrift,
	type LadoSetupEntry,
	type LadoSetupInventory,
	type LadoSetupTool,
} from "../../../lib/lado-setup";
import { cn } from "../../../lib/utils";
import { ConfirmDialog } from "../../ConfirmDialog";
import { SettingsRow } from "../../settings/SettingsRow";
import { SettingsSection } from "../../settings/SettingsSection";
import { Button } from "../../ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "../../ui/dropdown-menu";
import { Pressable } from "../../ui/pressable";
import { Switch } from "../../ui/switch";
import { LadoRuleImpactDialog } from "../LadoRuleImpactDialog";
import { LadoSetupDriftDialog } from "./LadoSetupDriftReview";
import { LadoSetupHistoryDialog } from "./LadoSetupHistoryDialog";
import { LadoSetupItemEditor } from "./LadoSetupItemEditor";
import {
	compareEntries,
	ladoSetupGroupKind,
	ladoSetupGroupLabel,
	ladoSetupKinds,
	ladoSetupManagedKeys,
	ladoSetupOtherEntries,
	ladoSetupRepoEntries,
	ladoSetupShortPath,
	ladoSetupShownEntries,
	ladoSetupStatusText,
} from "./lado-setup-view";

type Deleting = { open: boolean; entry: LadoSetupEntry | null; error: unknown };
// The editor, the history or a drift review of one item. Each opening mounts it again.
type Opening = { key: number; open: boolean; view: "edit" | "history" | "drift"; itemId: string | null };

export function LadoSetupItemList({ tool, inventory }: { tool: LadoSetupTool; inventory: LadoSetupInventory }) {
	const { t } = useTranslation();
	const change = useLadoSetupChange();
	const [changing, setChanging] = useState<string | null>(null);
	const [failure, setFailure] = useState<{ itemId: string; error: unknown } | null>(null);
	const [deleting, setDeleting] = useState<Deleting>({ open: false, entry: null, error: null });
	const [opening, setOpening] = useState<Opening>({ key: 0, open: false, view: "edit", itemId: null });

	const shown = ladoSetupShownEntries(inventory, tool).sort(compareEntries);
	const other = ladoSetupOtherEntries(inventory, tool).sort(compareEntries);
	const repo = ladoSetupRepoEntries(inventory, tool).sort(compareEntries);
	const rootErrors = inventory.roots.filter((root) => root.tool === tool && root.error);
	if (shown.length === 0 && other.length === 0 && repo.length === 0 && rootErrors.length === 0) return null;

	const context = {
		managed: ladoSetupManagedKeys(inventory),
		globalOff: new Set(inventory.items.filter((item) => item.global === "off").map((item) => item.itemId)),
	};
	// Managed copies changed by hand since their latest version.
	const edited = new Map<string, LadoSetupDrift>(
		inventory.drift.filter((drift) => drift.kind === "edited").map((drift) => [drift.itemId, drift]),
	);
	const versions = new Map(inventory.items.map((item) => [item.itemId, item.version]));
	const show = (view: Opening["view"], itemId: string) => setOpening((current) => ({ key: current.key + 1, open: true, view, itemId }));
	const groups = [...ladoSetupKinds, "" as const]
		.map((kind) => ({ kind, entries: shown.filter((entry) => ladoSetupGroupKind(entry.kind) === kind) }))
		.filter((group) => group.entries.length > 0);

	// Every change runs as a dry run first (useLadoSetupChange); one at a time.
	const run = (itemId: string, request: LadoSetupChangeRequest) => {
		if (change.isPending) return;
		setChanging(itemId);
		setFailure(null);
		change
			.change(request)
			.catch((error: unknown) => setFailure({ itemId, error }))
			.finally(() => setChanging(null));
	};

	const remove = () => {
		const entry = deleting.entry;
		if (!entry || change.isPending) return;
		setChanging(entry.itemId);
		setDeleting((current) => ({ ...current, error: null }));
		change
			.change({ op: "delete", itemId: entry.itemId })
			// A delete that reaches approved tasks continues in the impact dialog.
			.then(() => setDeleting((current) => ({ ...current, open: false })))
			.catch((error: unknown) => setDeleting((current) => ({ ...current, error })))
			.finally(() => setChanging(null));
	};

	const row = (entry: LadoSetupEntry) => (
		<EntryRow
			key={`${entry.location}:${entry.path}`}
			entry={entry}
			status={
				entry.status === "managed" && edited.has(entry.itemId)
					? `${ladoSetupStatusText(t, entry, context)} · ${t("lado.setup.drift.changedStatus")}`
					: ladoSetupStatusText(t, entry, context)
			}
			path={ladoSetupShortPath(entry.path, inventory)}
			busy={changing === entry.itemId}
			error={entry.itemId && failure?.itemId === entry.itemId ? failure.error : undefined}
			globalOn={!context.globalOff.has(entry.itemId)}
			onGlobalChange={(on) =>
				run(entry.itemId, { op: "binding", input: { itemId: entry.itemId, scope: "global", scopeId: "", state: on ? "on" : "off" } })
			}
			onEdit={() => show("edit", entry.itemId)}
			onHistory={() => show("history", entry.itemId)}
			onReviewDrift={edited.has(entry.itemId) ? () => show("drift", entry.itemId) : undefined}
			onDelete={() => setDeleting({ open: true, entry, error: null })}
		/>
	);
	const onOpeningChange = (open: boolean) => setOpening((current) => ({ ...current, open }));

	return (
		<>
			<div className="flex w-full flex-col gap-(--size-settings-section-inner-gap)" data-testid="lado-setup-tool" data-tool={tool}>
				<SettingsSection title={agentLabel(tool)} grouped>
					{rootErrors.map((root) => (
						<p key={root.location} role="alert" className="settings-content-row text-control leading-4 text-error">
							{t("lado.setup.list.rootError", { path: ladoSetupShortPath(root.path, inventory), error: root.error })}
						</p>
					))}
					{groups.map((group) => (
						<KindGroup key={group.kind || "other"} label={ladoSetupGroupLabel(t, group.kind)} kind={group.kind}>
							{group.entries.map(row)}
						</KindGroup>
					))}
					{groups.length === 0 && rootErrors.length === 0 ? (
						<p className="settings-content-row text-control leading-4 text-settings-muted">{t("lado.setup.list.nothing")}</p>
					) : null}
				</SettingsSection>
				{repo.length > 0 ? <CollapsedGroup label={t("lado.setup.list.repoGroup")} entries={repo} row={row} /> : null}
				{other.length > 0 ? <CollapsedGroup label={t("lado.setup.list.otherGroup")} entries={other} row={row} /> : null}
			</div>
			<LadoRuleImpactDialog
				impact={change.pending?.result.impact ?? null}
				busy={change.isPending}
				error={change.pending ? change.error : null}
				title={t("lado.setup.impact.title")}
				onConfirm={() => void change.confirm().catch(() => undefined)}
				onCancel={change.cancel}
			/>
			{opening.view === "edit" ? (
				<LadoSetupItemEditor
					key={opening.key}
					itemId={opening.itemId}
					open={opening.open}
					onOpenChange={onOpeningChange}
					onReviewDrift={opening.itemId && edited.has(opening.itemId) ? () => show("drift", opening.itemId ?? "") : undefined}
				/>
			) : opening.view === "history" ? (
				<LadoSetupHistoryDialog key={opening.key} itemId={opening.itemId} open={opening.open} onOpenChange={onOpeningChange} />
			) : (
				<LadoSetupDriftDialog
					key={opening.key}
					drift={(opening.itemId && edited.get(opening.itemId)) || null}
					latestVersion={opening.itemId ? versions.get(opening.itemId) : undefined}
					open={opening.open}
					onOpenChange={onOpeningChange}
				/>
			)}
			<ConfirmDialog
				open={deleting.open}
				destructive
				title={t("lado.setup.delete.title", { name: deleting.entry?.name ?? "" })}
				description={t("lado.setup.delete.description")}
				confirmLabel={t("lado.setup.delete.action")}
				busy={change.isPending}
				error={deleting.error ? ladoErrorText(t, deleting.error) : null}
				onConfirm={remove}
				onOpenChange={(open) => {
					if (!open) setDeleting((current) => ({ ...current, open: false }));
				}}
			/>
		</>
	);
}

/** Entries under the card behind a heading with their count, closed until the developer opens them. */
function CollapsedGroup({ label, entries, row }: { label: string; entries: LadoSetupEntry[]; row: (entry: LadoSetupEntry) => ReactNode }) {
	const [open, setOpen] = useState(false);
	return (
		<section className="flex w-full flex-col items-stretch gap-(--size-settings-section-inner-gap)">
			<Pressable
				aria-expanded={open}
				onClick={() => setOpen((current) => !current)}
				className="flex h-5 w-fit items-center gap-1.5 rounded-sm px-(--settings-row-inset) text-foreground"
			>
				<span className="text-sm font-medium leading-5">{label}</span>
				<span className="text-sm leading-5 tabular-nums text-settings-muted">{entries.length}</span>
				<ChevronDown
					aria-hidden="true"
					className={cn("size-icon-sm text-settings-muted transition-transform duration-fast", open && "rotate-180")}
				/>
			</Pressable>
			{open ? <div className="settings-grouped-rows flex w-full flex-col">{entries.map(row)}</div> : null}
		</section>
	);
}

/** One kind's entries under a quiet heading; dividers separate the entries, not the heading. */
function KindGroup({ label, kind, children }: { label: string; kind: string; children: ReactNode }) {
	const labelId = useId();
	return (
		<div role="group" aria-labelledby={labelId} data-testid="lado-setup-kind" data-kind={kind || "other"} className="flex flex-col">
			<p id={labelId} className="px-(--settings-row-inset) pt-2.5 text-xs font-medium leading-4 text-settings-muted">
				{label}
			</p>
			<div className="flex flex-col divide-y divide-border">{children}</div>
		</div>
	);
}

/**
 * An entry: its name, its state in one line and where it lives. A managed
 * item adds its Global switch and its menu; a failed change shows under it.
 */
function EntryRow({
	entry,
	status,
	path,
	busy,
	error,
	globalOn,
	onGlobalChange,
	onEdit,
	onHistory,
	onReviewDrift,
	onDelete,
}: {
	entry: LadoSetupEntry;
	status: string;
	path: string;
	busy: boolean;
	error?: unknown;
	globalOn: boolean;
	onGlobalChange: (on: boolean) => void;
	onEdit: () => void;
	onHistory: () => void;
	/** Set when the managed copy changed by hand. */
	onReviewDrift?: () => void;
	onDelete: () => void;
}) {
	const { t } = useTranslation();
	const managed = entry.status === "managed" && Boolean(entry.itemId);
	return (
		<SettingsRow
			data-testid="lado-setup-entry"
			data-path={entry.path}
			data-status={entry.status}
			label={entry.name}
			description={
				<>
					<span className="block">{status}</span>
					<span className="block truncate font-mono text-xs" title={entry.path}>
						{path}
					</span>
					{error ? (
						<span role="alert" className="block text-error">
							{ladoErrorText(t, error)}
						</span>
					) : null}
				</>
			}
		>
			{managed ? (
				<div className="flex items-center gap-2">
					<Switch
						aria-label={t("lado.setup.list.global", { name: entry.name })}
						checked={globalOn}
						disabled={busy}
						onCheckedChange={onGlobalChange}
					/>
					<DropdownMenu>
						<DropdownMenuTrigger asChild disabled={busy}>
							<Button
								type="button"
								variant="quiet"
								size="icon"
								aria-label={t("lado.setup.list.actions", { name: entry.name })}
							>
								<MoreHorizontal aria-hidden="true" className="size-icon-md" />
							</Button>
						</DropdownMenuTrigger>
						<DropdownMenuContent align="end" className="min-w-40">
							<DropdownMenuItem onSelect={onEdit}>
								<Pencil aria-hidden="true" />
								{t("lado.rules.edit")}
							</DropdownMenuItem>
							<DropdownMenuItem onSelect={onHistory}>
								<History aria-hidden="true" />
								{t("lado.rules.showHistory")}
							</DropdownMenuItem>
							{onReviewDrift ? (
								<DropdownMenuItem onSelect={onReviewDrift}>
									<FileDiff aria-hidden="true" />
									{t("lado.setup.list.reviewChange")}
								</DropdownMenuItem>
							) : null}
							<DropdownMenuSeparator />
							<DropdownMenuItem
								className="text-destructive focus:text-destructive [&_svg]:text-destructive focus:[&_svg]:text-destructive"
								onSelect={onDelete}
							>
								<Trash2 aria-hidden="true" />
								{t("lado.setup.delete.action")}
							</DropdownMenuItem>
						</DropdownMenuContent>
					</DropdownMenu>
				</div>
			) : null}
		</SettingsRow>
	);
}
