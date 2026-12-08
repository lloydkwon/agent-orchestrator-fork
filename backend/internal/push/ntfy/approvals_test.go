package ntfy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// phoneClick is the example page a tap on an approval wait opens.
const phoneClick = "https://phone.example/approvals"

var approvalsT0 = time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC)

// fakeApprovals reads tasks the way the store does: a project is listed by
// its tasks' latest plan revisions and by their runs.
type fakeApprovals struct {
	mu        sync.Mutex
	tasks     map[domain.ProjectID][]domain.LadoTask
	failTasks bool
}

func newFakeApprovals() *fakeApprovals {
	return &fakeApprovals{tasks: map[domain.ProjectID][]domain.LadoTask{}}
}

// set replaces what the store holds for a project.
func (a *fakeApprovals) set(project domain.ProjectID, tasks ...domain.LadoTask) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tasks[project] = tasks
}

func (a *fakeApprovals) setFailing(fail bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.failTasks = fail
}

func (a *fakeApprovals) ListLadoPlanRevisionNoticeFacts(_ context.Context, since time.Time) ([]domain.LadoPlanRevisionNoticeFact, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []domain.LadoPlanRevisionNoticeFact
	for project, tasks := range a.tasks {
		for _, task := range tasks {
			if rev := task.Plan.Latest; rev.ID != "" && !rev.CreatedAt.Before(since) {
				out = append(out, domain.LadoPlanRevisionNoticeFact{TaskID: task.ID, ProjectID: project, IssueRef: task.IssueRef, Number: rev.Number, CreatedAt: rev.CreatedAt})
			}
		}
	}
	return out, nil
}

func (a *fakeApprovals) ListLadoProjectsWithRunsSince(_ context.Context, since time.Time) ([]domain.ProjectID, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []domain.ProjectID
	for project, tasks := range a.tasks {
		if slices.ContainsFunc(tasks, func(t domain.LadoTask) bool {
			return t.Execution.SessionID != "" && !t.Execution.StartedAt.Before(since)
		}) {
			out = append(out, project)
		}
	}
	return out, nil
}

func (a *fakeApprovals) ListLadoTasks(_ context.Context, project domain.ProjectID, includeCancelled bool) ([]domain.LadoTask, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failTasks {
		return nil, errors.New("database is locked")
	}
	var out []domain.LadoTask
	for _, task := range a.tasks[project] {
		if includeCancelled || task.CancelledAt.IsZero() {
			out = append(out, task)
		}
	}
	return out, nil
}

func newApprovalDispatcher(srv *fakeServer, approvals *fakeApprovals, alerts *fakeAlerts, click string) *Dispatcher {
	deps := Deps{Tasks: fakeTasks{}, Approvals: approvals, Log: quiet, Client: srv.srv.Client()}
	if alerts != nil {
		deps.Alerts = alerts
	}
	return New(Config{Server: srv.srv.URL, Topic: "test-topic", Click: click}, deps)
}

// plannedTask is a task whose revision number of the plan, with sha, waits
// for the owner's approval.
func plannedTask(id domain.LadoTaskID, project domain.ProjectID, issue, number int, sha string) domain.LadoTask {
	return domain.LadoTask{
		ID: id, ProjectID: project, IssueRef: domain.IssueID(fmt.Sprintf("github:acme/%s#%d", project, issue)),
		Plan: domain.LadoTaskPlan{Latest: domain.LadoPlanRevision{
			ID: domain.LadoPlanRevisionID(fmt.Sprintf("lado-plan-%s-%d", id, number)), TaskID: id,
			Number: number, SHA256: sha, CreatedAt: approvalsT0,
		}},
	}
}

// approvePlan approves the task's latest revision.
func approvePlan(task domain.LadoTask) domain.LadoTask {
	task.Plan.Approval = domain.LadoPlanApproval{ID: "lado-approval-1", RevisionID: task.Plan.Latest.ID, TaskID: task.ID, SHA256: task.Plan.Latest.SHA256}
	return task
}

