// LADO fork: docs/LJY-PRD/TDD.md §6.4, the whole chat of an approved run whose
// daemon refuses a model change, with only the daemon's answers replaced (#111).
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { appI18n } from "../../i18n";
import { chatFixtureEmpty } from "../../lib/chat-fixture";
import type { WorkspaceSession } from "../../types/workspace";
import { TooltipProvider } from "../ui/tooltip";

const { getMock, patchMock, postMock } = vi.hoisted(() => ({ getMock: vi.fn(), patchMock: vi.fn(), postMock: vi.fn() }));
vi.mock("../../lib/api-client", async (importOriginal) => ({
	...await importOriginal<typeof import("../../lib/api-client")>(),
	apiClient: { GET: getMock, PATCH: patchMock, POST: postMock, PUT: vi.fn(async () => ({ data: {} })) },
}));
vi.mock("../BackgroundTasks", () => ({ SessionBackgroundTasks: () => null }));
vi.mock("./IndependentSideChats", () => ({ useIndependentSideChats: () => ({ sides: [], loaded: true, show: () => {}, panel: null }) }));

import { SessionChatSurface } from "./SessionChatSurface";

const CONVERSATION = "/api/v1/sessions/{sessionId}/conversation";
const SETTINGS = `${CONVERSATION}/settings`;
const CONFIG_OPTION = `${CONVERSATION}/config-options/{configId}`;
const SWITCH_AND_CONTINUE = `${CONVERSATION}/switch-and-continue`;

const refusal = {
	error: {
		code: "LADO_EXECUTION_FIXED",
		message: "This session runs an approved LADO task: its model stays as LADO started it.",
		details: { sessionId: "lado-1", change: "model" },
	},
};

const select = (id: string, category: string, name: string, currentValue: string, choices: [string, string][]) => ({
	id, category, name, type: "select", currentValue, choices: choices.map(([value, label]) => ({ value, name: label })),
});

const claude = { harness: "claude-code", capability: "config_options", model: "opus", shown: /Opus/, other: /Sonnet/, path: CONFIG_OPTION } as const;
const codex = { harness: "codex", capability: "models", model: "gpt-5.5", shown: /GPT-5\.5/, other: /GPT-5\.4/, path: SETTINGS } as const;

/** Opens the chat on a daemon that keeps the run's model; refuse answers the refused pick, and turns are the run's so far. */
async function openChat(agent: typeof claude | typeof codex, refuse: () => Promise<unknown> = async () => refusal, turns: unknown[] = []) {
	const settings = { model: agent.model, reasoningEffort: "high", approvalMode: "auto" };
	const catalog = (effort: string) => ({
		options: [
			select("model", "model", "Model", agent.model, [["opus", "Opus"], ["sonnet", "Sonnet"]]),
			select("effort", "thought_level", "Effort", effort, [["low", "Low"], ["high", "High"]]),
		],
	});
	const answers: Record<string, unknown> = {
		[CONVERSATION]: {
			...chatFixtureEmpty, sessionId: "lado-1", harness: agent.harness, capabilities: [agent.capability],
			controller: "ready", settings, messages: [], activities: [], turns,
		},
		[`${CONVERSATION}/config-options`]: catalog("high"),
		[`${CONVERSATION}/models`]: {
			models: ["gpt-5.5", "gpt-5.4"].map((id) => ({ id, displayName: id.toUpperCase(), efforts: ["low", "high"], defaultEffort: "high" })),
			selected: settings,
		},
	};
	getMock.mockImplementation(async (path: string) => {
		// A reload after a pick never answers, so only the refusal itself can bring the model back.
		if (path === CONVERSATION && patchMock.mock.calls.length > 0) return new Promise(() => {});
		return { data: answers[path] ?? {}, response: { status: 200 } };
	});
	patchMock.mockImplementation(async (path: string, { body, params }: { body: { model?: string; value: string }; params: { path: { configId?: string } } }) => {
		if (path === SETTINGS) return body.model === agent.model ? { data: body } : refuse();
		return params.path.configId === "model" ? refuse() : { data: catalog(body.value) };
	});

	const session = {
		id: "lado-1", workspaceId: "proj-1", workspaceName: "my-app", title: "lado worker", provider: agent.harness,
		kind: "worker", mode: "chat", status: "working", updatedAt: "2026-12-26T00:00:00Z", prs: [],
	} satisfies WorkspaceSession;
	const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
	render(<QueryClientProvider client={client}><TooltipProvider><SessionChatSurface session={session} /></TooltipProvider></QueryClientProvider>);

	const user = userEvent.setup();
	const picker = await screen.findByRole("button", { name: appI18n.t("agentSwitch.pickerLabel") });
	await waitFor(() => expect(picker).toHaveTextContent(agent.shown));
	const pickModel = async () => {
		await user.click(picker);
		await user.click(await screen.findByRole("menuitemradio", { name: agent.other }));
	};
	const pickLowEffort = async () => {
		if (picker.getAttribute("aria-expanded") !== "true") await user.click(picker);
		await user.click(await screen.findByRole("menuitem", { name: /Effort.*High/ }));
		fireEvent.click(await screen.findByRole("menuitemradio", { name: "Low" }));
	};
	return { picker, pickModel, pickLowEffort };
}

