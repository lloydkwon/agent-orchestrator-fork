// LADO fork: docs/LJY-PRD/TDD.md §6.4, why the model picker of an approved run
// snapped back (#111). A pick made while the refused one was saving can succeed
// after it and clear the mutation's error, so the reason is kept here until the
// next pick or another session.
import { useCallback, useState } from "react";
import { appI18n } from "../i18n";
import { apiErrorMessage } from "../lib/api-client";
import { ladoModelRefusalText } from "../lib/lado-errors";

export function useLadoModelRefusal(sessionId: string | undefined) {
	const [kept, setKept] = useState<{ sessionId: string; text: string }>();

	/** Keeps a refused model change's reason and reports whether error was one. */
	const record = useCallback((error: unknown, refusedSessionId: string | undefined) => {
		const text = ladoModelRefusalText(appI18n.t, error);
		if (!text || !refusedSessionId) return false;
		setKept({ sessionId: refusedSessionId, text });
		return true;
	}, []);

	const clear = useCallback(() => setKept(undefined), []);

	/** A settings error in words: any other error first, then this session's reason. */
	const message = (error: unknown) => {
		if (error && !ladoModelRefusalText(appI18n.t, error)) return apiErrorMessage(error);
		return kept?.sessionId === sessionId ? kept?.text : undefined;
	};

	return { record, clear, message };
}
