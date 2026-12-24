package scm

// These tests pin the runs of lifecycle delivery failures (LADO fork, issue
// #27, delivery.go): a run that goes on tells DeliveryAlerter once at the
// threshold and logs at ERROR only at its first failure, at the threshold and
// every deliveryFailureLogEvery; a delivery that goes through ends the run, so
// the next failure counts from one again. The same change is retried on every
// poll either way.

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

// switchLifecycle fails while err is set and counts every call.
type switchLifecycle struct {
	err   error
	calls int
}

func (l *switchLifecycle) ApplySCMObservation(context.Context, domain.SessionID, ports.SCMObservation) error {
	l.calls++
	return l.err
}

type deliveryAlert struct {
	session       domain.SessionID
	failures      int
	firstFailedAt time.Time
	at            time.Time
}

type fakeDeliveryAlerter struct {
	alerts []deliveryAlert
	err    error
}

func (a *fakeDeliveryAlerter) LifecycleDeliveryFailing(_ context.Context, session domain.SessionID, failures int, firstFailedAt, at time.Time) error {
	if a.err != nil {
		return a.err
	}
	a.alerts = append(a.alerts, deliveryAlert{session: session, failures: failures, firstFailedAt: firstFailedAt, at: at})
	return nil
}

// logRecord is one line a recordingHandler kept.
type logRecord struct {
	level slog.Level
	msg   string
}

type recordingHandler struct {
	mu      sync.Mutex
	records []logRecord
}

func (h *recordingHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *recordingHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, logRecord{level: r.Level, msg: r.Message})
	return nil
}
func (h *recordingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordingHandler) WithGroup(string) slog.Handler      { return h }

// lines lists the messages logged at level.
func (h *recordingHandler) lines(level slog.Level) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, r := range h.records {
		if r.level == level {
			out = append(out, r.msg)
		}
	}
	return out
}

// deliveryFixture polls one live session's changed PR once a minute.
type deliveryFixture struct {
	t        *testing.T
	provider *fakeProvider
	lc       *switchLifecycle
	alerter  *fakeDeliveryAlerter
	logs     *recordingHandler
	obs      *Observer
	start    time.Time
	now      time.Time
	polls    int
}

func newDeliveryFixture(t *testing.T) *deliveryFixture {
	t.Helper()
	store := testStoreWithSession()
	local := knownPR(1)
	local.MetadataHash = "old-metadata"
	store.prs["p-1"] = []domain.PullRequest{local}
	changed := testObs(1)
	changed.PR.Title = "changed title"
	f := &deliveryFixture{
		t: t,
		provider: &fakeProvider{
			repoGuards:   map[string]ports.SCMGuardResult{},
			openPRs:      map[string][]ports.SCMPRObservation{prKey(testRepo, 0): {changed.PR}},
			observations: map[string]ports.SCMObservation{prKey(testRepo, 1): changed},
			identity:     ports.SCMIdentity{Login: "alice", Human: true},
		},
		lc:      &switchLifecycle{err: errors.New("guard p-1: send: resume agent p-1: context deadline exceeded")},
		alerter: &fakeDeliveryAlerter{},
		logs:    &recordingHandler{},
		start:   time.Date(2026, 11, 29, 1, 55, 0, 0, time.UTC),
	}
	f.now = f.start
	f.obs = New(f.provider, store, f.lc, Config{
		Clock: func() time.Time { return f.now }, Tick: time.Hour, Logger: slog.New(f.logs), CacheMax: 128,
		ScopedIdentityResolver: f.provider, DeliveryAlerts: f.alerter,
	})
	return f
}

// poll runs one poll at the fixture's next minute. A new repo ETag each poll
// and the PR in the provider's changed list keep it in the refresh.
func (f *deliveryFixture) poll() {
	f.t.Helper()
	f.now = f.start.Add(time.Duration(f.polls) * time.Minute)
	f.provider.mu.Lock()
	f.provider.repoGuards[prKey(testRepo, 0)] = ports.SCMGuardResult{ETag: fmt.Sprintf("repo-%d", f.polls)}
	f.provider.mu.Unlock()
	f.polls++
	if err := f.obs.Poll(context.Background()); err != nil {
		f.t.Fatal(err)
	}
}

func TestDeliveryFailuresAlertOnceAtTheThresholdAndLogSparingly(t *testing.T) {
	f := newDeliveryFixture(t)
	// Ten failures within the first nine minutes: past the count, not the time.
	for range 10 {
		f.poll()
	}
	if len(f.alerter.alerts) != 0 {
		t.Fatalf("alerted before %s passed: %+v", DeliveryFailureAlertAfter, f.alerter.alerts)
	}
	f.poll() // minute 10
	if len(f.alerter.alerts) != 1 {
		t.Fatalf("alerts at the threshold = %+v, want one", f.alerter.alerts)
	}
	got := f.alerter.alerts[0]
	if got.session != "p-1" || got.failures != 11 || !got.firstFailedAt.Equal(f.start) || !got.at.Equal(f.start.Add(10*time.Minute)) {
		t.Fatalf("alert = %+v, want p-1 after 11 failures from %s", got, f.start)
	}
	// Another hour of failures tells nothing more.
	for range 60 {
		f.poll()
	}
	if len(f.alerter.alerts) != 1 {
		t.Fatalf("alerts after the threshold = %d, want still one", len(f.alerter.alerts))
	}
	// Every poll tried the same change again.
	if f.lc.calls != f.polls {
		t.Fatalf("lifecycle calls = %d over %d polls, want one each", f.lc.calls, f.polls)
	}
	// 71 failures log four ERROR lines: the first, the threshold at minute
	// 10, and minutes 40 and 70.
	want := []string{
		"scm observer: lifecycle notification failed",
		"scm observer: lifecycle notification keeps failing",
		"scm observer: lifecycle notification still failing",
		"scm observer: lifecycle notification still failing",
	}
	if errs := f.logs.lines(slog.LevelError); fmt.Sprint(errs) != fmt.Sprint(want) {
		t.Fatalf("ERROR lines over %d failures = %q, want %q", f.polls, errs, want)
	}
}

