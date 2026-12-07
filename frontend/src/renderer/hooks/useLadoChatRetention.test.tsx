import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as retention from "../lib/lado-chat-retention";
import { useLadoChatRetention, useLadoChatRetentionAction } from "./useLadoChatRetention";

vi.mock("../lib/lado-chat-retention", async (original) => ({
	...(await original<typeof import("../lib/lado-chat-retention")>()),
	fetchLadoChatRetention: vi.fn(),
	runLadoChatRetentionAction: vi.fn(),
}));

const idle = { enabled: false, eventDays: 14, outputDays: 30 } as retention.LadoChatRetention;
const running = { ...idle, job: { kind: "clean", startedBy: "manual" } } as retention.LadoChatRetention;

function wrapper() {
	const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return function Wrapper({ children }: { children: ReactNode }) {
		return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
	};
}

const fetchState = vi.mocked(retention.fetchLadoChatRetention);

beforeEach(() => {
	vi.resetAllMocks();
	vi.useFakeTimers({ shouldAdvanceTime: true });
});

afterEach(() => {
	vi.useRealTimers();
});

const pass = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));

describe("useLadoChatRetention", () => {
	it("reads again only while a job runs", async () => {
		fetchState.mockResolvedValueOnce(running).mockResolvedValueOnce(running).mockResolvedValue(idle);
		const { result } = renderHook(() => useLadoChatRetention(), { wrapper: wrapper() });
		await waitFor(() => expect(result.current.data).toEqual(running));
		await pass(retention.LADO_CHAT_RETENTION_JOB_REFRESH_MS + 50);
		expect(fetchState).toHaveBeenCalledTimes(2);
		await pass(retention.LADO_CHAT_RETENTION_JOB_REFRESH_MS + 50);
		await waitFor(() => expect(result.current.data?.job).toBeUndefined());
		await pass(60_000);
		expect(fetchState).toHaveBeenCalledTimes(3);
	});
});

describe("useLadoChatRetentionAction", () => {
	it("shows the state the daemon answered with over a read that began before", async () => {
		fetchState.mockResolvedValueOnce(idle);
		vi.mocked(retention.runLadoChatRetentionAction).mockResolvedValue({ ...idle, eventDays: 60 });
		const { result } = renderHook(() => ({ state: useLadoChatRetention(), action: useLadoChatRetentionAction() }), { wrapper: wrapper() });
		await waitFor(() => expect(result.current.state.data).toEqual(idle));

		let late: (state: retention.LadoChatRetention) => void = () => {};
		fetchState.mockImplementationOnce(() => new Promise((resolve) => (late = resolve)));
		act(() => void result.current.state.refetch());
		await act(async () => void (await result.current.action.mutateAsync({ kind: "update", change: { eventDays: 60 } })));
		await act(async () => late(idle));
		await pass(50);
		expect(result.current.state.data?.eventDays).toBe(60);
	});

	it("starts the reads of a job that the action started", async () => {
		fetchState.mockResolvedValueOnce(idle).mockResolvedValueOnce(running).mockResolvedValue(idle);
		vi.mocked(retention.runLadoChatRetentionAction).mockResolvedValue(running);
		const { result } = renderHook(() => ({ state: useLadoChatRetention(), action: useLadoChatRetentionAction() }), { wrapper: wrapper() });
		await waitFor(() => expect(result.current.state.data).toEqual(idle));
		await act(async () => void (await result.current.action.mutateAsync({ kind: "clean" })));
		await waitFor(() => expect(result.current.state.data).toEqual(running));
		await pass(2 * retention.LADO_CHAT_RETENTION_JOB_REFRESH_MS + 100);
		await waitFor(() => expect(result.current.state.data).toEqual(idle));
		expect(fetchState).toHaveBeenCalledTimes(3);
	});

	it("reads the state again after a refusal", async () => {
		fetchState.mockResolvedValueOnce(idle).mockResolvedValue(running);
		vi.mocked(retention.runLadoChatRetentionAction).mockRejectedValue(new Error("busy"));
		const { result } = renderHook(() => ({ state: useLadoChatRetention(), action: useLadoChatRetentionAction() }), { wrapper: wrapper() });
		await waitFor(() => expect(result.current.state.data).toEqual(idle));
		act(() => result.current.action.mutate({ kind: "count" }));
		await waitFor(() => expect(result.current.state.data).toEqual(running));
	});
});
