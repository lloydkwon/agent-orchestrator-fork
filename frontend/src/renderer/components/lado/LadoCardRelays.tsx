// LADO fork: what a running worker's board card says of the orchestrator's
// instructions that wait for the developer's Send (issue #66). A running task
// has no lane card, and the relay's notification shows only once, so the card
// of the worker the relay goes to is where the developer finds it again. The
// board reads the project's attention lists once for all its cards; a relay
// that starts or stops waiting refreshes them (lado-events.ts), and a card
// drops a relay at its deadline without waiting for LADO to expire it.
import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useLadoProjectAttention } from "../../hooks/useLado";
import { type LadoAwaitingRelay, ladoAwaitingRelays } from "../../lib/lado-awaiting-relays";
import { cn } from "../../lib/utils";
import { ladoTaskToneDotClass } from "./lado-task-status";
import { Pressable } from "../ui/pressable";

/** Each worker session's relays that wait for the developer, earliest deadline first; read only while enabled. */
export function useLadoBoardRelays(projectId: string, enabled: boolean): (sessionId: string) => LadoAwaitingRelay[] {
	const attention = useLadoProjectAttention(projectId, enabled);
	const relays = useMemo(() => ladoAwaitingRelays(attention.data), [attention.data]);
	const [now, setNow] = useState(() => Date.now());
	// The earliest deadline still ahead; the list is sorted by deadline.
	const next = relays.find((relay) => relay.confirmBy > now)?.confirmBy;
	useEffect(() => {
		if (next === undefined) return;
		// A timer that fires a little early sets another: now changes.
		const timer = window.setTimeout(() => setNow(Date.now()), Math.max(0, next - Date.now()));
		return () => window.clearTimeout(timer);
	}, [next, now]);
	return useMemo(() => {
		const bySession = new Map<string, LadoAwaitingRelay[]>();
		for (const relay of relays) {
			if (relay.confirmBy <= now) continue;
			bySession.set(relay.sessionId, [...(bySession.get(relay.sessionId) ?? []), relay]);
		}
		return (sessionId: string) => bySession.get(sessionId) ?? [];
	}, [relays, now]);
}

/**
 * The card's mark of relays that wait for the developer: the needs-you dot
 * and "Instruction awaits you", with their count when more than one waits.
 * A click opens the one whose deadline comes first.
 */
export function LadoCardRelays({
	relays,
	className,
	onOpen,
}: {
	relays: readonly LadoAwaitingRelay[];
	className?: string;
	onOpen: (relay: LadoAwaitingRelay) => void;
}) {
	const { t } = useTranslation();
	const first = relays[0];
	if (!first) return null;
	const label = t("lado.card.relaysLabel", { count: relays.length });
	// The app styles buttons outside Tailwind's layers, so the type sits on the spans.
	return (
		<Pressable
			className={cn(
				"inline-flex min-w-0 shrink-0 items-center rounded-sm outline-none hover:opacity-80 focus-visible:outline-2 focus-visible:outline-ring",
				className,
			)}
			aria-label={label}
			title={label}
			data-testid="lado-card-relays"
			data-relay-id={first.relayId}
			onClick={(event) => {
				// The mark sits on a card that opens the session.
				event.stopPropagation();
				onOpen(first);
			}}
		>
			<span className="inline-flex min-w-0 items-center gap-1 font-sans text-caption font-medium text-[var(--color-status-needs-you)]">
				<span className={cn("size-1.5 shrink-0 rounded-full", ladoTaskToneDotClass.attention)} aria-hidden="true" />
				<span className="truncate">{t("lado.card.relays")}</span>
				{relays.length > 1 ? (
					<span className="tabular-nums" data-testid="lado-card-relays-count">
						{relays.length}
					</span>
				) : null}
			</span>
		</Pressable>
	);
}
