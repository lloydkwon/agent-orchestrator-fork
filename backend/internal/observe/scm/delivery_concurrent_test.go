package scm

// These tests pin the delivery-failure runs (LADO fork, issue #27,
// delivery.go) under upstream's per-session dispatch (upstream PR 7583): every
// session's reaction runs on its own goroutine, so the runs of sessions whose
// deliveries fail in the same poll must still be counted per session, and the
// alert must still go once per session at its threshold. A retained session's
// observation is stored without a reaction beside the live sessions, and one
// session's PRs still react in dispatchOrder.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// barrierLifecycle fails every reaction. Each poll's reactions wait for one
// another (up to a second), so the sessions' failures come back together.
type barrierLifecycle struct {
	mu      sync.Mutex
	err     error
	want    int
	arrived int
	release chan struct{}
	calls   map[domain.SessionID]int
	order   map[domain.SessionID][]int
}

func newBarrierLifecycle(want int, err error) *barrierLifecycle {
	return &barrierLifecycle{err: err, want: want, calls: map[domain.SessionID]int{}, order: map[domain.SessionID][]int{}}
}

func (l *barrierLifecycle) ApplySCMObservation(ctx context.Context, id domain.SessionID, obs ports.SCMObservation) error {
	l.mu.Lock()
	l.calls[id]++
	l.order[id] = append(l.order[id], obs.PR.Number)
	err := l.err
	if l.release == nil {
		l.release = make(chan struct{})
	}
	release := l.release
	l.arrived++
	if l.arrived >= l.want {
		close(release)
		l.release, l.arrived = nil, 0
	}
	l.mu.Unlock()
	select {
	case <-release:
	case <-time.After(time.Second):
	case <-ctx.Done():
	}
	return err
}

func (l *barrierLifecycle) callsOf(id domain.SessionID) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls[id]
}

func (l *barrierLifecycle) orderOf(id domain.SessionID) []int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]int(nil), l.order[id]...)
}

// lockedDeliveryAlerter records the alerts it hears under a lock.
type lockedDeliveryAlerter struct {
	mu     sync.Mutex
	alerts []deliveryAlert
}

func (a *lockedDeliveryAlerter) LifecycleDeliveryFailing(_ context.Context, session domain.SessionID, failures int, firstFailedAt, at time.Time) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.alerts = append(a.alerts, deliveryAlert{session: session, failures: failures, firstFailedAt: firstFailedAt, at: at})
	return nil
}

func (a *lockedDeliveryAlerter) bySession() map[domain.SessionID][]deliveryAlert {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[domain.SessionID][]deliveryAlert{}
	for _, alert := range a.alerts {
		out[alert.session] = append(out[alert.session], alert)
	}
	return out
}

// multiSessionStore holds n live sessions p-1…p-n, each with one open PR
// (#1…#n) whose stored metadata hash is stale, so every poll delivers it.
func multiSessionStore(n int) (*fakeStore, *fakeProvider) {
	store := &fakeStore{
		projects: map[string]domain.ProjectRecord{"p": {ID: "p", RepoOriginURL: "https://github.com/o/r.git"}},
		prs:      map[domain.SessionID][]domain.PullRequest{},
		checks:   map[string][]domain.PullRequestCheck{},
	}
	provider := &fakeProvider{
		repoGuards:   map[string]ports.SCMGuardResult{},
		observations: map[string]ports.SCMObservation{},
		identity:     ports.SCMIdentity{Login: "alice", Human: true},
	}
	for i := 1; i <= n; i++ {
		id := domain.SessionID(fmt.Sprintf("p-%d", i))
		store.sessions = append(store.sessions, domain.SessionRecord{ID: id, ProjectID: "p", Metadata: domain.SessionMetadata{Branch: fmt.Sprintf("b%d", i)}})
		pr := knownPR(i)
		pr.SessionID = id
		pr.MetadataHash = "old-metadata"
		store.prs[id] = []domain.PullRequest{pr}
		changed := testObs(i)
		changed.PR.Title = "changed title"
		provider.observations[prKey(testRepo, i)] = changed
	}
	return store, provider
}

