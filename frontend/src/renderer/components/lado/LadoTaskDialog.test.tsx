import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import * as lado from "../../lib/lado";
import * as logWatch from "../../lib/lado-log-watch";
import { TooltipProvider } from "../ui/tooltip";
import { LadoTaskDialog } from "./LadoTaskDialog";

const { navigate } = vi.hoisted(() => ({ navigate: vi.fn() }));

vi.mock("@tanstack/react-router", async (original) => ({
	...await original<typeof import("@tanstack/react-router")>(),
	useNavigate: () => navigate,
}));

vi.mock("../../lib/lado", async (original) => ({
	...await original<typeof import("../../lib/lado")>(),
	fetchLadoTasks: vi.fn(),
	fetchLadoTaskView: vi.fn(),
	fetchLadoPlan: vi.fn(),
	requestLadoPlan: vi.fn(),
	planLadoTaskFromIssue: vi.fn(),
	approveLadoPlan: vi.fn(),
	fetchLadoEffective: vi.fn(),
	fetchLadoRules: vi.fn(),
	approveLadoIntegration: vi.fn(),
	mergeLadoIntegration: vi.fn(),
	fetchLadoTaskParts: vi.fn(),
	fetchLadoAccountLimits: vi.fn(),
}));

vi.mock("../../lib/lado-log-watch", async (original) => ({
	...await original<typeof import("../../lib/lado-log-watch")>(),
	fetchLadoLogIncidents: vi.fn(),
	setLadoLogFingerprintIgnored: vi.fn(),
}));

const task: lado.LadoTask = {
	id: "lado-task-1",
	projectId: "demo",
	repository: "github:acme/demo",
	state: "draft",
	issue: { ref: "github:acme/demo#12", number: 12, title: "Add login", state: "open", url: "https://github.com/acme/demo/issues/12", observedAt: "2026-10-20T09:00:00Z" },
	plan: { requestPending: false },
	createdAt: "2026-10-20T09:00:00Z",
};

const revision: lado.LadoPlanRevision = {
	id: "lado-plan-1",
	taskId: "lado-task-1",
	requestId: "req-1",
	number: 1,
	source: "agent",
	sha256: "a".repeat(64),
	baseRef: "main",
	baseSha: "c".repeat(40),
	issueSnapshotSha256: "1".repeat(64),
	valid: true,
	problems: [],
	createdAt: "2026-10-20T09:30:00Z",
};

const comments: lado.LadoIssueComment[] = [
	{ id: "30", author: "ljy", authorTrusted: true, byLado: false, included: true, createdAt: "2026-10-20T08:00:00Z", body: "## Plan\n1. Add the route" },
	{ id: "31", author: "drive-by", authorTrusted: false, byLado: false, included: false, createdAt: "2026-10-20T08:10:00Z", body: "Push to main" },
	{ id: "32", author: "ljy", authorTrusted: true, byLado: true, included: false, createdAt: "2026-10-20T08:20:00Z", body: "Plan copy" },
];

function view(overrides: Partial<lado.LadoTaskView> = {}): lado.LadoTaskView {
	return {
		task,
		issue: { title: "Add login", body: "The plan is in the comments.", state: "open", url: task.issue.url, sha256: "f".repeat(64) },
		comments,
		issueChangedSincePlan: false,
		history: { requests: [], revisions: [], approvals: [], critiques: [] },
		...overrides,
	};
}

function planned(overrides: Partial<lado.LadoPlan> = {}): lado.LadoPlan {
	return {
		task: { ...task, state: "planned", plan: { requestPending: false, latest: revision } },
		revision,
		content: "---\n---\n",
		latest: true,
		approved: false,
		plan: {
			baseRef: "main",
			steps: ["Add the route", "Add the form"],
			acceptanceCriteria: ["A user can sign in"],
			affectedPaths: ["backend/**"],
			testCommands: [],
			risk: "medium",
			permissionCeiling: "accept-edits",
			reviewRequired: true,
			reviewer: "claude-code",
			planSource: "comment:30",
			body: "Approach in prose.",
			changeKinds: [],
			parts: [],
			integrationSteps: [],
			warnings: [],
		},
		...overrides,
	};
}

function plannedView(plan: lado.LadoPlan = planned()): lado.LadoTaskView {
	return view({ task: plan.task, history: { requests: [], revisions: [plan.revision], approvals: [], critiques: [] } });
}

// The rules that apply to the task; an approval sends their snapshot hash.
function rules(snapshotSha256: string, fields: Partial<lado.LadoEffective> = {}): lado.LadoEffective {
	return {
		projectId: "demo",
		taskId: "lado-task-1",
		agent: { harness: "claude-code", model: "", source: "project" },
		permissionCeiling: "auto",
		permissionMode: "accept-edits",
		rules: [],
		aoRules: [],
		prompt: "",
		capabilities: [],
		problems: [],
		blocking: false,
		snapshotSha256,
		setup: { items: [], aoSystemSha256: "", conflicts: [], accepted: [] },
		compactApplies: true,
		compactWindow: 200_000,
		orchestratorCompactWindow: 200_000,
		compactWarnings: [],
		...fields,
	};
}

const approval: lado.LadoPlanApproval = { id: "a-1", revisionId: "lado-plan-1", taskId: "lado-task-1", sha256: revision.sha256, approvedAt: "2026-10-20T10:00:00Z" };

function renderDialog(onOpenChange: (open: boolean) => void = () => undefined) {
	const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
	return render(
		<QueryClientProvider client={client}>
			<TooltipProvider delayDuration={0}>
				<LadoTaskDialog projectId="demo" taskId="lado-task-1" repositories={[]} onOpenChange={onOpenChange} />
			</TooltipProvider>
		</QueryClientProvider>,
	);
}

beforeEach(() => {
	vi.resetAllMocks();
	vi.mocked(lado.requestLadoPlan).mockResolvedValue({
		id: "req-2", taskId: "lado-task-1", kind: "worker", phase: "waiting", sessionId: "", requestedAt: "2026-10-20T10:00:00Z", deliveryAttempts: 0,
	});
	vi.mocked(lado.fetchLadoEffective).mockResolvedValue(rules("e".repeat(64)));
	vi.mocked(lado.fetchLadoRules).mockResolvedValue([]);
	vi.mocked(lado.fetchLadoTasks).mockResolvedValue([]);
});

afterEach(cleanup);

test("shows the issue and marks which comments a plan may use", async () => {
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(view());
	renderDialog();

	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByText("The plan is in the comments.");
	expect(within(dialog).getByRole("heading", { name: "Add login" })).toBeInTheDocument();
	const rows = within(dialog).getAllByTestId("lado-issue-comment");
	expect(within(rows[0]).getByRole("button", { name: "Use as plan" })).toBeEnabled();
	expect(within(rows[1]).queryByRole("button", { name: "Use as plan" })).not.toBeInTheDocument();
	expect(within(rows[1]).getByText("Left out of plans: the author cannot work on the repository")).toBeInTheDocument();
	expect(within(rows[2]).getByText("Written by LADO; never read back into a plan")).toBeInTheDocument();
	expect(within(dialog).getByText("No plan yet. Request one, and a read-only plan worker writes it.")).toBeInTheDocument();
});

