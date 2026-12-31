package ladoreap

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

func TestParseMode(t *testing.T) {
	cases := []struct {
		in          string
		observe, ok bool
	}{
		{"", false, true},
		{"  ", false, true},
		{"observe", true, true},
		{" OBSERVE ", true, true},
		{"off", true, false},
		{"reap", true, false},
	}
	for _, tc := range cases {
		observe, ok := ParseMode(tc.in)
		if observe != tc.observe || ok != tc.ok {
			t.Errorf("ParseMode(%q) = %v, %v; want %v, %v", tc.in, observe, ok, tc.observe, tc.ok)
		}
	}
}

func TestNewNeedsKeySessionsAndGuard(t *testing.T) {
	s := newFakeSessions()
	g := newFakeGuard(s)
	for name, cfg := range map[string]Config{
		"no key":      {Sessions: s, Guard: g},
		"no sessions": {InstallKey: testKey, Guard: g},
		"no guard":    {InstallKey: testKey, Sessions: s},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("New with %s succeeded", name)
		}
	}
}

func TestRunReturnsAtOnceWhereUnsupported(t *testing.T) {
	procs := newFakeProcs()
	procs.disabled = true
	tr := newTestReaper(t, procs, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tr.Run(context.Background())
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return on an unsupported system")
	}
	if procs.scanCount() != 0 {
		t.Fatalf("scans = %d, want 0", procs.scanCount())
	}
}

func TestRunStopsWhenContextEnds(t *testing.T) {
	tr := newTestReaper(t, newFakeProcs(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		tr.Run(ctx)
	}()
	waitFor(t, 5*time.Second, "the first pass", func() bool { return tr.passes.full() == 1 })
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run kept going after its context ended")
	}
}

func TestNotifyNeverBlocks(t *testing.T) {
	tr := newTestReaper(t, newFakeProcs(), nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			tr.Notify(domain.SessionID("s"))
		}
		tr.Notify("  ")
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Notify blocked without a running loop")
	}
}

// A notification that comes while the guard is busy (Kill still cleaning up)
// is kept, and the session is reaped once the guard frees, without waiting
// for a periodic pass and without scanning /proc meanwhile.
func TestBusyGuardKeepsTheNotificationWithoutScanning(t *testing.T) {
	procs := newFakeProcs(ownProc(100, 1, "s1"))
	tr := newTestReaper(t, procs, nil)
	tr.sessions.live("s1")
	tr.start(t)

	tr.guard.setBusy("s1", true)
	tr.sessions.ended("s1")
	tr.Notify("s1")
	waitFor(t, 5*time.Second, "several guard checks", func() bool { return tr.guard.callsFor("s1") >= 5 })
	if n := procs.scanCount(); n != 1 {
		t.Fatalf("scans while the guard was busy = %d, want only the first", n)
	}
	if len(procs.sentSignals()) != 0 {
		t.Fatal("signaled while the guard was busy")
	}

	tr.guard.setBusy("s1", false)
	waitFor(t, 5*time.Second, "the process to end", func() bool { return !procs.alive(100) })
	if got := procs.sentSignals(); len(got) != 1 || got[0].sig != SigTerm {
		t.Fatalf("signals = %+v, want one SIGTERM", got)
	}
	if n := tr.passes.full(); n != 1 {
		t.Fatalf("full passes = %d, want only the first", n)
	}
}