func TestDeliveryFailuresOfManySessionsInOnePollAreCountedPerSession(t *testing.T) {
	const sessions = 6
	store, provider := multiSessionStore(sessions)
	lc := newBarrierLifecycle(sessions, errors.New("guard: send: resume agent: context deadline exceeded"))
	alerter := &lockedDeliveryAlerter{}
	logs := &recordingHandler{}
	start := time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC)
	now := start
	obs := New(provider, store, lc, Config{
		Clock: func() time.Time { return now }, Tick: time.Hour, Logger: slog.New(logs), CacheMax: 128,
		ScopedIdentityResolver: provider, DeliveryAlerts: alerter,
	})
	const polls = 13 // minutes 0-12: the threshold at minute 10, then two more
	for p := range polls {
		now = start.Add(time.Duration(p) * time.Minute)
		provider.mu.Lock()
		provider.repoGuards[prKey(testRepo, 0)] = ports.SCMGuardResult{ETag: fmt.Sprintf("repo-%d", p)}
		provider.mu.Unlock()
		if err := obs.Poll(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	alerts := alerter.bySession()
	if len(alerts) != sessions {
		t.Fatalf("sessions alerted = %d (%+v), want every one of %d", len(alerts), alerts, sessions)
	}
	for i := 1; i <= sessions; i++ {
		id := domain.SessionID(fmt.Sprintf("p-%d", i))
		if got := lc.callsOf(id); got != polls {
			t.Fatalf("%s lifecycle calls = %d, want one each of %d polls", id, got, polls)
		}
		got := alerts[id]
		if len(got) != 1 {
			t.Fatalf("%s alerts = %+v, want one", id, got)
		}
		if got[0].failures != 11 || !got[0].firstFailedAt.Equal(start) || !got[0].at.Equal(start.Add(10*time.Minute)) {
			t.Fatalf("%s alert = %+v, want 11 failures from %s at minute 10", id, got[0], start)
		}
		run := obs.deliveryRuns[deliveryRunKey(id, prKey(testRepo, i))]
		if run.failures != polls || !run.firstFailedAt.Equal(start) {
			t.Fatalf("%s run = %+v, want %d failures from %s", id, run, polls, start)
		}
	}
	if len(obs.deliveryRuns) != sessions {
		t.Fatalf("runs = %d, want one per session", len(obs.deliveryRuns))
	}
	// Each session's run logged its first failure and its threshold at ERROR.
	errs := logs.lines(slog.LevelError)
	counts := map[string]int{}
	for _, msg := range errs {
		counts[msg]++
	}
	if counts["scm observer: lifecycle notification failed"] != sessions || counts["scm observer: lifecycle notification keeps failing"] != sessions || len(errs) != 2*sessions {
		t.Fatalf("ERROR lines = %q, want a first failure and a threshold per session", errs)
	}
}

func TestPoll_RetainedSessionBesideLiveSessionsGetsNoReactionAndPRsReactInOrder(t *testing.T) {
	store, provider := multiSessionStore(2)
	// p-1 owns a second PR, stored before its first: its reactions still run
	// #1 then #3, in dispatchOrder.
	third := knownPR(3)
	third.SessionID = "p-1"
	third.MetadataHash = "old-metadata"
	store.prs["p-1"] = append([]domain.PullRequest{third}, store.prs["p-1"]...)
	changed := testObs(3)
	changed.PR.Title = "changed title"
	provider.observations[prKey(testRepo, 3)] = changed
	// lado-1 ended but is retained (LADO: its execution is not settled).
	retained := knownPR(4)
	retained.SessionID = "lado-1"
	retained.MetadataHash = "old-metadata"
	store.sessions = append(store.sessions, domain.SessionRecord{ID: "lado-1", ProjectID: "p", IsTerminated: true, Metadata: domain.SessionMetadata{Branch: "lado/run"}})
	store.prs["lado-1"] = []domain.PullRequest{retained}
	changedRetained := testObs(4)
	changedRetained.PR.Title = "changed title"
	provider.observations[prKey(testRepo, 4)] = changedRetained
	provider.repoGuards[prKey(testRepo, 0)] = ports.SCMGuardResult{ETag: "repo"}

	// p-1 delivers; p-2 fails. No barrier: each reaction returns at once.
	lc := newBarrierLifecycle(1, nil)
	failing := &switchingLifecycle{inner: lc, fail: map[domain.SessionID]error{"p-2": errors.New("p-2 unreachable")}}
	alerter := &lockedDeliveryAlerter{}
	obs := New(provider, store, failing, Config{
		Clock: func() time.Time { return time.Unix(10, 0).UTC() }, Tick: time.Hour, Logger: quietSlog(), CacheMax: 128,
		ScopedIdentityResolver: provider, DeliveryAlerts: alerter, RetainedSessions: retainOnly("lado-1"),
	})
	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}

	if got := lc.orderOf("p-1"); fmt.Sprint(got) != "[1 3]" {
		t.Fatalf("p-1 reactions = %v, want [1 3]", got)
	}
	if got := lc.callsOf("lado-1"); got != 0 {
		t.Fatalf("retained session reacted %d times, want none", got)
	}
	if got := lc.callsOf("p-2"); got != 1 {
		t.Fatalf("p-2 reactions = %d, want one", got)
	}
	retainedWrites := 0
	store.mu.Lock()
	for _, w := range store.writes {
		if w.pr.SessionID != "lado-1" {
			continue
		}
		retainedWrites++
		if w.pr.MetadataHash == "" || w.pr.MetadataHash == "old-metadata" {
			t.Errorf("retained write kept hash %q, want it acknowledged in its one write", w.pr.MetadataHash)
		}
	}
	store.mu.Unlock()
	if retainedWrites != 1 {
		t.Fatalf("retained session's changed PR was written %d times, want once", retainedWrites)
	}
	if len(obs.deliveryRuns) != 1 {
		t.Fatalf("runs = %+v, want only p-2's", obs.deliveryRuns)
	}
	if run, ok := obs.deliveryRuns[deliveryRunKey("p-2", prKey(testRepo, 2))]; !ok || run.failures != 1 {
		t.Fatalf("p-2 run = %+v (found %v), want its first failure", run, ok)
	}
}

// switchingLifecycle fails the named sessions' reactions after inner saw them.
type switchingLifecycle struct {
	inner Lifecycle
	fail  map[domain.SessionID]error
}

func (l *switchingLifecycle) ApplySCMObservation(ctx context.Context, id domain.SessionID, obs ports.SCMObservation) error {
	err := l.inner.ApplySCMObservation(ctx, id, obs)
	if failErr := l.fail[id]; failErr != nil {
		return failErr
	}
	return err
}