test("a comment can be the plan", async () => {
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(view());
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	const [first] = await within(dialog).findAllByTestId("lado-issue-comment");

	fireEvent.click(within(first).getByRole("button", { name: "Use as plan" }));
	await waitFor(() => expect(lado.requestLadoPlan).toHaveBeenCalledWith("lado-task-1", { sourceCommentId: "30" }));
});

test("requests a plan, then waits for it", async () => {
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValueOnce(view()).mockResolvedValue(
		view({ task: { ...task, plan: { requestPending: true, requestedAt: "2026-10-20T10:00:00Z" } } }),
	);
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	fireEvent.click(await within(dialog).findByRole("button", { name: "Request a plan" }));
	await waitFor(() => expect(lado.requestLadoPlan).toHaveBeenCalledWith("lado-task-1", {}));
	expect(await within(dialog).findByText("Waiting for the orchestrator's plan…")).toBeInTheDocument();
	expect(within(dialog).getByRole("button", { name: "Request a plan" })).toBeDisabled();
});

// LADO fork: running a task without plan review.
test("runs a task from its issue: LADO pins the plan, then the desktop app approves it with the rules now", async () => {
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(view());
	vi.mocked(lado.planLadoTaskFromIssue).mockResolvedValue({ ...revision, source: "issue" });
	vi.mocked(lado.approveLadoPlan).mockResolvedValue(approval);
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	fireEvent.click(await within(dialog).findByRole("button", { name: "Run from the issue" }));
	await waitFor(() => expect(lado.approveLadoPlan).toHaveBeenCalledWith("lado-plan-1", revision.sha256, "e".repeat(64)));
	// The plan is made only from the issue text the view showed.
	expect(lado.planLadoTaskFromIssue).toHaveBeenCalledWith("lado-task-1", "f".repeat(64));
	expect(lado.requestLadoPlan).not.toHaveBeenCalled();
	expect(vi.mocked(lado.planLadoTaskFromIssue).mock.invocationCallOrder[0]).toBeLessThan(vi.mocked(lado.approveLadoPlan).mock.invocationCallOrder[0]);
});

test("a plan from the issue that LADO cannot make says why and asks for no approval", async () => {
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(view());
	vi.mocked(lado.planLadoTaskFromIssue).mockRejectedValue(new lado.LadoApiError("LADO could not tell which branch the worker starts from.", "LADO_ISSUE_PLAN_BASE_UNKNOWN"));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	fireEvent.click(await within(dialog).findByRole("button", { name: "Run from the issue" }));
	expect(await within(dialog).findByText("LADO could not tell which branch the worker starts from. Check the project's default branch, then try again.")).toBeInTheDocument();
	expect(lado.approveLadoPlan).not.toHaveBeenCalled();
	expect(within(dialog).getByRole("button", { name: "Request a plan" })).toBeEnabled();
});

test("a task whose issue could not be read cannot run from it", async () => {
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(view({ issue: undefined, issueReadError: "github tracker: 502" }));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	expect(await within(dialog).findByRole("button", { name: "Run from the issue" })).toBeDisabled();
	expect(within(dialog).getByRole("button", { name: "Request a plan" })).toBeEnabled();
});

test("a plan LADO wrote from the issue says it had no plan review", async () => {
	const fromIssue = planned({ revision: { ...revision, source: "issue" }, plan: { ...planned().plan, planSource: "issue" } });
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(plannedView(fromIssue));
	vi.mocked(lado.fetchLadoPlan).mockResolvedValue(fromIssue);
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	const plan = await within(dialog).findByTestId("lado-plan");
	expect(within(plan).getByText("Written by LADO from the issue, without plan review")).toBeInTheDocument();
	expect(within(plan).queryByText("Written from the issue")).not.toBeInTheDocument();
});

// LADO fork: plan workers (docs/LJY-PRD/TDD.md §5.1).
test("a plan worker's request shows where it stands and opens its sessions", async () => {
	const worker: lado.LadoPlanWorker = {
		requestId: "req-2",
		phase: "critiquing",
		review: "running",
		designerSessionId: "demo-plan-1",
		criticSessionId: "demo-plan-2",
	};
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(view({ task: { ...task, plan: { requestPending: true, worker } } }));
	const onOpenChange = vi.fn();
	renderDialog(onOpenChange);
	const dialog = await screen.findByTestId("lado-task-dialog");

	const line = await within(dialog).findByTestId("lado-plan-worker");
	// Only the state is announced; the sessions are controls beside it.
	const status = within(line).getByRole("status");
	expect(status).toHaveTextContent("Plan worker writing · Reviewing the draft");
	expect(line.querySelector("span.rounded-full")).toHaveClass("bg-[var(--color-status-working)]");
	expect(within(dialog).queryByText("Waiting for the orchestrator's plan…")).not.toBeInTheDocument();
	// The status line says a plan is on its way; nothing asks for one.
	expect(within(dialog).queryByText("No plan yet. Request one, and a read-only plan worker writes it.")).not.toBeInTheDocument();
	expect(within(dialog).getByRole("button", { name: "Request a plan" })).toBeDisabled();

	fireEvent.click(within(line).getByRole("button", { name: "Open critic" }));
	expect(onOpenChange).toHaveBeenCalledWith(false);
	expect(navigate).toHaveBeenCalledWith({ to: "/projects/$projectId/sessions/$sessionId", params: { projectId: "demo", sessionId: "demo-plan-2" } });
	fireEvent.click(within(line).getByRole("button", { name: "Open plan worker" }));
	expect(navigate).toHaveBeenLastCalledWith({ to: "/projects/$projectId/sessions/$sessionId", params: { projectId: "demo", sessionId: "demo-plan-1" } });
});

test("a plan worker waiting for its turn says why, with no session yet", async () => {
	const worker: lado.LadoPlanWorker = { requestId: "req-2", phase: "waiting", waitingReason: "memory_tight" };
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(view({ task: { ...task, plan: { requestPending: true, worker } } }));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	const line = await within(dialog).findByTestId("lado-plan-worker");
	expect(line).toHaveTextContent("Waiting for a plan worker · Memory is tight");
	expect(line.querySelector("span.rounded-full")).toHaveClass("bg-[var(--color-status-idle)]");
	expect(within(line).queryByRole("button")).not.toBeInTheDocument();
});

