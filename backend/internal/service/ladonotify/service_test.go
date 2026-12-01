package ladonotify

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

var t0 = time.Date(2026, 10, 28, 9, 0, 0, 0, time.UTC)

// fakeStore is the outbox and the facts, in memory.
type fakeStore struct {
	mu        sync.Mutex
	adds      int
	since     time.Time
	notices   []domain.LadoOrchestratorNotice
	requests  []domain.LadoPlanRequestNoticeFact
	revisions []domain.LadoPlanRevisionNoticeFact
	tasks     map[domain.ProjectID][]domain.LadoTask
	alerts    []domain.LadoAlert
	// alertsSince is the time the last alert read started from.
	alertsSince time.Time
}

func (f *fakeStore) LadoNoticeSince(context.Context) (time.Time, error) { return f.since, nil }

func (f *fakeStore) AddLadoOrchestratorNotice(_ context.Context, n domain.LadoOrchestratorNotice) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.adds++
	for _, have := range f.notices {
		if have.Key == n.Key {
			return false, nil
		}
	}
	n.ID = int64(len(f.notices) + 1)
	f.notices = append(f.notices, n)
	return true, nil
}

func (f *fakeStore) ListWaitingLadoOrchestratorNotices(context.Context) ([]domain.LadoOrchestratorNotice, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.LadoOrchestratorNotice
	for _, n := range f.notices {
		if n.SentAt.IsZero() && n.DroppedAt.IsZero() {
			out = append(out, n)
		}
	}
	return out, nil
}

func (f *fakeStore) mark(ids []int64, edit func(*domain.LadoOrchestratorNotice)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.notices {
		if slices.Contains(ids, f.notices[i].ID) {
			edit(&f.notices[i])
		}
	}
}

func (f *fakeStore) MarkLadoOrchestratorNoticesSent(_ context.Context, ids []int64, to domain.SessionID, at time.Time) error {
	f.mark(ids, func(n *domain.LadoOrchestratorNotice) { n.SentAt, n.SentTo = at, to })
	return nil
}

func (f *fakeStore) DropLadoOrchestratorNotices(_ context.Context, ids []int64, at time.Time) error {
	f.mark(ids, func(n *domain.LadoOrchestratorNotice) { n.DroppedAt = at })
	return nil
}

func (f *fakeStore) ListLadoPlanRequestNoticeFacts(context.Context, time.Time) ([]domain.LadoPlanRequestNoticeFact, error) {
	return f.requests, nil
}

func (f *fakeStore) ListLadoPlanRevisionNoticeFacts(context.Context, time.Time) ([]domain.LadoPlanRevisionNoticeFact, error) {
	return f.revisions, nil
}

func (f *fakeStore) ListLadoProjectsWithRunsSince(context.Context, time.Time) ([]domain.ProjectID, error) {
	var out []domain.ProjectID
	for id := range f.tasks {
		out = append(out, id)
	}
	slices.Sort(out)
	return out, nil
}

func (f *fakeStore) ListLadoTasks(_ context.Context, id domain.ProjectID, _ bool) ([]domain.LadoTask, error) {
	return f.tasks[id], nil
}

func (f *fakeStore) ListLadoAlertsSince(_ context.Context, since time.Time) ([]domain.LadoAlert, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.alertsSince = since
	var out []domain.LadoAlert
	for _, a := range f.alerts {
		if !a.CreatedAt.Before(since) {
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *fakeStore) texts(sent bool) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, n := range f.notices {
		if !n.SentAt.IsZero() == sent && n.DroppedAt.IsZero() {
			out = append(out, n.Text)
		}
	}
	return out
}

// fakeOrchestrators is one project's orchestrator, or none.
type fakeOrchestrators struct {
	mu       sync.Mutex
	live     bool
	activity domain.ActivityState
	sent     []string
	asked    int
}

func (f *fakeOrchestrators) Orchestrator(context.Context, domain.ProjectID) (domain.SessionID, domain.ActivityState, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	return "demo-orchestrator-1", f.activity, f.live, nil
}

func (f *fakeOrchestrators) Send(_ context.Context, _ domain.SessionID, message string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, message)
	return nil
}

type fixture struct {
	store *fakeStore
	orch  *fakeOrchestrators
	svc   *Service
	now   time.Time
}