// runTask is a task whose run's PR is at head, with LADO's passing record of
// the verified head and, when approved, the integration approval of head.
func runTask(id domain.LadoTaskID, project domain.ProjectID, issue int, session domain.SessionID, head, verified string, approved bool) domain.LadoTask {
	return domain.LadoTask{
		ID: id, ProjectID: project, IssueRef: domain.IssueID(fmt.Sprintf("github:acme/%s#%d", project, issue)),
		Execution: domain.LadoExecution{
			SessionID: session, TaskID: id, StartedAt: approvalsT0,
			PR:           domain.LadoExecutionPR{URL: fmt.Sprintf("https://github.com/acme/%s/pull/41", project), Number: 41, HeadSHA: head},
			Verification: domain.LadoExecutionVerification{HeadSHA: verified, Outcome: domain.LadoVerifyPass},
			Integration:  domain.LadoExecutionIntegration{HeadApproved: approved},
		},
	}
}

// A plan revision that waits for the owner's approval goes out once, however
// often the poll reads it; the revision a change request brings goes out
// again. A revision with problems cannot be approved, and an approved one
// waits no more.
func TestPlanApprovalWaitGoesOutOncePerRevision(t *testing.T) {
	srv := newFakeServer(t)
	approvals := newFakeApprovals()
	d := newApprovalDispatcher(srv, approvals, nil, phoneClick)
	ctx := context.Background()
	d.pollApprovals(ctx, approvalsT0)

	approvals.set("demo", plannedTask("task-12", "demo", 12, 1, "sha-1"))
	d.pollApprovals(ctx, approvalsT0.Add(30*time.Second))
	d.pollApprovals(ctx, approvalsT0.Add(time.Minute))
	got := srv.messages()
	if len(got) != 1 {
		t.Fatalf("published %d messages for one revision read twice, want 1: %+v", len(got), got)
	}
	want := published{Topic: "test-topic", Title: "📝 demo #12 · 계획 승인 대기", Message: "계획 1판이 승인을 기다립니다", Priority: 4, Click: phoneClick}
	if !equalPublished(got[0], want) {
		t.Fatalf("plan wait = %+v, want %+v", got[0], want)
	}

	approvals.set("demo", plannedTask("task-12", "demo", 12, 2, "sha-2"))
	d.pollApprovals(ctx, approvalsT0.Add(90*time.Second))
	d.pollApprovals(ctx, approvalsT0.Add(2*time.Minute))
	got = srv.messages()
	if len(got) != 2 || got[1].Message != "계획 2판이 승인을 기다립니다" || got[1].Title != want.Title {
		t.Fatalf("the second revision: published %+v, want it once more", got)
	}

	invalid := plannedTask("task-13", "demo", 13, 1, "sha-13")
	invalid.Plan.Latest.Problems = []domain.LadoPlanProblem{{Code: "missing_field", Field: "steps"}}
	approvals.set("demo", approvePlan(plannedTask("task-12", "demo", 12, 2, "sha-2")), invalid)
	d.pollApprovals(ctx, approvalsT0.Add(3*time.Minute))
	if got := srv.messages(); len(got) != 2 {
		t.Fatalf("an approved or invalid revision went out: %+v", got)
	}
}

// A run's PR heads that wait for the integration approval go out once per
// set of heads: a head pushed after a review goes out again once LADO
// verified it, and an approved head goes out no more.
func TestIntegrationWaitGoesOutOncePerHeadSet(t *testing.T) {
	srv := newFakeServer(t)
	approvals := newFakeApprovals()
	d := newApprovalDispatcher(srv, approvals, nil, phoneClick)
	ctx := context.Background()
	d.pollApprovals(ctx, approvalsT0)

	approvals.set("ops", runTask("task-31", "ops", 31, "ops-9", "aaa", "aaa", false))
	d.pollApprovals(ctx, approvalsT0.Add(30*time.Second))
	d.pollApprovals(ctx, approvalsT0.Add(time.Minute))
	got := srv.messages()
	if len(got) != 1 {
		t.Fatalf("published %d messages for one head read twice, want 1: %+v", len(got), got)
	}
	want := published{Topic: "test-topic", Title: "✅ ops #31 · 통합 승인 대기", Message: "검증을 마친 PR 이 통합 승인을 기다립니다", Priority: 4, Click: phoneClick}
	if !equalPublished(got[0], want) {
		t.Fatalf("integration wait = %+v, want %+v", got[0], want)
	}

	// The worker pushes bbb after a review: Validating while LADO verifies it.
	approvals.set("ops", runTask("task-31", "ops", 31, "ops-9", "bbb", "aaa", false))
	d.pollApprovals(ctx, approvalsT0.Add(90*time.Second))
	if got := srv.messages(); len(got) != 1 {
		t.Fatalf("a head being verified went out: %+v", got)
	}
	approvals.set("ops", runTask("task-31", "ops", 31, "ops-9", "bbb", "bbb", false))
	d.pollApprovals(ctx, approvalsT0.Add(2*time.Minute))
	d.pollApprovals(ctx, approvalsT0.Add(150*time.Second))
	approvals.set("ops", runTask("task-31", "ops", 31, "ops-9", "bbb", "bbb", true))
	d.pollApprovals(ctx, approvalsT0.Add(3*time.Minute))
	got = srv.messages()
	if len(got) != 2 || !equalPublished(got[1], want) {
		t.Fatalf("the verified new head: published %+v, want it once more", got)
	}
}