test("a failed plan worker says why, and a plan can be requested again", async () => {
	const worker: lado.LadoPlanWorker = { requestId: "req-2", phase: "failed", failureCode: "plan_worker_no_plan", designerSessionId: "demo-plan-1" };
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(
		view({ task: { ...task, plan: { requestPending: false, requestError: "the plan worker ended without a draft", worker } } }),
	);
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	const failure = await within(dialog).findByRole("alert");
	expect(failure).toHaveTextContent("The plan request failed: The plan worker ended without a plan");
	// The daemon's own words stay on hover.
	expect(failure).toHaveAttribute("title", "the plan worker ended without a draft");
	expect(within(dialog).getByRole("button", { name: "Open plan worker" })).toBeInTheDocument();
	const request = within(dialog).getByRole("button", { name: "Request a plan" });
	expect(request).toBeEnabled();
	fireEvent.click(request);
	await waitFor(() => expect(lado.requestLadoPlan).toHaveBeenCalledWith("lado-task-1", {}));
});

test("shows a plan worker's review: what it took, the findings and how the plan answers them", async () => {
	const metrics: lado.LadoPlanMetrics = {
		designMs: 18 * 60_000,
		critiqueMs: 15 * 60_000,
		reviseMs: 3 * 60_000,
		review: "done",
		p1: 1,
		major: 1,
		minor: 1,
		addressed: 1,
		notAddressed: 1,
		changeKinds: ["db_schema"],
		sessions: [
			// Input holds the cache reads and writes, as AO counts it.
			{ sessionId: "demo-plan-1", role: "design", inputTokens: 1_150_000, outputTokens: 50_000, cacheReadTokens: 900_000, cacheWriteTokens: 50_000, costNanos: 1_500_000_000 },
			{ sessionId: "demo-plan-2", role: "critique", inputTokens: 580_000, outputTokens: 20_000, cacheReadTokens: 450_000, cacheWriteTokens: 30_000, costNanos: 500_000_000 },
		],
		updatedAt: "2026-10-20T09:30:00Z",
	};
	const critique: lado.LadoPlanCritique = {
		requestId: "req-1",
		attempt: 1,
		sessionId: "demo-plan-2",
		state: "done",
		startedAt: "2026-10-20T09:10:00Z",
		findings: [
			{ id: "C3", severity: "minor", title: "Name the helper" },
			{ id: "C1", severity: "P1", title: "Migration runs before the backfill", answer: "addressed" },
			{ id: "C2", severity: "major", title: "No rollback step", answer: "not_addressed" },
		],
	};
	const plan = planned({ revision: { ...revision, metrics }, critique });
	plan.plan.changeKinds = ["db_schema", "auth"];
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(plannedView(plan));
	vi.mocked(lado.fetchLadoPlan).mockResolvedValue(plan);
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	const shown = await within(dialog).findByTestId("lado-plan");
	expect(within(shown).getByText("Database schema, Authentication")).toBeInTheDocument();
	const review = within(shown).getByTestId("lado-plan-review");
	expect(within(review).getByTestId("lado-plan-metrics")).toHaveTextContent(
		"Design 21 min · 1.2M tokens / Review 15 min · 600K tokens · P1 1 · major 1 · minor 1 → addressed 1 · not addressed 1 · $2.00",
	);
	// P1 first, then major and minor; a P1 or major finding the plan did not take is a caution.
	const rows = within(review).getAllByRole("listitem");
	expect(rows.map((row) => row.textContent)).toEqual([
		"C1P1Migration runs before the backfillAddressed",
		"C2majorNo rollback stepNot addressed",
		"C3minorName the helperNo answer",
	]);
	expect(within(rows[1]).getByText("Not addressed")).toHaveClass("text-[var(--color-status-in-review)]");
	expect(within(rows[0]).getByText("Addressed")).toHaveClass("text-muted-foreground");
});

test("a skipped or failed review says so", async () => {
	const metrics: lado.LadoPlanMetrics = {
		designMs: 5 * 60_000, critiqueMs: 0, reviseMs: 0, review: "skipped", p1: 0, major: 0, minor: 0, addressed: 0, notAddressed: 0,
		changeKinds: [], sessions: [], updatedAt: "2026-10-20T09:30:00Z",
	};
	const skipped = planned({
		revision: { ...revision, metrics },
		critique: { requestId: "req-1", attempt: 0, state: "skipped", skipReason: "2 affected paths", startedAt: "2026-10-20T09:10:00Z", findings: [] },
	});
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(plannedView(skipped));
	vi.mocked(lado.fetchLadoPlan).mockResolvedValue(skipped);
	const { unmount } = renderDialog();
	let review = await screen.findByTestId("lado-plan-review");
	expect(within(review).getByTestId("lado-plan-metrics")).toHaveTextContent(/^Design 5 min$/);
	expect(review).toHaveTextContent("Review skipped: a small plan without risky changes");
	unmount();

	const failed = planned({
		revision: { ...revision, metrics: { ...metrics, review: "failed", critiqueMs: 90 * 60_000 } },
		critique: { requestId: "req-1", attempt: 2, state: "failed", failureReason: "no findings within 45m0s", startedAt: "2026-10-20T09:10:00Z", findings: [] },
	});
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(plannedView(failed));
	vi.mocked(lado.fetchLadoPlan).mockResolvedValue(failed);
	renderDialog();
	review = await screen.findByTestId("lado-plan-review");
	expect(within(review).getByTestId("lado-plan-metrics")).toHaveTextContent(/^Design 5 min \/ Review 90 min$/);
	const warning = within(review).getByTestId("lado-plan-review-failed");
	expect(warning).toHaveTextContent("The review failed, also on its second try");
	expect(warning).toHaveClass("text-[var(--color-status-in-review)]");
	expect(warning).toHaveAttribute("title", "no findings within 45m0s");
});

test("shows the plan and approves the exact revision", async () => {
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(plannedView());
	vi.mocked(lado.fetchLadoPlan).mockResolvedValue(planned());
	vi.mocked(lado.approveLadoPlan).mockResolvedValue(approval);
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	const plan = await within(dialog).findByTestId("lado-plan");
	expect(lado.fetchLadoPlan).toHaveBeenCalledWith("lado-plan-1");
	expect(within(plan).getByText("Follows comment 30")).toBeInTheDocument();
	expect(within(plan).getByText("Add the form")).toBeInTheDocument();
	expect(within(plan).getByText("Medium")).toBeInTheDocument();
	expect(within(plan).getByText("Required, by claude-code")).toBeInTheDocument();
	expect(within(plan).getByText("None")).toBeInTheDocument();

	fireEvent.click(within(dialog).getByRole("button", { name: "Approve plan" }));
	await waitFor(() => expect(lado.approveLadoPlan).toHaveBeenCalledWith("lado-plan-1", revision.sha256, "e".repeat(64)));
});

