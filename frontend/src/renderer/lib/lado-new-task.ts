// LADO fork (#63): what New Task needs from LADO since upstream v0.15.8
// replaced the global New Task dialog with the new chat page. A LADO project
// makes issue tasks in the New Task dialog's composer (TaskComposer,
// docs/LJY-PRD/TDD.md §5.1), and a request's prompt fills whichever composer
// opens: the dialog's, or the new chat page's draft.

import type { QueryClient } from "@tanstack/react-query";
import { useUiStore } from "../stores/ui-store";
import { newChatDraftScope, readChatSessionDraft, writeChatComposerText } from "./chat-drafts";
import { ladoProjectSettingsQueryKey, type LadoProjectSettings } from "./lado";

/** Whether the project is known, from what was already read, to be in LADO mode. */
export function ladoModeKnownOn(queryClient: QueryClient, projectId: string): boolean {
	return queryClient.getQueryData<LadoProjectSettings>(ladoProjectSettingsQueryKey(projectId))?.ladoMode === true;
}

/**
 * Puts prompt above what the new chat draft of hostId holds, as a kept
 * artifact does, and reloads an open composer. Reports whether the draft
 * holds it.
 */
export function writeNewChatPrompt(hostId: string | undefined, prompt: string): boolean {
	const scope = newChatDraftScope(hostId);
	const draft = readChatSessionDraft(scope).composer.text;
	if (!draft.includes(prompt)) {
		const written = writeChatComposerText(scope, draft.trim() ? `${prompt}\n\n${draft}` : prompt);
		if (!written.ok) return false;
	}
	useUiStore.setState((state) => ({ newChatDraftRevision: state.newChatDraftRevision + 1 }));
	return true;
}
