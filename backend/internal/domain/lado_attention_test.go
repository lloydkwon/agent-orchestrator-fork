package domain_test

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// attentionNow is the clock of the attention tests.
var attentionNow = time.Date(2026, 12, 1, 5, 0, 0, 0, time.UTC)

// attentionPR is the run's open pull request #8 at head a…a.
var attentionPR = domain.LadoExecutionPR{URL: "https://github.com/acme/demo/pull/8", Number: 8, HeadSHA: strings.Repeat("a", 40), TargetBranch: "main"}

// draftAttentionTask is an open task of issue #1 without a plan.
func draftAttentionTask() domain.LadoTask {
	return domain.LadoTask{
		ID: "lado-task-1", ProjectID: "demo", IssueRef: "github:acme/demo#1",
		Issue: domain.LadoObservedIssue{Title: "로그인 추가", State: domain.IssueOpen, URL: "https://github.com/acme/demo/issues/1"},
	}
}

// planWorkerRequest is a plan worker request made at requested that waits for
// its turn.
func planWorkerRequest(requested time.Time) domain.LadoPlanRequest {
	return domain.LadoPlanRequest{
		ID: "lado-plan-request-2", TaskID: "lado-task-1", Kind: domain.LadoPlanRequestWorker,
		SessionID: domain.LadoPlanRequestPlaceholder("lado-plan-request-2"), RequestedAt: requested,
	}
}

// verifiedAttentionTask is a running task whose PR #8 has a record at its
// current head.
func verifiedAttentionTask(outcome domain.LadoVerifyOutcome, reason string) domain.LadoTask {
	task := dispatchedLadoTask(attentionNow.Add(-3 * time.Hour))
	task.Issue.Title = "로그인 추가"
	task.Execution.PR = attentionPR
	task.Execution.Verification = domain.LadoExecutionVerification{HeadSHA: attentionPR.HeadSHA, Outcome: outcome, Reason: reason}
	return task
}

// approvedAttentionTask is verifiedAttentionTask with its head approved and
// the merge in state.
func approvedAttentionTask(state domain.LadoMergeState) domain.LadoTask {
	task := verifiedAttentionTask(domain.LadoVerifyPass, "")
	task.Execution.Integration = domain.LadoExecutionIntegration{HeadApproved: true, StatusState: domain.LadoIntegrationStatusPosted, MergeState: state}
	return task
}

