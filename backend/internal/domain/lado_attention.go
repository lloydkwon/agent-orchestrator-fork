package domain

// LADO fork: what a project's LADO work needs from the developer now, what
// runs, and what completed lately (agent-orchestrator-fork#46). The
// orchestrator, its workers and `ao lado todo` read it before they tell the
// developer that something waits, runs or merged, so they never piece the
// state together from `gh` and a part of LADO's API. Its lanes are the desktop
// app's (frontend/src/renderer/components/lado/LadoLanes.tsx): a golden test
// (controllers' TestLadoLanesFixture) writes each case's task as the API sends
// it with the lane computed here, and the app's test checks its own lanes
// against the same file, so the two cannot drift apart. Everything here is a
// pure function of the stored facts; the attention service reads them.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// LadoLane is the column of the desktop app's board that shows a task.
type LadoLane string

// Lanes.
const (
	// LadoLanePlan holds drafts: tasks with no plan requested, whose plan
	// request failed, and issues closed before any run.
	LadoLanePlan LadoLane = "plan"
	// LadoLanePlanReview holds the tasks from the plan request until the
	// approval, approved tasks that need review or are blocked, and failed
	// runs.
	LadoLanePlanReview LadoLane = "plan_review"
	// LadoLaneQueued holds approved tasks LADO starts next, and tasks whose
	// parts run before their integration worker starts.
	LadoLaneQueued LadoLane = "queued"
	// LadoLaneBoard is a task whose worker started: its session card on the
	// board stands for it.
	LadoLaneBoard LadoLane = "board"
)

// LadoTaskLaneAt is the lane the desktop app shows the task in at now. A
// cancelled task has none ("").
func LadoTaskLaneAt(t LadoTask, now time.Time) LadoLane {
	state, _ := t.stateAt(now)
	if state == LadoTaskCancelled {
		return ""
	}
	parts := t.runningPartsAt(state, now)
	if !parts {
		switch state {
		case LadoTaskRunning, LadoTaskValidating, LadoTaskIntegrationPending, LadoTaskIntegrating, LadoTaskCompleted:
			return LadoLaneBoard
		case LadoTaskClosedUnmerged:
			// After a run, the run's card stands for the work that closed.
			if _, current := t.CurrentExecution(); current {
				return LadoLaneBoard
			}
		}
	}
	switch {
	case parts, state == LadoTaskQueued, state == LadoTaskDispatching, state == LadoTaskApproved:
		return LadoLaneQueued
	case state == LadoTaskPlanned, state == LadoTaskReviewRequired, state == LadoTaskBlocked, state == LadoTaskFailed,
		state == LadoTaskDraft && t.planComing():
		return LadoLanePlanReview
	default:
		return LadoLanePlan
	}
}

// runningPartsAt reports whether the task's parts run before its integration
// worker starts, so no session card stands for it yet: it is Running, split
// into parts, and its queue entry runs the parts or it has no current
// execution.
func (t LadoTask) runningPartsAt(state LadoTaskState, now time.Time) bool {
	if state != LadoTaskRunning || t.Parts.Total == 0 {
		return false
	}
	if t.Queue.ID != "" && t.Queue.State(now) == LadoQueueRunningParts {
		return true
	}
	_, current := t.CurrentExecution()
	return !current
}

// openPlanWorker reports whether the task's plan worker request still runs:
// waiting for its turn, or designing, reviewing or fixing the plan.
func (t LadoTask) openPlanWorker() bool {
	r := t.Plan.Request
	if r.ID == "" || !r.IsWorker() {
		return false
	}
	switch r.WorkerPhase() {
	case LadoPlanPhaseDone, LadoPlanPhaseFailed, LadoPlanPhaseReplaced:
		return false
	}
	return true
}

// planComing reports whether a new plan is on its way: an open plan worker,
// or a request that still waits for its revision.
func (t LadoTask) planComing() bool {
	return t.openPlanWorker() || t.Plan.RequestPending()
}

// planRequestFailed reports whether the task's newest plan request failed:
// LADO gave up delivering it, or its plan worker failed.
func (t LadoTask) planRequestFailed() bool {
	r := t.Plan.Request
	if r.ID == "" || r.FailedAt.IsZero() {
		return false
	}
	return r.DeliveryError != "" || r.WorkerPhase() == LadoPlanPhaseFailed
}