// Notifications that pile up are handled in one pass.
func TestNotificationsAreBatched(t *testing.T) {
	procs := newFakeProcs(ownProc(100, 1, "a"), ownProc(200, 1, "b"))
	tr := newTestReaper(t, procs, func(c *Config) { c.Recheck = 50 * time.Millisecond })
	tr.sessions.live("a")
	tr.sessions.live("b")
	tr.start(t)

	tr.guard.setBusy("a", true)
	tr.guard.setBusy("b", true)
	tr.sessions.ended("a")
	tr.sessions.ended("b")
	tr.Notify("a")
	tr.Notify("b")
	tr.Notify("a")
	waitFor(t, 5*time.Second, "a guard check of both", func() bool { return tr.guard.callsFor("a") >= 1 && tr.guard.callsFor("b") >= 1 })
	tr.guard.release("a", "b")
	waitFor(t, 5*time.Second, "both processes to end", func() bool { return !procs.alive(100) && !procs.alive(200) })

	passes := tr.passes.all()
	if want := [][]domain.SessionID{nil, {"a", "b"}}; !reflect.DeepEqual(passes, want) {
		t.Fatalf("passes = %v, want %v", passes, want)
	}
}

// Notifications about sessions that are no targets leave the list after one
// guard check and scan nothing.
func TestNotificationOfANonTargetScansNothing(t *testing.T) {
	procs := newFakeProcs()
	tr := newTestReaper(t, procs, nil)
	tr.sessions.plain("plain")
	tr.start(t)
	tr.Notify("plain")
	tr.Notify("missing")
	waitFor(t, 5*time.Second, "the guard checks", func() bool {
		return tr.guard.callsFor("plain") == 1 && tr.guard.callsFor("missing") == 1
	})
	time.Sleep(100 * time.Millisecond)
	if tr.guard.callsFor("plain") != 1 || tr.guard.callsFor("missing") != 1 {
		t.Fatal("a non-target stayed on the waiting list")
	}
	if procs.scanCount() != 1 {
		t.Fatalf("scans = %d, want only the first", procs.scanCount())
	}
}

// A process that ignores SIGTERM gets SIGKILL once the grace period passed.
func TestSigkillAfterGrace(t *testing.T) {
	procs := newFakeProcs(ownProc(100, 1, "s1"))
	procs.ignore[100] = true
	tr := newTestReaper(t, procs, nil)
	tr.sessions.ended("s1")
	tr.start(t)

	waitFor(t, 5*time.Second, "SIGKILL", func() bool { return !procs.alive(100) })
	got := procs.sentSignals()
	if len(got) != 2 || got[0].sig != SigTerm || got[1].sig != SigKill {
		t.Fatalf("signals = %+v, want SIGTERM then SIGKILL", got)
	}
	if gap := got[1].at.Sub(got[0].at); gap < 200*time.Millisecond {
		t.Fatalf("SIGKILL came %v after SIGTERM, before the grace period", gap)
	}
	if n := tr.passes.full(); n != 1 {
		t.Fatalf("full passes = %d, want only the first", n)
	}
}

// SIGKILL only goes to a process that got SIGTERM: one first seen in the
// follow-up pass gets SIGTERM.
func TestSigkillOnlyAfterSigterm(t *testing.T) {
	procs := newFakeProcs(ownProc(100, 1, "s1"))
	procs.ignore[100] = true
	tr := newTestReaper(t, procs, func(c *Config) { c.Grace = 300 * time.Millisecond })
	tr.sessions.ended("s1")
	tr.start(t)
	waitFor(t, 5*time.Second, "SIGTERM", func() bool { return len(procs.sentSignals()) == 1 })
	late := ownProc(101, 1, "s1")
	procs.ignore[101] = true
	procs.add(late)
	waitFor(t, 5*time.Second, "SIGKILL to 100", func() bool { return !procs.alive(100) })

	var to101 []Signal
	for _, s := range procs.sentSignals() {
		if s.target.PID == 101 {
			to101 = append(to101, s.sig)
		}
	}
	if len(to101) == 0 || to101[0] != SigTerm {
		t.Fatalf("signals to the late process = %v, want SIGTERM first", to101)
	}
	waitFor(t, 5*time.Second, "SIGKILL to 101", func() bool { return !procs.alive(101) })
}