func TestLadoTaskAttention(t *testing.T) {
	requested := attentionNow.Add(-40 * time.Minute)
	started := attentionNow.Add(-30 * time.Minute)
	revised := attentionNow.Add(-20 * time.Minute)
	opened := attentionNow.Add(-2 * time.Hour)
	verified := attentionNow.Add(-90 * time.Minute)
	approvedAt := attentionNow.Add(-time.Hour)
	timeline := domain.LadoTaskTimeline{Points: []domain.LadoTimingPoint{
		{Stage: domain.LadoTimingPROpened, At: opened},
		{Stage: domain.LadoTimingVerified, At: verified},
		{Stage: domain.LadoTimingIntegrationApproved, At: approvedAt},
	}}
	revision := domain.LadoPlanRevision{ID: "lado-plan-2", RequestID: "lado-plan-request-2", Number: 2, SHA256: strings.Repeat("b", 64), CreatedAt: revised}
	none := domain.LadoAttentionKind("")
	for _, tc := range []struct {
		name    string
		task    func() domain.LadoTask
		kind    domain.LadoAttentionKind
		group   domain.LadoAttentionGroup
		lane    domain.LadoLane
		reason  string
		action  domain.LadoAttentionAction
		since   time.Time
		session domain.SessionID
		prs     []int
		check   func(t *testing.T, item domain.LadoAttentionItem)
	}{
		{name: "draft without a plan request", task: draftAttentionTask, kind: none, lane: domain.LadoLanePlan},
		{name: "plan worker waits for its turn", task: func() domain.LadoTask {
			task := draftAttentionTask()
			task.Plan.Request = planWorkerRequest(requested)
			task.Plan.Request.WaitingReason = domain.LadoPlanWaitingCapacity
			return task
		}, kind: domain.LadoAttentionPlanWaiting, group: domain.LadoAttentionProgress, lane: domain.LadoLanePlanReview,
			reason: domain.LadoPlanWaitingCapacity, since: requested},
		{name: "plan worker designs", task: func() domain.LadoTask {
			task := draftAttentionTask()
			task.Plan.Request = planWorkerRequest(requested)
			task.Plan.Request.SessionID, task.Plan.Request.WorkerStartedAt = "demo-plan-1", started
			return task
		}, kind: domain.LadoAttentionPlanWriting, group: domain.LadoAttentionProgress, lane: domain.LadoLanePlanReview,
			reason: string(domain.LadoPlanPhaseDesigning), since: started, session: "demo-plan-1"},
		{name: "plan worker failed to start", task: func() domain.LadoTask {
			task := draftAttentionTask()
			task.Plan.Request = planWorkerRequest(requested)
			task.Plan.Request.FailedAt, task.Plan.Request.FailureCode = started, domain.LadoPlanWorkerSpawnFailed
			return task
		}, kind: domain.LadoAttentionPlanFailed, group: domain.LadoAttentionHuman, lane: domain.LadoLanePlan,
			reason: domain.LadoPlanWorkerSpawnFailed, action: domain.LadoActionRequestPlan, since: started},
		{name: "plan revision waits for its approval", task: func() domain.LadoTask {
			task := draftAttentionTask()
			task.Plan.Request = planWorkerRequest(requested)
			task.Plan.Request.SessionID, task.Plan.Request.WorkerStartedAt = "demo-plan-1", started
			task.Plan.Request.CleanedAt = revised
			task.Plan.Latest = revision
			return task
		}, kind: domain.LadoAttentionPlanApproval, group: domain.LadoAttentionHuman, lane: domain.LadoLanePlanReview,
			action: domain.LadoActionApprovePlan, since: revised,
			check: func(t *testing.T, item domain.LadoAttentionItem) {
				if item.RevisionNumber != 2 {
					t.Errorf("RevisionNumber = %d, want 2", item.RevisionNumber)
				}
			}},
		{name: "plan revision with problems", task: func() domain.LadoTask {
			task := draftAttentionTask()
			task.Plan.Latest = revision
			task.Plan.Latest.Problems = []domain.LadoPlanProblem{{Field: "steps", Detail: "missing"}}
			return task
		}, kind: domain.LadoAttentionPlanInvalid, group: domain.LadoAttentionHuman, lane: domain.LadoLanePlanReview,
			action: domain.LadoActionRequestPlan, since: revised},
		{name: "a new plan is on its way after a revision", task: func() domain.LadoTask {
			task := draftAttentionTask()
			task.Plan.Latest = revision
			task.Plan.Request = planWorkerRequest(requested)
			task.Plan.Request.ID = "lado-plan-request-3"
			task.Plan.Request.SessionID = domain.LadoPlanRequestPlaceholder("lado-plan-request-3")
			return task
		}, kind: domain.LadoAttentionPlanWaiting, group: domain.LadoAttentionProgress, lane: domain.LadoLanePlanReview, since: requested},
		{name: "issue edited after the plan", task: func() domain.LadoTask {
			task := queuedLadoTask(requested)
			task.Queue.ReviewRequiredReason = domain.LadoReviewIssueEdited
			return task
		}, kind: domain.LadoAttentionApproveAgain, group: domain.LadoAttentionHuman, lane: domain.LadoLanePlanReview,
			reason: domain.LadoReviewIssueEdited, action: domain.LadoActionRequestPlan},
		{name: "rules changed since the approval", task: func() domain.LadoTask {
			task := queuedLadoTask(requested)
			task.Plan.PolicySHA256 = strings.Repeat("d", 64)
			return task
		}, kind: domain.LadoAttentionApproveAgain, group: domain.LadoAttentionHuman, lane: domain.LadoLanePlanReview,
			reason: domain.LadoReviewRulesChanged, action: domain.LadoActionApproveAgain},
		{name: "approved with a blocking problem", task: func() domain.LadoTask {
			task := queuedLadoTask(requested)
			task.Plan.Snapshot.Blocking, task.Plan.Approval.ApprovedAt = true, approvedAt
			return task
		}, kind: domain.LadoAttentionBlocked, group: domain.LadoAttentionHuman, lane: domain.LadoLanePlanReview,
			reason: domain.LadoBlockedSnapshot, action: domain.LadoActionReviewTask, since: approvedAt},
		{name: "worker never started", task: func() domain.LadoTask {
			task := queuedLadoTask(requested)
			task.Queue.FailedAt = started
			return task
		}, kind: domain.LadoAttentionFailed, group: domain.LadoAttentionHuman, lane: domain.LadoLanePlanReview,
			reason: domain.LadoFailedAttemptsExhausted, action: domain.LadoActionReviewTask, since: started},
		{name: "run timed out", task: func() domain.LadoTask {
			task := dispatchedLadoTask(attentionNow.Add(-9 * time.Hour))
			task.Execution.TimedOutAt = started
			return task
		}, kind: domain.LadoAttentionFailed, group: domain.LadoAttentionHuman, lane: domain.LadoLanePlanReview,
			reason: domain.LadoFailedTimedOut, action: domain.LadoActionReviewTask, since: started},
		{name: "queued", task: func() domain.LadoTask { return queuedLadoTask(requested) },
			kind: domain.LadoAttentionQueued, group: domain.LadoAttentionProgress, lane: domain.LadoLaneQueued, since: requested},
		{name: "waiting for a slot", task: func() domain.LadoTask {
			task := queuedLadoTask(requested)
			task.Queue.WaitingReason = domain.LadoWaitingSlotProject
			return task
		}, kind: domain.LadoAttentionQueued, group: domain.LadoAttentionProgress, lane: domain.LadoLaneQueued,
			reason: domain.LadoWaitingSlotProject, since: requested},
		{name: "dispatching", task: func() domain.LadoTask {
			task := queuedLadoTask(requested)
			task.Queue.LeaseToken, task.Queue.LeaseExpiresAt, task.Queue.ClaimedAt = "lease-1", attentionNow.Add(time.Minute), started
			return task
		}, kind: domain.LadoAttentionDispatching, group: domain.LadoAttentionProgress, lane: domain.LadoLaneQueued, since: started},
		{name: "running", task: func() domain.LadoTask { return dispatchedLadoTask(started) },
			kind: domain.LadoAttentionRunning, group: domain.LadoAttentionProgress, lane: domain.LadoLaneBoard, since: started, session: "demo-7"},
		{name: "running parts", task: func() domain.LadoTask {
			task := queuedLadoTask(requested)
			task.Queue.PartsStartedAt = started
			task.Parts = domain.LadoTaskPartsSummary{Total: 3, Merged: 1}
			return task
		}, kind: domain.LadoAttentionRunning, group: domain.LadoAttentionProgress, lane: domain.LadoLaneQueued, since: started,
			check: func(t *testing.T, item domain.LadoAttentionItem) {
				if item.Parts.Total != 3 || item.Parts.Merged != 1 {
					t.Errorf("Parts = %+v, want 3 with 1 merged", item.Parts)
				}
			}},
		{name: "verifying", task: func() domain.LadoTask {
			return verifiedAttentionTask(domain.LadoVerifyWait, domain.LadoCodeChecksPending)
		},
			kind: domain.LadoAttentionValidating, group: domain.LadoAttentionProgress, lane: domain.LadoLaneBoard,
			reason: domain.LadoCodeChecksPending, since: opened, session: "demo-7", prs: []int{8}},
		{name: "conflict the resolve workers gave up on", task: func() domain.LadoTask {
			task := verifiedAttentionTask(domain.LadoVerifyWait, domain.LadoCodeChecksPending)
			task.Execution.PR.Mergeability = domain.MergeConflicting
			task.Execution.Resolve.State = domain.LadoResolveNeedsHuman
			return task
		}, kind: domain.LadoAttentionConflict, group: domain.LadoAttentionHuman, lane: domain.LadoLaneBoard,
			reason: domain.LadoValidatingConflictUnresolved, action: domain.LadoActionResolveConflict, since: opened, session: "demo-7", prs: []int{8}},
		{name: "integration approval without a CI result", task: func() domain.LadoTask {
			task := verifiedAttentionTask(domain.LadoVerifyConfirm, "")
			task.Execution.Verification.CINotReported = true
			return task
		}, kind: domain.LadoAttentionIntegrationApproval, group: domain.LadoAttentionHuman, lane: domain.LadoLaneBoard,
			action: domain.LadoActionApproveIntegration, since: verified, session: "demo-7", prs: []int{8},
			check: func(t *testing.T, item domain.LadoAttentionItem) {
				if !item.NoCIResult {
					t.Error("NoCIResult = false, want true")
				}
			}},
		{name: "integration approval", task: func() domain.LadoTask { return verifiedAttentionTask(domain.LadoVerifyPass, "") },
			kind: domain.LadoAttentionIntegrationApproval, group: domain.LadoAttentionHuman, lane: domain.LadoLaneBoard,
			action: domain.LadoActionApproveIntegration, since: verified, session: "demo-7", prs: []int{8},
			check: func(t *testing.T, item domain.LadoAttentionItem) {
				if item.NoCIResult {
					t.Error("NoCIResult = true, want false")
				}
			}},
		{name: "approved only, waiting for the Merge button", task: func() domain.LadoTask { return approvedAttentionTask(domain.LadoMergeWaiting) },
			kind: domain.LadoAttentionMerge, group: domain.LadoAttentionHuman, lane: domain.LadoLaneBoard,
			reason: domain.LadoIntegratingMergeWaiting, action: domain.LadoActionMerge, since: approvedAt, session: "demo-7", prs: []int{8}},
		{name: "LADO's merge stopped", task: func() domain.LadoTask { return approvedAttentionTask(domain.LadoMergeBlocked) },
			kind: domain.LadoAttentionMerge, group: domain.LadoAttentionHuman, lane: domain.LadoLaneBoard,
			reason: domain.LadoIntegratingMergeBlocked, action: domain.LadoActionMerge, since: approvedAt, session: "demo-7", prs: []int{8}},
		{name: "LADO merges", task: func() domain.LadoTask { return approvedAttentionTask(domain.LadoMergeMerging) },
			kind: domain.LadoAttentionIntegrating, group: domain.LadoAttentionProgress, lane: domain.LadoLaneBoard,
			reason: domain.LadoIntegratingMerging, since: approvedAt, session: "demo-7", prs: []int{8}},
		{name: "merged an hour ago", task: func() domain.LadoTask {
			task := approvedAttentionTask(domain.LadoMergeMerged)
			task.Execution.PR.Merged, task.Execution.Integration.MergedHeadApproved = true, true
			task.Execution.SettledAt = attentionNow.Add(-time.Hour)
			return task
		}, kind: domain.LadoAttentionCompleted, group: domain.LadoAttentionRecent, lane: domain.LadoLaneBoard,
			since: attentionNow.Add(-time.Hour), session: "demo-7", prs: []int{8}},
		{name: "merged two days ago", task: func() domain.LadoTask {
			task := approvedAttentionTask(domain.LadoMergeMerged)
			task.Execution.PR.Merged, task.Execution.Integration.MergedHeadApproved = true, true
			task.Execution.SettledAt = attentionNow.Add(-48 * time.Hour)
			return task
		}, kind: none, lane: domain.LadoLaneBoard},
		{name: "closed without a merge", task: func() domain.LadoTask {
			task := verifiedAttentionTask(domain.LadoVerifyPass, "")
			task.Execution.PR.Closed = true
			return task
		}, kind: none, lane: domain.LadoLaneBoard},
		{name: "issue closed before any run", task: func() domain.LadoTask {
			task := draftAttentionTask()
			task.Issue.State = domain.IssueDone
			return task
		}, kind: none, lane: domain.LadoLanePlan},
		{name: "cancelled", task: func() domain.LadoTask {
			task := queuedLadoTask(requested)
			task.CancelledAt = started
			return task
		}, kind: none},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := tc.task()
			task.Issue.Title = "로그인 추가"
			if got := domain.LadoTaskLaneAt(task, attentionNow); got != tc.lane {
				t.Errorf("lane = %q, want %q", got, tc.lane)
			}
			item, ok := domain.LadoTaskAttentionAt(task, timeline, attentionNow)
			if tc.kind == none {
				if ok {
					t.Fatalf("item = %+v, want none", item)
				}
				return
			}
			if !ok {
				t.Fatalf("no item, want %q", tc.kind)
			}
			if item.Kind != tc.kind || item.Group() != tc.group || item.Lane != tc.lane {
				t.Fatalf("item kind %q group %q lane %q, want %q %q %q", item.Kind, item.Group(), item.Lane, tc.kind, tc.group, tc.lane)
			}
			if item.Reason != tc.reason {
				t.Errorf("reason = %q, want %q", item.Reason, tc.reason)
			}
			if item.Action() != tc.action {
				t.Errorf("action = %q, want %q", item.Action(), tc.action)
			}
			if (tc.action == "") != (item.Action().Text() == "") {
				t.Errorf("action text = %q for %q", item.Action().Text(), tc.action)
			}
			if !item.Since.Equal(tc.since) {
				t.Errorf("since = %v, want %v", item.Since, tc.since)
			}
			if item.SessionID != tc.session {
				t.Errorf("session = %q, want %q", item.SessionID, tc.session)
			}
			var prs []int
			for _, pr := range item.PRs {
				prs = append(prs, pr.Number)
			}
			if len(prs) != len(tc.prs) || (len(prs) > 0 && prs[0] != tc.prs[0]) {
				t.Errorf("PRs = %v, want %v", prs, tc.prs)
			}
			if item.IssueNumber != 1 || item.Title == "" || item.TaskID == "" {
				t.Errorf("issue = #%d %q task %q, want #1 with its title", item.IssueNumber, item.Title, item.TaskID)
			}
			if item.Kind.Label() == string(item.Kind) {
				t.Errorf("kind %q has no label", item.Kind)
			}
			if item.Reason != "" && item.ReasonText() == item.Reason {
				t.Errorf("reason %q has no text", item.Reason)
			}
			if tc.check != nil {
				tc.check(t, item)
			}
		})
	}
}

