// LADO fork: the archived notes of a project's knowledge (issue #113,
// docs/LJY-PRD/adr/0010-project-knowledge-store.md). Archiving moves a note
// out of the notes sessions read; nothing is deleted until the retention
// purges it. The group stays collapsed, like the archived rules, and each row
// says when, why and by which note it was replaced. Restore puts the note back
// at its archived revision + 1 after a confirmation.
import { ChevronDown } from "@/components/app-icons";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useRestoreLadoKnowledgeArchive } from "../../hooks/useLado";
import type { LadoKnowledgeArchived } from "../../lib/lado";
import { ladoErrorText } from "../../lib/lado-errors";
import { cn } from "../../lib/utils";
import { ConfirmDialog } from "../ConfirmDialog";
import { SettingsRow } from "../settings/SettingsRow";
import { Button } from "../ui/button";
import { Pressable } from "../ui/pressable";

/** Latest archived first; the same note archived twice keeps both revisions. */
function orderedArchive(archived: readonly LadoKnowledgeArchived[]): LadoKnowledgeArchived[] {
	return [...archived].sort((a, b) => b.archivedAt.localeCompare(a.archivedAt) || a.slug.localeCompare(b.slug) || b.revision - a.revision);
}

export function LadoKnowledgeArchive({ projectId, archived }: { projectId: string; archived: readonly LadoKnowledgeArchived[] }) {
	const { t, i18n } = useTranslation();
	const [open, setOpen] = useState(false);
	const [target, setTarget] = useState<LadoKnowledgeArchived | null>(null);
	const restore = useRestoreLadoKnowledgeArchive(projectId);
	if (archived.length === 0) return null;
	const time = (iso: string) => new Date(iso).toLocaleString(i18n.language, { dateStyle: "medium", timeStyle: "short" });
	const rows = orderedArchive(archived);
	return (
		<section className="flex w-full flex-col items-stretch gap-(--size-settings-section-inner-gap)" data-testid="lado-knowledge-archive">
			<Pressable
				aria-expanded={open}
				onClick={() => setOpen((current) => !current)}
				className="flex h-5 w-fit items-center gap-1.5 rounded-sm px-(--settings-row-inset) text-foreground"
			>
				{/* The app styles buttons outside Tailwind's layers, so the type sits on the spans. */}
				<span className="text-sm font-medium leading-5">{t("lado.knowledge.archived")}</span>
				<span className="text-sm leading-5 tabular-nums text-settings-muted">{archived.length}</span>
				<ChevronDown
					aria-hidden="true"
					className={cn("size-icon-sm text-settings-muted transition-transform duration-fast", open && "rotate-180")}
				/>
			</Pressable>
			{open ? (
				<div className="settings-grouped-rows flex w-full flex-col">
					{rows.map((note) => (
						<SettingsRow
							key={`${note.slug}\n${note.revision}`}
							data-testid="lado-knowledge-archived-note"
							label={note.title || note.slug}
							description={
								<>
									<span className="block">
										<span className="font-mono">{note.slug}</span>
										{" · "}
										<span className="tabular-nums">{t("lado.knowledge.revision", { revision: note.revision })}</span>
										{" · "}
										<span className="tabular-nums">{t("lado.knowledge.archivedAt", { time: time(note.archivedAt) })}</span>
									</span>
									{note.supersededBy ? (
										<span className="block">
											{t("lado.knowledge.supersededBy")} <span className="font-mono">{note.supersededBy}</span>
										</span>
									) : null}
									<span className="block break-words">{note.reason}</span>
								</>
							}
						>
							<Button
								type="button"
								variant="ghost"
								size="sm"
								className="text-settings-muted hover:text-settings-label"
								aria-label={t("lado.knowledge.restoreNote", { slug: note.slug })}
								disabled={restore.isPending}
								onClick={() => {
									restore.reset();
									setTarget(note);
								}}
							>
								<span className="text-sm">{t("lado.knowledge.restore")}</span>
							</Button>
						</SettingsRow>
					))}
				</div>
			) : null}
			<ConfirmDialog
				open={target !== null}
				title={t("lado.knowledge.restoreTitle")}
				description={target ? t("lado.knowledge.restoreBody", { slug: target.slug, revision: target.revision + 1 }) : ""}
				confirmLabel={t("lado.knowledge.restoreConfirm")}
				busy={restore.isPending}
				error={restore.isError ? ladoErrorText(t, restore.error) : null}
				onConfirm={() => {
					if (!target) return;
					restore.mutate({ slug: target.slug, revision: target.revision }, { onSuccess: () => setTarget(null) });
				}}
				onOpenChange={(next) => {
					if (!next) setTarget(null);
				}}
			/>
		</section>
	);
}
