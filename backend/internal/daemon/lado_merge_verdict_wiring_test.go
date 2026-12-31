package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/cdc"
	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/lifecycle"
	"github.com/aoagents/agent-orchestrator/backend/internal/notify"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladodbchange"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoverify"
	sessionsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/session"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/ladoblob"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
	"github.com/aoagents/agent-orchestrator/backend/pkg/contract"
)

type fakeLadoMergeLifecycle struct {
	resolveFails int
	resolved     chan []domain.SessionID
	rejudged     chan []domain.SessionID
}

func (f *fakeLadoMergeLifecycle) ResolveHeldLadoMerges(_ context.Context, ids []domain.SessionID) error {
	if f.resolveFails > 0 {
		f.resolveFails--
		return errors.New("database is locked")
	}
	f.resolved <- ids
	return nil
}

func (f *fakeLadoMergeLifecycle) RejudgeLadoMerge(_ context.Context, ids []domain.SessionID) error {
	f.rejudged <- ids
	return nil
}

type fakeLadoMergeExecutions struct {
	mu    sync.Mutex
	fails int
	calls int
	ids   []domain.SessionID
}

func (f *fakeLadoMergeExecutions) ListLadoExecutionsToVerify(context.Context, int) ([]domain.LadoExecution, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.fails > 0 {
		f.fails--
		return nil, errors.New("database is locked")
	}
	out := make([]domain.LadoExecution, 0, len(f.ids))
	for _, id := range f.ids {
		out = append(out, domain.LadoExecution{SessionID: id})
	}
	return out, nil
}

func ladoMergeEvent(t *testing.T, payload map[string]any) cdc.Event {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return cdc.Event{Type: cdc.EventSessionUpdated, ProjectID: "p1", Payload: raw}
}

func receiveSessionIDs(t *testing.T, ch <-chan []domain.SessionID) []domain.SessionID {
	t.Helper()
	select {
	case ids := <-ch:
		out := slices.Clone(ids)
		slices.Sort(out)
		return out
	case <-time.After(5 * time.Second):
		t.Fatal("no call within 5s")
		return nil
	}
}

func startLadoMergeNotices(t *testing.T, n *ladoMergeNotices) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := n.Start(ctx)
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

func TestLadoMergeNoticesStartupPassRetriesUntilItResolves(t *testing.T) {
	lc := &fakeLadoMergeLifecycle{resolveFails: 1, resolved: make(chan []domain.SessionID, 4), rejudged: make(chan []domain.SessionID, 4)}
	executions := &fakeLadoMergeExecutions{fails: 2, ids: []domain.SessionID{"lado-2", "lado-1", "lado-2"}}
	startLadoMergeNotices(t, newLadoMergeNotices(lc, executions, time.Millisecond, slog.New(slog.DiscardHandler)))

	if got := receiveSessionIDs(t, lc.resolved); !slices.Equal(got, []domain.SessionID{"lado-1", "lado-2"}) {
		t.Fatalf("startup pass resolved %v, want each execution session once", got)
	}
	executions.mu.Lock()
	calls := executions.calls
	executions.mu.Unlock()
	if calls != 4 {
		t.Fatalf("executions read %d times, want 2 failed reads, 1 failed resolve and 1 success", calls)
	}
	select {
	case ids := <-lc.resolved:
		t.Fatalf("startup pass ran again for %v after it succeeded", ids)
	case <-time.After(20 * time.Millisecond):
	}
}

