package controllers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoattention"
)

// LADO fork (agent-orchestrator-fork#46): a project's attention lists.

// ladoAttentionTime is the clock of the attention tests. The tasks' times lie
// before it and their leases far after, so each task has the same state at
// this time and when the test runs: the task list, which the lanes fixture
// records, reads the queue at the time of the request.
var ladoAttentionTime = time.Date(2026, 11, 30, 3, 0, 0, 0, time.UTC)

// ladoAttentionCase is a task in one state, with the item and the lane the
// daemon gives it; "" for none.
type ladoAttentionCase struct {
	name string
	task domain.LadoTask
	kind domain.LadoAttentionKind
	lane domain.LadoLane
	// since says the item tells since when it is in its state.
	since bool
	prs   []int
}

// attentionAt is ladoAttentionTime moved by d.
func attentionAt(d time.Duration) time.Time { return ladoAttentionTime.Add(d) }

// attentionTask is an open task of issue #n with no plan.
func attentionTask(n int) domain.LadoTask {
	return domain.LadoTask{
		ID: domain.LadoTaskID(fmt.Sprintf("lado-task-%d", n)), ProjectID: "demo", IssueRef: domain.IssueID(fmt.Sprintf("github:acme/demo#%d", n)),
		Issue: domain.LadoObservedIssue{
			Title: fmt.Sprintf("작업 %d", n), State: domain.IssueOpen, URL: fmt.Sprintf("https://github.com/acme/demo/issues/%d", n),
			ObservedAt: attentionAt(-48 * time.Hour),
		},
		CreatedAt: attentionAt(-48 * time.Hour),
	}
}

// withPlanWorker gives the task a plan worker request made 40 minutes ago,
// started when started is not zero.
func withPlanWorker(task domain.LadoTask, n int, started time.Time) domain.LadoTask {
	id := domain.LadoPlanRequestID(fmt.Sprintf("lado-plan-request-%d", n))
	task.Plan.Request = domain.LadoPlanRequest{
		ID: id, TaskID: task.ID, Kind: domain.LadoPlanRequestWorker, SessionID: domain.LadoPlanRequestPlaceholder(id),
		RequestedAt: attentionAt(-40 * time.Minute),
	}
	if !started.IsZero() {
		task.Plan.Request.SessionID, task.Plan.Request.WorkerStartedAt = domain.SessionID(fmt.Sprintf("demo-plan-%d", n)), started
	}
	return task
}

// withRevision gives the task revision 1 of its plan, made 20 minutes ago.
func withRevision(task domain.LadoTask, n int) domain.LadoTask {
	task.Plan.Latest = domain.LadoPlanRevision{
		ID: domain.LadoPlanRevisionID(fmt.Sprintf("lado-plan-%d", n)), TaskID: task.ID, RequestID: domain.LadoPlanRequestID(fmt.Sprintf("lado-plan-request-%d", n)),
		Number: 1, SHA256: strings.Repeat("a", 64), CreatedAt: attentionAt(-20 * time.Minute),
	}
	return task
}

// approvedTask is task n with its revision approved an hour and a half ago
// and queued.
func approvedTask(n int) domain.LadoTask {
	task := withRevision(attentionTask(n), n)
	approval := domain.LadoPlanApproval{
		ID: domain.LadoPlanApprovalID(fmt.Sprintf("lado-approval-%d", n)), RevisionID: task.Plan.Latest.ID, TaskID: task.ID,
		SHA256: task.Plan.Latest.SHA256, ApprovedAt: attentionAt(-90 * time.Minute),
	}
	snapshot := domain.LadoPolicySnapshotRef{ID: domain.LadoPolicySnapshotID(fmt.Sprintf("lado-snapshot-%d", n)), SHA256: strings.Repeat("c", 64)}
	task.Plan.Approval, task.Plan.Snapshot, task.Plan.PolicySHA256 = approval, snapshot, snapshot.SHA256
	task.Queue = domain.LadoQueueEntry{
		ID: domain.LadoQueueEntryID(fmt.Sprintf("lado-queue-%d", n)), TaskID: task.ID, ProjectID: task.ProjectID,
		PlanApprovalID: approval.ID, PolicySnapshotID: snapshot.ID, EnqueuedAt: approval.ApprovedAt,
	}
	return task
}

