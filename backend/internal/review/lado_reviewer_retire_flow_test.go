package review_test

// LADO fork (#101): the whole path of closing a LADO worker's reviewer, from
// the reviewer's submit through the review service to the next pass.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	reviewcore "github.com/aoagents/agent-orchestrator/backend/internal/review"
	reviewsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/review"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

const flowPRURL = "https://github.com/o/r/pull/7"

// flowLauncher records reviewer launches and teardowns; the reviewer the
// engine closes in the background is read under its lock.
type flowLauncher struct {
	mu         sync.Mutex
	live       map[string]bool
	spawns     []reviewcore.LaunchSpec
	notifies   int
	destroyed  []string
	destroyErr error
}

func (l *flowLauncher) InterfaceMode(domain.ReviewerHarness) domain.ReviewerInterfaceMode {
	return domain.ReviewerInterfaceTUI
}
func (l *flowLauncher) Preflight(context.Context, domain.ReviewerHarness, string, ...domain.ReviewerInterfaceMode) error {
	return nil
}
func (l *flowLauncher) Spawn(_ context.Context, spec reviewcore.LaunchSpec) (reviewcore.LaunchResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	handle := "review-" + string(spec.WorkerID)
	l.live[handle] = true
	l.spawns = append(l.spawns, spec)
	agentSession := spec.AgentSessionID
	if agentSession == "" {
		agentSession = "agent-session-1"
	}
	return reviewcore.LaunchResult{HandleID: handle, LaunchID: spec.LaunchID, AgentSessionID: agentSession}, nil
}
func (l *flowLauncher) RestoreTerminal(ctx context.Context, spec reviewcore.LaunchSpec) (reviewcore.LaunchResult, error) {
	return l.Spawn(ctx, spec)
}
func (l *flowLauncher) Notify(context.Context, string, reviewcore.LaunchSpec) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.notifies++
	return nil
}
func (l *flowLauncher) Alive(_ context.Context, handle, _ string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.live[handle], nil
}
func (l *flowLauncher) Reusable(domain.ReviewerHarness) bool { return true }
func (l *flowLauncher) Cancel(context.Context, string, domain.ReviewerHarness) error {
	return nil
}
func (l *flowLauncher) Destroy(_ context.Context, handle string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.destroyErr != nil {
		return l.destroyErr
	}
	delete(l.live, handle)
	l.destroyed = append(l.destroyed, handle)
	return nil
}

func (l *flowLauncher) state() (spawns []reviewcore.LaunchSpec, notifies int, destroyed []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]reviewcore.LaunchSpec(nil), l.spawns...), l.notifies, append([]string(nil), l.destroyed...)
}

type flowPRs struct {
	mu  sync.Mutex
	sha string
}

func (p *flowPRs) ListPRsBySession(context.Context, domain.SessionID) ([]domain.PullRequest, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return []domain.PullRequest{{URL: flowPRURL, Number: 7, HeadSHA: p.sha}}, nil
}

type reviewFlow struct {
	store    *sqlite.Store
	svc      *reviewsvc.Service
	launcher *flowLauncher
	prs      *flowPRs
	worker   domain.SessionRecord
}

func newReviewFlow(t *testing.T, clientRequestID string) *reviewFlow {
	t.Helper()
	reviewcore.SetLadoRetireGraceForTest(t, 0)
	ctx := context.Background()
	st := sqlitetest.MustOpen(t)
	worker := domain.SessionRecord{
		ID: "flow-1", ProjectID: "flow", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		ClientRequestID: clientRequestID, Metadata: domain.SessionMetadata{WorkspacePath: t.TempDir()},
	}
	if err := st.UpsertProject(ctx, domain.ProjectRecord{ID: "flow", Path: t.TempDir(), RegisteredAt: time.Now().UTC().Truncate(time.Second)}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateSession(ctx, worker); err != nil {
		t.Fatal(err)
	}
	launcher := &flowLauncher{live: map[string]bool{}}
	prs := &flowPRs{sha: "sha1"}
	var idMu sync.Mutex
	ids := 0
	engine := reviewcore.New(reviewcore.Deps{
		Store: st, Sessions: st, PRs: prs, Projects: st, Launcher: launcher,
		NewID: func() string { idMu.Lock(); defer idMu.Unlock(); ids++; return fmt.Sprintf("flow-id-%d", ids) },
	})
	return &reviewFlow{store: st, svc: reviewsvc.New(engine, st), launcher: launcher, prs: prs, worker: worker}
}

// pass asks for a review of the PR's current head, then submits verdict as
// the reviewer does, and returns the recorded run.
func (f *reviewFlow) pass(t *testing.T, verdict domain.ReviewVerdict) domain.ReviewRun {
	t.Helper()
	ctx := context.Background()
	outcome, err := f.svc.TriggerRequested(ctx, f.worker.ID, reviewsvc.TriggerRequest{Source: domain.ReviewTriggerAgent})
	if err != nil || !outcome.Created {
		t.Fatalf("trigger: created=%v err=%v", outcome.Created, err)
	}
	run, err := f.svc.Submit(ctx, f.worker.ID, outcome.Run.ID, verdict, "review of "+outcome.Run.TargetSHA, "")
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if run.Status != domain.ReviewRunCompleted || run.Verdict != verdict {
		t.Fatalf("submitted run = %+v, want completed with %s", run, verdict)
	}
	return run
}

func (f *reviewFlow) reviewer(t *testing.T) domain.Review {
	t.Helper()
	review, ok, err := f.store.GetReviewBySessionAndHarness(context.Background(), f.worker.ID, domain.ReviewerClaudeCode)
	if err != nil || !ok {
		t.Fatalf("reviewer row: ok=%v err=%v", ok, err)
	}
	return review
}

func (f *reviewFlow) waitForClosedReviewer(t *testing.T) domain.Review {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		review := f.reviewer(t)
		if review.ReviewerHandleID == "" {
			return review
		}
		if time.Now().After(deadline) {
			t.Fatalf("reviewer %q still open 10 s after the verdict", review.ReviewerHandleID)
		}
	}
}

