import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import "../../i18n";

// What LADO's run lookup answers; a disabled lookup answers nothing, as react-query does.
const { lookup } = vi.hoisted(() => ({ lookup: { current: { data: undefined as unknown, isSuccess: false } } }));

vi.mock("../../hooks/useLado", () => ({
	useLadoExecution: (_sessionId: string, enabled: boolean) => (enabled ? lookup.current : { data: undefined, isSuccess: false }),
	useMergeLadoIntegration: () => ({ data: undefined, error: null, isPending: false, isSuccess: false, mutate: vi.fn() }),
}));

import { useLadoPRMerge } from "./LadoPRMerge";

const PR_URL = "https://example.com/pr/7";

function run(trackedUrl: string, integration: Record<string, unknown>) {
	return {
		sessionId: "sess-1",
		snapshot: { sha256: "1".repeat(64) },
		trackedPrs: [{
			url: trackedUrl, number: 7, repo: "", position: 0, headSha: "a".repeat(40),
			closed: false, merged: false, settled: false, state: "integrating", targetBranch: "main", integration,
		}],
	};
}

const approvedOnly = { headApproved: true, statusState: "posted", mergeMode: "approve_only", mergeState: "waiting" };

function merge(ladoProjectId: string | undefined, cloud = false) {
	return renderHook(() => useLadoPRMerge(ladoProjectId, "sess-1", PR_URL, cloud)).result.current;
}

beforeEach(() => {
	lookup.current = { data: undefined, isSuccess: false };
});

// LADO fork (#31, #63): every card that offers AO's merge asks this hook first.
describe("useLadoPRMerge", () => {
	it("allows AO's merge for a project LADO does not manage", () => {
		expect(merge(undefined)).toMatchObject({ aoMergeAllowed: true, mergeable: undefined });
	});

	it("holds AO's merge until LADO answers whether it tracks the run", () => {
		expect(merge("proj-1").aoMergeAllowed).toBe(false);
	});

	it("allows AO's merge once LADO answers that it tracks no run", () => {
		lookup.current = { data: null, isSuccess: true };
		expect(merge("proj-1").aoMergeAllowed).toBe(true);
	});

	it("never allows AO's merge for a pull request a LADO run tracks, and offers LADO's for a head approved only", () => {
		lookup.current = { data: run(PR_URL, approvedOnly), isSuccess: true };
		const lado = merge("proj-1");
		expect(lado.aoMergeAllowed).toBe(false);
		expect(lado.mergeable?.url).toBe(PR_URL);
	});

	it("offers no LADO merge for a head LADO merges itself, and still no AO merge", () => {
		lookup.current = { data: run(PR_URL, { ...approvedOnly, mergeMode: "merge_now", mergeState: "queued" }), isSuccess: true };
		expect(merge("proj-1")).toMatchObject({ aoMergeAllowed: false, mergeable: undefined });
	});

	it("allows AO's merge for another pull request of the session", () => {
		lookup.current = { data: run("https://example.com/pr/8", approvedOnly), isSuccess: true };
		expect(merge("proj-1")).toMatchObject({ aoMergeAllowed: true, mergeable: undefined });
	});

	it("does not wait on LADO for a cloud session", () => {
		expect(merge("proj-1", true).aoMergeAllowed).toBe(true);
	});
});