// LadoAttentionGroup is the list an attention item belongs in.
type LadoAttentionGroup string

// Groups.
const (
	// LadoAttentionHuman is what waits for the developer.
	LadoAttentionHuman LadoAttentionGroup = "human"
	// LadoAttentionProgress is what LADO or a worker does now.
	LadoAttentionProgress LadoAttentionGroup = "in_progress"
	// LadoAttentionRecent is work that completed within LadoAttentionRecentFor.
	LadoAttentionRecent LadoAttentionGroup = "recent"
)

// LadoAttentionRecentFor is how long completed work stays in the recent list.
const LadoAttentionRecentFor = 24 * time.Hour

// LadoAttentionKind is what an attention item is about.
type LadoAttentionKind string

// The developer's items, in the order the lists show them.
const (
	LadoAttentionPlanApproval        LadoAttentionKind = "plan_approval"
	LadoAttentionApproveAgain        LadoAttentionKind = "approve_again"
	LadoAttentionPlanInvalid         LadoAttentionKind = "plan_invalid"
	LadoAttentionPlanFailed          LadoAttentionKind = "plan_failed"
	LadoAttentionIntegrationApproval LadoAttentionKind = "integration_approval"
	LadoAttentionMerge               LadoAttentionKind = "merge"
	LadoAttentionWorkerInput         LadoAttentionKind = "worker_input"
	LadoAttentionRelayConfirmation   LadoAttentionKind = "relay_confirmation"
	LadoAttentionConflict            LadoAttentionKind = "conflict"
	LadoAttentionBlocked             LadoAttentionKind = "blocked"
	LadoAttentionFailed              LadoAttentionKind = "failed"
)

// The items of work in progress, in the order the lists show them, and the
// recent ones.
const (
	LadoAttentionPlanWriting LadoAttentionKind = "plan_writing"
	LadoAttentionPlanWaiting LadoAttentionKind = "plan_waiting"
	LadoAttentionQueued      LadoAttentionKind = "queued"
	LadoAttentionDispatching LadoAttentionKind = "dispatching"
	LadoAttentionRunning     LadoAttentionKind = "running"
	LadoAttentionValidating  LadoAttentionKind = "validating"
	LadoAttentionIntegrating LadoAttentionKind = "integrating"
	LadoAttentionCompleted   LadoAttentionKind = "completed"
)

// LadoAttentionKinds lists every kind in the order the lists show them.
var LadoAttentionKinds = []LadoAttentionKind{
	LadoAttentionPlanApproval, LadoAttentionApproveAgain, LadoAttentionPlanInvalid, LadoAttentionPlanFailed,
	LadoAttentionIntegrationApproval, LadoAttentionMerge, LadoAttentionWorkerInput, LadoAttentionRelayConfirmation,
	LadoAttentionConflict, LadoAttentionBlocked, LadoAttentionFailed,
	LadoAttentionPlanWriting, LadoAttentionPlanWaiting, LadoAttentionQueued, LadoAttentionDispatching,
	LadoAttentionRunning, LadoAttentionValidating, LadoAttentionIntegrating, LadoAttentionCompleted,
}

// Group is the list the kind's items belong in.
func (k LadoAttentionKind) Group() LadoAttentionGroup {
	switch k {
	case LadoAttentionPlanWriting, LadoAttentionPlanWaiting, LadoAttentionQueued, LadoAttentionDispatching,
		LadoAttentionRunning, LadoAttentionValidating, LadoAttentionIntegrating:
		return LadoAttentionProgress
	case LadoAttentionCompleted:
		return LadoAttentionRecent
	default:
		return LadoAttentionHuman
	}
}

// ladoAttentionLabels name each kind in the words of LADO's notices.
var ladoAttentionLabels = map[LadoAttentionKind]string{
	LadoAttentionPlanApproval:        "계획 승인 대기",
	LadoAttentionApproveAgain:        "다시 승인 필요",
	LadoAttentionPlanInvalid:         "계획에 문제",
	LadoAttentionPlanFailed:          "계획 요청 실패",
	LadoAttentionIntegrationApproval: "통합 승인 대기",
	LadoAttentionMerge:               "승인됨·병합 안 됨",
	LadoAttentionWorkerInput:         "워커가 답을 기다림",
	LadoAttentionRelayConfirmation:   "워커 지시 확인 대기",
	LadoAttentionConflict:            "충돌 해결 필요",
	LadoAttentionBlocked:             "막힘",
	LadoAttentionFailed:              "실패",
	LadoAttentionPlanWriting:         "계획 작성 중",
	LadoAttentionPlanWaiting:         "계획 워커 시작 전",
	LadoAttentionQueued:              "실행 대기",
	LadoAttentionDispatching:         "실행 시작 중",
	LadoAttentionRunning:             "실행 중",
	LadoAttentionValidating:          "검증 중",
	LadoAttentionIntegrating:         "통합 중",
	LadoAttentionCompleted:           "완료",
}

