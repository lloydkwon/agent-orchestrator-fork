package lifecycle

// LADO fork (#48): a session whose PR merged while its agent was working
// ends once the agent stops, unless a PR is still open or the session was
// relaunched since.

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// signalingTerminator reports each session it ends; the deferred end runs
// apart from the signal that triggers it.
type signalingTerminator struct {
	killed chan domain.SessionID
	// holds is what upstream's archive asks before it ends a session. The
	// fork's end of a LADO session never asks it.
	holds atomic.Bool
}

func (t *signalingTerminator) HoldsArchive(context.Context, domain.SessionID) bool {
	return t.holds.Load()
}

func newSignalingTerminator() *signalingTerminator {
	return &signalingTerminator{killed: make(chan domain.SessionID, 4)}
}

func (t *signalingTerminator) KillMerged(_ context.Context, id domain.SessionID, _ domain.SessionControllerOwner) (bool, error) {
	t.killed <- id
	return true, nil
}

func (t *signalingTerminator) wantEnded(tb testing.TB, id domain.SessionID) {
	tb.Helper()
	select {
	case got := <-t.killed:
		if got != id {
			tb.Fatalf("ended %s, want %s", got, id)
		}
	case <-time.After(5 * time.Second):
		tb.Fatalf("%s was not ended", id)
	}
}

func (t *signalingTerminator) wantNotEnded(tb testing.TB) {
	tb.Helper()
	select {
	case got := <-t.killed:
		tb.Fatalf("ended %s, want no end", got)
	case <-time.After(100 * time.Millisecond):
	}
}

// prListSignalingStore tells when a PR set was read, which the deferred end
// does last before it decides.
type prListSignalingStore struct {
	*fakeStore
	listed chan struct{}
}

func (s prListSignalingStore) ListPRsBySession(ctx context.Context, id domain.SessionID) ([]domain.PullRequest, error) {
	prs, err := s.fakeStore.ListPRsBySession(ctx, id)
	s.listed <- struct{}{}
	return prs, err
}

// workingOnMerge seeds a session set to end on merge whose agent works in
// launch "launch-1" (a terminal) or controller "gen-1" (a Chat).
func workingOnMerge(st *fakeStore, mode domain.SessionMode, prs ...domain.PullRequest) domain.SessionID {
	rec := working("mer-1")
	rec.ClientRequestID = "lado:lado-queue-1/1"
	rec.TerminateOnPRMerge = true
	rec.Mode = mode
	if mode == domain.SessionModeChat {
		rec.Metadata.ControllerGeneration = "gen-1"
	} else {
		rec.Metadata.RuntimeLaunchID = "launch-1"
	}
	st.sessions[rec.ID] = rec
	if len(prs) == 0 {
		prs = []domain.PullRequest{{URL: "pr1", Merged: true}}
	}
	st.prs[rec.ID] = prs
	return rec.ID
}

func observeMerge(t *testing.T, m *Manager, id domain.SessionID) {
	t.Helper()
	if err := m.ApplyPRObservation(ctx, id, ports.PRObservation{Fetched: true, URL: "pr1", Merged: true}); err != nil {
		t.Fatal(err)
	}
}

// signalFrom reports an activity state from the agent of mode's seeded
// launch, as its hooks or its Chat controller do.
func signalFrom(t *testing.T, m *Manager, id domain.SessionID, mode domain.SessionMode, state domain.ActivityState, event string) {
	t.Helper()
	signal := ports.ActivitySignal{Valid: true, State: state, Event: event, Timestamp: time.Now()}
	if mode == domain.SessionModeChat {
		signal.ControllerGeneration = "gen-1"
	} else {
		signal.LaunchID = "launch-1"
	}
	if err := m.ApplyActivitySignal(ctx, id, signal); err != nil {
		t.Fatal(err)
	}
}