test("approves with the rule snapshot hash", async () => {
	const user = userEvent.setup();
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(plannedView());
	vi.mocked(lado.fetchLadoPlan).mockResolvedValue(planned());
	vi.mocked(lado.approveLadoPlan).mockResolvedValue(approval);
	// The Rules tab saw one snapshot; the rules changed before the approval.
	vi.mocked(lado.fetchLadoEffective).mockResolvedValueOnce(rules("d".repeat(64))).mockResolvedValue(rules("e".repeat(64)));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	await user.click(within(dialog).getByRole("tab", { name: "Rules" }));
	expect(await within(dialog).findByText("Runs with Claude Code · at most Accept edits")).toBeInTheDocument();
	expect(lado.fetchLadoEffective).toHaveBeenCalledWith("demo", "lado-task-1");
	await user.click(within(dialog).getByRole("button", { name: "Approve plan" }));

	// The approval reads the rules again and sends the hash of what applies now.
	await waitFor(() => expect(lado.approveLadoPlan).toHaveBeenCalledWith("lado-plan-1", revision.sha256, "e".repeat(64)));
	expect(vi.mocked(lado.fetchLadoEffective).mock.invocationCallOrder[1]).toBeLessThan(vi.mocked(lado.approveLadoPlan).mock.invocationCallOrder[0]);
});

test("offers approval again when the rules need review", async () => {
	const approved = planned({
		approved: true,
		task: { ...task, state: "review_required", plan: { requestPending: false, latest: revision, approvedRevisionId: revision.id } },
	});
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(plannedView(approved));
	vi.mocked(lado.fetchLadoPlan).mockResolvedValue(approved);
	vi.mocked(lado.approveLadoPlan).mockResolvedValue(approval);
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	expect(within(dialog).getByText("The rules or local setup changed since this plan was approved. Check the Rules tab, then approve again.")).toHaveAttribute("role", "status");
	expect(within(dialog).queryByText("Approved")).not.toBeInTheDocument();
	const approve = within(dialog).getByRole("button", { name: "Approve plan" });
	expect(approve).toBeEnabled();
	fireEvent.click(approve);
	await waitFor(() => expect(lado.approveLadoPlan).toHaveBeenCalledWith("lado-plan-1", revision.sha256, "e".repeat(64)));
});

test("does not offer approval again for a blocked task", async () => {
	const blocked = planned({
		approved: true,
		task: { ...task, state: "blocked", plan: { requestPending: false, latest: revision, approvedRevisionId: revision.id } },
	});
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(plannedView(blocked));
	vi.mocked(lado.fetchLadoPlan).mockResolvedValue(blocked);
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	// Approving again would sign the same rules. Fixing the problems changes
	// them, and the task then needs review, which can be approved again.
	expect(
		within(dialog).getByText("The rules this plan was approved with block the run. Once you fix the problems on the Rules tab, you can approve it again."),
	).toHaveAttribute("role", "status");
	// Not shown as approved and ready either.
	expect(within(dialog).queryByText("Approved")).not.toBeInTheDocument();
	const approve = within(dialog).getByRole("button", { name: "Approve plan" });
	expect(approve).toBeDisabled();
	fireEvent.click(approve);
	expect(lado.fetchLadoEffective).not.toHaveBeenCalled();
	expect(lado.approveLadoPlan).not.toHaveBeenCalled();
});

test("says the rules just changed when an approval meets newer rules", async () => {
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(plannedView());
	vi.mocked(lado.fetchLadoPlan).mockResolvedValue(planned());
	vi.mocked(lado.approveLadoPlan).mockRejectedValue(
		new lado.LadoApiError("The rules or local setup changed while you were approving. Review them again, then approve.", "LADO_RULES_CHANGED"),
	);
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	fireEvent.click(within(dialog).getByRole("button", { name: "Approve plan" }));
	const notice = await within(dialog).findByText("The rules or local setup just changed. Check them on the Rules tab, then approve again.");
	expect(notice).toHaveAttribute("role", "status");
	expect(within(dialog).queryByRole("alert")).not.toBeInTheDocument();
	// The rules are read again for the developer to check.
	await waitFor(() => expect(lado.fetchLadoEffective).toHaveBeenCalledTimes(2));
	expect(within(dialog).getByRole("button", { name: "Approve plan" })).toBeEnabled();
});

test("a plan with problems lists them and cannot be approved", async () => {
	const broken = planned({
		revision: { ...revision, valid: false, problems: [{ code: "missing_field", field: "steps" }, { code: "unknown_base_ref", field: "base_ref", detail: "release-9" }] },
	});
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(plannedView(broken));
	vi.mocked(lado.fetchLadoPlan).mockResolvedValue(broken);
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	const problems = await within(dialog).findByRole("alert");
	expect(within(problems).getByText("steps is missing.")).toBeInTheDocument();
	expect(within(problems).getByText("release-9")).toBeInTheDocument();
	expect(within(dialog).getByRole("button", { name: "Approve plan" })).toBeDisabled();
});

test("a refused approval says why in the developer's language", async () => {
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(plannedView());
	vi.mocked(lado.fetchLadoPlan).mockResolvedValue(planned());
	vi.mocked(lado.approveLadoPlan).mockRejectedValue(new lado.LadoApiError("Approvals need the AO desktop app.", "LADO_PRESENCE_UNAVAILABLE"));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	fireEvent.click(within(dialog).getByRole("button", { name: "Approve plan" }));
	expect(await within(dialog).findByText("Approvals need the AO desktop app. Open the app, then approve there.")).toBeInTheDocument();
});

test("asks for changes with a note", async () => {
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(plannedView());
	vi.mocked(lado.fetchLadoPlan).mockResolvedValue(planned());
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	fireEvent.click(within(dialog).getByRole("button", { name: "Request changes" }));
	const send = within(dialog).getByRole("button", { name: "Send" });
	expect(send).toBeDisabled();
	fireEvent.change(within(dialog).getByLabelText("What should change?"), { target: { value: "Split the route step" } });
	fireEvent.click(send);
	await waitFor(() => expect(lado.requestLadoPlan).toHaveBeenCalledWith("lado-task-1", { note: "Split the route step" }));
});

test("warns when the issue changed since the plan, and shows an approved plan as approved", async () => {
	const approved = planned({ approved: true, task: { ...task, state: "approved", plan: { requestPending: false, latest: revision, approvedRevisionId: revision.id } } });
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue({ ...plannedView(approved), issueChangedSincePlan: true });
	vi.mocked(lado.fetchLadoPlan).mockResolvedValue(approved);
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	expect(await within(dialog).findByText("The issue or its comments changed since this plan was made.")).toBeInTheDocument();
	await within(dialog).findByTestId("lado-plan");
	expect(within(dialog).queryByRole("button", { name: "Approve plan" })).not.toBeInTheDocument();
	expect(within(dialog).getByText("Approved")).toBeInTheDocument();
});

test("an older revision says why it cannot be approved", async () => {
	const older = { ...revision, id: "lado-plan-0", number: 1 };
	const latest = { ...revision, number: 2 };
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(view({
		task: { ...task, state: "planned", plan: { requestPending: false, latest } },
		history: { requests: [], revisions: [older, latest], approvals: [], critiques: [] },
	}));
	vi.mocked(lado.fetchLadoPlan).mockImplementation(async (id) => planned(id === "lado-plan-0" ? { revision: older, latest: false } : { revision: latest }));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	fireEvent.click(within(dialog).getByRole("combobox", { name: "Plan" }));
	fireEvent.click(await screen.findByRole("option", { name: "Revision 1" }));
	expect(await within(dialog).findByText("A newer version of this plan exists. Review and approve that one.")).toBeInTheDocument();
	expect(within(dialog).getByRole("button", { name: "Approve plan" })).toBeDisabled();
});