// runningTask is approvedTask n whose worker demo-n started an hour ago.
func runningTask(n int) domain.LadoTask {
	task := approvedTask(n)
	session := domain.SessionID(fmt.Sprintf("demo-%d", n))
	task.Queue.AttemptCount, task.Queue.DispatchedSessionID, task.Queue.ClaimedAt = 1, session, attentionAt(-61*time.Minute)
	task.Execution = domain.LadoExecution{
		SessionID: session, TaskID: task.ID, QueueEntryID: task.Queue.ID, PlanRevisionID: task.Plan.Latest.ID,
		PlanApprovalID: task.Plan.Approval.ID, PolicySnapshotID: task.Plan.Snapshot.ID, Attempt: 1,
		StartedAt: attentionAt(-time.Hour), DeadlineAt: attentionAt(7 * time.Hour), IntegrationGated: true,
	}
	return task
}

// prTask is runningTask n whose PR #(100+n) has a record at its head.
func prTask(n int, outcome domain.LadoVerifyOutcome, reason string) domain.LadoTask {
	task := runningTask(n)
	head := strings.Repeat("e", 40)
	task.Execution.PR = domain.LadoExecutionPR{
		URL: fmt.Sprintf("https://github.com/acme/demo/pull/%d", 100+n), Number: 100 + n, HeadSHA: head, TargetBranch: "main",
		Title: fmt.Sprintf("작업 %d", n),
	}
	task.Execution.Verification = domain.LadoExecutionVerification{HeadSHA: head, Outcome: outcome, Reason: reason}
	return task
}

// approvedPRTask is prTask n with its head approved and the merge in state.
func approvedPRTask(n int, state domain.LadoMergeState) domain.LadoTask {
	task := prTask(n, domain.LadoVerifyPass, "")
	task.Execution.Integration = domain.LadoExecutionIntegration{HeadApproved: true, StatusState: domain.LadoIntegrationStatusPosted, MergeState: state}
	return task
}