// Label names the kind.
func (k LadoAttentionKind) Label() string {
	if label, ok := ladoAttentionLabels[k]; ok {
		return label
	}
	return string(k)
}

// LadoAttentionAction is what the developer does in the app for an item; ""
// for work in progress and recent work.
type LadoAttentionAction string

// Actions.
const (
	LadoActionApprovePlan        LadoAttentionAction = "approve_plan"
	LadoActionApproveAgain       LadoAttentionAction = "approve_again"
	LadoActionRequestPlan        LadoAttentionAction = "request_plan"
	LadoActionReviewTask         LadoAttentionAction = "review_task"
	LadoActionApproveIntegration LadoAttentionAction = "approve_integration"
	LadoActionMerge              LadoAttentionAction = "merge"
	LadoActionAnswerWorker       LadoAttentionAction = "answer_worker"
	LadoActionConfirmRelay       LadoAttentionAction = "confirm_relay"
	LadoActionResolveConflict    LadoAttentionAction = "resolve_conflict"
)

// ladoActionTexts say each action in the developer's words.
var ladoActionTexts = map[LadoAttentionAction]string{
	LadoActionApprovePlan:        "칸반 «계획 검토»에서 계획을 읽고 승인",
	LadoActionApproveAgain:       "작업 창에서 바뀐 점을 확인하고 다시 승인",
	LadoActionRequestPlan:        "작업 창에서 계획을 다시 요청",
	LadoActionReviewTask:         "작업 창에서 이유를 확인하고 다시 승인하거나 계획을 다시 요청",
	LadoActionApproveIntegration: "PR 카드에서 통합 승인",
	LadoActionMerge:              "PR 카드의 «병합» 버튼",
	LadoActionAnswerWorker:       "워커 세션에서 답하기",
	LadoActionConfirmRelay:       "작업 창 «지시 전달» 탭에서 보내기 또는 거절",
	LadoActionResolveConflict:    "PR 의 충돌을 직접 풀기",
}

// Text says the action in the developer's words, "" for none.
func (a LadoAttentionAction) Text() string { return ladoActionTexts[a] }

// LadoAttentionPR is a pull request an item names.
type LadoAttentionPR struct {
	Number int
	URL    string
}

// LadoAttentionItem is one entry of a project's attention lists.
type LadoAttentionItem struct {
	Kind        LadoAttentionKind
	TaskID      LadoTaskID
	IssueRef    IssueID
	IssueNumber int
	Title       string
	IssueURL    string
	// PRs are the pull requests the item is about, in merge order.
	PRs []LadoAttentionPR
	// State and Reason are the task's state and its reason, as the board
	// shows them; Reason is the waiting or plan worker reason for the plan
	// items.
	State  LadoTaskState
	Reason string
	// Since is when the item reached its state, as far as LADO records it;
	// zero when LADO keeps no time for it.
	Since time.Time
	Lane  LadoLane
	// SessionID is the worker session the item is about: the one waiting for
	// the developer, the one a relay waits to reach, or the run's.
	SessionID SessionID
	RelayID   LadoRelayID
	// ConfirmBy is when the relay that waits for the developer expires; zero
	// for every other item.
	ConfirmBy time.Time
	// RevisionNumber is the plan revision a plan item is about.
	RevisionNumber int
	Parts          LadoTaskPartsSummary
	// NoCIResult says a head waits for its integration approval with no CI
	// result though its repository runs CI (LadoCodeCINotReported).
	NoCIResult bool
}

// Group is the list the item belongs in.
func (i LadoAttentionItem) Group() LadoAttentionGroup { return i.Kind.Group() }