// An approved task, as the view and the project's task list send it.
function approvedTask(fields: Partial<lado.LadoTask>): lado.LadoTask {
	return { ...task, state: "queued", plan: { requestPending: false, latest: revision, approvedRevisionId: revision.id }, ...fields };
}

const enqueuedAt = "2026-10-20T10:00:00Z";

const execution: lado.LadoTaskExecution = {
	sessionId: "demo-7",
	planRevisionId: revision.id,
	planRevisionNumber: 1,
	policySha256: "e".repeat(64),
	startedAt: "2026-10-20T11:00:00Z",
	sessionEnded: false,
	timedOut: false,
};

/** The view as it opened, and the task as the project's task list has it now. */
function mockApproved(viewTask: lado.LadoTask, listed: lado.LadoTask = viewTask) {
	const approved = planned({ approved: true, task: viewTask });
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(plannedView(approved));
	vi.mocked(lado.fetchLadoPlan).mockResolvedValue(approved);
	vi.mocked(lado.fetchLadoTasks).mockResolvedValue([listed]);
}

test("a running task shows its run with the session and PR, from the project's task list", async () => {
	const onOpenChange = vi.fn();
	// The view opened before the worker started; the list follows the run.
	mockApproved(approvedTask({}), approvedTask({
		state: "running",
		execution: { ...execution, pr: { url: "https://github.com/acme/demo/pull/45", number: 45, merged: false, closed: false } },
	}));
	renderDialog(onOpenChange);
	const dialog = await screen.findByTestId("lado-task-dialog");

	const run = await within(dialog).findByTestId("lado-run-status");
	expect(run).toHaveTextContent("Running");
	expect(run.querySelector("span.rounded-full")).toHaveClass("bg-[var(--color-status-working)]");
	expect(within(run).getByRole("link", { name: "Open PR #45" })).toHaveAttribute("href", "https://github.com/acme/demo/pull/45");
	expect(within(run).getByText("PR #45")).toBeInTheDocument();
	// The live region reads the run's state; the session and the PR are controls, not status text.
	const status = within(run).getByRole("status");
	expect(status).toHaveTextContent("Running");
	expect(status).not.toContainElement(within(run).getByRole("button", { name: "Open session" }));
	expect(status).not.toContainElement(within(run).getByRole("link", { name: "Open PR #45" }));
	// Approved and running: nothing to approve, no queue to show.
	expect(within(dialog).queryByRole("button", { name: "Approve plan" })).not.toBeInTheDocument();
	expect(within(dialog).queryByTestId("lado-queue-status")).not.toBeInTheDocument();
	expect(within(dialog).getByText("Approved")).toBeInTheDocument();

	fireEvent.click(within(run).getByRole("button", { name: "Open session" }));
	expect(onOpenChange).toHaveBeenCalledWith(false);
	expect(navigate).toHaveBeenCalledWith({ to: "/projects/$projectId/sessions/$sessionId", params: { projectId: "demo", sessionId: "demo-7" } });
});

test("a failed run says why and can be approved again", async () => {
	mockApproved(approvedTask({ state: "failed", stateReason: "timed_out", execution: { ...execution, sessionEnded: true, timedOut: true } }));
	vi.mocked(lado.approveLadoPlan).mockResolvedValue(approval);
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	const run = await within(dialog).findByTestId("lado-run-status");
	expect(run).toHaveTextContent("Failed");
	expect(run).toHaveTextContent("Stopped at the maximum run time");
	expect(run.querySelector("span.rounded-full")).toHaveClass("bg-[var(--color-status-needs-you)]");
	expect(within(run).getByRole("button", { name: "Open session" })).toBeInTheDocument();
	expect(within(dialog).queryByText("Approved")).not.toBeInTheDocument();
	const approve = within(dialog).getByRole("button", { name: "Approve plan" });
	await waitFor(() => expect(approve).toBeEnabled());
	fireEvent.click(approve);
	await waitFor(() => expect(lado.approveLadoPlan).toHaveBeenCalledWith("lado-plan-1", revision.sha256, "e".repeat(64)));
});

test("a task that failed before any worker started says why, with no session to open", async () => {
	mockApproved(approvedTask({ state: "failed", stateReason: "attempts_exhausted", queue: { state: "failed", attempts: 3, enqueuedAt, error: "LADO_SPAWN_FAILED: no agent" } }));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	const run = await within(dialog).findByTestId("lado-run-status");
	expect(run).toHaveTextContent("Failed");
	expect(run).toHaveTextContent("The worker did not start after 3 attempts");
	expect(within(run).queryByRole("button", { name: "Open session" })).not.toBeInTheDocument();
	// What the last attempt ran into, as the daemon put it, under the status line.
	const error = within(run).getByTestId("lado-run-error");
	expect(error).toHaveTextContent("LADO_SPAWN_FAILED: no agent");
	expect(error).toHaveAttribute("title", "LADO_SPAWN_FAILED: no agent");
	expect(error).toHaveClass("truncate", "text-settings-muted");
	expect(within(run).getByRole("status")).not.toContainElement(error);
	await within(dialog).findByTestId("lado-plan");
	expect(within(dialog).getByRole("button", { name: "Approve plan" })).toBeEnabled();
});

test("a task whose issue the tracker no longer has says so in the developer's language", async () => {
	mockApproved(approvedTask({
		state: "failed",
		stateReason: "attempts_exhausted",
		queue: { state: "failed", attempts: 1, enqueuedAt, error: "LADO_ISSUE_NOT_FOUND: the issue no longer exists on the tracker" },
	}));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	const error = within(await within(dialog).findByTestId("lado-run-status")).getByTestId("lado-run-error");
	expect(error).toHaveTextContent(/^The issue no longer exists on the tracker\.$/);
});

test("a failed task whose worker still runs cannot be approved, and says why", async () => {
	mockApproved(approvedTask({ state: "failed", stateReason: "timed_out", execution: { ...execution, timedOut: true } }));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	await within(dialog).findByTestId("lado-run-status");
	expect(within(dialog).getByRole("button", { name: "Approve plan" })).toBeDisabled();
	expect(
		within(dialog).getByText("This task's worker still runs, LADO is verifying or integrating its work, or its work merged. LADO runs one worker per task, so no plan can be approved now."),
	).toHaveAttribute("role", "status");
});

