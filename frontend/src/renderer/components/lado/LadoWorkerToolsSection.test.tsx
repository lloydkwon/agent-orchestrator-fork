import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { appI18n } from "../../i18n";
import { apiClient } from "../../lib/api-client";
import { aoBridge } from "../../lib/bridge";
import * as workerTools from "../../lib/lado-worker-tools";
import { TooltipProvider } from "../ui/tooltip";
import { LadoWorkerToolsSection } from "./LadoWorkerToolsSection";

vi.mock("../../lib/lado-worker-tools", async (original) => ({
	...(await original<typeof import("../../lib/lado-worker-tools")>()),
	fetchLadoWorkerTools: vi.fn(),
}));

const defaults: workerTools.LadoWorkerToolsSettings = { trim: true, mcpServers: ["atuin", "claude-in-chrome", "cua-driver"] };
// What the daemon holds: a change it accepts is what the next read gets.
let held: workerTools.LadoWorkerToolsSettings = defaults;

// The desktop app's confirmation of widening the worker tools (lib/lado-worker-tools.ts).
const confirmWiden = () => vi.mocked(aoBridge.lado.presence.changeWorkerTools);
const put = () => vi.mocked(apiClient.PUT);
const trimSwitch = () => screen.findByRole("switch", { name: "Leave out unused MCP servers and tools" });
const nameField = () => screen.findByRole("textbox", { name: "Allowed MCP servers" });
const addButton = () => screen.getByRole("button", { name: "Add" });
const removeButton = (name: string) => screen.findByRole("button", { name: `Remove ${name}` });
const listed = () =>
	screen
		.queryAllByRole("button", { name: /^Remove / })
		.map((button) => button.getAttribute("aria-label")?.replace(/^Remove /, ""));

function renderSection() {
	const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
	const invalidate = vi.spyOn(client, "invalidateQueries");
	render(
		<QueryClientProvider client={client}>
			<TooltipProvider>
				<LadoWorkerToolsSection />
			</TooltipProvider>
		</QueryClientProvider>,
	);
	return { client, invalidate };
}