// The set of heads names every PR of the run in merge order, so a new head
// on any of them waits again.
func TestPRHeadsNameEveryPRInMergeOrder(t *testing.T) {
	e := domain.LadoExecution{PRs: []domain.LadoExecutionTrackedPR{
		{Position: 2, PR: domain.LadoExecutionPR{URL: "https://github.com/acme/web/pull/7", HeadSHA: "web1"}},
		{Position: 1, PR: domain.LadoExecutionPR{URL: "https://github.com/acme/api/pull/3", HeadSHA: "api1"}},
	}}
	if got := prHeads(e); got != "api1,web1" {
		t.Fatalf("prHeads = %q, want api1,web1", got)
	}
}

// Approvals that waited when the daemon started do not go out, also when the
// first poll could not read them: polls only mark until one reads
// everything. A wait that starts after that goes out.
func TestApprovalsWaitingAtStartDoNotGoOut(t *testing.T) {
	srv := newFakeServer(t)
	approvals := newFakeApprovals()
	approvals.set("demo", plannedTask("task-11", "demo", 11, 1, "sha-11"))
	approvals.set("ops", runTask("task-30", "ops", 30, "ops-8", "ccc", "ccc", false))
	d := newApprovalDispatcher(srv, approvals, nil, phoneClick)
	ctx := context.Background()

	approvals.setFailing(true)
	d.pollApprovals(ctx, approvalsT0)
	approvals.setFailing(false)
	d.pollApprovals(ctx, approvalsT0.Add(30*time.Second))
	d.pollApprovals(ctx, approvalsT0.Add(time.Minute))
	if got := srv.messages(); len(got) != 0 {
		t.Fatalf("an approval that waited at start went out: %+v", got)
	}

	approvals.set("demo", plannedTask("task-11", "demo", 11, 1, "sha-11"), plannedTask("task-14", "demo", 14, 1, "sha-14"))
	d.pollApprovals(ctx, approvalsT0.Add(90*time.Second))
	got := srv.messages()
	if len(got) != 1 || got[0].Title != "📝 demo #14 · 계획 승인 대기" {
		t.Fatalf("published %+v, want only the plan of #14", got)
	}

	// A wait that starts while a read fails goes out once the read works.
	approvals.setFailing(true)
	approvals.set("ops", runTask("task-30", "ops", 30, "ops-8", "ddd", "ddd", false))
	d.pollApprovals(ctx, approvalsT0.Add(2*time.Minute))
	approvals.setFailing(false)
	d.pollApprovals(ctx, approvalsT0.Add(150*time.Second))
	if got := srv.messages(); len(got) != 2 || got[1].Title != "✅ ops #30 · 통합 승인 대기" {
		t.Fatalf("published %+v, want the new head of #30 after the failed read", got)
	}
}