func TestMergeWhileWorkingEndsTheSessionOnceTheAgentStops(t *testing.T) {
	for name, tc := range map[string]struct {
		mode  domain.SessionMode
		state domain.ActivityState
		event string
	}{
		"terminal goes idle":        {mode: domain.SessionModeTUI, state: domain.ActivityIdle, event: "stop"},
		"terminal agent exits":      {mode: domain.SessionModeTUI, state: domain.ActivityExited, event: "session-end"},
		"chat turn ends":            {mode: domain.SessionModeChat, state: domain.ActivityIdle, event: "stop"},
		"chat waits for the person": {mode: domain.SessionModeChat, state: domain.ActivityWaitingInput, event: "stop"},
	} {
		t.Run(name, func(t *testing.T) {
			m, st, _ := newManager()
			terminator := newSignalingTerminator()
			m.SetCompletionTerminator(terminator)
			id := workingOnMerge(st, tc.mode)

			observeMerge(t, m, id)
			terminator.wantNotEnded(t)

			signalFrom(t, m, id, tc.mode, tc.state, tc.event)
			terminator.wantEnded(t, id)
		})
	}
}

func TestMergeWhileWorkingWaitsThroughAPermissionPrompt(t *testing.T) {
	m, st, _ := newManager()
	terminator := newSignalingTerminator()
	m.SetCompletionTerminator(terminator)
	id := workingOnMerge(st, domain.SessionModeTUI)

	observeMerge(t, m, id)
	signalFrom(t, m, id, domain.SessionModeTUI, domain.ActivityBlocked, "permission-request")
	terminator.wantNotEnded(t)
	signalFrom(t, m, id, domain.SessionModeTUI, domain.ActivityActive, "post-tool-use")
	signalFrom(t, m, id, domain.SessionModeTUI, domain.ActivityIdle, "stop")
	terminator.wantEnded(t, id)
}

func TestMergeWhileIdleEndsTheSessionAtOnce(t *testing.T) {
	m, st, _ := newManager()
	terminator := &fakeCompletionTerminator{}
	m.SetCompletionTerminator(terminator)
	id := workingOnMerge(st, domain.SessionModeTUI)
	rec := st.sessions[id]
	rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: time.Now()}
	st.sessions[id] = rec

	observeMerge(t, m, id)
	if terminator.calls != 1 {
		t.Fatalf("terminator calls = %d, want 1 at the merge", terminator.calls)
	}
}

func TestMergeWhileWorkingKeepsASessionWithAnOpenPR(t *testing.T) {
	st := newFakeStore()
	store := prListSignalingStore{fakeStore: st, listed: make(chan struct{}, 4)}
	m := New(store, &fakeMessenger{})
	terminator := newSignalingTerminator()
	m.SetCompletionTerminator(terminator)
	// The agent raised its next PR before it stopped.
	id := workingOnMerge(st, domain.SessionModeTUI,
		domain.PullRequest{URL: "pr1", Merged: true},
		domain.PullRequest{URL: "pr2"},
	)

	observeMerge(t, m, id)
	signalFrom(t, m, id, domain.SessionModeTUI, domain.ActivityIdle, "stop")
	select {
	case <-store.listed:
	case <-time.After(5 * time.Second):
		t.Fatal("the deferred end did not look at the session's PRs")
	}
	terminator.wantNotEnded(t)
}

func TestMergeWhileWorkingKeepsASessionRelaunchedSince(t *testing.T) {
	m, st, _ := newManager()
	terminator := newSignalingTerminator()
	m.SetCompletionTerminator(terminator)
	id := workingOnMerge(st, domain.SessionModeTUI)

	observeMerge(t, m, id)
	// Someone restored the session: a new launch that is working.
	rec := st.sessions[id]
	rec.Metadata.RuntimeLaunchID = "launch-2"
	st.sessions[id] = rec
	signal := ports.ActivitySignal{Valid: true, State: domain.ActivityIdle, Event: "stop", LaunchID: "launch-2", Timestamp: time.Now()}
	if err := m.ApplyActivitySignal(ctx, id, signal); err != nil {
		t.Fatal(err)
	}
	terminator.wantNotEnded(t)
}

// The agent can stop between the merge's read and the moment the end is
// remembered; the end is then tried at once.
func TestDeferredMergeEndOfAnAgentThatStoppedMeanwhile(t *testing.T) {
	m, st, _ := newManager()
	terminator := newSignalingTerminator()
	m.SetCompletionTerminator(terminator)
	id := workingOnMerge(st, domain.SessionModeTUI)
	readAtMerge := st.sessions[id]
	stopped := readAtMerge
	stopped.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: time.Now()}
	st.sessions[id] = stopped

	m.deferMergeEnd(ctx, readAtMerge)
	terminator.wantEnded(t, id)
}