// ladoAttentionCases are a task in each state the lists and the lanes tell
// apart, each of its own issue.
func ladoAttentionCases() []ladoAttentionCase {
	edit := func(task domain.LadoTask, change func(*domain.LadoTask)) domain.LadoTask {
		change(&task)
		return task
	}
	return []ladoAttentionCase{
		{name: "draft without a plan request", task: attentionTask(1), lane: domain.LadoLanePlan},
		{name: "plan worker waits for a slot", task: edit(withPlanWorker(attentionTask(2), 2, time.Time{}), func(t *domain.LadoTask) {
			t.Plan.Request.WaitingReason = domain.LadoPlanWaitingCapacity
		}), kind: domain.LadoAttentionPlanWaiting, lane: domain.LadoLanePlanReview, since: true},
		{name: "plan worker writes", task: withPlanWorker(attentionTask(3), 3, attentionAt(-30*time.Minute)),
			kind: domain.LadoAttentionPlanWriting, lane: domain.LadoLanePlanReview, since: true},
		{name: "plan request failed", task: edit(withPlanWorker(attentionTask(4), 4, time.Time{}), func(t *domain.LadoTask) {
			t.Plan.Request.FailedAt, t.Plan.Request.FailureCode = attentionAt(-35*time.Minute), domain.LadoPlanWorkerSpawnFailed
		}), kind: domain.LadoAttentionPlanFailed, lane: domain.LadoLanePlan, since: true},
		{name: "plan waits for its approval", task: edit(withRevision(withPlanWorker(attentionTask(5), 5, attentionAt(-30*time.Minute)), 5), func(t *domain.LadoTask) {
			t.Plan.Request.CleanedAt = attentionAt(-19 * time.Minute)
		}), kind: domain.LadoAttentionPlanApproval, lane: domain.LadoLanePlanReview, since: true},
		{name: "issue edited after the plan", task: edit(approvedTask(6), func(t *domain.LadoTask) {
			t.Queue.ReviewRequiredReason = domain.LadoReviewIssueEdited
		}), kind: domain.LadoAttentionApproveAgain, lane: domain.LadoLanePlanReview},
		{name: "blocked by its rules", task: edit(approvedTask(7), func(t *domain.LadoTask) { t.Plan.Snapshot.Blocking = true }),
			kind: domain.LadoAttentionBlocked, lane: domain.LadoLanePlanReview, since: true},
		{name: "worker never started", task: edit(approvedTask(8), func(t *domain.LadoTask) { t.Queue.FailedAt = attentionAt(-10 * time.Minute) }),
			kind: domain.LadoAttentionFailed, lane: domain.LadoLanePlanReview, since: true},
		{name: "queued, waiting for a slot", task: edit(approvedTask(9), func(t *domain.LadoTask) { t.Queue.WaitingReason = domain.LadoWaitingSlotProject }),
			kind: domain.LadoAttentionQueued, lane: domain.LadoLaneQueued, since: true},
		{name: "dispatching", task: edit(approvedTask(10), func(t *domain.LadoTask) {
			t.Queue.LeaseToken, t.Queue.LeaseExpiresAt, t.Queue.ClaimedAt = "lease-10", time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC), attentionAt(-time.Minute)
		}), kind: domain.LadoAttentionDispatching, lane: domain.LadoLaneQueued, since: true},
		{name: "running", task: runningTask(11), kind: domain.LadoAttentionRunning, lane: domain.LadoLaneBoard, since: true},
		{name: "parts running", task: edit(approvedTask(12), func(t *domain.LadoTask) {
			t.Queue.PartsStartedAt = attentionAt(-50 * time.Minute)
			t.Parts = domain.LadoTaskPartsSummary{Total: 3, Merged: 1}
		}), kind: domain.LadoAttentionRunning, lane: domain.LadoLaneQueued, since: true},
		{name: "verifying", task: prTask(13, domain.LadoVerifyWait, domain.LadoCodeChecksPending),
			kind: domain.LadoAttentionValidating, lane: domain.LadoLaneBoard, since: true, prs: []int{113}},
		{name: "conflict left to the developer", task: edit(prTask(14, domain.LadoVerifyWait, domain.LadoCodeChecksPending), func(t *domain.LadoTask) {
			t.Execution.PR.Mergeability = domain.MergeConflicting
			t.Execution.Resolve.State = domain.LadoResolveNeedsHuman
		}), kind: domain.LadoAttentionConflict, lane: domain.LadoLaneBoard, since: true, prs: []int{114}},
		{name: "integration approval without a CI result", task: edit(prTask(15, domain.LadoVerifyConfirm, ""), func(t *domain.LadoTask) {
			t.Execution.Verification.CINotReported = true
		}), kind: domain.LadoAttentionIntegrationApproval, lane: domain.LadoLaneBoard, since: true, prs: []int{115}},
		{name: "approved only", task: approvedPRTask(16, domain.LadoMergeWaiting),
			kind: domain.LadoAttentionMerge, lane: domain.LadoLaneBoard, since: true, prs: []int{116}},
		{name: "LADO merges", task: approvedPRTask(17, domain.LadoMergeMerging),
			kind: domain.LadoAttentionIntegrating, lane: domain.LadoLaneBoard, since: true, prs: []int{117}},
		{name: "merged an hour ago", task: edit(approvedPRTask(18, domain.LadoMergeMerged), func(t *domain.LadoTask) {
			t.Execution.PR.Merged, t.Execution.Integration.MergedHeadApproved = true, true
			t.Execution.SettledAt = attentionAt(-time.Hour)
		}), kind: domain.LadoAttentionCompleted, lane: domain.LadoLaneBoard, since: true, prs: []int{118}},
		{name: "closed without a merge", task: edit(prTask(19, domain.LadoVerifyPass, ""), func(t *domain.LadoTask) {
			t.Execution.PR.Closed = true
		}), lane: domain.LadoLaneBoard},
		{name: "issue closed before any run", task: edit(attentionTask(20), func(t *domain.LadoTask) { t.Issue.State = domain.IssueDone }),
			lane: domain.LadoLanePlan},
		{name: "run timed out", task: edit(runningTask(21), func(t *domain.LadoTask) { t.Execution.TimedOutAt = attentionAt(-5 * time.Minute) }),
			kind: domain.LadoAttentionFailed, lane: domain.LadoLanePlanReview, since: true},
		{name: "a new plan is on its way after a revision", task: edit(withRevision(attentionTask(22), 22), func(t *domain.LadoTask) {
			*t = withPlanWorker(*t, 23, time.Time{})
		}), kind: domain.LadoAttentionPlanWaiting, lane: domain.LadoLanePlanReview, since: true},
	}
}