// Action is what the developer does for the item.
func (i LadoAttentionItem) Action() LadoAttentionAction {
	switch i.Kind {
	case LadoAttentionPlanApproval:
		return LadoActionApprovePlan
	case LadoAttentionApproveAgain:
		// An edited issue keeps failing the same plan: it needs a new plan.
		if i.Reason == LadoReviewIssueEdited {
			return LadoActionRequestPlan
		}
		return LadoActionApproveAgain
	case LadoAttentionPlanInvalid, LadoAttentionPlanFailed:
		return LadoActionRequestPlan
	case LadoAttentionBlocked, LadoAttentionFailed:
		return LadoActionReviewTask
	case LadoAttentionIntegrationApproval:
		return LadoActionApproveIntegration
	case LadoAttentionMerge:
		return LadoActionMerge
	case LadoAttentionWorkerInput:
		return LadoActionAnswerWorker
	case LadoAttentionRelayConfirmation:
		return LadoActionConfirmRelay
	case LadoAttentionConflict:
		return LadoActionResolveConflict
	}
	return ""
}

// ReasonText says the item's reason in the developer's words, "" without one.
func (i LadoAttentionItem) ReasonText() string {
	if i.Reason == "" {
		return ""
	}
	if text, ok := ladoAttentionReasons[i.Reason]; ok {
		return text
	}
	return i.Reason
}

// ladoAttentionReasons say the reasons in the app's Korean words.
var ladoAttentionReasons = map[string]string{ //nolint:gosec // G101: reason texts, not credentials.
	LadoReviewRulesChanged:           "승인 뒤 규칙이나 로컬 설정이 바뀜",
	LadoReviewIssueEdited:            "계획을 만든 뒤 이슈가 바뀜 — 같은 계획을 다시 승인해도 진행되지 않음",
	LadoReviewPlanSuperseded:         "새 계획 리비전이 이 승인을 대신함",
	LadoReviewApprovedBeforeQueue:    "대기열에 없음 — 다시 승인하면 대기열에 듦",
	LadoBlockedSnapshot:              "승인한 규칙이 실행을 막음",
	LadoBlockedBaseRefMismatch:       "계획의 기준 브랜치가 워커가 시작하는 브랜치와 다름",
	LadoBlockedAgentUnsupported:      "LADO가 승인한 에이전트를 시작할 수 없음",
	LadoFailedAttemptsExhausted:      "워커가 시작되지 않음",
	LadoFailedTimedOut:               "최대 실행 시간에 도달해 중지됨",
	LadoFailedEndedWithoutPR:         "워커가 PR 없이 끝남",
	LadoWaitingSlotGlobal:            "빈 실행 자리를 기다림",
	LadoWaitingSlotProject:           "이 프로젝트의 빈 실행 자리를 기다림",
	LadoWaitingMemoryTight:           "메모리가 부족해 기다림",
	LadoWaitingIssueUnreadable:       "이슈를 다시 읽으려고 기다림",
	LadoWaitingRetry:                 "다시 시도하려고 기다림",
	LadoWaitingModeOff:               "LADO 모드가 켜질 때까지 기다림",
	LadoWaitingRunLive:               "이 작업의 이전 실행이 아직 돎",
	LadoWaitingAccountLimited:        "계정 사용 한도가 풀릴 때까지 기다림",
	LadoWaitingAgentUnavailable:      "에이전트를 띄울 수 있을 때까지 기다림",
	LadoWaitingSlotWorkers:           "빈 워커 자리를 기다림",
	LadoWaitingDiskLow:               "디스크 공간을 기다림",
	LadoWaitingPathsOverlap:          "같은 파일을 바꾸는 작업을 기다림",
	LadoWaitingPartDependency:        "먼저 병합될 파트를 기다림",
	LadoWaitingPartOverlap:           "같은 파일을 바꾸는 파트를 기다림",
	LadoPlanWaitingCapacity:          "계획 작업 자리가 모두 참",
	string(LadoPlanPhaseDesigning):   "계획을 설계하는 중",
	string(LadoPlanPhaseCritiquing):  "초안을 검수하는 중",
	string(LadoPlanPhaseRevising):    "검수를 반영하는 중",
	string(LadoPlanPhaseSubmitted):   "계획을 고정하는 중",
	string(LadoPlanPhaseFixing):      "계획의 문제를 고치는 중",
	LadoPlanWorkerSpawnFailed:        "계획 워커가 뜨지 못함",
	LadoPlanWorkerNoPlan:             "계획 워커가 계획 없이 끝남",
	LadoPlanWorkerTimedOut:           "계획 워커가 시간을 넘김",
	LadoPlanWorkerAgentUnsupported:   "계획 워커로 쓸 수 없는 에이전트",
	LadoValidatingVerifying:          "LADO가 PR head를 검증하는 중",
	LadoValidatingMergeConflict:      "PR 이 기준 브랜치와 충돌함",
	LadoValidatingResolving:          "LADO의 해결 워커가 충돌을 푸는 중",
	LadoValidatingConflictUnresolved: "LADO의 해결 워커가 충돌을 풀지 못함",
	LadoValidatingPRMissing:          "저장소별 PR 을 기다림",
	LadoRunningReportedPRUntracked:   "보고된 PR 이 추적되지 않음",
	LadoCodeBaseOverlap:              "기준 브랜치가 같은 파일을 바꾸며 움직임",
	LadoCodeChecksPending:            "필수 검사를 기다림",
	LadoCodeChecksFailed:             "필수 검사가 실패함",
	LadoCodeCINotStarted:             "CI가 시작하지 못함",
	LadoCodeCommandsRunning:          "검사 명령을 실행하는 중",
	LadoCodeCommandsFailed:           "검사 명령이 실패함",
	LadoCodeCommandTimedOut:          "검사 명령이 시간 제한을 넘김",
	LadoCodeWorktreeNotAtHead:        "워크트리가 PR head와 같아지기를 기다림",
	LadoCodeWorktreeChanged:          "마지막 검사 명령 뒤에 워크트리가 바뀜",
	LadoCodeWorktreeDirty:            "워크트리의 커밋 안 된 파일이 정리되기를 기다림",
	LadoCodeWorktreeMissing:          "실행의 워크트리가 없음",
	LadoCodeHeadUnavailable:          "PR head를 가져오지 못함",
	LadoCodeCommitMessagesFailed:     "커밋 메시지가 규칙에 맞지 않음",
	LadoCodeProtectedPath:            "계획이 이름을 대지 않은 보호 경로를 PR 이 바꿈",
	LadoCodeReviewPending:            "리뷰를 기다림",
	LadoCodeChangesRequested:         "리뷰가 변경을 요청함",
	LadoCodePRRepoNotInWorkspace:     "PR 이 워크스페이스 밖의 저장소에 열림",
	LadoCodeDBChangeSecretsMissing:   "DB 변경 비밀 값이 저장되지 않음",
	LadoIntegratingStatusNotPosted:   "LADO가 아직 통합 상태를 게시하지 못함",
	LadoIntegratingMergeWaiting:      "승인만 함 — 병합 버튼을 기다림",
	LadoIntegratingMerging:           "LADO가 병합하는 중",
	LadoIntegratingMergeBlocked:      "LADO가 병합 전 검사에서 멈춤",
	LadoIntegratingMergeFailed:       "호스트가 병합을 거절함",
	LadoCompletedWithoutApproval:     "통합 승인 없이 병합됨",
}