// statusItem is an attention item of issue n of kind for the status line.
func statusItem(kind domain.LadoAttentionKind, n int, title string, prs ...int) domain.LadoAttentionItem {
	item := domain.LadoAttentionItem{Kind: kind, TaskID: domain.LadoTaskID("lado-task-" + title), IssueNumber: n, Title: title}
	for _, pr := range prs {
		item.PRs = append(item.PRs, domain.LadoAttentionPR{Number: pr})
	}
	return item
}

func TestLadoAttentionStatusLine(t *testing.T) {
	kst := time.FixedZone("KST", 9*3600)
	base := domain.LadoAttention{ProjectID: "demo", ComputedAt: attentionNow, LadoMode: true}
	t.Run("nothing waits", func(t *testing.T) {
		got := base.StatusLine(kst)
		if want := "LADO 현황(14:00): 사람 할 일 없음 / 진행 중 없음"; got != want {
			t.Fatalf("StatusLine = %q, want %q", got, want)
		}
	})
	t.Run("work waits and runs", func(t *testing.T) {
		att := base
		ci := statusItem(domain.LadoAttentionIntegrationApproval, 12, "결제 화면", 41)
		ci.NoCIResult = true
		for _, item := range []domain.LadoAttentionItem{
			statusItem(domain.LadoAttentionPlanApproval, 7, "로그인 추가"),
			statusItem(domain.LadoAttentionPlanApproval, 9, "알림 정리"),
			ci,
			statusItem(domain.LadoAttentionPlanWriting, 15, "설정 화면"),
			statusItem(domain.LadoAttentionRunning, 16, "검색"),
			statusItem(domain.LadoAttentionRunning, 17, "목록"),
			statusItem(domain.LadoAttentionCompleted, 3, "첫 화면", 30),
		} {
			att.Add(item)
		}
		att.Sort()
		got := att.StatusLine(kst)
		want := "LADO 현황(14:00): 계획 승인 대기 2 — 이슈 #7 로그인 추가, 이슈 #9 알림 정리 / " +
			"통합 승인 대기 1 — 이슈 #12 (PR #41) 결제 화면 (CI 결과 없음) / " +
			"진행 중: 계획 작성 중 1·실행 중 2 / 24시간 안에 완료: 이슈 #3"
		if got != want {
			t.Fatalf("StatusLine =\n%q\nwant\n%q", got, want)
		}
	})
	// A plan whose worker has not started is not said to wait for a slot:
	// without a recorded wait LADO has not taken the request yet.
	t.Run("plan worker not started", func(t *testing.T) {
		att := base
		att.Add(statusItem(domain.LadoAttentionPlanWaiting, 3, "로그인 추가"))
		if got, want := att.StatusLine(kst), "LADO 현황(14:00): 사람 할 일 없음 / 진행 중: 계획 워커 시작 전 1"; got != want {
			t.Fatalf("StatusLine = %q, want %q", got, want)
		}
	})
	t.Run("GitLab merge request", func(t *testing.T) {
		att := base
		item := statusItem(domain.LadoAttentionMerge, 4, "배포 스크립트")
		item.PRs = []domain.LadoAttentionPR{{Number: 5, URL: "https://gitlab.com/acme/demo/-/merge_requests/5"}}
		att.Add(item)
		if got, want := att.StatusLine(kst), "LADO 현황(14:00): 승인됨·병합 안 됨 1 — 이슈 #4 (MR !5) 배포 스크립트 / 진행 중 없음"; got != want {
			t.Fatalf("StatusLine = %q, want %q", got, want)
		}
	})
	t.Run("more than three of a kind", func(t *testing.T) {
		att := base
		for n := 1; n <= 5; n++ {
			att.Add(statusItem(domain.LadoAttentionWorkerInput, n, "작업"))
		}
		got := att.StatusLine(kst)
		if !strings.Contains(got, "워커가 답을 기다림 5 — 이슈 #1 작업, 이슈 #2 작업, 이슈 #3 작업 외 2건") {
			t.Fatalf("StatusLine = %q, want three names and the rest counted", got)
		}
	})
	t.Run("capped", func(t *testing.T) {
		att := base
		long := strings.Repeat("아주 긴 제목", 20)
		for _, kind := range domain.LadoAttentionKinds {
			for n := 1; n <= 4; n++ {
				att.Add(statusItem(kind, n, long, 100+n))
			}
		}
		att.Sort()
		got := att.StatusLine(kst)
		if n := utf8.RuneCountInString(got); n != domain.LadoStatusMaxRunes {
			t.Fatalf("StatusLine has %d runes, want the cap %d", n, domain.LadoStatusMaxRunes)
		}
		if !strings.HasSuffix(got, "(전체: ao lado todo)") {
			t.Fatalf("a cut StatusLine must point at ao lado todo: %q", got)
		}
	})
	t.Run("archived", func(t *testing.T) {
		att := base
		att.Archived = true
		if got, want := att.StatusLine(kst), "LADO 현황(14:00): 보관된 프로젝트 — LADO 작업 없음"; got != want {
			t.Fatalf("StatusLine = %q, want %q", got, want)
		}
	})
	t.Run("LADO mode off", func(t *testing.T) {
		att := base
		att.LadoMode = false
		if got, want := att.StatusLine(kst), "LADO 현황(14:00, LADO 모드 꺼짐): 사람 할 일 없음 / 진행 중 없음"; got != want {
			t.Fatalf("StatusLine = %q, want %q", got, want)
		}
	})
}