// A lado_execution change re-judges every open execution, with or without a
// session of its own: a PR that opens, moves or merges changes what waits
// behind an earlier task. A lado_db_change with a session re-judges that
// session alone; without one, every execution. Changes that queue before a
// pass are one pass.
func TestLadoMergeNoticesRejudgeSessionsOfLadoChanges(t *testing.T) {
	lc := &fakeLadoMergeLifecycle{resolved: make(chan []domain.SessionID, 4), rejudged: make(chan []domain.SessionID, 4)}
	executions := &fakeLadoMergeExecutions{ids: []domain.SessionID{"lado-3", "lado-1"}}
	n := newLadoMergeNotices(lc, executions, time.Hour, slog.New(slog.DiscardHandler))
	n.Observe(ladoMergeEvent(t, map[string]any{"kind": "lado_execution", "sessionId": "lado-1"}))
	n.Observe(ladoMergeEvent(t, map[string]any{"kind": "lado_db_change", "projectId": "p1", "sessionId": "lado-2", "op": "run"}))
	n.Observe(ladoMergeEvent(t, map[string]any{"kind": "lado_execution", "sessionId": "lado-1"}))
	n.Observe(ladoMergeEvent(t, map[string]any{"kind": "lado_execution", "sessionId": nil}))
	n.Observe(ladoMergeEvent(t, map[string]any{"kind": "lado_plan", "sessionId": "other"}))
	n.Observe(cdc.Event{Type: cdc.EventPRUpdated, SessionID: "pr-only"})
	startLadoMergeNotices(t, n)

	if got := receiveSessionIDs(t, lc.rejudged); !slices.Equal(got, []domain.SessionID{"lado-1", "lado-2", "lado-3"}) {
		t.Fatalf("re-judged %v, want the payload sessions and every execution session in one pass", got)
	}
	receiveSessionIDs(t, lc.resolved)

	changes := []struct {
		name    string
		payload map[string]any
		want    []domain.SessionID
	}{
		{"an execution change of an open execution", map[string]any{"kind": "lado_execution", "sessionId": "lado-1"}, []domain.SessionID{"lado-1", "lado-3"}},
		{"an execution change of one that is no longer open", map[string]any{"kind": "lado_execution", "sessionId": "lado-9"}, []domain.SessionID{"lado-1", "lado-3", "lado-9"}},
		{"an execution change without a session", map[string]any{"kind": "lado_execution", "sessionId": nil}, []domain.SessionID{"lado-1", "lado-3"}},
		{"a database change of a session", map[string]any{"kind": "lado_db_change", "projectId": "p1", "sessionId": "lado-2", "op": "run"}, []domain.SessionID{"lado-2"}},
		{"a database change application without a session", map[string]any{"kind": "lado_db_change", "projectId": "p1", "sessionId": nil, "op": "application"}, []domain.SessionID{"lado-1", "lado-3"}},
		{"a database change run without a session", map[string]any{"kind": "lado_db_change", "projectId": "p1", "sessionId": nil, "op": "run"}, []domain.SessionID{"lado-1", "lado-3"}},
		{"database change settings", map[string]any{"kind": "lado_db_change", "projectId": "p1", "sessionId": nil, "op": "settings"}, []domain.SessionID{"lado-1", "lado-3"}},
	}
	for _, change := range changes {
		n.Observe(ladoMergeEvent(t, change.payload))
		if got := receiveSessionIDs(t, lc.rejudged); !slices.Equal(got, change.want) {
			t.Fatalf("%s re-judged %v, want %v", change.name, got, change.want)
		}
	}

	burst := &fakeLadoMergeLifecycle{resolved: make(chan []domain.SessionID, 4), rejudged: make(chan []domain.SessionID, 4)}
	coalesced := newLadoMergeNotices(burst, executions, time.Hour, slog.New(slog.DiscardHandler))
	coalesced.Observe(ladoMergeEvent(t, map[string]any{"kind": "lado_execution", "sessionId": "lado-3"}))
	coalesced.Observe(ladoMergeEvent(t, map[string]any{"kind": "lado_execution", "sessionId": nil}))
	coalesced.Observe(ladoMergeEvent(t, map[string]any{"kind": "lado_db_change", "projectId": "p1", "sessionId": nil, "op": "run"}))
	coalesced.Observe(ladoMergeEvent(t, map[string]any{"kind": "lado_db_change", "projectId": "p1", "sessionId": "lado-2", "op": "run"}))
	startLadoMergeNotices(t, coalesced)

	if got := receiveSessionIDs(t, burst.rejudged); !slices.Equal(got, []domain.SessionID{"lado-1", "lado-2", "lado-3"}) {
		t.Fatalf("queued changes re-judged %v, want each session once in one pass", got)
	}
	select {
	case ids := <-burst.rejudged:
		t.Fatalf("queued changes re-judged again for %v", ids)
	case <-time.After(20 * time.Millisecond):
	}
}