func TestLadoWorkerReviewerClosesAfterSubmitAndResumesForTheNextPass(t *testing.T) {
	f := newReviewFlow(t, domain.LadoClientRequestID("entry-1", 1))

	first := f.pass(t, domain.VerdictChangesRequested)
	closed := f.waitForClosedReviewer(t)
	if closed.AgentSessionID != "agent-session-1" {
		t.Fatalf("agent session = %q after closing, want it kept", closed.AgentSessionID)
	}
	if _, _, destroyed := f.launcher.state(); len(destroyed) != 1 || destroyed[0] != "review-flow-1" {
		t.Fatalf("destroyed = %v, want the worker's reviewer", destroyed)
	}

	f.prs.mu.Lock()
	f.prs.sha = "sha2"
	f.prs.mu.Unlock()
	second := f.pass(t, domain.VerdictApproved)

	spawns, notifies, _ := f.launcher.state()
	if len(spawns) != 2 || notifies != 0 {
		t.Fatalf("spawns = %d notifies = %d, want the closed reviewer relaunched", len(spawns), notifies)
	}
	if spawns[1].AgentSessionID != "agent-session-1" || spawns[1].TargetSHA != "sha2" {
		t.Fatalf("relaunch = agent session %q head %q, want agent-session-1 on sha2", spawns[1].AgentSessionID, spawns[1].TargetSHA)
	}
	f.waitForClosedReviewer(t)

	runs, err := f.store.ListReviewRunsBySession(context.Background(), f.worker.ID)
	if err != nil {
		t.Fatal(err)
	}
	verdicts := map[string]domain.ReviewVerdict{}
	for _, run := range runs {
		if run.Status != domain.ReviewRunCompleted {
			t.Fatalf("run %s is %s after closing, want completed", run.ID, run.Status)
		}
		verdicts[run.ID] = run.Verdict
	}
	if len(runs) != 2 || verdicts[first.ID] != domain.VerdictChangesRequested || verdicts[second.ID] != domain.VerdictApproved {
		t.Fatalf("verdicts = %v, want both passes' verdicts", verdicts)
	}
}

func TestOrdinaryWorkerReviewerStaysAfterSubmit(t *testing.T) {
	f := newReviewFlow(t, "")
	f.pass(t, domain.VerdictApproved)

	time.Sleep(300 * time.Millisecond)
	if handle := f.reviewer(t).ReviewerHandleID; handle != "review-flow-1" {
		t.Fatalf("reviewer handle = %q, want AO's reviewer kept", handle)
	}
	if _, _, destroyed := f.launcher.state(); len(destroyed) != 0 {
		t.Fatalf("destroyed = %v, want none", destroyed)
	}
}

func TestFailedClosingNeverFailsTheSubmit(t *testing.T) {
	f := newReviewFlow(t, domain.LadoClientRequestID("entry-1", 1))
	f.launcher.mu.Lock()
	f.launcher.destroyErr = errors.New("pty-host did not stop")
	f.launcher.mu.Unlock()

	run := f.pass(t, domain.VerdictApproved)

	time.Sleep(300 * time.Millisecond)
	if handle := f.reviewer(t).ReviewerHandleID; handle != "review-flow-1" {
		t.Fatalf("reviewer handle = %q after a failed closing, want it kept", handle)
	}
	stored, ok, err := f.store.GetReviewRun(context.Background(), run.ID)
	if err != nil || !ok || stored.Status != domain.ReviewRunCompleted || stored.Verdict != domain.VerdictApproved {
		t.Fatalf("stored run = %+v ok=%v err=%v, want the approved verdict", stored, ok, err)
	}
}

func TestLadoWorkerRestoreLeavesTheClosedReviewerClosed(t *testing.T) {
	ctx := context.Background()
	f := newReviewFlow(t, domain.LadoClientRequestID("entry-1", 1))
	f.pass(t, domain.VerdictApproved)
	f.waitForClosedReviewer(t)

	if err := f.svc.LadoRestoreReviewerWithWorker(ctx, f.worker.ID); err != nil {
		t.Fatalf("restore with the worker: %v", err)
	}
	if spawns, _, _ := f.launcher.state(); len(spawns) != 1 {
		t.Fatalf("launches = %d after the worker's restore, want the closed reviewer left closed", len(spawns))
	}
	if handle := f.reviewer(t).ReviewerHandleID; handle != "" {
		t.Fatalf("reviewer handle = %q after the worker's restore, want none", handle)
	}
}

func TestOrdinaryWorkerRestoreRelaunchesItsReviewer(t *testing.T) {
	ctx := context.Background()
	f := newReviewFlow(t, "")
	f.pass(t, domain.VerdictApproved)
	f.launcher.mu.Lock()
	delete(f.launcher.live, "review-flow-1") // the reboot that stopped the worker stopped its reviewer too
	f.launcher.mu.Unlock()

	if err := f.svc.LadoRestoreReviewerWithWorker(ctx, f.worker.ID); err != nil {
		t.Fatalf("restore with the worker: %v", err)
	}
	spawns, _, _ := f.launcher.state()
	if len(spawns) != 2 || spawns[1].AgentSessionID != "agent-session-1" {
		t.Fatalf("launches = %+v, want AO's relaunch of the reviewer with its agent session", spawns)
	}
}