// ntfy.sh is a public server: an approval wait names the project, the issue
// and the revision number, never plan text, the issue's or the PR's title
// or a URL. The only URL in the body is the click page from ntfy.json.
func TestApprovalWaitsCarryNoPlanTextTitleOrURL(t *testing.T) {
	srv := newFakeServer(t)
	approvals := newFakeApprovals()
	d := newApprovalDispatcher(srv, approvals, nil, phoneClick)
	ctx := context.Background()
	d.pollApprovals(ctx, approvalsT0)

	const private = "PRIVATE-issue-plan-and-pr-text"
	plan := plannedTask("task-12", "demo", 12, 1, "sha-1")
	plan.Issue = domain.LadoObservedIssue{Title: private, URL: "https://github.com/acme/demo/issues/12"}
	plan.Plan.Latest.Path = "plans/" + private + ".md"
	plan.Plan.Latest.BaseRef = private
	run := runTask("task-31", "demo", 31, "demo-9", "aaa", "aaa", false)
	run.Issue = domain.LadoObservedIssue{Title: private, URL: "https://github.com/acme/demo/issues/31"}
	run.Execution.PR.Title = private
	run.Execution.PR.TargetBranch = private
	approvals.set("demo", plan, run)
	d.pollApprovals(ctx, approvalsT0.Add(30*time.Second))

	bodies := srv.bodies()
	if len(bodies) != 2 {
		t.Fatalf("published %d messages, want the plan and the integration waits: %+v", len(bodies), bodies)
	}
	for _, body := range bodies {
		if body["click"] != phoneClick {
			t.Fatalf("click = %v, want %s", body["click"], phoneClick)
		}
		for field, value := range body {
			s := fmt.Sprint(value)
			if strings.Contains(s, "PRIVATE") {
				t.Fatalf("field %s carries the issue's, the plan's or the PR's text: %+v", field, body)
			}
			if field != "click" && (strings.Contains(s, "://") || strings.Contains(s, "github.com") || strings.Contains(s, "/pull/") || strings.Contains(s, "/issues/")) {
				t.Fatalf("field %s carries a URL: %+v", field, body)
			}
		}
	}
}

// Click goes only with the two approval waits: a session's notification and
// a LADO alert never carry it, and without click in ntfy.json no message
// does.
func TestClickGoesOnlyWithApprovalWaits(t *testing.T) {
	srv := newFakeServer(t)
	approvals := newFakeApprovals()
	alerts := &fakeAlerts{}
	d := newApprovalDispatcher(srv, approvals, alerts, phoneClick)
	ctx := context.Background()
	d.pollAlerts(ctx, approvalsT0)
	d.pollApprovals(ctx, approvalsT0)

	for _, typ := range []domain.NotificationType{domain.NotificationNeedsInput, domain.NotificationReadyToMerge} {
		d.handle(ctx, domain.NotificationEvent{Kind: domain.NotificationCreated, Record: domain.NotificationRecord{
			ID: "ntf-" + string(typ), Type: typ, SessionID: "water_ai-52", ProjectID: "water_ai",
		}})
	}
	alerts.mu.Lock()
	alerts.alerts = append(alerts.alerts, domain.LadoAlert{ID: 1, Kind: domain.LadoAlertStalled, SessionID: "water_ai-51", ProjectID: "water_ai", IssueRef: "gitlab:lado/water_ai#13", Value: 120, CreatedAt: approvalsT0.Add(time.Minute)})
	alerts.mu.Unlock()
	d.pollAlerts(ctx, approvalsT0.Add(time.Minute))
	approvals.set("demo", plannedTask("task-12", "demo", 12, 1, "sha-1"), runTask("task-31", "demo", 31, "demo-9", "aaa", "aaa", false))
	d.pollApprovals(ctx, approvalsT0.Add(time.Minute))

	bodies := srv.bodies()
	if len(bodies) != 5 {
		t.Fatalf("published %d messages, want needs_input, ready_to_merge, the alert and two approval waits: %+v", len(bodies), bodies)
	}
	for i, body := range bodies {
		click, has := body["click"]
		approval := i >= 3
		if approval && click != phoneClick {
			t.Fatalf("approval wait %d: click = %v, want %s", i, click, phoneClick)
		}
		if !approval && has {
			t.Fatalf("message %d carries click: %+v", i, body)
		}
	}

	// Without click in ntfy.json, the approval waits carry none either.
	plain := newFakeServer(t)
	approvals = newFakeApprovals()
	d = newApprovalDispatcher(plain, approvals, nil, "")
	d.pollApprovals(ctx, approvalsT0)
	approvals.set("demo", plannedTask("task-12", "demo", 12, 1, "sha-1"))
	d.pollApprovals(ctx, approvalsT0.Add(time.Minute))
	if bodies := plain.bodies(); len(bodies) != 1 {
		t.Fatalf("published %+v, want the plan wait", bodies)
	} else if _, has := bodies[0]["click"]; has {
		t.Fatalf("a plan wait carries click without one in ntfy.json: %+v", bodies[0])
	}
}

func equalPublished(a, b published) bool {
	return a.Topic == b.Topic && a.Title == b.Title && a.Message == b.Message && a.Priority == b.Priority && a.Click == b.Click && len(a.Tags) == len(b.Tags)
}