func newFixture() *fixture {
	f := &fixture{store: &fakeStore{since: t0, tasks: map[domain.ProjectID][]domain.LadoTask{}}, orch: &fakeOrchestrators{live: true, activity: domain.ActivityIdle}, now: t0.Add(time.Hour)}
	f.svc = New(Deps{Store: f.store, Orchestrators: f.orch, Clock: func() time.Time { return f.now }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	return f
}

func (f *fixture) tick(t *testing.T) {
	t.Helper()
	if err := f.svc.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
}

// Each kind of event gives one line, once, and none tells of an event from
// before notices started, of a request to an orchestrator, or of a request
// a newer one replaced.
func TestTickQueuesOneLinePerEvent(t *testing.T) {
	f := newFixture()
	ref := domain.IssueID("github:acme/demo#27")
	f.store.requests = []domain.LadoPlanRequestNoticeFact{
		{ID: "r-1", ProjectID: "demo", IssueRef: ref, Kind: domain.LadoPlanRequestWorker, RequestedAt: t0.Add(time.Minute), WorkerStartedAt: t0.Add(time.Minute)},
		{ID: "r-2", ProjectID: "demo", IssueRef: ref, Kind: domain.LadoPlanRequestWorker, RequestedAt: t0.Add(2 * time.Minute), WorkerStartedAt: t0.Add(2 * time.Minute), FailedAt: t0.Add(3 * time.Minute), FailureCode: domain.LadoPlanWorkerTimedOut},
		{ID: "r-3", ProjectID: "demo", IssueRef: ref, Kind: domain.LadoPlanRequestWorker, RequestedAt: t0.Add(-time.Hour), FailedAt: t0.Add(4 * time.Minute), FailureCode: domain.LadoPlanRequestReplaced},
		{ID: "r-4", ProjectID: "demo", IssueRef: ref, Kind: domain.LadoPlanRequestOrchestrator, RequestedAt: t0.Add(5 * time.Minute)},
	}
	f.store.revisions = []domain.LadoPlanRevisionNoticeFact{{TaskID: "lado-task-1", ProjectID: "demo", IssueRef: ref, Number: 2, CreatedAt: t0.Add(6 * time.Minute)}}
	f.store.tasks["demo"] = []domain.LadoTask{
		{ID: "lado-task-1", ProjectID: "demo", IssueRef: ref, Execution: domain.LadoExecution{
			SessionID: "demo-9", StartedAt: t0.Add(7 * time.Minute), PR: domain.LadoExecutionPR{URL: "https://github.com/acme/demo/pull/41", Merged: true},
		}},
		{ID: "lado-task-2", ProjectID: "demo", IssueRef: "github:acme/demo#28", Execution: domain.LadoExecution{
			SessionID: "demo-10", StartedAt: t0.Add(8 * time.Minute), SessionTerminated: true,
		}},
		{ID: "lado-task-3", ProjectID: "demo", IssueRef: "github:acme/demo#29", Queue: domain.LadoQueueEntry{ID: "q-1", FailedAt: t0.Add(9 * time.Minute)}},
		{ID: "lado-task-4", ProjectID: "demo", IssueRef: "github:acme/demo#30", Execution: domain.LadoExecution{SessionID: "demo-old", StartedAt: t0.Add(-time.Hour)}},
	}
	f.orch.live = false
	f.tick(t)
	adds := f.store.adds
	// The next tick reads the same facts and writes nothing.
	f.tick(t)
	if f.store.adds != adds {
		t.Fatalf("the second tick wrote %d notices again", f.store.adds-adds)
	}
	got := f.store.texts(false)
	want := []string{
		"LADO 알림: 이슈 #27 계획 요청 접수 — 계획 워커가 씁니다",
		"LADO 알림: 이슈 #27 계획 요청 접수 — 계획 워커가 씁니다",
		"LADO 알림: 이슈 #27 계획 실패: 시간 초과",
		"LADO 알림: 이슈 #27 계획 리비전 2 — 칸반에서 확인",
		"LADO 알림: 이슈 #27 실행 시작",
		"LADO 알림: 이슈 #27 PR #41 열림",
		"LADO 알림: 이슈 #27 (PR #41) 완료",
		"LADO 알림: 이슈 #28 실행 시작",
		"LADO 알림: 이슈 #28 실행 실패: PR 없이 끝남",
		"LADO 알림: 이슈 #29 실행 실패: 워커를 띄우지 못함",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("notices =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Without a live orchestrator nothing goes, and none is started.
	f.now = f.now.Add(quietFor)
	f.tick(t)
	if f.orch.asked != 1 || len(f.orch.sent) != 0 || len(f.store.texts(false)) != len(want) {
		t.Fatalf("asked %d, sent %d; want the orchestrator looked up once and the notices kept", f.orch.asked, len(f.orch.sent))
	}
}

// A plan request's line says what became of it as the plan loop left it: a
// worker that waits for its turn is not said to write
// (agent-orchestrator-fork#46), a request the loop has not taken yet is not
// said to wait for a slot, and a request that failed before its worker
// started only says it was taken, its failure having its own line.
func TestTickTellsWhetherAPlanWorkerStarted(t *testing.T) {
	f := newFixture()
	ref := domain.IssueID("github:acme/demo#27")
	f.store.requests = []domain.LadoPlanRequestNoticeFact{
		{ID: "r-1", ProjectID: "demo", IssueRef: ref, Kind: domain.LadoPlanRequestWorker, RequestedAt: t0.Add(time.Minute), WaitingReason: domain.LadoPlanWaitingCapacity},
		{ID: "r-2", ProjectID: "demo", IssueRef: "github:acme/demo#28", Kind: domain.LadoPlanRequestWorker, RequestedAt: t0.Add(2 * time.Minute)},
		{ID: "r-3", ProjectID: "demo", IssueRef: "github:acme/demo#29", Kind: domain.LadoPlanRequestWorker, RequestedAt: t0.Add(3 * time.Minute), FailedAt: t0.Add(4 * time.Minute), FailureCode: domain.LadoPlanWorkerSpawnFailed},
		{ID: "r-4", ProjectID: "demo", IssueRef: "github:acme/demo#30", Kind: domain.LadoPlanRequestWorker, RequestedAt: t0.Add(5 * time.Minute), WorkerStartedAt: t0.Add(6 * time.Minute)},
	}
	f.orch.live = false
	f.tick(t)
	want := []string{
		"LADO 알림: 이슈 #27 계획 요청 접수 — 자리 대기(계획 작업 자리가 모두 참), 계획 워커는 아직 안 뜸",
		"LADO 알림: 이슈 #28 계획 요청 접수 — 계획 워커는 아직 안 뜸",
		"LADO 알림: 이슈 #29 계획 요청 접수",
		"LADO 알림: 이슈 #29 계획 실패: 계획 워커가 뜨지 못함",
		"LADO 알림: 이슈 #30 계획 요청 접수 — 계획 워커가 씁니다",
	}
	if got := f.store.texts(false); !slices.Equal(got, want) {
		t.Fatalf("notices =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// fakeStatus sums a project's work up as att does, or fails.
type fakeStatus struct {
	mu    sync.Mutex
	att   domain.LadoAttention
	err   error
	asked []domain.ProjectID
}

func (f *fakeStatus) StatusLine(_ context.Context, projectID domain.ProjectID) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, projectID)
	if f.err != nil {
		return "", f.err
	}
	return f.att.StatusLine(time.FixedZone("KST", 9*3600)), nil
}

// The message to an idle orchestrator ends with the project's status line as
// of sending, «사람 할 일 없음» when nothing waits for the developer, and a
// line that says LADO could not read it when it fails
// (agent-orchestrator-fork#46).
func TestSentNoticesEndWithTheStatusLine(t *testing.T) {
	ref := domain.IssueID("github:acme/demo#27")
	revision := func(n int, at time.Time) domain.LadoPlanRevisionNoticeFact {
		return domain.LadoPlanRevisionNoticeFact{TaskID: "lado-task-1", ProjectID: "demo", IssueRef: ref, Number: n, CreatedAt: at}
	}
	f := newFixture()
	status := &fakeStatus{att: domain.LadoAttention{ProjectID: "demo", ComputedAt: t0, LadoMode: true}}
	f.svc.SetStatus(status)
	f.store.revisions = []domain.LadoPlanRevisionNoticeFact{revision(1, t0.Add(time.Minute))}
	f.tick(t)
	f.now = f.now.Add(quietFor)
	f.tick(t)
	want := "LADO 알림: 이슈 #27 계획 리비전 1 — 칸반에서 확인\nLADO 현황(18:00): 사람 할 일 없음 / 진행 중 없음"
	if len(f.orch.sent) != 1 || f.orch.sent[0] != want {
		t.Fatalf("sent = %q, want %q", f.orch.sent, want)
	}
	if !slices.Equal(status.asked, []domain.ProjectID{"demo"}) {
		t.Fatalf("status asked for %v, want demo once", status.asked)
	}

	status.att.Human = []domain.LadoAttentionItem{{Kind: domain.LadoAttentionPlanApproval, TaskID: "lado-task-1", IssueNumber: 27, Title: "로그인 추가"}}
	f.store.revisions = append(f.store.revisions, revision(2, f.now))
	f.tick(t)
	f.now = f.now.Add(quietFor)
	f.tick(t)
	want = "LADO 알림: 이슈 #27 계획 리비전 2 — 칸반에서 확인\nLADO 현황(18:00): 계획 승인 대기 1 — 이슈 #27 로그인 추가 / 진행 중 없음"
	if len(f.orch.sent) != 2 || f.orch.sent[1] != want {
		t.Fatalf("sent = %q, want %q last", f.orch.sent, want)
	}

	status.err = errors.New("database is locked")
	f.store.revisions = append(f.store.revisions, revision(3, f.now))
	f.tick(t)
	f.now = f.now.Add(quietFor)
	f.tick(t)
	want = "LADO 알림: 이슈 #27 계획 리비전 3 — 칸반에서 확인\n" + domain.LadoStatusUnreadable
	if len(f.orch.sent) != 3 || f.orch.sent[2] != want {
		t.Fatalf("sent = %q, want %q last", f.orch.sent, want)
	}
	// Nothing to send asks for no status.
	asked := len(status.asked)
	f.now = f.now.Add(quietFor)
	f.tick(t)
	if len(status.asked) != asked || len(f.orch.sent) != 3 {
		t.Fatalf("an empty outbox asked for the status (%d) or sent (%d)", len(status.asked)-asked, len(f.orch.sent))
	}
}

// A task run in parts tells its start when its parts run starts, before any
// worker that can open its pull request exists, and its integration worker's
// start as the integration, not as a second start. A parts run from before
// notices started tells nothing.
func TestTickTellsAPartsRunStartAndItsIntegration(t *testing.T) {
	f := newFixture()
	f.store.tasks["demo"] = []domain.LadoTask{
		{ID: "lado-task-5", ProjectID: "demo", IssueRef: "github:acme/demo#31",
			Queue: domain.LadoQueueEntry{ID: "q-5", PartsStartedAt: t0.Add(time.Minute)},
			Parts: domain.LadoTaskPartsSummary{Total: 4},
		},
		{ID: "lado-task-6", ProjectID: "demo", IssueRef: "github:acme/demo#32",
			Queue: domain.LadoQueueEntry{ID: "q-6", PartsStartedAt: t0.Add(2 * time.Minute)},
			Parts: domain.LadoTaskPartsSummary{Total: 2, Merged: 2},
			Execution: domain.LadoExecution{
				SessionID: "demo-12", Role: domain.LadoRoleIntegration, StartedAt: t0.Add(20 * time.Minute),
				PR: domain.LadoExecutionPR{URL: "https://github.com/acme/demo/pull/44"},
			},
		},
		{ID: "lado-task-7", ProjectID: "demo", IssueRef: "github:acme/demo#33",
			Queue: domain.LadoQueueEntry{ID: "q-7", PartsStartedAt: t0.Add(3 * time.Minute)},
		},
		{ID: "lado-task-8", ProjectID: "demo", IssueRef: "github:acme/demo#34",
			Queue: domain.LadoQueueEntry{ID: "q-8", PartsStartedAt: t0.Add(-time.Hour)},
			Parts: domain.LadoTaskPartsSummary{Total: 3},
		},
	}
	f.orch.live = false
	f.tick(t)
	adds := f.store.adds
	f.tick(t)
	if f.store.adds != adds {
		t.Fatalf("the second tick wrote %d notices again", f.store.adds-adds)
	}
	got := f.store.texts(false)
	want := []string{
		"LADO 알림: 이슈 #31 실행 시작 (파트 4개)",
		"LADO 알림: 이슈 #32 실행 시작 (파트 2개)",
		"LADO 알림: 이슈 #32 통합 시작",
		"LADO 알림: 이슈 #32 PR #44 열림",
		"LADO 알림: 이슈 #33 실행 시작 (파트로 나눔)",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("notices =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Notices wait while the orchestrator works and go together, in one message
// of their lines only, once it is idle and no new one came for a while.
func TestNoticesWaitForAnIdleOrchestratorAndGoTogether(t *testing.T) {
	f := newFixture()
	ref := domain.IssueID("github:acme/demo#27")
	f.store.requests = []domain.LadoPlanRequestNoticeFact{{ID: "r-1", ProjectID: "demo", IssueRef: ref, Kind: domain.LadoPlanRequestWorker, RequestedAt: t0.Add(time.Minute), WorkerStartedAt: t0.Add(time.Minute)}}
	f.store.revisions = []domain.LadoPlanRevisionNoticeFact{{TaskID: "lado-task-1", ProjectID: "demo", IssueRef: ref, Number: 1, CreatedAt: t0.Add(2 * time.Minute)}}
	f.orch.activity = domain.ActivityActive
	f.tick(t)
	f.now = f.now.Add(time.Minute)
	f.tick(t)
	if len(f.orch.sent) != 0 {
		t.Fatalf("sent %q while the orchestrator works", f.orch.sent)
	}
	f.orch.activity = domain.ActivityIdle
	f.tick(t)
	if len(f.orch.sent) != 1 || f.orch.sent[0] != "LADO 알림: 이슈 #27 계획 요청 접수 — 계획 워커가 씁니다\nLADO 알림: 이슈 #27 계획 리비전 1 — 칸반에서 확인" {
		t.Fatalf("sent = %q", f.orch.sent)
	}
	if len(f.store.texts(true)) != 2 {
		t.Fatal("the sent notices are not marked")
	}
	f.tick(t)
	if len(f.orch.sent) != 1 {
		t.Fatal("notices went twice")
	}

	// A fresh notice waits for a quiet moment, so a burst goes together.
	f.store.revisions = append(f.store.revisions, domain.LadoPlanRevisionNoticeFact{TaskID: "lado-task-1", ProjectID: "demo", IssueRef: ref, Number: 2, CreatedAt: f.now})
	f.tick(t)
	if len(f.orch.sent) != 1 {
		t.Fatal("a fresh notice went at once")
	}
	f.now = f.now.Add(quietFor)
	f.tick(t)
	if len(f.orch.sent) != 2 || f.orch.sent[1] != "LADO 알림: 이슈 #27 계획 리비전 2 — 칸반에서 확인" {
		t.Fatalf("sent = %q", f.orch.sent)
	}
}

// Without an orchestrator, notices wait a day at most, and only the newest
// twenty of a project.
func TestNoticesNobodyTakesAreDropped(t *testing.T) {
	f := newFixture()
	f.orch.live = false
	for i := range 25 {
		f.store.requests = append(f.store.requests, domain.LadoPlanRequestNoticeFact{
			ID: domain.LadoPlanRequestID("r-" + string(rune('a'+i))), ProjectID: "demo", IssueRef: domain.IssueID("github:acme/demo#" + string(rune('1'+i%9))),
			Kind: domain.LadoPlanRequestWorker, RequestedAt: t0.Add(time.Duration(i) * time.Minute),
		})
	}
	f.tick(t)
	if waiting := f.store.texts(false); len(waiting) != domain.LadoNoticeMaxPending {
		t.Fatalf("%d notices wait, want %d", len(waiting), domain.LadoNoticeMaxPending)
	}
	f.now = f.now.Add(domain.LadoNoticeKeep + time.Minute)
	f.tick(t)
	if waiting := f.store.texts(false); len(waiting) != 0 {
		t.Fatalf("%d notices still wait after a day", len(waiting))
	}
	f.orch.live = true
	f.tick(t)
	if len(f.orch.sent) != 0 {
		t.Fatalf("dropped notices were sent: %q", f.orch.sent)
	}
}

// Each new watch alert row becomes one notice of its one line, once; a
// notice for it is never queued again, and an alert older than a day is not
// read.
func TestTickMovesWatchAlertsToTheOutboxOnce(t *testing.T) {
	f := newFixture()
	f.orch.live = false
	f.now = t0.Add(48 * time.Hour)
	ref := domain.IssueID("github:acme/demo#42")
	f.store.alerts = []domain.LadoAlert{
		{ID: 1, TaskID: "lado-task-1", ProjectID: "demo", IssueRef: ref, Kind: domain.LadoAlertTaskCost, Level: 1, Value: 120_00, Threshold: 100_00, CreatedAt: f.now.Add(-time.Minute)},
		{ID: 2, TaskID: "lado-task-1", SessionID: "demo-7", ProjectID: "demo", IssueRef: ref, Kind: domain.LadoAlertSessionCompactions, Level: 1, Value: 3, Threshold: 3, CreatedAt: f.now.Add(-time.Minute)},
		{ID: 3, TaskID: "lado-task-1", ProjectID: "demo", IssueRef: ref, Kind: domain.LadoAlertTaskCost, Level: 1, CreatedAt: f.now.Add(-30 * time.Hour)},
	}
	f.tick(t)
	if want := f.now.Add(-domain.LadoNoticeKeep); !f.store.alertsSince.Equal(want) {
		t.Fatalf("alerts read from %v, want %v", f.store.alertsSince, want)
	}
	adds := f.store.adds
	f.tick(t)
	if f.store.adds != adds {
		t.Fatalf("the second tick queued %d alert notices again", f.store.adds-adds)
	}
	got := f.store.texts(false)
	want := []string{
		"LADO 알림: 이슈 #42 작업 비용 추정 $120.00, 기준 $100.00 넘음",
		"LADO 알림: 이슈 #42 세션 demo-7 compact 3번(기준 3번) — 파트를 다시 쪼갤지 확인하세요",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("notices =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, n := range f.store.notices {
		if n.ProjectID != "demo" || !strings.HasPrefix(n.Key, "alert:") {
			t.Fatalf("notice %+v, want project demo and an alert key", n)
		}
	}
}

// A run whose PR waits for its integration approval tells so once per head:
// a newer head waiting again tells again, and an approved head tells
// nothing more.
func TestTickTellsAnIntegrationWaitOncePerHead(t *testing.T) {
	f := newFixture()
	ref := domain.IssueID("github:acme/demo#31")
	waiting := func(head string, approved bool) []domain.LadoTask {
		return []domain.LadoTask{{ID: "lado-task-1", ProjectID: "demo", IssueRef: ref, Execution: domain.LadoExecution{
			SessionID: "demo-9", StartedAt: t0.Add(time.Minute),
			PR:           domain.LadoExecutionPR{URL: "https://github.com/acme/demo/pull/41", HeadSHA: head},
			Verification: domain.LadoExecutionVerification{HeadSHA: head, Outcome: domain.LadoVerifyPass},
			Integration:  domain.LadoExecutionIntegration{HeadApproved: approved},
		}}}
	}
	f.orch.live = false
	f.store.tasks["demo"] = waiting("aaa", false)
	f.tick(t)
	f.tick(t)
	f.store.tasks["demo"] = waiting("bbb", false)
	f.tick(t)
	f.store.tasks["demo"] = waiting("bbb", true)
	f.tick(t)
	got := f.store.texts(false)
	want := []string{
		"LADO 알림: 이슈 #31 실행 시작",
		"LADO 알림: 이슈 #31 PR #41 열림",
		"LADO 알림: 이슈 #31 (PR #41) 통합 승인 대기 — 칸반에서 승인",
		"LADO 알림: 이슈 #31 (PR #41) 통합 승인 대기 — 칸반에서 승인",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("notices =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A head that waits with no CI result though its repository runs CI says so
// in the notice (agent-orchestrator-fork#22); a merged PR's record does not.
func TestTickTellsAnIntegrationWaitWithoutCIResults(t *testing.T) {
	f := newFixture()
	ref := domain.IssueID("github:acme/demo#32")
	waiting := func(head string, noCI, merged bool) []domain.LadoTask {
		return []domain.LadoTask{{ID: "lado-task-2", ProjectID: "demo", IssueRef: ref, Execution: domain.LadoExecution{
			SessionID: "demo-10", StartedAt: t0.Add(time.Minute),
			PR:           domain.LadoExecutionPR{URL: "https://github.com/acme/demo/pull/42", HeadSHA: head, Merged: merged},
			Verification: domain.LadoExecutionVerification{HeadSHA: head, Outcome: domain.LadoVerifyConfirm, CINotReported: noCI},
		}}}
	}
	f.orch.live = false
	f.store.tasks["demo"] = waiting("aaa", true, false)
	f.tick(t)
	f.store.tasks["demo"] = waiting("bbb", false, false)
	f.tick(t)
	got := f.store.texts(false)
	want := []string{
		"LADO 알림: 이슈 #32 실행 시작",
		"LADO 알림: 이슈 #32 PR #42 열림",
		"LADO 알림: 이슈 #32 (PR #42) 통합 승인 대기 (CI 결과 없음) — 칸반에서 확인 후 승인",
		"LADO 알림: 이슈 #32 (PR #42) 통합 승인 대기 — 칸반에서 승인",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("notices =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if noCIResult(waiting("ccc", true, true)[0].Execution) {
		t.Fatal("a merged PR waits without CI results")
	}
}