// fakeLadoTasks lists the tasks of ladoAttentionCases; the rest of the task
// service is not used.
type fakeLadoTasks struct {
	controllers.LadoTaskService
	tasks []domain.LadoTask
}

func (f fakeLadoTasks) List(_ context.Context, projectID domain.ProjectID, _ bool) ([]domain.LadoTask, error) {
	var out []domain.LadoTask
	for _, task := range f.tasks {
		if task.ProjectID == projectID {
			out = append(out, task)
		}
	}
	return out, nil
}

// fakeAttentionProjects knows demo, quiet (LADO mode off) and old
// (archived).
type fakeAttentionProjects struct{}

func (fakeAttentionProjects) GetProject(_ context.Context, id string) (domain.ProjectRecord, bool, error) {
	switch id {
	case "demo", "quiet":
		return domain.ProjectRecord{ID: id}, true, nil
	case "old":
		return domain.ProjectRecord{ID: id, ArchivedAt: attentionAt(-72 * time.Hour)}, true, nil
	}
	return domain.ProjectRecord{}, false, nil
}

// fakeAttentionStore holds the facts besides the tasks: worker demo-11 waits
// for the developer, a relay to it waits for the developer's Send and another
// expired, and each PR's run has its stage times.
type fakeAttentionStore struct {
	tasks []domain.LadoTask
}

func (fakeAttentionStore) LadoProjectSettings(_ context.Context, projectID domain.ProjectID) (domain.LadoProjectSettings, error) {
	return domain.LadoProjectSettings{ProjectID: projectID, LadoMode: projectID != "quiet"}, nil
}

func (fakeAttentionStore) ListLadoWorkersAwaitingInput(_ context.Context, projectID domain.ProjectID) ([]domain.LadoAwaitingWorker, error) {
	if projectID != "demo" {
		return nil, nil
	}
	return []domain.LadoAwaitingWorker{
		{TaskID: "lado-task-11", SessionID: "demo-11", Since: attentionAt(-12 * time.Minute)},
		// A worker of a task the list does not hold says nothing.
		{TaskID: "lado-task-99", SessionID: "demo-99", Since: attentionAt(-12 * time.Minute)},
	}, nil
}

func (fakeAttentionStore) LadoRelaysAwaiting(context.Context) ([]domain.LadoRelay, error) {
	relay := domain.LadoRelay{
		ID: "lado-relay-1", TaskID: "lado-task-11", ProjectID: "demo", WorkerSessionID: "demo-11",
		State: domain.LadoRelayAwaitingConfirmation, CreatedAt: attentionAt(-3 * time.Minute), ConfirmBy: attentionAt(time.Hour),
	}
	expired := relay
	expired.ID, expired.ConfirmBy = "lado-relay-2", attentionAt(-time.Minute)
	other := relay
	other.ID, other.ProjectID = "lado-relay-3", "quiet"
	return []domain.LadoRelay{relay, expired, other}, nil
}