func TestDeliverySuccessEndsTheRunAndTheNextFailureCountsAgain(t *testing.T) {
	f := newDeliveryFixture(t)
	for range 10 { // minutes 0-9
		f.poll()
	}
	f.lc.err = nil
	f.poll() // minute 10: the change goes through
	if len(f.alerter.alerts) != 0 {
		t.Fatalf("a delivered run alerted: %+v", f.alerter.alerts)
	}
	if infos := f.logs.lines(slog.LevelInfo); len(infos) != 1 || infos[0] != "scm observer: lifecycle notification delivered again" {
		t.Fatalf("INFO lines after the delivery = %q, want the delivered-again line", infos)
	}
	if len(f.obs.deliveryRuns) != 0 {
		t.Fatalf("runs after the delivery = %+v, want none", f.obs.deliveryRuns)
	}

	f.lc.err = errors.New("lifecycle down again")
	for range 10 { // minutes 11-20: three failures and more, not ten minutes
		f.poll()
	}
	if len(f.alerter.alerts) != 0 {
		t.Fatalf("the new run alerted before its own threshold: %+v", f.alerter.alerts)
	}
	run := f.obs.deliveryRuns[deliveryRunKey("p-1", prKey(testRepo, 1))]
	if run.failures != 10 || !run.firstFailedAt.Equal(f.start.Add(11*time.Minute)) {
		t.Fatalf("new run = %+v, want 10 failures from minute 11", run)
	}
	f.poll() // minute 21
	if len(f.alerter.alerts) != 1 || f.alerter.alerts[0].failures != 11 || !f.alerter.alerts[0].firstFailedAt.Equal(f.start.Add(11*time.Minute)) {
		t.Fatalf("alerts of the new run = %+v, want one after 11 failures from minute 11", f.alerter.alerts)
	}
	// The second run logged its first failure again.
	if errs := f.logs.lines(slog.LevelError); len(errs) != 3 || errs[1] != "scm observer: lifecycle notification failed" {
		t.Fatalf("ERROR lines = %q, want first failure, first failure, threshold", errs)
	}
}

func TestDeliveryAlertThatFailsIsTriedAgainAtTheNextFailure(t *testing.T) {
	f := newDeliveryFixture(t)
	f.alerter.err = errors.New("db locked")
	for range 11 { // minutes 0-10: the threshold, but the alert fails
		f.poll()
	}
	f.alerter.err = nil
	f.poll()
	f.poll()
	if len(f.alerter.alerts) != 1 || f.alerter.alerts[0].failures != 12 {
		t.Fatalf("alerts = %+v, want one at the failure after the failed alert", f.alerter.alerts)
	}
	// The threshold was logged once, not on each try of the alert.
	keeps := 0
	for _, msg := range f.logs.lines(slog.LevelError) {
		if msg == "scm observer: lifecycle notification keeps failing" {
			keeps++
		}
	}
	if keeps != 1 {
		t.Fatalf("threshold ERROR lines = %d, want 1", keeps)
	}
}

func TestDeliveryRunsWithoutAlerterOnlyLog(t *testing.T) {
	f := newDeliveryFixture(t)
	f.obs.deliveryAlerts = nil
	for range 12 {
		f.poll()
	}
	errs := f.logs.lines(slog.LevelError)
	if len(errs) != 2 || errs[1] != "scm observer: lifecycle notification keeps failing" {
		t.Fatalf("ERROR lines = %q, want the first failure and the threshold", errs)
	}
}

func TestDeliveryRunsAreForgottenWhenTheyStopFailing(t *testing.T) {
	f := newDeliveryFixture(t)
	f.poll()
	if len(f.obs.deliveryRuns) != 1 {
		t.Fatalf("runs = %+v, want one", f.obs.deliveryRuns)
	}
	f.obs.expireDeliveryRuns(f.now.Add(deliveryFailureForget))
	if len(f.obs.deliveryRuns) != 1 {
		t.Fatal("a run was forgotten at the forget window, want it kept until past it")
	}
	f.obs.expireDeliveryRuns(f.now.Add(deliveryFailureForget + time.Second))
	if len(f.obs.deliveryRuns) != 0 {
		t.Fatalf("runs past the forget window = %+v, want none", f.obs.deliveryRuns)
	}
}

func TestDeliveryRunEndsWhenTheSessionGetsNoReaction(t *testing.T) {
	f := newDeliveryFixture(t)
	f.poll()
	store := f.obs.store.(*fakeStore)
	store.mu.Lock()
	store.sessions[0].IsTerminated = true
	store.mu.Unlock()
	f.obs.retainedSessions = retainOnly("p-1")
	f.poll()
	if len(f.obs.deliveryRuns) != 0 {
		t.Fatalf("runs of an ended session = %+v, want none", f.obs.deliveryRuns)
	}
	if f.lc.calls != 1 {
		t.Fatalf("lifecycle calls = %d, want only the live session's one", f.lc.calls)
	}
	if infos := f.logs.lines(slog.LevelInfo); len(infos) != 1 || infos[0] != "scm observer: lifecycle notification no longer needed" {
		t.Fatalf("INFO lines = %q, want the no-longer-needed line", infos)
	}
}
