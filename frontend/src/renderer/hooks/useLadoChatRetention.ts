// LADO fork: query hooks for the chat history settings (issue #110).
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
	fetchLadoChatRetention,
	LADO_CHAT_RETENTION_JOB_REFRESH_MS,
	ladoChatRetentionQueryKey,
	runLadoChatRetentionAction,
} from "../lib/lado-chat-retention";

/** The state of the chat retention, read again only while a job runs. */
export function useLadoChatRetention() {
	return useQuery({
		queryKey: ladoChatRetentionQueryKey,
		queryFn: ({ signal }) => fetchLadoChatRetention(signal),
		refetchInterval: (query) => (query.state.data?.job ? LADO_CHAT_RETENTION_JOB_REFRESH_MS : false),
		// An automatic clean can have started or ended since the last look.
		staleTime: 0,
		retry: false,
	});
}

/** Does one action at a time; the screen shows the state the daemon answers with. */
export function useLadoChatRetentionAction() {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: runLadoChatRetentionAction,
		onSuccess: async (state) => {
			// A read that began before the action must not put the old state back.
			await queryClient.cancelQueries({ queryKey: ladoChatRetentionQueryKey });
			queryClient.setQueryData(ladoChatRetentionQueryKey, state);
		},
		// A refusal means the state on screen was out of date.
		onError: () => queryClient.invalidateQueries({ queryKey: ladoChatRetentionQueryKey }),
		retry: false,
	});
}