// 다음 원본 동기화가 daemon.go 의 훅을 빠뜨리면 여기서 드러난다(#115).
func TestDaemonKeepsLadoMergeVerdictWiring(t *testing.T) {
	src, err := os.ReadFile("daemon.go")
	if err != nil {
		t.Fatal(err)
	}
	hooks := []struct{ line, lost string }{
		{"ladoMergeNotices := wireLadoMergeVerdicts(store, ladoDBChanges, ladoVerify, sessionSvc, lcStack.LCM, log)", "a LADO session that cannot merge yet would look mergeable and be notified"},
		{"unsubscribeLadoMergeNotices := cdcPipe.Broadcaster.Subscribe(ladoMergeNotices.Observe)", "a LADO change would not re-judge the ready-to-merge notices"},
		{"ladoMergeNoticesDone := ladoMergeNotices.Start(ctx)", "no startup pass and no re-judge would run"},
		{"\n\tunsubscribeLadoMergeNotices()", "a change during shutdown would still queue a re-judge"},
		{"\n\t<-ladoMergeNoticesDone", "shutdown would not wait for a re-judge in progress"},
	}
	for _, hook := range hooks {
		if !strings.Contains(string(src), hook.line) {
			t.Errorf("daemon.go lost %q: %s", hook.line, hook.lost)
		}
	}
}

// ladoSessionFace is what the session list says of a session's delivery.
type ladoSessionFace struct {
	status, scm domain.SessionStatus
	column      domain.KanbanColumn
	display     domain.DisplayStatus
}

var (
	ladoMergeableFace = ladoSessionFace{status: domain.StatusMergeable, scm: domain.StatusMergeable, column: domain.KanbanReady, display: contract.DisplayMergeable}
	ladoOnHoldFace    = ladoSessionFace{status: domain.StatusPROpen, scm: domain.StatusPROpen, column: domain.KanbanValidating, display: domain.DisplayMergeOnHold}
)

// ladoVerdictSessions reads AO's session list of one store twice: wired has
// LADO's merge verdicts as the daemon wires them, upstream has none and says
// what the PR facts alone read as. notices are the re-judges the wiring
// returned, over AO's lifecycle manager, which writes its notifications to
// the store.
type ladoVerdictSessions struct {
	store           *sqlite.Store
	wired, upstream *sessionsvc.Service
	notices         *ladoMergeNotices
}

// wireLadoVerdictSessions wires LADO's merge verdicts into AO's session
// service and lifecycle manager over store with the daemon's
// wireLadoMergeVerdicts.
func wireLadoVerdictSessions(store *sqlite.Store, db *ladodbchange.Service, verify *ladoverify.Service) ladoVerdictSessions {
	wired := sessionsvc.NewWithDeps(sessionsvc.Deps{Store: store})
	lc := lifecycle.New(store, nil, lifecycle.WithNotificationSink(notify.New(notify.Deps{Store: store})))
	notices := wireLadoMergeVerdicts(store, db, verify, wired, lc, slog.New(slog.DiscardHandler))
	return ladoVerdictSessions{store: store, wired: wired, upstream: sessionsvc.NewWithDeps(sessionsvc.Deps{Store: store}), notices: notices}
}

// ladoFixtureVerdictSessions is wireLadoVerdictSessions over the store of a
// merge fixture, which keeps its verification service to itself: wireLadoWork
// builds one more over the same store.
func ladoFixtureVerdictSessions(t *testing.T, store *sqlite.Store, db *ladodbchange.Service) ladoVerdictSessions {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cfg := config.Config{DataDir: t.TempDir(), StateDir: t.TempDir()}
	lado := wireLadoWork(ctx, cfg, store, &recordingProjectCloner{}, ladoWorkDeps{}, slog.New(slog.DiscardHandler))
	return wireLadoVerdictSessions(store, db, lado.verify)
}

func ladoListedSession(t *testing.T, sessions *sessionsvc.Service, worker domain.SessionID) domain.Session {
	t.Helper()
	list, err := sessions.List(context.Background(), sessionsvc.ListFilter{ProjectID: "mer"})
	if err != nil {
		t.Fatalf("list the sessions: %v", err)
	}
	for _, session := range list {
		if session.ID == worker {
			return session
		}
	}
	t.Fatalf("the session list has no %s", worker)
	return domain.Session{}
}

func ladoFaceOf(session domain.Session) ladoSessionFace {
	return ladoSessionFace{status: session.Status, scm: session.SCMStatus, column: session.KanbanColumn, display: session.DisplayStatus}
}