// LadoTaskAttentionAt is where the task stands for the developer at now: the
// item for the list it belongs in, or false for a task in no list (a
// cancelled task, a draft nobody asked a plan for, an issue closed before a
// run, work that closed without merging, and work that completed before
// LadoAttentionRecentFor). It follows the card's status line in the app
// (lado-task-status.ts): a plan on its way wins over a review, a block or a
// failure; a plan, an integration, a merge waiting for the Merge button, a
// conflict LADO's resolve workers gave up on, a block and a failure are the
// developer's. timeline, which may be zero, gives the run stages' times.
func LadoTaskAttentionAt(t LadoTask, timeline LadoTaskTimeline, now time.Time) (LadoAttentionItem, bool) {
	state, reason := t.stateAt(now)
	item := NewLadoAttentionItem(t, "", now)
	item.State, item.Reason = state, reason
	exec, current := t.CurrentExecution()
	stage := func(s LadoTimingStage) time.Time {
		for _, p := range timeline.Points {
			if p.Stage == s {
				return p.At
			}
		}
		return time.Time{}
	}
	switch state {
	case LadoTaskCancelled, LadoTaskClosedUnmerged:
		return LadoAttentionItem{}, false
	case LadoTaskDraft, LadoTaskPlanned, LadoTaskReviewRequired, LadoTaskBlocked, LadoTaskFailed:
		if t.planComing() {
			return t.planComingItem(item), true
		}
	}
	switch state {
	case LadoTaskDraft:
		if !t.planRequestFailed() {
			return LadoAttentionItem{}, false
		}
		item.Kind, item.Reason, item.Since = LadoAttentionPlanFailed, t.Plan.Request.FailureCode, t.Plan.Request.FailedAt
	case LadoTaskPlanned:
		item.Kind, item.Since, item.RevisionNumber = LadoAttentionPlanApproval, t.Plan.Latest.CreatedAt, t.Plan.Latest.Number
		if !t.Plan.Latest.Valid() {
			item.Kind = LadoAttentionPlanInvalid
		}
	case LadoTaskReviewRequired:
		item.Kind, item.RevisionNumber = LadoAttentionApproveAgain, t.Plan.Latest.Number
		if reason == LadoReviewApprovedBeforeQueue {
			item.Since = t.Plan.Approval.ApprovedAt
		}
	case LadoTaskBlocked:
		item.Kind = LadoAttentionBlocked
		if reason == LadoBlockedSnapshot {
			item.Since = t.Plan.Approval.ApprovedAt
		}
	case LadoTaskFailed:
		item.Kind = LadoAttentionFailed
		switch {
		case reason == LadoFailedAttemptsExhausted:
			item.Since = t.Queue.FailedAt
		case current && !exec.TimedOutAt.IsZero():
			item.Since = exec.TimedOutAt
		}
	case LadoTaskApproved, LadoTaskQueued:
		item.Kind, item.Since = LadoAttentionQueued, t.Queue.EnqueuedAt
	case LadoTaskDispatching:
		item.Kind, item.Since = LadoAttentionDispatching, t.Queue.ClaimedAt
	case LadoTaskRunning:
		item.Kind, item.Parts = LadoAttentionRunning, t.Parts
		if t.runningPartsAt(state, now) || !current {
			item.Since = t.Queue.PartsStartedAt
		} else {
			item.Since, item.SessionID = exec.StartedAt, exec.SessionID
		}
	case LadoTaskValidating:
		item.Kind, item.Since = LadoAttentionValidating, stage(LadoTimingPROpened)
		if reason == LadoValidatingConflictUnresolved {
			item.Kind = LadoAttentionConflict
		}
	case LadoTaskIntegrationPending:
		item.Kind, item.Since = LadoAttentionIntegrationApproval, stage(LadoTimingVerified)
		item.NoCIResult = ladoNoCIResult(exec)
	case LadoTaskIntegrating:
		item.Kind, item.Since = LadoAttentionIntegrating, stage(LadoTimingIntegrationApproved)
		switch reason {
		case LadoIntegratingMergeWaiting, LadoIntegratingMergeBlocked, LadoIntegratingMergeFailed:
			item.Kind = LadoAttentionMerge
		}
	case LadoTaskCompleted:
		if !exec.SettledAt.IsZero() && now.Sub(exec.SettledAt) > LadoAttentionRecentFor {
			return LadoAttentionItem{}, false
		}
		item.Kind, item.Since = LadoAttentionCompleted, exec.SettledAt
	default:
		return LadoAttentionItem{}, false
	}
	if current && state != LadoTaskRunning && state != LadoTaskFailed {
		item.SessionID = exec.SessionID
		item.PRs = ladoAttentionPRs(exec, state == LadoTaskCompleted)
	}
	return item, true
}