// The orchestrator reads the relay's action from `ao lado todo --json` and
// tells the developer where to go: the task view's tab is «지시 전달»
// (lado.relays.title), and a shorter name sent the developer looking for a
// tab that does not exist (issue #66).
func TestLadoConfirmRelayActionNamesTheRelaysTab(t *testing.T) {
	item := statusItem(domain.LadoAttentionRelayConfirmation, 7, "relay")
	if got, want := item.Action(), domain.LadoActionConfirmRelay; got != want {
		t.Fatalf("action = %q, want %q", got, want)
	}
	if got, want := item.Action().Text(), "작업 창 «지시 전달» 탭에서 보내기 또는 거절"; got != want {
		t.Fatalf("action text = %q, want %q", got, want)
	}
}

func TestLadoAttentionSortsByKindThenAge(t *testing.T) {
	var att domain.LadoAttention
	older := statusItem(domain.LadoAttentionPlanApproval, 9, "b")
	older.Since = attentionNow.Add(-time.Hour)
	newer := statusItem(domain.LadoAttentionPlanApproval, 2, "a")
	newer.Since = attentionNow
	undated := statusItem(domain.LadoAttentionPlanApproval, 1, "c")
	for _, item := range []domain.LadoAttentionItem{statusItem(domain.LadoAttentionFailed, 1, "d"), undated, newer, older} {
		att.Add(item)
	}
	att.Sort()
	var got []string
	for _, item := range att.Human {
		got = append(got, item.Title)
	}
	if want := "b a c d"; strings.Join(got, " ") != want {
		t.Fatalf("order = %v, want %s", got, want)
	}
}

