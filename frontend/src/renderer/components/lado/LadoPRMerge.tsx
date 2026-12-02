// LADO fork (#31): LADO's part of a pull request's merge, shared by every place
// that offers AO's merge: the classic PR card, the PR view's card and its PR
// tab (upstream v0.15.8, #63). LADO merges a pull request its run tracks, right
// after the integration approval or with its own Merge button, which only a
// head approved only or one whose merge LADO stopped offers. AO's merge is
// never offered for such a pull request, and waits until LADO said whether it
// tracks the run: a lookup that failed, or one still loading, must not offer it.
import { useTranslation } from "react-i18next";
import { GitMerge, Loader2 } from "@/components/app-icons";
import { useLadoExecution, useMergeLadoIntegration } from "../../hooks/useLado";
import { ladoErrorText } from "../../lib/lado-errors";
import { Button } from "../ui/button";
import { ladoMergeable, ladoTrackedPRs } from "./lado-task-status";

export function useLadoPRMerge(ladoProjectId: string | undefined, sessionId: string, prUrl: string, cloud: boolean) {
	const { t } = useTranslation();
	const run = useLadoExecution(sessionId, ladoProjectId !== undefined && !cloud);
	const merge = useMergeLadoIntegration(ladoProjectId ?? "", sessionId);
	const tracked = run.data?.snapshot ? ladoTrackedPRs(run.data).find((one) => one.url === prUrl) : undefined;
	const mergeable = run.data && tracked && ladoMergeable(run.data, tracked) && tracked.headSha ? tracked : undefined;
	const known = ladoProjectId === undefined || cloud || run.isSuccess;
	return {
		/** AO's merge may be offered: LADO answered, and it does not track this pull request. */
		aoMergeAllowed: known && !tracked,
		/** The pull request LADO's Merge button merges, when it offers one. */
		mergeable,
		merge,
		/** LADO's merge failure, for the card to show in place of AO's. */
		error: mergeable && merge.error ? ladoErrorText(t, merge.error) : null,
	};
}

export type LadoPRMerge = ReturnType<typeof useLadoPRMerge>;

export function LadoPRMergeButton({ lado, number }: { lado: LadoPRMerge; number: number }) {
	const { t } = useTranslation();
	const pr = lado.mergeable;
	if (!pr) return null;
	const { merge } = lado;
	// A merge LADO queued leaves the button off until the run shows LADO merging it.
	const queued = merge.isSuccess && merge.data !== null;
	return (
		<Button
			aria-label={t("pr.merge.actionFor", { number })}
			className="gap-1 bg-success px-2 text-xs text-background hover:bg-success/80"
			disabled={merge.isPending || queued}
			onClick={() => merge.mutate({ url: pr.url, headSha: pr.headSha ?? "" })}
			size="sm"
			type="button"
			data-testid="lado-pr-merge"
		>
			{merge.isPending ? (
				<Loader2 className="size-icon-sm animate-spin" aria-hidden="true" />
			) : (
				<GitMerge className="size-icon-sm" aria-hidden="true" />
			)}
			{merge.isPending ? t("pr.merge.merging") : queued ? t("lado.verify.mergeQueued") : t("lado.verify.mergeLado")}
		</Button>
	);
}
