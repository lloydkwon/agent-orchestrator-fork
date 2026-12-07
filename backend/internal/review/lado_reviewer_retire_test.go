package review

// LADO fork (#101): tests of closing a LADO worker's reviewer after its verdict.

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
)

const ladoRetirePRURL = "https://github.com/o/r/pull/1"

// ladoHeadPRs is one PR whose head a test moves.
type ladoHeadPRs struct {
	mu  sync.Mutex
	sha string
}

func (p *ladoHeadPRs) ListPRsBySession(context.Context, domain.SessionID) ([]domain.PullRequest, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return []domain.PullRequest{{URL: ladoRetirePRURL, Number: 1, HeadSHA: p.sha}}, nil
}

func (p *ladoHeadPRs) move(sha string) {
	p.mu.Lock()
	p.sha = sha
	p.mu.Unlock()
}

type ladoRetireFixture struct {
	store    *sqlite.Store
	eng      *Engine
	launcher *fakeLauncher
	worker   domain.SessionRecord
	prs      *ladoHeadPRs
	now      *time.Time
}

func newLadoRetireFixture(t *testing.T, worker domain.SessionRecord) *ladoRetireFixture {
	t.Helper()
	st := newSQLiteReviewStore(t)
	seedReviewWorker(t, st, worker)
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	f := &ladoRetireFixture{
		store:    st,
		launcher: &fakeLauncher{handle: reviewerHandleID(worker.ID), agentSessionID: "agent-1", killOnDestroy: true, destroyCalled: make(chan string, 8)},
		worker:   worker,
		prs:      &ladoHeadPRs{sha: "sha1"},
		now:      &now,
	}
	ids := 0
	f.eng = New(Deps{
		Store: st, Sessions: st, PRs: f.prs, Projects: fakeProjects{}, Launcher: f.launcher,
		Clock: func() time.Time { return *f.now },
		NewID: func() string { ids++; return "lado-retire-id-" + string(rune('a'+ids)) },
	})
	return f
}

func ladoRetireWorker(clientRequestID string) domain.SessionRecord {
	worker := liveWorker()
	worker.ClientRequestID = clientRequestID
	return worker
}

// review triggers a pass on the PR's current head and records verdict on it,
// as the reviewer's submit does.
func (f *ladoRetireFixture) review(t *testing.T, verdict domain.ReviewVerdict) domain.ReviewRun {
	t.Helper()
	res, err := f.eng.TriggerWithOptions(context.Background(), f.worker.ID, TriggerOptions{Source: domain.ReviewTriggerAgent})
	if err != nil {
		t.Fatalf("trigger: %v", err)
	}
	if !res.Created {
		t.Fatalf("trigger started no pass: %+v", res)
	}
	return f.complete(t, res.Run, verdict)
}