func (f fakeAttentionStore) LadoTaskTimingFacts(_ context.Context, id domain.LadoTaskID) (domain.LadoTaskTimingFacts, bool, error) {
	for _, task := range f.tasks {
		if task.ID != id || task.Execution.SessionID == "" {
			continue
		}
		e := task.Execution
		return domain.LadoTaskTimingFacts{
			TaskID: id, ProjectID: task.ProjectID, CreatedAt: task.CreatedAt,
			Executions: []domain.LadoTimingExecution{{
				SessionID: e.SessionID, ApprovalID: e.PlanApprovalID, QueueEntryID: e.QueueEntryID, StartedAt: e.StartedAt,
				PRSeenAt: attentionAt(-45 * time.Minute), VerifiedAt: attentionAt(-30 * time.Minute),
			}},
			IntegrationApprovals: []domain.LadoTimingIntegrationApproval{{SessionID: e.SessionID, At: attentionAt(-20 * time.Minute)}},
		}, true, nil
	}
	return domain.LadoTaskTimingFacts{}, false, nil
}

func newLadoAttentionServer(t *testing.T, cases []ladoAttentionCase) *httptest.Server {
	t.Helper()
	tasks := make([]domain.LadoTask, 0, len(cases))
	for _, c := range cases {
		tasks = append(tasks, c.task)
	}
	attention := ladoattention.New(ladoattention.Deps{
		Projects: fakeAttentionProjects{}, Tasks: fakeLadoTasks{tasks: tasks}, Store: fakeAttentionStore{tasks: tasks},
		Clock: func() time.Time { return ladoAttentionTime }, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return newLadoTestServer(t, httpd.APIDeps{LadoAttention: attention, LadoTasks: fakeLadoTasks{tasks: tasks}})
}

// The route answers, for a task in each state, the item of its list with
// what the developer does, and the workers and relays that wait for the
// developer; the lane counts are the board's. An archived project says so
// with empty lists, a project with LADO mode off says so too, an unknown one
// is a 404 and the route answers 501 until the daemon wires it.
func TestLadoAPI_ProjectAttention(t *testing.T) {
	cases := ladoAttentionCases()
	srv := newLadoAttentionServer(t, cases)
	body, status, _ := doRequest(t, srv, "GET", "/api/v1/lado/projects/demo/attention", "")
	if status != http.StatusOK {
		t.Fatalf("GET = %d %s", status, body)
	}
	got := decodeLadoJSON[controllers.LadoAttentionResponse](t, body)
	if got.ProjectID != "demo" || !got.ComputedAt.Equal(ladoAttentionTime) || got.Archived || !got.LadoMode {
		t.Fatalf("head = %+v", got)
	}
	items := map[string]controllers.LadoAttentionItemResponse{}
	lists := map[string]string{}
	for list, entries := range map[string][]controllers.LadoAttentionItemResponse{"human": got.Human, "in_progress": got.InProgress, "recent": got.Recent} {
		for _, item := range entries {
			key := item.TaskID + "/" + item.Kind
			items[key], lists[key] = item, list
		}
	}
	lanes := map[domain.LadoLane]int{}
	for _, c := range cases {
		lanes[c.lane]++
		if c.kind == "" {
			for key := range items {
				if strings.HasPrefix(key, string(c.task.ID)+"/") && !strings.HasSuffix(key, "/worker_input") && !strings.HasSuffix(key, "/relay_confirmation") {
					t.Errorf("%s: listed as %s, want no item", c.name, key)
				}
			}
			continue
		}
		key := string(c.task.ID) + "/" + string(c.kind)
		item, ok := items[key]
		if !ok {
			t.Errorf("%s: no %s item", c.name, c.kind)
			continue
		}
		if lists[key] != string(c.kind.Group()) || item.Lane != string(c.lane) || item.Label != c.kind.Label() || item.State != string(c.task.StateAt(ladoAttentionTime)) {
			t.Errorf("%s: list %s lane %s label %q state %s", c.name, lists[key], item.Lane, item.Label, item.State)
		}
		if item.Issue.Number == 0 || item.Issue.Title == "" || item.Issue.Ref != string(c.task.IssueRef) {
			t.Errorf("%s: issue = %+v", c.name, item.Issue)
		}
		if human := c.kind.Group() == domain.LadoAttentionHuman; human != (item.Action != "" && item.ActionText != "") {
			t.Errorf("%s: action %q %q", c.name, item.Action, item.ActionText)
		}
		if c.since != (item.Since != nil) {
			t.Errorf("%s: since = %v, want one %v", c.name, item.Since, c.since)
		}
		var prs []int
		for _, pr := range item.PRs {
			prs = append(prs, pr.Number)
		}
		if !slices.Equal(prs, c.prs) {
			t.Errorf("%s: PRs = %v, want %v", c.name, prs, c.prs)
		}
	}
	if want := (controllers.LadoAttentionLanesResponse{
		Plan: lanes[domain.LadoLanePlan], PlanReview: lanes[domain.LadoLanePlanReview], Queued: lanes[domain.LadoLaneQueued], Board: lanes[domain.LadoLaneBoard],
	}); got.Lanes != want {
		t.Errorf("lanes = %+v, want %+v", got.Lanes, want)
	}
	// What the cases' rows do not carry: a worker's question and a relay.
	waiting := items["lado-task-11/worker_input"]
	if waiting.SessionID != "demo-11" || waiting.Action != "answer_worker" || waiting.Since == nil || lists["lado-task-11/worker_input"] != "human" {
		t.Errorf("worker input = %+v", waiting)
	}
	relay := items["lado-task-11/relay_confirmation"]
	if relay.RelayID != "lado-relay-1" || relay.Action != "confirm_relay" || relay.SessionID != "demo-11" {
		t.Errorf("relay = %+v", relay)
	}
	// The app's session card hides a relay past its deadline and opens the earliest one.
	if relay.ConfirmBy == nil || !relay.ConfirmBy.Equal(attentionAt(time.Hour)) {
		t.Errorf("relay confirmBy = %v, want %v", relay.ConfirmBy, attentionAt(time.Hour))
	}
	if waiting.ConfirmBy != nil {
		t.Errorf("worker input confirmBy = %v, want none", waiting.ConfirmBy)
	}
	if n := len(got.Human); n != 11 {
		t.Errorf("%d human items, want 11: %+v", n, got.Human)
	}
	noCI := items["lado-task-15/integration_approval"]
	if !noCI.NoCIResult || !strings.Contains(got.StatusLine, "이슈 #15 (PR #115) 작업 15 (CI 결과 없음)") {
		t.Errorf("integration without CI = %+v, status line %q", noCI, got.StatusLine)
	}
	parts := items["lado-task-12/running"]
	if parts.Parts == nil || parts.Parts.Total != 3 || parts.Parts.Merged != 1 {
		t.Errorf("parts = %+v", parts.Parts)
	}
	waitingPlan := items["lado-task-2/plan_waiting"]
	if waitingPlan.Reason != domain.LadoPlanWaitingCapacity || waitingPlan.ReasonText == "" {
		t.Errorf("waiting plan = %+v", waitingPlan)
	}
	if !strings.HasPrefix(got.StatusLine, "LADO 현황(") || !strings.Contains(got.StatusLine, "계획 승인 대기 1 — 이슈 #5 작업 5") {
		t.Errorf("status line = %q", got.StatusLine)
	}

	for _, tc := range []struct {
		project       string
		archived      bool
		ladoMode      bool
		statusContain string
	}{
		{"old", true, true, "보관된 프로젝트"},
		{"quiet", false, false, "LADO 모드 꺼짐"},
	} {
		body, status, _ := doRequest(t, srv, "GET", "/api/v1/lado/projects/"+tc.project+"/attention", "")
		if status != http.StatusOK {
			t.Fatalf("GET %s = %d %s", tc.project, status, body)
		}
		got := decodeLadoJSON[controllers.LadoAttentionResponse](t, body)
		if got.Archived != tc.archived || got.LadoMode != tc.ladoMode || !strings.Contains(got.StatusLine, tc.statusContain) {
			t.Errorf("%s = %+v", tc.project, got)
		}
		if !bytes.Contains(body, []byte(`"human":[]`)) || len(got.InProgress) != 0 {
			t.Errorf("%s: lists = %s", tc.project, body)
		}
	}
	body, status, _ = doRequest(t, srv, "GET", "/api/v1/lado/projects/nobody/attention", "")
	wantLadoErrorCode(t, body, status, http.StatusNotFound, "PROJECT_NOT_FOUND")
	unwired := newLadoTestServer(t, httpd.APIDeps{})
	if body, status, _ := doRequest(t, unwired, "GET", "/api/v1/lado/projects/demo/attention", ""); status != http.StatusNotImplemented {
		t.Fatalf("unwired GET = %d %s, want 501", status, body)
	}
}

// ladoLanesFixture is the file the desktop app's test reads
// (LadoLanes.fixture.test.ts): each case's task as the task list sends it,
// with the lane the daemon gives it.
const ladoLanesFixture = "../../../../frontend/src/renderer/components/lado/lado-lanes.fixture.json"

type ladoLanesFixtureCase struct {
	Name string          `json:"name"`
	Lane domain.LadoLane `json:"lane"`
	Task json.RawMessage `json:"task"`
}

// The app's lanes and the daemon's are one rule: this writes each case's
// task as GET /api/v1/lado/tasks sends it with the lane domain.LadoTaskLaneAt
// gives it, and the app's test checks ladoTaskLane against the same file. A
// change of either side's rules or of the task's JSON shows here; run with
// LADO_UPDATE_FIXTURES=1 to write the file again, then run the app's test.
func TestLadoLanesFixture(t *testing.T) {
	cases := ladoAttentionCases()
	srv := newLadoAttentionServer(t, cases)
	body, status, _ := doRequest(t, srv, "GET", "/api/v1/lado/tasks?projectId=demo", "")
	if status != http.StatusOK {
		t.Fatalf("GET tasks = %d %s", status, body)
	}
	var list struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	if err := json.Unmarshal(body, &list); err != nil || len(list.Tasks) != len(cases) {
		t.Fatalf("tasks = %d, %v; want %d", len(list.Tasks), err, len(cases))
	}
	fixture := struct {
		Comment string                 `json:"comment"`
		Cases   []ladoLanesFixtureCase `json:"cases"`
	}{Comment: "Written by backend TestLadoLanesFixture (agent-orchestrator-fork#46); do not edit. LADO_UPDATE_FIXTURES=1 go test ./internal/httpd/controllers -run TestLadoLanesFixture writes it again."}
	for i, c := range cases {
		// The task list reads the queue at the time of the request; the
		// cases keep their state from the test's clock to now.
		lane := domain.LadoTaskLaneAt(c.task, ladoAttentionTime)
		if now := domain.LadoTaskLaneAt(c.task, time.Now()); now != lane || lane != c.lane {
			t.Fatalf("%s: lane %q at the test's clock, %q now, want %q", c.name, lane, now, c.lane)
		}
		// The list's order is the cases' order; a task of another case
		// would put a lane on the wrong task.
		var listed struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(list.Tasks[i], &listed); err != nil || listed.ID != string(c.task.ID) {
			t.Fatalf("%s: task %d of the list is %q (%v), want %q", c.name, i, listed.ID, err, c.task.ID)
		}
		var indented bytes.Buffer
		if err := json.Indent(&indented, list.Tasks[i], "\t\t\t", "\t"); err != nil {
			t.Fatal(err)
		}
		fixture.Cases = append(fixture.Cases, ladoLanesFixtureCase{Name: c.name, Lane: lane, Task: indented.Bytes()})
	}
	want, err := json.MarshalIndent(fixture, "", "\t")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	if os.Getenv("LADO_UPDATE_FIXTURES") == "1" {
		if err := os.WriteFile(ladoLanesFixture, want, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(ladoLanesFixture)
	if err != nil {
		t.Fatalf("read the fixture: %v; run with LADO_UPDATE_FIXTURES=1", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is stale: run LADO_UPDATE_FIXTURES=1 go test ./internal/httpd/controllers -run TestLadoLanesFixture, then the app's LadoLanes.fixture test", ladoLanesFixture)
	}
}