// A session restored in the grace period gets no SIGKILL, and when it ends
// again its processes start over with SIGTERM.
func TestNoSigkillWhenRestoredDuringGrace(t *testing.T) {
	procs := newFakeProcs(ownProc(100, 1, "s1"))
	procs.ignore[100] = true
	tr := newTestReaper(t, procs, func(c *Config) { c.Grace = 150 * time.Millisecond })
	tr.sessions.ended("s1")
	tr.start(t)
	waitFor(t, 5*time.Second, "SIGTERM", func() bool { return len(procs.sentSignals()) == 1 })
	tr.sessions.live("s1")
	waitFor(t, 5*time.Second, "the follow-up pass", func() bool { return len(tr.passes.all()) >= 2 })
	time.Sleep(400 * time.Millisecond)
	if got := procs.sentSignals(); len(got) != 1 || !procs.alive(100) {
		t.Fatalf("signals after a restore = %+v (alive %v), want only the first SIGTERM", got, procs.alive(100))
	}

	tr.sessions.ended("s1")
	tr.Notify("s1")
	waitFor(t, 5*time.Second, "a new SIGTERM", func() bool { return len(procs.sentSignals()) == 2 })
	if got := procs.sentSignals()[1].sig; got != SigTerm {
		t.Fatalf("signal after the session ended again = %v, want SIGTERM", got)
	}
}

// A busy guard at the follow-up keeps the SIGKILL for when it frees.
func TestSigkillWaitsForTheGuard(t *testing.T) {
	procs := newFakeProcs(ownProc(100, 1, "s1"))
	procs.ignore[100] = true
	tr := newTestReaper(t, procs, nil)
	tr.sessions.ended("s1")
	tr.start(t)
	waitFor(t, 5*time.Second, "SIGTERM", func() bool { return len(procs.sentSignals()) == 1 })
	tr.guard.setBusy("s1", true)
	time.Sleep(400 * time.Millisecond)
	if !procs.alive(100) {
		t.Fatal("SIGKILL while the guard was busy")
	}
	tr.guard.setBusy("s1", false)
	waitFor(t, 5*time.Second, "SIGKILL", func() bool { return !procs.alive(100) })
}

// Observe logs each target once and signals nothing.
func TestObserveSignalsNothing(t *testing.T) {
	procs := newFakeProcs(ownProc(100, 1, "s1"))
	tr := newTestReaper(t, procs, func(c *Config) { c.Observe = true })
	tr.sessions.ended("s1")
	tr.start(t)
	for i := 0; i < 3; i++ {
		tr.Notify("s1")
		n := i + 2
		waitFor(t, 5*time.Second, "a notified pass", func() bool { return len(tr.passes.all()) >= n })
	}
	if got := procs.sentSignals(); len(got) != 0 {
		t.Fatalf("observe sent %+v", got)
	}
	if got := tr.logs.results(t, 100); !reflect.DeepEqual(got, map[string]int{resultObserve: 1}) {
		t.Fatalf("log results for 100 = %v, want one observe line", got)
	}
}

// A pid whose start time or mark changed is not signaled and is logged once.
func TestChangedIdentityIsLeftAlone(t *testing.T) {
	procs := newFakeProcs(ownProc(100, 1, "s1"))
	procs.errs[100] = ErrChanged
	tr := newTestReaper(t, procs, nil)
	tr.sessions.ended("s1")
	tr.start(t)
	tr.Notify("s1")
	waitFor(t, 5*time.Second, "a second pass", func() bool { return len(tr.passes.all()) >= 2 })
	if !procs.alive(100) || len(procs.sentSignals()) != 0 {
		t.Fatal("a changed process was signaled")
	}
	if got := tr.logs.results(t, 100); !reflect.DeepEqual(got, map[string]int{resultIdentityChanged: 1}) {
		t.Fatalf("log results = %v, want one identity_changed line", got)
	}
}