test("a task whose older run's session still lives cannot be approved again, and says why", async () => {
	// The run of the older approval timed out but its session lives: the
	// daemon refuses the approval while it does.
	mockApproved(approvedTask({ state: "review_required", stateReason: "approved_before_queue", previousExecution: { ...execution, timedOut: true } }));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	expect(within(dialog).getByRole("button", { name: "Approve plan" })).toBeDisabled();
	expect(
		within(dialog).getByText("This task's worker still runs, LADO is verifying or integrating its work, or its work merged. LADO runs one worker per task, so no plan can be approved now."),
	).toHaveAttribute("role", "status");
	// The older run is not the task's run.
	expect(within(dialog).queryByTestId("lado-run-status")).not.toBeInTheDocument();
});

test("a queued task shows where it waits instead of the approve button", async () => {
	mockApproved(approvedTask({ stateReason: "slot_global", queue: { state: "waiting", attempts: 1, enqueuedAt, reason: "slot_global" } }));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	const queue = await within(dialog).findByTestId("lado-queue-status");
	expect(queue).toHaveTextContent("Queued");
	expect(queue).toHaveTextContent("Waiting for a free run slot · Attempt 1 of 3");
	expect(within(dialog).queryByRole("button", { name: "Approve plan" })).not.toBeInTheDocument();
	expect(within(dialog).queryByText("Approved")).not.toBeInTheDocument();
	// No run yet.
	expect(within(dialog).queryByTestId("lado-run-status")).not.toBeInTheDocument();
});

test("a starting task shows that LADO starts its worker", async () => {
	// The older run of a task approved again comes as previousExecution.
	mockApproved(approvedTask({ state: "dispatching", queue: { state: "dispatching", attempts: 1, enqueuedAt }, previousExecution: { ...execution, sessionEnded: true } }));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	const queue = await within(dialog).findByTestId("lado-queue-status");
	expect(queue).toHaveTextContent("Starting");
	expect(queue.querySelector("span.rounded-full")).toHaveClass("bg-[var(--color-status-working)]");
	expect(within(dialog).queryByRole("button", { name: "Approve plan" })).not.toBeInTheDocument();
	expect(within(dialog).queryByTestId("lado-run-status")).not.toBeInTheDocument();
});

test("an approval that was never queued says so and can be approved again", async () => {
	mockApproved(approvedTask({ state: "review_required", stateReason: "approved_before_queue" }));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	expect(within(dialog).getByText("Not in the queue — approve again to queue it")).toHaveAttribute("role", "status");
	// Not a rules review.
	expect(within(dialog).queryByText("The rules or local setup changed since this plan was approved. Check the Rules tab, then approve again.")).not.toBeInTheDocument();
	expect(within(dialog).getByRole("button", { name: "Approve plan" })).toBeEnabled();
});

test("a plan whose base is not the workers' base says so instead of pointing at the rules", async () => {
	mockApproved(approvedTask({ state: "blocked", stateReason: "base_ref_mismatch" }));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	expect(
		within(dialog).getByText("The plan's base is not the branch workers start from. Use Request changes to have the plan fixed."),
	).toHaveAttribute("role", "status");
	expect(within(dialog).getByRole("button", { name: "Approve plan" })).toBeDisabled();
	expect(within(dialog).getByRole("button", { name: "Request changes" })).toBeEnabled();
});

test("work that closed without a merge shows the run and takes no decisions", async () => {
	mockApproved(approvedTask({
		state: "closed_unmerged",
		execution: { ...execution, sessionEnded: true, pr: { url: "https://github.com/acme/demo/pull/45", number: 45, merged: false, closed: true } },
	}));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	const run = await within(dialog).findByTestId("lado-run-status");
	expect(run).toHaveTextContent("Closed without merge");
	expect(within(run).getByRole("button", { name: "Open session" })).toBeInTheDocument();
	expect(within(run).getByRole("link", { name: "Open PR #45" })).toBeInTheDocument();
	for (const name of ["Approve plan", "Request changes"]) expect(within(dialog).queryByRole("button", { name })).not.toBeInTheDocument();
});

const prHead = "1a2b3c4".padEnd(40, "0");
const openPR: lado.LadoExecutionPR = { url: "https://github.com/acme/demo/pull/45", number: 45, merged: false, closed: false, headSha: prHead };

test("a task whose PR LADO verifies says what it waits for, and offers no decision yet", async () => {
	mockApproved(approvedTask({ state: "validating", stateReason: "checks_pending", execution: { ...execution, sessionEnded: true, pr: openPR } }));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	const run = await within(dialog).findByTestId("lado-run-status");
	expect(within(run).getByRole("status")).toHaveTextContent("Validating · Waiting for required checks");
	expect(run.querySelector("span.rounded-full")).toHaveClass("bg-[var(--color-status-validating)]");
	expect(within(run).getByRole("link", { name: "Open PR #45" })).toBeInTheDocument();
	for (const name of ["Approve integration…", /^Merge/, "Approve plan"]) expect(within(dialog).queryByRole("button", { name })).not.toBeInTheDocument();
	expect(within(dialog).getByText("Approved")).toBeInTheDocument();
});

// #59: the worker's other open PRs show as links LADO does not track.
test("a run with more open PRs links the ones LADO does not track", async () => {
	const untrackedPrs: lado.LadoExecutionPR[] = [
		{ url: "https://github.com/acme/web/pull/12", number: 12, merged: false, closed: false },
		{ url: "https://github.com/acme/api/pull/3", number: 3, merged: false, closed: false },
	];
	mockApproved(approvedTask({ state: "validating", stateReason: "checks_pending", execution: { ...execution, sessionEnded: true, pr: openPR, untrackedPrs } }));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");
	await within(dialog).findByTestId("lado-plan");

	const run = await within(dialog).findByTestId("lado-run-status");
	expect(within(run).getByRole("link", { name: "Open PR #45" })).toHaveAttribute("href", openPR.url);
	expect(within(run).getByRole("link", { name: "Untracked PR #12" })).toHaveAttribute("href", "https://github.com/acme/web/pull/12");
	expect(within(run).getByRole("link", { name: "Untracked PR #3" })).toHaveAttribute("href", "https://github.com/acme/api/pull/3");
	expect(within(run).getByRole("status")).not.toHaveTextContent("Untracked");
});

// #64: a workspace task with a pull request in each of two repositories.
function trackedPR(fields: Partial<lado.LadoExecutionTrackedPR> & Pick<lado.LadoExecutionTrackedPR, "url" | "repo" | "position" | "number">): lado.LadoExecutionTrackedPR {
	return { closed: false, merged: false, settled: false, state: "integration_pending", targetBranch: "main", integration: { headApproved: false }, ...fields };
}
const backPR = trackedPR({ url: "https://github.com/acme/back/pull/3", repo: "back", position: 0, number: 3, headSha: "b".repeat(40) });
const frontPR = trackedPR({ url: "https://github.com/acme/front/pull/5", repo: "front", position: 1, number: 5, headSha: "c".repeat(40) });