func (f *ladoRetireFixture) complete(t *testing.T, run domain.ReviewRun, verdict domain.ReviewVerdict) domain.ReviewRun {
	t.Helper()
	body := "review body"
	ended := *f.now
	ok, err := f.store.TransitionReviewRun(context.Background(), run.ID,
		[]domain.ReviewRunStatus{domain.ReviewRunLaunching, domain.ReviewRunRunning}, domain.ReviewRunCompleted,
		domain.ReviewRunPatch{Verdict: verdict, Body: &body, EndedAt: &ended})
	if err != nil || !ok {
		t.Fatalf("complete run %s: ok=%v err=%v", run.ID, ok, err)
	}
	completed, _, err := f.store.GetReviewRun(context.Background(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	return completed
}

func (f *ladoRetireFixture) reviewRow(t *testing.T) domain.Review {
	t.Helper()
	review, ok, err := f.store.GetReviewBySessionAndHarness(context.Background(), f.worker.ID, domain.ReviewerClaudeCode)
	if err != nil || !ok {
		t.Fatalf("reviewer row: ok=%v err=%v", ok, err)
	}
	return review
}

func (f *ladoRetireFixture) runs(t *testing.T) []domain.ReviewRun {
	t.Helper()
	runs, err := f.store.ListReviewRunsBySession(context.Background(), f.worker.ID)
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func TestLadoRetireClosesTheReviewerOfALadoWorkerAfterItsVerdict(t *testing.T) {
	for name, id := range map[string]string{
		"single":      domain.LadoClientRequestID("entry-1", 1),
		"part":        domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: "entry-1", Role: domain.LadoRolePart, Part: "api", Attempt: 1}),
		"merge":       domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: "entry-1", Role: domain.LadoRoleMerge, Part: "api", Attempt: 2}),
		"resolve":     domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: "entry-1", Role: domain.LadoRoleMerge, Attempt: 1}),
		"integration": domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: "entry-1", Role: domain.LadoRoleIntegration, Attempt: 1}),
	} {
		t.Run(name, func(t *testing.T) {
			f := newLadoRetireFixture(t, ladoRetireWorker(id))
			completed := f.review(t, domain.VerdictApproved)
			before := f.reviewRow(t)
			if before.ReviewerHandleID == "" || before.AgentSessionID != "agent-1" {
				t.Fatalf("reviewer before closing = %+v, want a live handle and the agent session", before)
			}

			closed, err := f.eng.ladoRetireIdleReviewer(context.Background(), f.worker.ID)
			if err != nil {
				t.Fatalf("ladoRetireIdleReviewer: %v", err)
			}
			if len(closed) != 1 || closed[0] != before.ReviewerHandleID {
				t.Fatalf("closed = %v, want [%s]", closed, before.ReviewerHandleID)
			}
			if f.launcher.destroyCalls != 1 || f.launcher.destroyedHandle != before.ReviewerHandleID {
				t.Fatalf("destroy calls = %d handle = %q, want one on %q", f.launcher.destroyCalls, f.launcher.destroyedHandle, before.ReviewerHandleID)
			}
			after := f.reviewRow(t)
			if after.ReviewerHandleID != "" {
				t.Fatalf("reviewer handle = %q after closing, want empty", after.ReviewerHandleID)
			}
			if after.ID != before.ID || after.AgentSessionID != before.AgentSessionID || after.IsArchived {
				t.Fatalf("reviewer row = %+v, want %+v kept with its agent session", after, before)
			}
			runs := f.runs(t)
			if len(runs) != 1 || runs[0].ID != completed.ID || runs[0].Status != domain.ReviewRunCompleted ||
				runs[0].Verdict != domain.VerdictApproved || runs[0].Body != completed.Body {
				t.Fatalf("runs = %+v, want the completed approved run unchanged", runs)
			}
		})
	}
}

func TestLadoRetireKeepsTheReviewerWhileAPassIsQueuedOrRunning(t *testing.T) {
	for _, status := range []domain.ReviewRunStatus{
		domain.ReviewRunQueued, domain.ReviewRunLaunching, domain.ReviewRunRunning, domain.ReviewRunCancelling,
	} {
		t.Run(string(status), func(t *testing.T) {
			f := newLadoRetireFixture(t, ladoRetireWorker(domain.LadoClientRequestID("entry-1", 1)))
			done := f.review(t, domain.VerdictApproved)
			// An older pass on another PR, still queued or running.
			pending := domain.ReviewRun{
				ID: "pending-run", ReviewID: done.ReviewID, SessionID: f.worker.ID, BatchID: "other-batch",
				Harness: domain.ReviewerClaudeCode, TriggerSource: domain.ReviewTriggerAgent,
				PRURL: "https://github.com/o/r/pull/2", TargetSHA: "sha9", Status: status,
				CreatedAt: f.now.Add(-time.Minute),
			}
			if err := f.store.InsertReviewRun(context.Background(), pending); err != nil {
				t.Fatal(err)
			}
			handle := f.reviewRow(t).ReviewerHandleID

			closed, err := f.eng.ladoRetireIdleReviewer(context.Background(), f.worker.ID)
			if err != nil || len(closed) != 0 {
				t.Fatalf("closed = %v err = %v, want nothing while a pass is %s", closed, err, status)
			}
			if f.launcher.destroyCalls != 0 || f.reviewRow(t).ReviewerHandleID != handle {
				t.Fatalf("reviewer closed while a pass is %s: destroy calls = %d", status, f.launcher.destroyCalls)
			}
		})
	}
}