// Without pidfd nothing is signaled and the reaper says so once.
func TestNoPidfdIsLoggedOnce(t *testing.T) {
	procs := newFakeProcs(ownProc(100, 1, "s1"), ownProc(101, 1, "s1"))
	procs.errs[100] = ErrUnsupported
	procs.errs[101] = ErrUnsupported
	tr := newTestReaper(t, procs, nil)
	tr.sessions.ended("s1")
	tr.start(t)
	tr.Notify("s1")
	waitFor(t, 5*time.Second, "a second pass", func() bool { return len(tr.passes.all()) >= 2 })
	n := strings.Count(tr.logs.String(), resultPidfdUnavailable)
	if n != 1 {
		t.Fatalf("pidfd_unavailable lines = %d, want 1", n)
	}
}

// Log-only processes are logged once per process and reason, not per pass.
func TestLogOnlyLinesAreLoggedOnce(t *testing.T) {
	procs := newFakeProcs(ownProc(100, 1, "gone"), Proc{PID: 101, PPID: 1, Start: 1010, TTY: 34816, Owned: true, EnvRead: true, Mark: mark(testKey, "s1")})
	tr := newTestReaper(t, procs, nil)
	tr.sessions.ended("s1")
	for i := 0; i < 3; i++ {
		tr.pass(context.Background(), nil)
	}
	if got := tr.logs.results(t, 100); !reflect.DeepEqual(got, map[string]int{resultSessionMissing: 1}) {
		t.Fatalf("results for 100 = %v", got)
	}
	if got := tr.logs.results(t, 101); !reflect.DeepEqual(got, map[string]int{resultProtected: 1}) {
		t.Fatalf("results for 101 = %v", got)
	}
}

// Every line about a process names its pid, start time, session and result,
// and never the mark or another environment value.
func TestLogLinesNameTheProcessAndNoEnvironment(t *testing.T) {
	procs := newFakeProcs(ownProc(100, 1, "s1"), ownProc(200, 1, "gone"))
	procs.ignore[100] = true
	tr := newTestReaper(t, procs, nil)
	tr.sessions.ended("s1")
	tr.start(t)
	waitFor(t, 5*time.Second, "SIGKILL", func() bool { return !procs.alive(100) })

	text := tr.logs.String()
	for _, banned := range []string{mark(testKey, "s1"), mark(testKey, "gone"), testKey, domain.LadoOwnerEnv} {
		if strings.Contains(text, banned) {
			t.Fatalf("log holds %q:\n%s", banned, text)
		}
	}
	seen := map[string]bool{}
	for _, l := range tr.logs.lines(t) {
		result, ok := l["result"].(string)
		if !ok || l["pid"] == nil {
			continue
		}
		seen[result] = true
		for _, k := range []string{"pid", "start", "session", "result"} {
			if _, ok := l[k]; !ok {
				t.Fatalf("line %v has no %s", l, k)
			}
		}
		for k := range l {
			switch k {
			case "time", "level", "msg", "pid", "start", "session", "result", "err":
			default:
				t.Fatalf("line %v has unexpected key %q", l, k)
			}
		}
	}
	for _, r := range []string{resultSigterm, resultSigkill, resultSessionMissing} {
		if !seen[r] {
			t.Fatalf("no %s line in:\n%s", r, text)
		}
	}
}

// The memory of signaled and logged processes follows the process table.
func TestMemoryFollowsTheProcessTable(t *testing.T) {
	procs := newFakeProcs(ownProc(100, 1, "gone"))
	tr := newTestReaper(t, procs, nil)
	tr.pass(context.Background(), nil)
	if len(tr.logged) != 1 {
		t.Fatalf("logged = %v", tr.logged)
	}
	procs.mu.Lock()
	delete(procs.procs, 100)
	procs.mu.Unlock()
	tr.pass(context.Background(), nil)
	if len(tr.logged) != 0 || len(tr.termed) != 0 {
		t.Fatalf("memory after the process ended: logged %v termed %v", tr.logged, tr.termed)
	}
}