// shows fails the test unless the session list carries verdict on worker's
// session and lowers it only when the verdict is not ready, where the PR
// facts alone read as Mergeable.
func (s ladoVerdictSessions) shows(t *testing.T, worker domain.SessionID, verdict domain.LadoMergeVerdict) {
	t.Helper()
	upstream := ladoListedSession(t, s.upstream, worker)
	if got := ladoFaceOf(upstream); got != ladoMergeableFace || upstream.LadoMerge != nil {
		t.Fatalf("without LADO's verdicts %s reads %+v with verdict %+v, want %+v and none", worker, got, upstream.LadoMerge, ladoMergeableFace)
	}
	want := ladoOnHoldFace
	if verdict.Ready {
		want = ladoMergeableFace
	}
	wired := ladoListedSession(t, s.wired, worker)
	if got := ladoFaceOf(wired); got != want {
		t.Errorf("%s reads %+v, want %+v", worker, got, want)
	}
	if wired.LadoMerge == nil || !reflect.DeepEqual(*wired.LadoMerge, verdict) {
		t.Errorf("%s carries the verdict %s, want %s", worker, ladoVerdictText(wired.LadoMerge), ladoVerdictText(&verdict))
	}
}

// readyToMerge are the PRs the open ready_to_merge notifications name,
// sorted.
func (s ladoVerdictSessions) readyToMerge(t *testing.T) []string {
	t.Helper()
	open, err := s.store.ListNotifications(context.Background(), domain.NotificationListUnresolved, time.Time{}, "", 100)
	if err != nil {
		t.Fatalf("list the notifications: %v", err)
	}
	var urls []string
	for _, n := range open {
		if n.Type == domain.NotificationReadyToMerge {
			urls = append(urls, n.PRURL)
		}
	}
	slices.Sort(urls)
	return urls
}