func TestLadoRetireLeavesTheReviewerOfOtherSessions(t *testing.T) {
	orchestrator := ladoRetireWorker("")
	orchestrator.Kind = domain.KindOrchestrator
	for name, worker := range map[string]domain.SessionRecord{
		"worker":       ladoRetireWorker(""),
		"orchestrator": orchestrator,
		"plan worker":  ladoRetireWorker(domain.LadoPlanWorkerClientRequestID("plan-1", domain.LadoPlanRoleDesigner, 1)),
		"gardener":     ladoRetireWorker(domain.LadoGardenerClientRequestID("mer", "garden-1", 1)),
	} {
		t.Run(name, func(t *testing.T) {
			f := newLadoRetireFixture(t, worker)
			f.review(t, domain.VerdictApproved)
			handle := f.reviewRow(t).ReviewerHandleID

			closed, err := f.eng.ladoRetireIdleReviewer(context.Background(), f.worker.ID)
			if err != nil || len(closed) != 0 {
				t.Fatalf("closed = %v err = %v, want AO's reviewer kept", closed, err)
			}
			if f.launcher.destroyCalls != 0 || f.reviewRow(t).ReviewerHandleID != handle {
				t.Fatalf("reviewer of a %s closed: destroy calls = %d", name, f.launcher.destroyCalls)
			}
		})
	}
}

func TestLadoRetiredReviewerRelaunchesWithItsAgentSessionForTheNextPass(t *testing.T) {
	f := newLadoRetireFixture(t, ladoRetireWorker(domain.LadoClientRequestID("entry-1", 1)))
	first := f.review(t, domain.VerdictChangesRequested)
	if _, err := f.eng.ladoRetireIdleReviewer(context.Background(), f.worker.ID); err != nil {
		t.Fatal(err)
	}
	if f.reviewRow(t).ReviewerHandleID != "" {
		t.Fatal("reviewer was not closed after its verdict")
	}

	*f.now = f.now.Add(time.Hour)
	f.prs.move("sha2")
	second := f.review(t, domain.VerdictApproved)

	if f.launcher.spawnCount != 2 || f.launcher.notified {
		t.Fatalf("spawns = %d notified = %v, want a relaunch instead of a message to the closed reviewer", f.launcher.spawnCount, f.launcher.notified)
	}
	if spec := f.launcher.specs[len(f.launcher.specs)-1]; spec.AgentSessionID != "agent-1" || spec.TargetSHA != "sha2" {
		t.Fatalf("relaunch spec = agent session %q head %q, want agent-1 on sha2", spec.AgentSessionID, spec.TargetSHA)
	}
	if row := f.reviewRow(t); row.ReviewerHandleID == "" || row.AgentSessionID != "agent-1" {
		t.Fatalf("reviewer after relaunch = %+v, want a live handle on the same agent session", row)
	}
	runs := f.runs(t)
	if len(runs) != 2 {
		t.Fatalf("runs = %+v, want both passes", runs)
	}
	for _, run := range runs {
		want := map[string]domain.ReviewVerdict{first.ID: domain.VerdictChangesRequested, second.ID: domain.VerdictApproved}[run.ID]
		if run.Status != domain.ReviewRunCompleted || run.Verdict != want {
			t.Fatalf("run %s = %s/%s, want completed/%s", run.ID, run.Status, run.Verdict, want)
		}
	}
	// The relaunched reviewer closes after its verdict too.
	if closed, err := f.eng.ladoRetireIdleReviewer(context.Background(), f.worker.ID); err != nil || len(closed) != 1 {
		t.Fatalf("second closing = %v, %v", closed, err)
	}
}