// planComingItem is the item of a task whose new plan is on its way: its
// plan worker waits for its turn, or writes the plan.
func (t LadoTask) planComingItem(item LadoAttentionItem) LadoAttentionItem {
	r := t.Plan.Request
	item.Kind, item.Reason, item.Since = LadoAttentionPlanWriting, "", r.RequestedAt
	if !t.openPlanWorker() {
		return item
	}
	if phase := r.WorkerPhase(); phase == LadoPlanPhaseWaiting {
		item.Kind, item.Reason = LadoAttentionPlanWaiting, r.WaitingReason
	} else {
		item.Reason, item.Since, item.SessionID = string(phase), r.WorkerStartedAt, r.WorkerSession()
	}
	return item
}

// NewLadoAttentionItem is an item of kind about the task, with its issue,
// state and lane; the caller fills in the rest.
func NewLadoAttentionItem(t LadoTask, kind LadoAttentionKind, now time.Time) LadoAttentionItem {
	state, reason := t.stateAt(now)
	item := LadoAttentionItem{
		Kind: kind, TaskID: t.ID, IssueRef: t.IssueRef, Title: t.Issue.Title, IssueURL: t.Issue.URL,
		State: state, Reason: reason, Lane: LadoTaskLaneAt(t, now),
	}
	if id, err := ParseLadoIssueRef(t.IssueRef); err == nil {
		item.IssueNumber = LadoIssueNumber(id)
	}
	return item
}