// LADO fork: Settings → General → LADO worker tools (issue #67).
describe("LadoWorkerToolsSection", () => {
	beforeEach(async () => {
		vi.resetAllMocks();
		await appI18n.changeLanguage("en");
		held = defaults;
		vi.mocked(workerTools.fetchLadoWorkerTools).mockImplementation(async () => held);
		vi.spyOn(aoBridge.lado.presence, "changeWorkerTools").mockResolvedValue({ status: "cancelled" });
		vi.spyOn(apiClient, "PUT").mockImplementation((async (_path: string, init: { body: workerTools.LadoWorkerToolsSettings }) => {
			held = init.body;
			return { data: init.body, error: undefined };
		}) as never);
	});

	afterEach(() => {
		cleanup();
	});

	it("draws the switch and the list from the daemon's setting and says when a change applies", async () => {
		renderSection();
		expect(await trimSwitch()).toBeChecked();
		await removeButton("cua-driver");
		expect(listed()).toEqual(["atuin", "claude-in-chrome", "cua-driver"]);
		expect(screen.getByText("LADO worker tools")).toBeInTheDocument();
		expect(screen.getByText(/applies to workers that start afterwards/)).toBeInTheDocument();
		expect(await nameField()).toBeEnabled();
	});

	it("removes a name with a plain call, without the desktop confirmation", async () => {
		const user = userEvent.setup();
		const { invalidate } = renderSection();
		await user.click(await removeButton("claude-in-chrome"));

		await waitFor(() =>
			expect(put()).toHaveBeenCalledWith("/api/v1/lado/worker-tools", {
				body: { trim: true, mcpServers: ["atuin", "cua-driver"] },
			}),
		);
		expect(confirmWiden()).not.toHaveBeenCalled();
		await waitFor(() => expect(listed()).toEqual(["atuin", "cua-driver"]));
		// The list caps Claude in Chrome for workers, so its state is read again.
		expect(invalidate).toHaveBeenCalledWith({ queryKey: ["lado", "claude-chrome"] });
	});

	it("adds a name through the desktop confirmation and empties the field", async () => {
		const user = userEvent.setup();
		confirmWiden().mockImplementation(async (settings) => {
			held = settings;
			return { status: "changed", settings };
		});
		const { invalidate } = renderSection();
		await user.type(await nameField(), "  rea  ");
		await user.click(addButton());

		await waitFor(() =>
			expect(confirmWiden()).toHaveBeenCalledWith({
				trim: true,
				mcpServers: ["atuin", "claude-in-chrome", "cua-driver", "rea"],
			}),
		);
		expect(put()).not.toHaveBeenCalled();
		await waitFor(() => expect(listed()).toEqual(["atuin", "claude-in-chrome", "cua-driver", "rea"]));
		expect(await nameField()).toHaveValue("");
		expect(invalidate).toHaveBeenCalledWith({ queryKey: ["lado", "claude-chrome"] });
	});

	it("keeps the list and the typed name after a cancelled confirmation", async () => {
		const user = userEvent.setup();
		const { invalidate } = renderSection();
		await user.type(await nameField(), "rea{Enter}");

		await waitFor(() => expect(confirmWiden()).toHaveBeenCalled());
		await waitFor(() => expect(screen.getByRole("textbox", { name: "Allowed MCP servers" })).toBeEnabled());
		expect(listed()).toEqual(["atuin", "claude-in-chrome", "cua-driver"]);
		expect(screen.getByRole("textbox", { name: "Allowed MCP servers" })).toHaveValue("rea");
		expect(screen.queryByRole("alert")).not.toBeInTheDocument();
		expect(put()).not.toHaveBeenCalled();
		expect(invalidate).not.toHaveBeenCalled();
	});

	it("refuses a malformed name before sending anything", async () => {
		const user = userEvent.setup();
		renderSection();
		await user.type(await nameField(), "my server");
		await user.click(addButton());

		expect((await screen.findByRole("alert")).textContent).toMatch(/starts with a letter or digit/);
		expect(screen.getByRole("textbox", { name: "Allowed MCP servers" })).toHaveAttribute("aria-invalid", "true");
		expect(confirmWiden()).not.toHaveBeenCalled();
		expect(put()).not.toHaveBeenCalled();

		// Typing again clears the message.
		await user.type(screen.getByRole("textbox", { name: "Allowed MCP servers" }), "x");
		expect(screen.queryByRole("alert")).not.toBeInTheDocument();
	});

	it("refuses AO's own server and a name already listed, ignoring case", async () => {
		const user = userEvent.setup();
		renderSection();
		await user.type(await nameField(), "ao{Enter}");
		expect((await screen.findByRole("alert")).textContent).toMatch(/ao is not allowed/);

		await user.clear(screen.getByRole("textbox", { name: "Allowed MCP servers" }));
		await user.type(screen.getByRole("textbox", { name: "Allowed MCP servers" }), "ATUIN{Enter}");
		expect((await screen.findByRole("alert")).textContent).toBe("This name is already in the list.");
		expect(confirmWiden()).not.toHaveBeenCalled();
		expect(put()).not.toHaveBeenCalled();
	});

	it("turns trimming off only through the desktop confirmation and keeps it on when cancelled", async () => {
		const user = userEvent.setup();
		renderSection();
		await user.click(await trimSwitch());

		await waitFor(() => expect(confirmWiden()).toHaveBeenCalledWith({ trim: false, mcpServers: defaults.mcpServers }));
		expect(put()).not.toHaveBeenCalled();
		await waitFor(() => expect(screen.getByRole("switch", { name: "Leave out unused MCP servers and tools" })).toBeEnabled());
		expect(screen.getByRole("switch", { name: "Leave out unused MCP servers and tools" })).toBeChecked();
	});

	it("locks the list while trimming is off and turns it back on with a plain call", async () => {
		const user = userEvent.setup();
		held = { trim: false, mcpServers: ["atuin"] };
		renderSection();
		expect(await trimSwitch()).not.toBeChecked();
		expect(await nameField()).toBeDisabled();
		expect(await removeButton("atuin")).toBeDisabled();

		await user.click(await trimSwitch());
		await waitFor(() =>
			expect(put()).toHaveBeenCalledWith("/api/v1/lado/worker-tools", { body: { trim: true, mcpServers: ["atuin"] } }),
		);
		expect(confirmWiden()).not.toHaveBeenCalled();
		await waitFor(() => expect(screen.getByRole("textbox", { name: "Allowed MCP servers" })).toBeEnabled());
	});

	it("shows a refusal under the list's row", async () => {
		const user = userEvent.setup();
		confirmWiden().mockResolvedValue({
			status: "error",
			code: "LADO_PRESENCE_REPLAYED",
			message: "This confirmation was already used.",
		});
		renderSection();
		await user.type(await nameField(), "rea{Enter}");

		const alert = await screen.findByRole("alert");
		expect(alert.textContent).not.toBe("");
		expect(listed()).toEqual(["atuin", "claude-in-chrome", "cua-driver"]);
	});

	it("says when no MCP server is allowed", async () => {
		held = { trim: true, mcpServers: [] };
		renderSection();
		expect(await screen.findByText("No MCP servers allowed. Workers get only the ao server.")).toBeInTheDocument();
		expect(listed()).toEqual([]);
	});

	it("shows nothing when the setting cannot be read", async () => {
		vi.mocked(workerTools.fetchLadoWorkerTools).mockRejectedValue(new Error("down"));
		renderSection();
		await waitFor(() => expect(workerTools.fetchLadoWorkerTools).toHaveBeenCalled());
		// The app reports a daemon that is down elsewhere; this adds no second alert.
		await new Promise((resolve) => setTimeout(resolve, 20));
		expect(screen.queryByText("LADO worker tools")).not.toBeInTheDocument();
		expect(screen.queryByRole("alert")).not.toBeInTheDocument();
	});
});