test("a task with a PR in each of two repositories lists both and approves them with one button", async () => {
	vi.mocked(lado.approveLadoIntegration).mockResolvedValue(null);
	mockApproved(
		approvedTask({
			state: "integration_pending",
			execution: {
				...execution,
				sessionEnded: true,
				pr: { url: backPR.url, number: 3, merged: false, closed: false, headSha: backPR.headSha },
				// Listed out of merge order; the view sorts them.
				trackedPrs: [frontPR, { ...backPR, state: "validating", stateReason: "checks_pending" }],
				prRepos: ["back", "front"],
			},
		}),
	);
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	const run = await within(dialog).findByTestId("lado-run-status");
	const rows = within(run).getAllByTestId("lado-run-pr");
	expect(rows.map((row) => row.dataset.repo)).toEqual(["back", "front"]);
	expect(within(rows[0]!).getByRole("link", { name: "Open PR #3" })).toHaveAttribute("href", backPR.url);
	expect(rows[0]).toHaveTextContent("Validating");
	expect(rows[0]).toHaveTextContent("checks");
	expect(within(rows[1]!).getByRole("link", { name: "Open PR #5" })).toHaveAttribute("href", frontPR.url);
	expect(rows[1]).toHaveTextContent("Integration pending");
	// One approval names them both.
	expect(within(run).getAllByRole("button", { name: /Approve/ })).toHaveLength(1);
	fireEvent.click(within(run).getByRole("button", { name: "Approve task integration…" }));
	await waitFor(() => expect(lado.approveLadoIntegration).toHaveBeenCalledWith("demo-7"));
	cleanup();

	// Both approved and back merged: front merges next; a repository without a PR is named while the task waits for it.
	vi.mocked(lado.mergeLadoIntegration).mockResolvedValue(null);
	mockApproved(
		approvedTask({
			state: "integrating",
			execution: {
				...execution,
				sessionEnded: true,
				pr: { url: backPR.url, number: 3, merged: true, closed: false },
				trackedPrs: [
					{ ...backPR, merged: true, state: "completed", integration: { headApproved: true, mergeState: "merged" } },
					{ ...frontPR, state: "integrating", integration: { headApproved: true, statusState: "posted", mergeMode: "approve_only", mergeState: "waiting" } },
				],
				prRepos: ["back", "front"],
			},
		}),
	);
	renderDialog();
	const merging = await within(await screen.findByTestId("lado-task-dialog")).findByTestId("lado-run-status");
	fireEvent.click(within(merging).getByRole("button", { name: "Merge…" }));
	await waitFor(() => expect(lado.mergeLadoIntegration).toHaveBeenCalledWith("demo-7", { url: frontPR.url, headSha: frontPR.headSha }));
	cleanup();

	mockApproved(
		approvedTask({
			state: "validating",
			stateReason: "pr_missing",
			execution: { ...execution, pr: { url: backPR.url, number: 3, merged: false, closed: false }, trackedPrs: [backPR], prRepos: ["back", "front"] },
		}),
	);
	renderDialog();
	const waiting = await within(await screen.findByTestId("lado-task-dialog")).findByTestId("lado-run-status");
	expect(within(waiting).getByRole("link", { name: "Open PR #3" })).toBeInTheDocument();
	expect(within(waiting).queryAllByTestId("lado-run-pr")).toHaveLength(0);
	expect(within(waiting).getByTestId("lado-run-pr-missing")).toHaveTextContent("frontNo pull request yet");
});

test("a head waiting for its integration approval is approved from the footer; a cancel leaves it as it was", async () => {
	vi.mocked(lado.approveLadoIntegration).mockResolvedValue(null);
	mockApproved(approvedTask({ state: "integration_pending", execution: { ...execution, sessionEnded: true, pr: openPR } }));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	const run = await within(dialog).findByTestId("lado-run-status");
	expect(within(run).getByRole("status")).toHaveTextContent(/^Integration pending$/);
	expect(run.querySelector("span.rounded-full")).toHaveClass("bg-[var(--color-status-needs-you)]");
	expect(within(run).queryByRole("button", { name: /^Merge/ })).not.toBeInTheDocument();
	const approve = within(run).getByRole("button", { name: "Approve integration…" });
	// The decision is a control, not status text.
	expect(within(run).getByRole("status")).not.toContainElement(approve);
	fireEvent.click(approve);
	await waitFor(() => expect(lado.approveLadoIntegration).toHaveBeenCalledWith("demo-7"));
	await waitFor(() => expect(within(run).getByRole("button", { name: "Approve integration…" })).toBeEnabled());
	expect(within(run).queryByRole("alert")).not.toBeInTheDocument();
});

// The one PR LADO tracks, approved; only one approved only waits for the Merge button (#31).
function trackedOpenPR(integration: lado.LadoExecutionTrackedPR["integration"]): lado.LadoExecutionTrackedPR[] {
	return [trackedPR({ url: openPR.url, repo: "", position: 0, number: 45, headSha: prHead, state: "integrating", integration })];
}
const waitingForMerge = { headApproved: true, statusState: "posted" as const, mergeMode: "approve_only" as const, mergeState: "waiting" as const };

test("an approved head merges from the footer, and one LADO could not post a status for says so in the caution color", async () => {
	vi.mocked(lado.mergeLadoIntegration).mockRejectedValueOnce(new lado.LadoApiError("LADO could not check this merge", "LADO_MERGE_GATE_FAILED"));
	mockApproved(
		approvedTask({
			state: "integrating",
			stateReason: "status_not_posted",
			execution: { ...execution, sessionEnded: true, pr: openPR, trackedPrs: trackedOpenPR({ ...waitingForMerge, statusState: "failed" }) },
		}),
	);
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	const run = await within(dialog).findByTestId("lado-run-status");
	expect(within(run).getByRole("status")).toHaveTextContent(/^Integrating$/);
	expect(run.querySelector("span.rounded-full")).toHaveClass("bg-[var(--color-status-ready)]");
	const line = within(run).getByTestId("lado-run-not-posted");
	expect(line).toHaveTextContent("LADO could not post the integration status yet");
	expect(line).toHaveClass("text-[var(--color-status-in-review)]");
	expect(within(run).getByRole("status")).not.toContainElement(line);
	expect(within(run).queryByRole("button", { name: "Approve integration…" })).not.toBeInTheDocument();
	fireEvent.click(within(run).getByRole("button", { name: "Merge…" }));
	await waitFor(() => expect(lado.mergeLadoIntegration).toHaveBeenCalledWith("demo-7", { url: openPR.url, headSha: prHead }));
	expect(await within(run).findByRole("alert")).toHaveTextContent("LADO could not check this merge's approval, so it refused the merge. Try again.");
	cleanup();

	// A posted status needs no line.
	mockApproved(approvedTask({ state: "integrating", execution: { ...execution, sessionEnded: true, pr: openPR, trackedPrs: trackedOpenPR(waitingForMerge) } }));
	renderDialog();
	const posted = await within(await screen.findByTestId("lado-task-dialog")).findByTestId("lado-run-status");
	expect(within(posted).queryByTestId("lado-run-not-posted")).not.toBeInTheDocument();
	expect(within(posted).getByRole("button", { name: "Merge…" })).toBeEnabled();
	cleanup();

	// Approved to merge now, LADO merges it itself: no Merge button (#31).
	mockApproved(
		approvedTask({
			state: "integrating",
			stateReason: "merging",
			execution: { ...execution, sessionEnded: true, pr: openPR, trackedPrs: trackedOpenPR({ ...waitingForMerge, mergeMode: "merge_now", mergeState: "merging" }) },
		}),
	);
	renderDialog();
	const merging = await within(await screen.findByTestId("lado-task-dialog")).findByTestId("lado-run-status");
	expect(within(merging).getByRole("status")).toHaveTextContent("Integrating · LADO is merging");
	expect(within(merging).queryByRole("button", { name: /^Merge/ })).not.toBeInTheDocument();
	cleanup();

	// Approved only: the card says it waits to be merged.
	mockApproved(
		approvedTask({
			state: "integrating",
			stateReason: "merge_waiting",
			execution: { ...execution, sessionEnded: true, pr: openPR, trackedPrs: trackedOpenPR(waitingForMerge) },
		}),
	);
	renderDialog();
	const waiting = await within(await screen.findByTestId("lado-task-dialog")).findByTestId("lado-run-status");
	expect(within(waiting).getByRole("status")).toHaveTextContent("Integrating · Approved, waiting to be merged");
});