// ladoAttentionPRs are the run's pull requests an item names: its open ones,
// or with merged, the merged ones.
func ladoAttentionPRs(e LadoExecution, merged bool) []LadoAttentionPR {
	var prs []LadoAttentionPR
	for _, pr := range e.TrackedPRs() {
		if pr.PR.URL == "" || pr.PR.Closed || pr.PR.Merged != merged {
			continue
		}
		number := pr.PR.Number
		if number <= 0 {
			number = ladoTrailingNumber(pr.PR.URL)
		}
		prs = append(prs, LadoAttentionPR{Number: number, URL: pr.PR.URL})
	}
	return prs
}

// ladoNoCIResult reports whether an open PR of the run waits at its current
// head with no CI result though its repository runs CI.
func ladoNoCIResult(e LadoExecution) bool {
	for _, pr := range e.TrackedPRs() {
		if !pr.PR.Merged && !pr.PR.Closed && pr.Verification.HeadSHA == pr.PR.HeadSHA && pr.Verification.CINotReported {
			return true
		}
	}
	return false
}

// LadoAttention is what a project's LADO work needs from the developer, what
// runs and what completed lately, as of ComputedAt.
type LadoAttention struct {
	ProjectID  ProjectID
	ComputedAt time.Time
	// Archived says the project is archived: it has no lists then.
	Archived bool
	// LadoMode says the project runs in LADO mode. With it off the app shows
	// no lanes, but the lists still tell what LADO's tasks wait for.
	LadoMode   bool
	Human      []LadoAttentionItem
	InProgress []LadoAttentionItem
	Recent     []LadoAttentionItem
	// Lanes counts the tasks in each lane.
	Lanes map[LadoLane]int
}

// Add puts an item in its list.
func (a *LadoAttention) Add(item LadoAttentionItem) {
	switch item.Group() {
	case LadoAttentionHuman:
		a.Human = append(a.Human, item)
	case LadoAttentionProgress:
		a.InProgress = append(a.InProgress, item)
	default:
		a.Recent = append(a.Recent, item)
	}
}

// Sort orders each list by kind, as LadoAttentionKinds lists them, then the
// oldest first, then by issue number.
func (a *LadoAttention) Sort() {
	order := func(k LadoAttentionKind) int { return slices.Index(LadoAttentionKinds, k) }
	less := func(x, y LadoAttentionItem) int {
		if d := order(x.Kind) - order(y.Kind); d != 0 {
			return d
		}
		switch {
		case x.Since.IsZero() != y.Since.IsZero():
			if x.Since.IsZero() {
				return 1
			}
			return -1
		case !x.Since.Equal(y.Since):
			return x.Since.Compare(y.Since)
		}
		if d := x.IssueNumber - y.IssueNumber; d != 0 {
			return d
		}
		return strings.Compare(string(x.TaskID), string(y.TaskID))
	}
	slices.SortStableFunc(a.Human, less)
	slices.SortStableFunc(a.InProgress, less)
	slices.SortStableFunc(a.Recent, less)
}

// The status line LADO puts after the notices it sends an orchestrator
// (agent-orchestrator-fork#46). Each notice line keeps LadoNoticeMaxRunes;
// the status line has its own cap, and names at most ladoStatusPerKind items
// of a kind, each title cut to ladoStatusTitleRunes.
const (
	LadoStatusMaxRunes    = 600
	LadoStatusPrefix      = "LADO 현황"
	LadoStatusNoHumanWork = "사람 할 일 없음"
	ladoStatusPerKind     = 3
	ladoStatusTitleRunes  = 30
	ladoStatusCut         = "… (전체: ao lado todo)"
	// LadoStatusUnreadable stands in for the status line when LADO could not
	// read the project's work.
	LadoStatusUnreadable = LadoStatusPrefix + ": 지금 읽지 못함 — ao lado todo 로 확인"
)

