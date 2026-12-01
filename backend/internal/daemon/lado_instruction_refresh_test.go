package daemon

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

type recordingModeHook struct {
	fn func(domain.ProjectID, bool)
}

func (h *recordingModeHook) SetOnLadoModeChanged(fn func(domain.ProjectID, bool)) { h.fn = fn }

type recordingRefresher struct {
	mu        sync.Mutex
	noted     []domain.ProjectID
	compared  [][]domain.ProjectID
	refreshes chan struct{}
}

func (r *recordingRefresher) QueueOutdatedInstructions(_ context.Context, projectIDs []domain.ProjectID) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.compared = append(r.compared, append([]domain.ProjectID(nil), projectIDs...))
	return len(projectIDs), nil
}

func (r *recordingRefresher) comparisons() [][]domain.ProjectID {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]domain.ProjectID(nil), r.compared...)
}

type fixedLadoModeProjects []domain.ProjectID

func (p fixedLadoModeProjects) ListLadoModeProjectIDs(context.Context) ([]domain.ProjectID, error) {
	return p, nil
}

func (r *recordingRefresher) NoteLadoModeChanged(projectID domain.ProjectID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.noted = append(r.noted, projectID)
}

func (r *recordingRefresher) RefreshPendingInstructions(context.Context) (int, error) {
	r.refreshes <- struct{}{}
	return 0, nil
}

func TestLadoModeChangeQueuesAndKicksTheInstructionRefresh(t *testing.T) {
	hook := &recordingModeHook{}
	refresher := &recordingRefresher{refreshes: make(chan struct{}, 4)}
	run := wireLadoInstructionRefresh(hook, nil, refresher, slog.New(slog.DiscardHandler))
	if run == nil || hook.fn == nil {
		t.Fatalf("wiring = run %v, hook %v; want both set", run != nil, hook.fn != nil)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()

	hook.fn("proj", true)
	select {
	case <-refresher.refreshes:
	case <-time.After(ladoInstructionRefreshTick / 2):
		t.Fatal("a mode change did not try the queued orchestrators before the next tick")
	}
	refresher.mu.Lock()
	noted := append([]domain.ProjectID(nil), refresher.noted...)
	refresher.mu.Unlock()
	if len(noted) != 1 || noted[0] != "proj" {
		t.Fatalf("noted = %v, want [proj]", noted)
	}
}

func TestLadoInstructionRefreshNeedsASessionManagerThatRelaunches(t *testing.T) {
	hook := &recordingModeHook{}
	if run := wireLadoInstructionRefresh(hook, nil, struct{}{}, slog.New(slog.DiscardHandler)); run != nil || hook.fn != nil {
		t.Fatalf("wiring without a refresher = run %v, hook %v; want neither", run != nil, hook.fn != nil)
	}
}

// LADO fork (#48): when the loop starts, it compares the instructions of the
// LADO projects' orchestrators once, before any mode changes.
func TestLadoInstructionRefreshComparesTheLadoProjectsWhenTheDaemonStarts(t *testing.T) {
	hook := &recordingModeHook{}
	refresher := &recordingRefresher{refreshes: make(chan struct{}, 4)}
	run := wireLadoInstructionRefresh(hook, fixedLadoModeProjects{"fork", "water"}, refresher, slog.New(slog.DiscardHandler))
	if run == nil {
		t.Fatal("wiring returned no loop")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()

	// The comparison queues before the first try, which a mode change makes.
	hook.fn("fork", true)
	select {
	case <-refresher.refreshes:
	case <-time.After(ladoInstructionRefreshTick / 2):
		t.Fatal("the loop did not try the queued orchestrators")
	}
	compared := refresher.comparisons()
	if len(compared) != 1 || len(compared[0]) != 2 || compared[0][0] != "fork" || compared[0][1] != "water" {
		t.Fatalf("compared = %v, want the LADO projects once", compared)
	}
}