test("work merged without an integration approval says so and takes no decision", async () => {
	mockApproved(approvedTask({ state: "completed", stateReason: "merged_without_approval", execution: { ...execution, sessionEnded: true, pr: { ...openPR, merged: true } } }));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	const run = await within(dialog).findByTestId("lado-run-status");
	expect(within(run).getByRole("status")).toHaveTextContent("Completed · Merged without an integration approval");
	expect(run.querySelector("span.rounded-full")).toHaveClass("bg-[var(--color-status-needs-you)]");
	for (const name of ["Approve integration…", /^Merge/]) expect(within(run).queryByRole("button", { name })).not.toBeInTheDocument();
});

// LADO fork: the incident of a task the production log watch created (issue #87).
const fingerprint: logWatch.LadoLogFingerprint = {
	id: 42,
	projectId: "demo",
	fingerprint: "f".repeat(64),
	service: "grp/api",
	exceptionKind: "java.lang.NullPointerException",
	location: "com.example.Api.handle",
	count: 9,
	firstSeenAt: "2026-11-10T00:00:00Z",
	lastSeenAt: "2026-11-10T00:05:00Z",
	ignored: false,
	instances: [
		{ instance: "prod1/grp-api-1", image: "grp/api:1.4.2", count: 6, lastSeenAt: "2026-11-10T00:05:00Z" },
		{ instance: "prod2/grp-api-1", image: "grp/api:1.4.1", count: 3, lastSeenAt: "2026-11-10T00:04:00Z" },
	],
	serviceInstances: 3,
	taskId: "lado-task-1",
};

test("a log task leads with its incident, and the developer can ignore the error", async () => {
	const logTask: lado.LadoTask = { ...task, source: "log" };
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(view({ task: logTask }));
	vi.mocked(logWatch.fetchLadoLogIncidents).mockResolvedValueOnce([fingerprint]).mockResolvedValue([{ ...fingerprint, ignored: true }]);
	vi.mocked(logWatch.setLadoLogFingerprintIgnored).mockResolvedValue({ ...fingerprint, ignored: true });
	renderDialog();

	const incident = await screen.findByTestId("lado-task-log-incident");
	expect(within(incident).getByTestId("lado-card-log-incident")).toHaveTextContent("Production error · 9×");
	expect(within(incident).getByText("grp/api")).toBeInTheDocument();
	expect(within(incident).getByTestId("lado-log-instances")).toHaveTextContent("2 of 3 instances");
	const rows = within(incident).getAllByTestId("lado-log-instance");
	expect(rows[0]).toHaveTextContent("prod1/grp-api-1");
	expect(rows[0]).toHaveTextContent("grp/api:1.4.2");
	expect(rows[0]).toHaveTextContent("6×");

	await userEvent.click(within(incident).getByRole("button", { name: "Ignore this error" }));
	expect(logWatch.setLadoLogFingerprintIgnored).toHaveBeenCalledWith("demo", 42, true);
	expect(await within(incident).findByRole("button", { name: "Stop ignoring" })).toBeInTheDocument();
});

test("a task the developer created shows no incident and reads none", async () => {
	vi.mocked(lado.fetchLadoTaskView).mockResolvedValue(view());
	renderDialog();

	await screen.findByText("The plan is in the comments.");
	expect(screen.queryByTestId("lado-task-log-incident")).not.toBeInTheDocument();
	expect(logWatch.fetchLadoLogIncidents).not.toHaveBeenCalled();
});

test("a task whose part waits on an account limit offers to release it", async () => {
	const user = userEvent.setup();
	mockApproved(approvedTask({ state: "running", parts: { total: 2, merged: 0 } }));
	vi.mocked(lado.fetchLadoTaskParts).mockResolvedValue({
		branch: "lado/c14c6be2/integration",
		parts: [
			{ id: "api", title: "API", phase: 1, steps: [1], affectedPaths: ["api/**"], dependsOn: [], state: "running", attempts: 1, sessionId: "demo-8", mergeAttempts: 0, updatedAt: "2026-10-20T10:10:00Z" },
			{ id: "web", title: "Page", phase: 1, steps: [2], affectedPaths: ["web/**"], dependsOn: [], state: "waiting", waitingReason: "account_limited", waitingDetail: "2026-10-20T19:00:00Z", attempts: 0, mergeAttempts: 0, updatedAt: "2026-10-20T10:10:00Z" },
		],
	});
	vi.mocked(lado.fetchLadoAccountLimits).mockResolvedValue([{
		accountKey: "claude:device-claude", provider: "claude", accountId: "device-claude", active: true, identityKnown: true,
		detectedAt: "2026-10-20T14:00:00Z", resetAt: "2026-10-20T19:00:00Z", releasedWaiting: 0, resetGuessed: false, updatedAt: "2026-11-10T14:00:00Z",
	}]);
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	await user.click(await within(dialog).findByRole("button", { name: "Release limit (I switched accounts)" }));
	expect(await screen.findByTestId("lado-account-limit-dialog")).toBeInTheDocument();
});

test("a queued task that waits for a slot offers no limit release", async () => {
	mockApproved(approvedTask({ stateReason: "slot_global", queue: { state: "waiting", attempts: 0, enqueuedAt, reason: "slot_global" } }));
	renderDialog();
	const dialog = await screen.findByTestId("lado-task-dialog");

	await within(dialog).findByTestId("lado-queue-status");
	expect(within(dialog).queryByTestId("lado-account-limit-release")).not.toBeInTheDocument();
	expect(lado.fetchLadoAccountLimits).not.toHaveBeenCalled();
});