func TestLadoNoticeRequestedSaysWhetherTheWorkerStarted(t *testing.T) {
	for _, tc := range []struct {
		name, got, want string
	}{
		{"started", domain.LadoNoticeRequested(3), "LADO 알림: 이슈 #3 계획 요청 접수 — 계획 워커가 씁니다"},
		{"waiting for a slot", domain.LadoNoticeRequestedWaiting(3, domain.LadoPlanWaitingCapacity),
			"LADO 알림: 이슈 #3 계획 요청 접수 — 자리 대기(계획 작업 자리가 모두 참), 계획 워커는 아직 안 뜸"},
		{"not taken yet, no wait recorded", domain.LadoNoticeRequestedWaiting(3, ""), "LADO 알림: 이슈 #3 계획 요청 접수 — 계획 워커는 아직 안 뜸"},
		{"waiting for an unknown reason", domain.LadoNoticeRequestedWaiting(3, "something_new"), "LADO 알림: 이슈 #3 계획 요청 접수 — 자리 대기, 계획 워커는 아직 안 뜸"},
		{"failed before it started", domain.LadoNoticeRequestedOnly(3), "LADO 알림: 이슈 #3 계획 요청 접수"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, tc.got, tc.want)
		}
		if n := utf8.RuneCountInString(tc.got); n > domain.LadoNoticeMaxRunes {
			t.Errorf("%s: %d runes, over %d", tc.name, n, domain.LadoNoticeMaxRunes)
		}
	}
}
