package lifecycle

// LADO fork (#80): the review comment batch (#89) under upstream's per-session
// SCM dispatch (upstream PR 7583). A batch wedged on one session's pane or
// Chat host must not hold up another session's nudge, and two observations of
// one PR at once still send its batch once.

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

func TestReviewCommentBatch_WedgedBatchDoesNotDelayAnotherSessionsNudge(t *testing.T) {
	conflicting := func(url string) ports.PRObservation {
		return ports.PRObservation{Fetched: true, URL: url, Number: 2, Mergeability: domain.MergeConflicting}
	}
	commented := func(url string) ports.PRObservation {
		return ports.PRObservation{Fetched: true, URL: url, Number: 2}
	}
	for _, tc := range []struct {
		name       string
		wedgedMode domain.SessionMode
		healthy    func(url string) ports.PRObservation
		comments   bool
	}{
		{"terminal batch wedged, merge-conflict nudge", domain.SessionModeTUI, conflicting, false},
		{"terminal batch wedged, another batch", domain.SessionModeTUI, commented, true},
		{"chat batch wedged, another batch", domain.SessionModeChat, commented, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &chatNoticeStore{noticeStore: &noticeStore{fakeStore: newFakeStore()}, turns: map[string]domain.TurnState{}, errs: map[string]string{}, started: map[string]bool{}}
			wedgedRec := working("mer-1")
			wedgedRec.Mode = tc.wedgedMode
			st.sessions["mer-1"] = wedgedRec
			st.sessions["mer-2"] = working("mer-2")
			st.comments["pr1"] = batchComments(1, 3)
			if tc.comments {
				st.comments["pr2"] = batchComments(4, 5)
			}
			messenger := &wedgedMessenger{wedged: "mer-1", entered: make(chan struct{}), sent: make(chan domain.SessionID, 1)}
			m := New(st, messenger)

			wedgedCtx, release := context.WithCancel(ctx)
			defer release()
			wedged := make(chan error, 1)
			go func() {
				wedged <- m.ApplyPRObservation(wedgedCtx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr1", Number: 1})
			}()
			<-messenger.entered

			healthy := make(chan error, 1)
			go func() { healthy <- m.ApplyPRObservation(ctx, "mer-2", tc.healthy("pr2")) }()
			select {
			case err := <-healthy:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				release()
				<-wedged
				<-healthy
				t.Fatal("a wedged review comment batch held up another session's nudge")
			}
			if got := <-messenger.sent; got != "mer-2" {
				t.Fatalf("delivered to %s, want mer-2", got)
			}
			release()
			if err := <-wedged; !errors.Is(err, context.Canceled) {
				t.Fatalf("wedged batch err = %v, want context.Canceled", err)
			}
		})
	}
}

// slowMessenger counts its sends and takes a while over each, so overlapping
// reactions to one PR would both reach it if nothing serialized them.
type slowMessenger struct {
	mu   sync.Mutex
	msgs []string
}

func (s *slowMessenger) Send(_ context.Context, _ domain.SessionID, msg string) error {
	time.Sleep(50 * time.Millisecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgs = append(s.msgs, msg)
	return nil
}

func (s *slowMessenger) sent() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.msgs...)
}

// The observer and the PR action service (service/pr) both call lifecycle, so
// two observations of one PR can arrive at once: its batch still goes once.
func TestReviewCommentBatch_ConcurrentObservationsOfOnePRSendOnce(t *testing.T) {
	st := newFakeStore()
	st.sessions["mer-1"] = working("mer-1")
	st.comments["pr1"] = batchComments(1, 3)
	messenger := &slowMessenger{}
	m := New(st, messenger)

	const observers = 4
	start := make(chan struct{})
	errs := make(chan error, observers)
	var wg sync.WaitGroup
	for range observers {
		wg.Go(func() {
			<-start
			errs <- m.ApplyPRObservation(ctx, "mer-1", batchObservation())
		})
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	sent := messenger.sent()
	if len(sent) != 1 {
		t.Fatalf("sent %d messages for one PR's batch, want 1: %q", len(sent), sent)
	}
	assertContainsAll(t, sent[0], "3 updates on ", batchComment(1).Body, batchComment(2).Body, batchComment(3).Body)
}