func TestLadoRetireFailureKeepsTheHandleAndTheVerdictAndIsLogged(t *testing.T) {
	f := newLadoRetireFixture(t, ladoRetireWorker(domain.LadoClientRequestID("entry-1", 1)))
	completed := f.review(t, domain.VerdictApproved)
	handle := f.reviewRow(t).ReviewerHandleID
	f.launcher.destroyErr = errors.New("pty-host did not stop")

	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	f.eng.ladoRetireLater(context.Background(), f.worker.ID, 0)

	if !strings.Contains(logs.String(), "could not close a worker's reviewer") || !strings.Contains(logs.String(), "pty-host did not stop") {
		t.Fatalf("log = %q, want the failed closing", logs.String())
	}
	if got := f.reviewRow(t).ReviewerHandleID; got != handle {
		t.Fatalf("handle = %q after a failed closing, want %q kept for the worker's end", got, handle)
	}
	runs := f.runs(t)
	if len(runs) != 1 || runs[0].Status != domain.ReviewRunCompleted || runs[0].Verdict != completed.Verdict {
		t.Fatalf("runs = %+v, want the verdict unchanged", runs)
	}
}

func TestLadoRetireAfterVerdictClosesInTheBackground(t *testing.T) {
	SetLadoRetireGraceForTest(t, 0)
	f := newLadoRetireFixture(t, ladoRetireWorker(domain.LadoClientRequestID("entry-1", 1)))
	f.review(t, domain.VerdictApproved)
	handle := f.reviewRow(t).ReviewerHandleID

	f.eng.LadoRetireReviewerAfterVerdict(context.Background(), f.worker.ID)

	select {
	case got := <-f.launcher.destroyCalled:
		if got != handle {
			t.Fatalf("destroyed %q, want %q", got, handle)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the reviewer was not closed")
	}
	for deadline := time.Now().Add(5 * time.Second); f.reviewRow(t).ReviewerHandleID != ""; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the reviewer's handle was not cleared")
		}
	}

	var none *Engine
	none.LadoRetireReviewerAfterVerdict(context.Background(), f.worker.ID)
}

func TestLadoReviewerRetirableNeedsAVerdictOnTheNewestPass(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	run := func(status domain.ReviewRunStatus, verdict domain.ReviewVerdict, at time.Time) domain.ReviewRun {
		return domain.ReviewRun{Status: status, Verdict: verdict, CreatedAt: at}
	}
	for name, tc := range map[string]struct {
		runs []domain.ReviewRun
		want bool
	}{
		"no pass":               {nil, false},
		"approved":              {[]domain.ReviewRun{run(domain.ReviewRunCompleted, domain.VerdictApproved, t0)}, true},
		"changes requested":     {[]domain.ReviewRun{run(domain.ReviewRunCompleted, domain.VerdictChangesRequested, t0)}, true},
		"newest failed":         {[]domain.ReviewRun{run(domain.ReviewRunCompleted, domain.VerdictApproved, t0), run(domain.ReviewRunFailed, domain.VerdictNone, t0.Add(time.Hour))}, false},
		"newest cancelled":      {[]domain.ReviewRun{run(domain.ReviewRunCompleted, domain.VerdictApproved, t0), run(domain.ReviewRunCancelled, domain.VerdictNone, t0.Add(time.Hour))}, false},
		"batch with a verdict":  {[]domain.ReviewRun{run(domain.ReviewRunSuperseded, domain.VerdictNone, t0), run(domain.ReviewRunCompleted, domain.VerdictApproved, t0)}, true},
		"older pass still runs": {[]domain.ReviewRun{run(domain.ReviewRunRunning, domain.VerdictNone, t0), run(domain.ReviewRunCompleted, domain.VerdictApproved, t0.Add(time.Hour))}, false},
	} {
		if got := ladoReviewerRetirable(tc.runs); got != tc.want {
			t.Errorf("%s: retirable = %v, want %v", name, got, tc.want)
		}
	}
}
