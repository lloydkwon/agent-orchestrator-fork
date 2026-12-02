import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { WorkspaceSummary } from "../types/workspace";
import { NewTaskDialog } from "./NewTaskDialog";

const workspaces: WorkspaceSummary[] = [
	{ id: "proj-1", name: "storefront", kind: "cloud", cloudOrgId: "org-1", path: "", sessions: [] },
	{ id: "agent-1", name: "Fix the flaky test", kind: "cloud", cloudOrgId: "org-1", standaloneAgent: true, path: "", sessions: [] },
	{ id: "lado-1", name: "billing", kind: "single_repo", path: "/repos/billing", sessions: [] },
	{ id: "local-2", name: "docs-site", kind: "single_repo", path: "/repos/docs-site", sessions: [] },
];

vi.mock("../hooks/useWorkspaceQuery", () => ({
	useWorkspaceQuery: () => ({ data: workspaces }),
	useRemoteWorkspaces: () => ({ data: [] }),
}));
vi.mock("./TaskComposer", () => ({ TaskComposer: () => <div data-testid="composer" /> }));
vi.mock("../lib/api-client", () => ({ apiClient: { GET: async () => ({ data: undefined, error: undefined }) } }));

describe("NewTaskDialog", () => {
	// A Cloud standalone agent runs one session of its own: the Coder New Task
	// dialog offers Cloud projects, never an agent's project.
	it("offers Cloud projects but no Cloud standalone agent", async () => {
		const user = userEvent.setup();
		const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		render(
			<QueryClientProvider client={client}>
				<NewTaskDialog open projectId="proj-1" onCreated={() => undefined} onOpenChange={() => undefined} />
			</QueryClientProvider>,
		);
		await user.click(screen.getByRole("button", { name: "Project" }));
		expect(await screen.findByRole("menuitem", { name: /storefront/ })).toBeInTheDocument();
		expect(screen.queryByRole("menuitem", { name: /Fix the flaky test/ })).not.toBeInTheDocument();
		expect(screen.queryByRole("menuitem", { name: /billing/ })).not.toBeInTheDocument();
	});

	// LADO fork (#63): the dialog also serves the local project in LADO mode it
	// was opened for, and no other local project.
	it("offers and names the local project in LADO mode it serves", async () => {
		const user = userEvent.setup();
		const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		render(
			<QueryClientProvider client={client}>
				<NewTaskDialog open projectId="lado-1" ladoProjectId="lado-1" onCreated={() => undefined} onOpenChange={() => undefined} />
			</QueryClientProvider>,
		);
		const trigger = screen.getByRole("button", { name: "Project" });
		expect(trigger).toHaveTextContent("billing");
		await user.click(trigger);
		expect(await screen.findByRole("menuitem", { name: /billing/ })).toBeInTheDocument();
		expect(screen.getByRole("menuitem", { name: /storefront/ })).toBeInTheDocument();
		expect(screen.queryByRole("menuitem", { name: /docs-site/ })).not.toBeInTheDocument();
	});
});