// StatusLine is the one line that sums the lists up as of ComputedAt, its
// time in loc: what waits for the developer, by kind, with the issues and
// pull requests; then how much runs, and what completed lately.
func (a LadoAttention) StatusLine(loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	head := LadoStatusPrefix + "(" + a.ComputedAt.In(loc).Format("15:04")
	if !a.LadoMode && !a.Archived {
		head += ", LADO 모드 꺼짐"
	}
	head += "): "
	if a.Archived {
		return head + "보관된 프로젝트 — LADO 작업 없음"
	}
	var parts []string
	if len(a.Human) == 0 {
		parts = append(parts, LadoStatusNoHumanWork)
	}
	for _, group := range groupLadoAttention(a.Human) {
		names := make([]string, 0, ladoStatusPerKind)
		for _, item := range group[:min(len(group), ladoStatusPerKind)] {
			names = append(names, item.statusName())
		}
		text := fmt.Sprintf("%s %d — %s", group[0].Kind.Label(), len(group), strings.Join(names, ", "))
		if extra := len(group) - ladoStatusPerKind; extra > 0 {
			text += fmt.Sprintf(" 외 %d건", extra)
		}
		parts = append(parts, text)
	}
	if len(a.InProgress) == 0 {
		parts = append(parts, "진행 중 없음")
	} else {
		counts := make([]string, 0, len(a.InProgress))
		for _, group := range groupLadoAttention(a.InProgress) {
			counts = append(counts, fmt.Sprintf("%s %d", group[0].Kind.Label(), len(group)))
		}
		parts = append(parts, "진행 중: "+strings.Join(counts, "·"))
	}
	if len(a.Recent) > 0 {
		numbers := make([]string, 0, len(a.Recent))
		for _, item := range a.Recent {
			numbers = append(numbers, item.issueLabel())
		}
		parts = append(parts, "24시간 안에 완료: "+strings.Join(numbers, ", "))
	}
	line := head + strings.Join(parts, " / ")
	if utf8.RuneCountInString(line) > LadoStatusMaxRunes {
		keep := LadoStatusMaxRunes - utf8.RuneCountInString(ladoStatusCut)
		line = string([]rune(line)[:keep]) + ladoStatusCut
	}
	return line
}

// groupLadoAttention splits a sorted list into runs of one kind.
func groupLadoAttention(items []LadoAttentionItem) [][]LadoAttentionItem {
	var groups [][]LadoAttentionItem
	for _, item := range items {
		if n := len(groups); n > 0 && groups[n-1][0].Kind == item.Kind {
			groups[n-1] = append(groups[n-1], item)
			continue
		}
		groups = append(groups, []LadoAttentionItem{item})
	}
	return groups
}

// statusName names the item in the status line as LADO's notices name a
// task (agent-orchestrator-fork#47): "이슈 #12 (PR #41)", "MR !41" for a
// GitLab merge request, the task id without either, then its title cut short.
func (i LadoAttentionItem) statusName() string {
	changes := make([]string, 0, len(i.PRs))
	for _, pr := range i.PRs {
		if pr.Number > 0 {
			changes = append(changes, ladoChangeRequestRef(pr.URL, pr.Number))
		}
	}
	name := ladoTaskRef(i.IssueNumber, changes)
	if name == "" {
		name = string(i.TaskID)
	}
	if title := strings.TrimSpace(i.Title); title != "" {
		if utf8.RuneCountInString(title) > ladoStatusTitleRunes {
			title = string([]rune(title)[:ladoStatusTitleRunes-1]) + "…"
		}
		name += " " + title
	}
	if i.NoCIResult {
		name += " (CI 결과 없음)"
	}
	return name
}

// issueLabel is "이슈 #N", or the task id for a task without an issue number.
func (i LadoAttentionItem) issueLabel() string {
	if i.IssueNumber > 0 {
		return "이슈 #" + strconv.Itoa(i.IssueNumber)
	}
	return string(i.TaskID)
}

// LadoAwaitingWorker is a running worker of a LADO task that waits for the
// developer: its session has an open needs_input notification, which AO
// raises for a session it shows waiting_input or blocked and the LADO watch
// for a worker that rests after asking or stays quiet past the project's
// await time (LadoWatchSettings.AwaitMinutes). Since is when the oldest such
// notification was raised.
type LadoAwaitingWorker struct {
	TaskID    LadoTaskID
	SessionID SessionID
	Role      string
	Since     time.Time
}