// notifiedOf hands the notices a lado_execution change of worker, as the
// change feed does, and waits until a ready_to_merge notification of pr is
// open.
func (s ladoVerdictSessions) notifiedOf(t *testing.T, worker domain.SessionID, pr domain.PullRequest) {
	t.Helper()
	s.notices.Observe(ladoMergeEvent(t, map[string]any{"kind": "lado_execution", "sessionId": string(worker)}))
	deadline := time.Now().Add(10 * time.Second)
	for !slices.Contains(s.readyToMerge(t), pr.URL) {
		if time.Now().After(deadline) {
			t.Fatalf("10s after a LADO change of %s the open ready_to_merge notifications name %v, want one of PR %d", worker, s.readyToMerge(t), pr.Number)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func ladoVerdictText(verdict *domain.LadoMergeVerdict) string {
	if verdict == nil {
		return "none"
	}
	data, err := json.Marshal(verdict)
	if err != nil {
		return err.Error()
	}
	return string(data)
}

// ladoVerdictPR is host's PR number of worker at head into main, as a host
// that calls it mergeable reports it: CI passed and nothing blocks the merge.
func ladoVerdictPR(host ladoMergeHost, worker domain.SessionID, number int, head string, at time.Time) domain.PullRequest {
	pr := host.pullRequest(worker, head, "로그인을 더한다", at)
	pr.Number, pr.URL = number, strings.TrimSuffix(pr.URL, "7")+strconv.Itoa(number)
	pr.CI = domain.CIPassing
	return pr
}

func writeLadoVerdictPR(t *testing.T, store *sqlite.Store, pr domain.PullRequest) {
	t.Helper()
	if err := store.WriteSCMObservation(context.Background(), pr, nil, nil, nil, nil, ports.ReviewWritePreserve); err != nil {
		t.Fatalf("write PR %d: %v", pr.Number, err)
	}
}

// recordLadoVerdictHead stores the verification record of pr's head, every
// item passing, or its required checks failed when failed is set, and
// returns the record's hash.
func recordLadoVerdictHead(t *testing.T, store *sqlite.Store, pr domain.PullRequest, failed bool) string {
	t.Helper()
	var items []domain.LadoVerifyItem
	for _, kind := range domain.LadoVerifyKinds() {
		outcome, code := domain.LadoVerifyPass, ""
		if failed && kind == domain.LadoVerifyRequiredChecks {
			outcome, code = domain.LadoVerifyFail, domain.LadoCodeChecksFailed
		}
		item, err := domain.NewLadoVerifyItem(kind, outcome, code, nil)
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, item)
	}
	record := domain.LadoVerification{ExecutionSessionID: pr.SessionID, HeadSHA: pr.HeadSHA, PRURL: pr.URL, Items: items, ComputedAt: pr.UpdatedAt}
	sum, err := record.SHA256()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertLadoVerification(context.Background(), record); err != nil {
		t.Fatalf("UpsertLadoVerification: %v", err)
	}
	return sum
}

// unreadableDBChangeSettings is LADO's store when the database change
// settings cannot be read.
type unreadableDBChangeSettings struct {
	ladodbchange.Store
}

func (unreadableDBChangeSettings) LadoDBChangeSetting(context.Context, domain.ProjectID, string) (domain.LadoDBChangeSettings, bool, error) {
	return domain.LadoDBChangeSettings{}, false, errors.New("database is locked")
}

// #115: over the daemon's wiring, a session whose PR its host calls mergeable
// reads as Mergeable only while the developer acts next on its LADO
// execution, on GitHub and on GitLab alike. Otherwise it reads as on hold
// with the execution's state and the reason.
func TestLadoMergeVerdictShowsOnSessionsByMergeState(t *testing.T) {
	movedHead := strings.Repeat("cd", 20)
	mergeLoop := func(mode domain.LadoMergeMode, arrange func(*testing.T, ladoMergeHost, *mergeLoopFixture)) func(*testing.T, ladoMergeHost) (ladoVerdictSessions, domain.SessionID) {
		return func(t *testing.T, host ladoMergeHost) (ladoVerdictSessions, domain.SessionID) {
			f := newMergeLoopFixtureOn(t, host, mode)
			writeLadoVerdictPR(t, f.store, ladoVerdictPR(host, f.worker, 7, f.head, f.at))
			if arrange != nil {
				arrange(t, host, f)
			}
			return ladoFixtureVerdictSessions(t, f.store, nil), f.worker
		}
	}
	movedTo := func(failed bool) func(*testing.T, ladoMergeHost, *mergeLoopFixture) {
		return func(t *testing.T, host ladoMergeHost, f *mergeLoopFixture) {
			pr := ladoVerdictPR(host, f.worker, 7, movedHead, f.at.Add(time.Minute))
			writeLadoVerdictPR(t, f.store, pr)
			recordLadoVerdictHead(t, f.store, pr, failed)
		}
	}
	preMergeSQL := func(db func(*dbChangeFixture) *ladodbchange.Service) func(*testing.T, ladoMergeHost) (ladoVerdictSessions, domain.SessionID) {
		return func(t *testing.T, host ladoMergeHost) (ladoVerdictSessions, domain.SessionID) {
			f := newDBChangeFixtureOn(t, host, true, map[string]string{"db/002_add.sql": "ALTER TABLE users ADD email text;\n"})
			writeLadoVerdictPR(t, f.store, ladoVerdictPR(host, f.worker, 7, f.head, f.at))
			return ladoFixtureVerdictSessions(t, f.store, db(f)), f.worker
		}
	}
	rows := []struct {
		name string
		seed func(*testing.T, ladoMergeHost) (ladoVerdictSessions, domain.SessionID)
		want domain.LadoMergeVerdict
	}{
		{"a new head whose verification failed", mergeLoop(domain.LadoMergeApproveOnly, movedTo(true)),
			domain.LadoMergeVerdict{State: domain.LadoTaskValidating, Reason: domain.LadoCodeChecksFailed}},
		{"a verified head waits for the integration approval", mergeLoop(domain.LadoMergeApproveOnly, movedTo(false)),
			domain.LadoMergeVerdict{Ready: true, State: domain.LadoTaskIntegrationPending}},
		{"a head approved only waits for the Merge button", mergeLoop(domain.LadoMergeApproveOnly, nil),
			domain.LadoMergeVerdict{Ready: true, State: domain.LadoTaskIntegrating, Reason: domain.LadoIntegratingMergeWaiting}},
		{"a head approved to merge now, before the merge loop ran", mergeLoop(domain.LadoMergeNow, nil),
			domain.LadoMergeVerdict{State: domain.LadoTaskIntegrating, Reason: domain.LadoIntegratingMerging}},
		{"a merge its preflight check stopped", mergeLoop(domain.LadoMergeNow, func(t *testing.T, _ ladoMergeHost, f *mergeLoopFixture) {
			f.scm.mu.Lock()
			f.scm.head = movedHead
			f.scm.mu.Unlock()
			f.tick(t)
			f.tick(t)
			if m := f.merge(t); m.State != domain.LadoMergeBlocked {
				t.Fatalf("the merge is %+v, want it blocked", m)
			}
		}), domain.LadoMergeVerdict{State: domain.LadoTaskIntegrating, Reason: domain.LadoIntegratingMergeBlocked}},
		{"an approved head with pre-merge SQL left", preMergeSQL(func(f *dbChangeFixture) *ladodbchange.Service { return f.db }),
			domain.LadoMergeVerdict{State: domain.LadoTaskIntegrating, Reason: domain.LadoMergeDBChangePending}},
		{"an approved head whose pre-merge SQL cannot be read", preMergeSQL(func(f *dbChangeFixture) *ladodbchange.Service {
			return ladodbchange.New(ladodbchange.Deps{Store: unreadableDBChangeSettings{f.store}, Log: slog.New(slog.DiscardHandler)})
		}), domain.LadoMergeUnreadable()},
	}
	for _, host := range []ladoMergeHost{ladoGitHubHost(), ladoGitLabHost()} {
		for _, row := range rows {
			t.Run(host.pr.Provider+": "+row.name, func(t *testing.T) {
				sessions, worker := row.seed(t, host)
				sessions.shows(t, worker, row.want)
			})
		}
	}
}

// ladoOverlapHeads are commits off main of a repository: routes and
// routesToo change server/routes.go, guide changes docs/guide.md.
type ladoOverlapHeads struct {
	routes, routesToo, guide string
}

// commitLadoOverlapHeads commits the three branches in the clone at dir and
// leaves it on main.
func commitLadoOverlapHeads(t *testing.T, dir string) ladoOverlapHeads {
	t.Helper()
	commit := func(branch, name, content string) string {
		ladoGit(t, dir, "checkout", "-q", "-b", branch, "main")
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		ladoGit(t, dir, "add", "-A")
		ladoGit(t, dir, "-c", "user.name=LADO", "-c", "user.email=lado@example.com", "-c", "commit.gpgsign=false",
			"commit", "-q", "--no-verify", "-m", "Change "+name)
		return ladoGit(t, dir, "rev-parse", "HEAD")
	}
	heads := ladoOverlapHeads{
		routes:    commit("login", "server/routes.go", "package server // login\n"),
		routesToo: commit("signup", "server/routes.go", "package server // signup\n"),
		guide:     commit("guide", "docs/guide.md", "# Guide\n"),
	}
	ladoGit(t, dir, "checkout", "-q", "main")
	return heads
}

// seedLadoLaterExecution gives project mer, which seedLadoVerifyExecutionAt
// seeded, a second task for issue #13 created at at, whose approved plan
// names web/**, and its worker session linked as that plan's execution.
func seedLadoLaterExecution(t *testing.T, store *sqlite.Store, cfg config.Config, at time.Time, origin string) domain.SessionID {
	t.Helper()
	ctx := context.Background()
	repo, err := domain.LadoTrackerRepoFromOrigin(origin)
	if err != nil {
		t.Fatalf("origin: %v", err)
	}
	blobs := ladoblob.New(cfg.StateDir)
	t.Cleanup(func() { _ = blobs.Close() })
	plan, err := blobs.Put([]byte(strings.NewReplacer("lado-task-1", "lado-task-2", "#12", "#13", "src/**", "web/**").Replace(ladoVerifyPlan)))
	if err != nil {
		t.Fatalf("pin the plan: %v", err)
	}
	issue := strings.Repeat("2", 64)
	if _, err := store.CreateLadoTask(ctx, domain.LadoTask{
		ID: "lado-task-2", ProjectID: "mer", Repo: repo, IssueRef: domain.LadoIssueRef(domain.TrackerID{Provider: repo.Provider, Native: repo.Native + "#13"}),
		CreatedAt: at, UpdatedAt: at,
		Issue: domain.LadoObservedIssue{Title: "Add signup", State: domain.IssueOpen, SnapshotSHA256: issue, ObservedAt: at},
	}); err != nil {
		t.Fatalf("CreateLadoTask: %v", err)
	}
	if _, err := store.CreateLadoPlanRequest(ctx, domain.LadoPlanRequest{ID: "req-2", TaskID: "lado-task-2", SessionID: "mer-orchestrator-1", IssueSnapshotSHA256: issue, RequestedAt: at}); err != nil {
		t.Fatalf("CreateLadoPlanRequest: %v", err)
	}
	rev, _, err := store.PinLadoPlanRevision(ctx, domain.LadoPlanRevision{
		ID: "lado-plan-2", TaskID: "lado-task-2", RequestID: "req-2", SessionID: "mer-orchestrator-1", Path: domain.LadoPlanPath("lado-task-2"),
		ArtifactVersion: 1, Source: "agent", SHA256: plan, BaseRef: "main", IssueSnapshotSHA256: issue, CreatedAt: at,
	})
	if err != nil {
		t.Fatalf("PinLadoPlanRevision: %v", err)
	}
	content, err := json.Marshal(map[string]string{"permissionCeiling": "auto"})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := domain.LadoPolicySnapshot{ID: "lado-snapshot-2", SHA256: strings.Repeat("4", 64), Content: content}
	proof := domain.LadoPresenceProof{Nonce: "DDDDDDDDDDDDDDDDDDDDDD", Action: domain.LadoPresencePlanApprove, SubjectID: string(rev.ID), ExpiresAt: at.Add(time.Minute), UsedAt: at}
	event := domain.LadoAuditEvent{At: at, Actor: "human", Action: "plan.approved", SubjectKind: "plan_revision", SubjectID: string(rev.ID), Payload: []byte("{}")}
	if _, _, err := store.ApproveLadoPlan(ctx, domain.LadoPlanApproval{ID: "approval-2", RevisionID: rev.ID, TaskID: rev.TaskID, SHA256: plan, ApprovedAt: at},
		proof, event, &snapshot, &domain.LadoQueueEntry{ID: "lado-queue-2"}); err != nil {
		t.Fatalf("ApproveLadoPlan: %v", err)
	}
	claimed, err := store.ClaimLadoQueueEntries(ctx, at, at.Add(time.Hour), 1, nil, func() string { return "lease-2" })
	if err != nil || len(claimed) != 1 || claimed[0].ID != "lado-queue-2" {
		t.Fatalf("claim = %+v, %v; want lado-queue-2", claimed, err)
	}
	worker, err := store.CreateSession(ctx, domain.SessionRecord{
		ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		ClientRequestID: domain.LadoClientRequestID(claimed[0].ID, claimed[0].AttemptCount), ClientRequestHash: strings.Repeat("f", 64),
		CreatedAt: at, UpdatedAt: at,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := store.LinkLadoExecution(ctx, claimed[0].ID, claimed[0].LeaseToken, domain.LadoExecution{SessionID: worker.ID, StartedAt: at}); err != nil {
		t.Fatalf("LinkLadoExecution: %v", err)
	}
	return worker.ID
}

// ladoMergeOrderFixture is two tasks of one project over LADO's real store
// and verification service, the daemon's merge verdict wiring and a real
// repository: the task for issue #12, created first, and the one for issue
// #13, each with its worker. A worker's PR is at a real commit of heads.
type ladoMergeOrderFixture struct {
	store          *sqlite.Store
	host           ladoMergeHost
	sessions       ladoVerdictSessions
	earlier, later domain.SessionID
	heads          ladoOverlapHeads
	baseTip        string
	at             time.Time
}

func newLadoMergeOrderFixture(t *testing.T, host ladoMergeHost) *ladoMergeOrderFixture {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	host.storeTokens(t)
	cfg := config.Config{DataDir: t.TempDir(), StateDir: t.TempDir()}
	f := &ladoMergeOrderFixture{store: sqlitetest.MustOpen(t), host: host, at: time.Now().UTC().Truncate(time.Second)}
	created := f.at.Add(-time.Hour)
	f.earlier = seedLadoVerifyExecutionAt(t, f.store, cfg, created, host.origin, domain.LadoExecution{})
	f.later = seedLadoLaterExecution(t, f.store, cfg, f.at, host.origin)
	repoDir, baseTip := ladoGateRepo(t)
	if err := f.store.UpsertProject(ctx, domain.ProjectRecord{ID: "mer", Path: repoDir, RepoOriginURL: host.origin, RegisteredAt: created}); err != nil {
		t.Fatalf("point the project at its repository: %v", err)
	}
	f.heads, f.baseTip = commitLadoOverlapHeads(t, repoDir), baseTip
	lado := wireLadoWork(ctx, cfg, f.store, &recordingProjectCloner{}, ladoWorkDeps{}, slog.New(slog.DiscardHandler))
	f.sessions = wireLadoVerdictSessions(f.store, nil, lado.verify)
	return f
}

// verified opens worker's PR number at head, as its host calls it mergeable,
// with a passing verification record, and returns it with the record's hash.
func (f *ladoMergeOrderFixture) verified(t *testing.T, worker domain.SessionID, number int, head string) (domain.PullRequest, string) {
	t.Helper()
	pr := ladoVerdictPR(f.host, worker, number, head, f.at)
	writeLadoVerdictPR(t, f.store, pr)
	return pr, recordLadoVerdictHead(t, f.store, pr, false)
}

// approveOnly records the developer's integration approval of pr's head
// without a merge: the head waits for the Merge button.
func (f *ladoMergeOrderFixture) approveOnly(t *testing.T, pr domain.PullRequest, verification string) {
	t.Helper()
	mode := domain.LadoMergeApproveOnly
	proof := domain.LadoPresenceProof{Nonce: "CCCCCCCCCCCCCCCCCCCCCC", Action: domain.LadoPresenceIntegrationApprove,
		SubjectID: domain.LadoIntegrationApproveSubject(pr.SessionID, []string{pr.HeadSHA}, mode), ExpiresAt: f.at.Add(time.Minute), UsedAt: f.at}
	if err := f.store.ApproveLadoIntegrations(context.Background(), []domain.LadoIntegrationApproval{{
		ID: "lado-integration-1", ExecutionSessionID: pr.SessionID, PRURL: pr.URL, HeadSHA: pr.HeadSHA, VerificationSHA256: verification,
		Actor: "human", ApprovedAt: f.at, StatusState: domain.LadoIntegrationStatusNotApplicable, BaseTipSHA: f.baseTip,
		Merge: &domain.LadoIntegrationMerge{Mode: mode, Recommended: mode, State: domain.LadoInitialMergeState(mode, false)},
	}}, proof, domain.LadoAuditEvent{At: f.at, Actor: "human", Action: "integration.approved", SubjectKind: "execution", SubjectID: string(pr.SessionID), Payload: []byte("{}")}); err != nil {
		t.Fatalf("ApproveLadoIntegrations: %v", err)
	}
}

// #115: over the daemon's wiring and real git, a session whose execution a
// person acts on next reads as on hold while the open PR of a task created
// earlier changes a file its own PR changes, and names that task. The
// earlier task stays ready, also once its PR is approved without merging.
// The ready_to_merge notification waits with the session: a LADO change of
// one execution re-judges the others, so the later task is notified once
// the earlier PR merged.
func TestLadoMergeVerdictHoldsBehindAnEarlierTask(t *testing.T) {
	waiting := domain.LadoMergeVerdict{Ready: true, State: domain.LadoTaskIntegrationPending}
	for _, host := range []ladoMergeHost{ladoGitHubHost(), ladoGitLabHost()} {
		behind := func(earlier domain.PullRequest) domain.LadoMergeVerdict {
			return domain.LadoMergeVerdict{State: domain.LadoTaskIntegrationPending, Reason: domain.LadoMergeReasonEarlierOverlap,
				Earlier: &domain.LadoMergeEarlier{Issue: 12, PRNumber: earlier.Number, PRURL: earlier.URL}}
		}
		t.Run(host.pr.Provider+": the earlier task's open PR changes the same file", func(t *testing.T) {
			f := newLadoMergeOrderFixture(t, host)
			earlier, _ := f.verified(t, f.earlier, 7, f.heads.routes)
			later, _ := f.verified(t, f.later, 8, f.heads.routesToo)
			f.sessions.shows(t, f.earlier, waiting)
			f.sessions.shows(t, f.later, behind(earlier))
			startLadoMergeNotices(t, f.sessions.notices)
			f.sessions.notifiedOf(t, f.later, earlier)
			if open := f.sessions.readyToMerge(t); !slices.Equal(open, []string{earlier.URL}) {
				t.Fatalf("open ready_to_merge notifications name %v, want the earlier task's PR alone", open)
			}

			earlier.Merged = true
			writeLadoVerdictPR(t, f.store, earlier)
			f.sessions.shows(t, f.later, waiting)
			f.sessions.notifiedOf(t, f.earlier, later)
		})
		t.Run(host.pr.Provider+": the earlier task's open PR changes another file", func(t *testing.T) {
			f := newLadoMergeOrderFixture(t, host)
			f.verified(t, f.earlier, 7, f.heads.guide)
			f.verified(t, f.later, 8, f.heads.routesToo)
			f.sessions.shows(t, f.earlier, waiting)
			f.sessions.shows(t, f.later, waiting)
		})
		t.Run(host.pr.Provider+": the earlier PR is approved and waits for the Merge button", func(t *testing.T) {
			f := newLadoMergeOrderFixture(t, host)
			earlier, verification := f.verified(t, f.earlier, 7, f.heads.routes)
			f.verified(t, f.later, 8, f.heads.routesToo)
			f.approveOnly(t, earlier, verification)
			f.sessions.shows(t, f.earlier, domain.LadoMergeVerdict{Ready: true, State: domain.LadoTaskIntegrating, Reason: domain.LadoIntegratingMergeWaiting})
			f.sessions.shows(t, f.later, behind(earlier))
		})
	}
}