const reason = () => appI18n.t("lado.error.modelFixed");

beforeEach(() => {
	getMock.mockReset();
	patchMock.mockReset();
	postMock.mockReset();
	postMock.mockImplementation(async () => ({ data: {} }));
});

describe("the model of an approved LADO run", () => {
	it.each([claude, codex])("$harness: says why a pick was refused and shows the approved model again", async (agent) => {
		const { picker, pickModel, pickLowEffort } = await openChat(agent);
		await pickModel();
		expect(await screen.findByText(reason())).toBeInTheDocument();
		expect(patchMock).toHaveBeenCalledExactlyOnceWith(agent.path, expect.anything());
		await waitFor(() => expect(picker).toHaveTextContent(agent.shown));
		expect(picker).not.toHaveTextContent(agent.other);

		await pickLowEffort();
		await waitFor(() => expect(picker).toHaveTextContent(/Low/));
		await waitFor(() => expect(screen.queryByText(reason())).not.toBeInTheDocument());
	});

	// Switch-and-continue sets a running turn's model and approval past those checks, so the daemon refuses it whole (#114).
	it("says why a running turn was not switched", async () => {
		postMock.mockImplementation(async (path: string) => path !== SWITCH_AND_CONTINUE ? { data: {} } : {
			error: { code: "LADO_EXECUTION_FIXED", message: "The daemon's English text", details: { sessionId: "lado-1" } },
			response: { status: 409 },
		});
		const running = { id: "turn-1", state: "running", model: "opus", reasoningEffort: "high", requestedAt: "2026-12-26T00:00:00Z", startedAt: "2026-12-26T00:00:01Z" };
		const { pickLowEffort } = await openChat(claude, undefined, [running]);
		await pickLowEffort();
		await userEvent.click(await screen.findByRole("button", { name: appI18n.t("agentSwitch.switchAndContinue") }));
		expect(await screen.findByText(appI18n.t("lado.error.executionFixed"))).toBeInTheDocument();
		expect(postMock).toHaveBeenCalledWith(SWITCH_AND_CONTINUE, expect.objectContaining({ body: expect.objectContaining({ expectedTurnId: "turn-1", reasoningEffort: "low" }) }));
	});

	it("keeps the reason when an effort picked during the save succeeds after it", async () => {
		let answer!: (value: unknown) => void;
		const { picker, pickModel, pickLowEffort } = await openChat(claude, () => new Promise((resolve) => { answer = resolve; }));
		await pickModel();
		await waitFor(() => expect(picker).toHaveTextContent(claude.other));
		await pickLowEffort();
		answer(refusal);
		await waitFor(() => expect(patchMock).toHaveBeenCalledTimes(2));
		await waitFor(() => expect(picker).toHaveTextContent(/Opus.*Low/));
		expect(screen.getByText(reason())).toBeInTheDocument();
	});
});
