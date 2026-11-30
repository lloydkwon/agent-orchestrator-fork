package ladophone

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// restart is the daemon starting again over the same store, state folder
// and tailscale: the old service closes (its socket goes, the setting and
// tailscale serve stay) and a new one is made from the same options.
func (h *phoneHarness) restart() *Service {
	h.t.Helper()
	h.s.Close()
	s := New(h.opts)
	h.t.Cleanup(s.Close)
	h.s = s
	return s
}

// quickResumeWait checks again every millisecond for a fifth of a second,
// so a refusal that waited for tailscale shows as many status reads.
var quickResumeWait = resumeWait{window: 200 * time.Millisecond, first: time.Millisecond, most: time.Millisecond}

// newResumeHarness is phone approval turned on with a notifier, then the
// daemon restarted, with quickResumeWait.
func newResumeHarness(t *testing.T) (*phoneHarness, *fakeNotifier) {
	t.Helper()
	return newResumeHarnessWaiting(t, quickResumeWait)
}

// newResumeHarnessWaiting is newResumeHarness with wait for tailscale.
func newResumeHarnessWaiting(t *testing.T, wait resumeWait) (*phoneHarness, *fakeNotifier) {
	t.Helper()
	alerts := &fakeNotifier{}
	h := newPhoneHarnessWith(t, func(o *Options) { o.Notifier = alerts; o.resumeWait = wait })
	h.enable()
	h.restart()
	if socketExists(h.socket()) {
		t.Fatal("the socket outlived the closed service")
	}
	return h, alerts
}

func (h *phoneHarness) listening() bool {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	return h.s.server != nil
}

func TestResumeDoesNothingWhenOff(t *testing.T) {
	h := newPhoneHarness(t)
	if err := h.s.Resume(context.Background()); err != nil {
		t.Fatalf("Resume while off: %v", err)
	}
	if calls := h.ts.allCalls(); len(calls) != 0 {
		t.Fatalf("Resume while off asked tailscale %q", calls)
	}
	if socketExists(h.socket()) || h.listening() {
		t.Fatal("Resume while off opened the socket")
	}
}

func TestResumeReopensWhenServeIsOurs(t *testing.T) {
	h, alerts := newResumeHarness(t)
	changes := len(h.ts.changes())
	if err := h.s.Resume(context.Background()); err != nil {
		t.Fatalf("Resume: %v\n%s", err, h.logs)
	}
	if !socketExists(h.socket()) || !h.listening() {
		t.Fatal("Resume did not reopen the socket")
	}
	if got := h.ts.changes(); len(got) != changes {
		t.Fatalf("Resume changed tailscale serve: %q", got[changes:])
	}
	h.s.mu.Lock()
	gate := h.s.gate
	h.s.mu.Unlock()
	if gate.Host != testHost || gate.OwnerLogin != testOwner || !slices.Contains(gate.SelfIPs, netip.MustParseAddr(testSelfV4)) {
		t.Fatalf("resumed gate = %+v", gate)
	}
	st, err := h.s.Status(context.Background())
	if err != nil || !st.Enabled || !st.Listening {
		t.Fatalf("Status after Resume = %+v, %v", st, err)
	}
	if kinds := alerts.kinds(); len(kinds) != 0 {
		t.Fatalf("Resume raised %q", kinds)
	}
}

func TestResumeLeavesForeignServeClosed(t *testing.T) {
	for name, edit := range map[string]func(f *fakeTailscale){
		"other proxy": func(f *fakeTailscale) { f.target = "http://127.0.0.1:9999" },
		"other unix":  func(f *fakeTailscale) { f.target = "unix:/tmp/other.sock" },
		"cleared":     func(f *fakeTailscale) { f.target = "" },
		"funnel on":   func(f *fakeTailscale) { f.funnel = true },
	} {
		t.Run(name, func(t *testing.T) {
			h, alerts := newResumeHarness(t)
			h.ts.mu.Lock()
			edit(h.ts)
			target := h.ts.target
			h.ts.mu.Unlock()
			changes := len(h.ts.changes())
			reads := statusReads(h.ts.allCalls())
			if err := h.s.Resume(context.Background()); !errors.Is(err, ErrResumeRefused) {
				t.Fatalf("Resume over a serve port that is not its own = %v, want %v", err, ErrResumeRefused)
			}
			if got := statusReads(h.ts.allCalls()) - reads; got != 1 {
				t.Fatalf("Resume read tailscale's status %d times; a refusal other than tailscale not answering must not check again", got)
			}
			if socketExists(h.socket()) || h.listening() {
				t.Fatal("Resume opened the socket")
			}
			if got := h.ts.changes(); len(got) != changes || h.ts.currentTarget() != target {
				t.Fatalf("Resume changed tailscale serve: %q, target %q", got[changes:], h.ts.currentTarget())
			}
			if !h.settings().Enabled {
				t.Fatal("Resume turned the setting off")
			}
			if !slices.Contains(alerts.kinds(), AlertResumeRefused) {
				t.Fatalf("alerts %q, want %s", alerts.kinds(), AlertResumeRefused)
			}
		})
	}
}

func TestResumeRefusesAnotherNodeOrOwner(t *testing.T) {
	for name, self := range map[string]string{
		"node":  `{"BackendState":"Running","Self":{"DNSName":"other.tail1234.ts.net.","TailscaleIPs":["100.64.0.9"],"UserID":42},"User":{"42":{"LoginName":"` + testOwner + `"}}}`,
		"owner": `{"BackendState":"Running","Self":{"DNSName":"` + testDNS + `.","TailscaleIPs":["100.64.0.9"],"UserID":7},"User":{"7":{"LoginName":"other@example.com"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			h, alerts := newResumeHarness(t)
			h.ts.mu.Lock()
			h.ts.self = self
			h.ts.mu.Unlock()
			reads := statusReads(h.ts.allCalls())
			if err := h.s.Resume(context.Background()); !errors.Is(err, ErrResumeRefused) {
				t.Fatalf("Resume for another node or owner = %v, want %v", err, ErrResumeRefused)
			}
			if got := statusReads(h.ts.allCalls()) - reads; got != 1 {
				t.Fatalf("Resume read tailscale's status %d times; a refusal other than tailscale not answering must not check again", got)
			}
			if socketExists(h.socket()) || h.listening() {
				t.Fatal("Resume opened the socket")
			}
			if !slices.Contains(alerts.kinds(), AlertResumeRefused) {
				t.Fatalf("alerts %q, want %s", alerts.kinds(), AlertResumeRefused)
			}
		})
	}
}

func TestResumeRefusesSameUIDTailscaled(t *testing.T) {
	h, alerts := newResumeHarness(t)
	h.s.tailscaledUID = func() (int, error) { return os.Getuid(), nil }
	calls := len(h.ts.allCalls())
	if err := h.s.Resume(context.Background()); err == nil {
		t.Fatal("Resume opened phone approval with tailscaled running as the daemon's user")
	}
	if socketExists(h.socket()) || h.listening() {
		t.Fatal("Resume opened the socket")
	}
	if got := h.ts.allCalls(); len(got) != calls {
		t.Fatalf("Resume asked tailscale %q before refusing", got[calls:])
	}
	if !h.settings().Enabled {
		t.Fatal("Resume turned the setting off")
	}
	if !slices.Contains(alerts.kinds(), AlertResumeRefused) {
		t.Fatalf("alerts %q, want %s", alerts.kinds(), AlertResumeRefused)
	}
}

// refusals counts the warnings that phone approval stays closed.
func (h *phoneHarness) refusals() int {
	return strings.Count(h.logs.String(), "phone approval is on but stays closed")
}

func TestResumeWaitsForTailscaleToAnswer(t *testing.T) {
	h, alerts := newResumeHarnessWaiting(t, resumeWait{window: time.Minute, first: time.Millisecond, most: 4 * time.Millisecond})
	h.ts.mu.Lock()
	h.ts.starting = 3
	h.ts.mu.Unlock()
	reads := statusReads(h.ts.allCalls())
	if err := h.s.Resume(context.Background()); err != nil {
		t.Fatalf("Resume after tailscale answered: %v\n%s", err, h.logs)
	}
	if got := statusReads(h.ts.allCalls()) - reads; got != 4 {
		t.Fatalf("Resume read tailscale's status %d times, want 3 while starting and 1 more", got)
	}
	if !socketExists(h.socket()) || !h.listening() {
		t.Fatal("Resume did not reopen the socket once tailscale answered")
	}
	if kinds := alerts.kinds(); len(kinds) != 0 {
		t.Fatalf("Resume raised %q while waiting for tailscale", kinds)
	}
	if n := h.refusals(); n != 0 || !strings.Contains(h.logs.String(), "phone approval reopened") {
		t.Fatalf("logs have %d refusals and no reopening:\n%s", n, h.logs)
	}
}

func TestResumeChecksEverythingOnceTailscaleAnswers(t *testing.T) {
	h, alerts := newResumeHarnessWaiting(t, resumeWait{window: time.Minute, first: time.Millisecond, most: time.Millisecond})
	h.ts.mu.Lock()
	h.ts.starting = 2
	h.ts.funnel = true
	h.ts.mu.Unlock()
	reads := statusReads(h.ts.allCalls())
	if err := h.s.Resume(context.Background()); !errors.Is(err, ErrResumeRefused) {
		t.Fatalf("Resume with funnel on once tailscale answered = %v, want %v", err, ErrResumeRefused)
	}
	if got := statusReads(h.ts.allCalls()) - reads; got != 3 {
		t.Fatalf("Resume read tailscale's status %d times, want 2 while starting and 1 more", got)
	}
	if socketExists(h.socket()) || h.listening() {
		t.Fatal("Resume opened the socket with funnel on")
	}
	if kinds := alerts.kinds(); !slices.Equal(kinds, []string{AlertResumeRefused}) {
		t.Fatalf("alerts %q, want one %s", kinds, AlertResumeRefused)
	}
	if !strings.Contains(h.logs.String(), "tailscale funnel is on") {
		t.Fatalf("the refusal does not name funnel:\n%s", h.logs)
	}
}

func TestResumeGivesUpWhenTailscaleNeverAnswers(t *testing.T) {
	wait := resumeWait{window: 30 * time.Millisecond, first: time.Millisecond, most: 5 * time.Millisecond}
	h, alerts := newResumeHarnessWaiting(t, wait)
	h.ts.mu.Lock()
	h.ts.starting = -1
	h.ts.mu.Unlock()
	reads := statusReads(h.ts.allCalls())
	started := time.Now()
	err := h.s.Resume(context.Background())
	if !errors.Is(err, ErrResumeRefused) {
		t.Fatalf("Resume with tailscale never answering = %v, want %v", err, ErrResumeRefused)
	}
	if took := time.Since(started); took < wait.window {
		t.Fatalf("Resume gave up after %v, before its %v", took, wait.window)
	}
	if got := statusReads(h.ts.allCalls()) - reads; got < 3 {
		t.Fatalf("Resume read tailscale's status %d times; it should check again while it waits", got)
	}
	if socketExists(h.socket()) || h.listening() {
		t.Fatal("Resume opened the socket")
	}
	if !h.settings().Enabled {
		t.Fatal("Resume turned the setting off")
	}
	if kinds := alerts.kinds(); !slices.Equal(kinds, []string{AlertResumeRefused}) {
		t.Fatalf("alerts %q, want one %s", kinds, AlertResumeRefused)
	}
	if n := h.refusals(); n != 1 {
		t.Fatalf("logs have %d refusals, want 1:\n%s", n, h.logs)
	}
}

func TestResumeStopsWaitingWhenTheDaemonStops(t *testing.T) {
	h, alerts := newResumeHarnessWaiting(t, resumeWait{window: time.Hour, first: time.Hour, most: time.Hour})
	read := make(chan struct{}, 1)
	h.ts.mu.Lock()
	h.ts.starting = -1
	h.ts.onStatus = func(int) {
		select {
		case read <- struct{}{}:
		default:
		}
	}
	h.ts.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.s.Resume(ctx) }()
	<-read
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrResumeRefused) {
			t.Fatalf("Resume stopped with %v, want %v and no refusal", err, context.Canceled)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Resume kept waiting for tailscale after its context ended")
	}
	if socketExists(h.socket()) || h.listening() {
		t.Fatal("Resume opened the socket")
	}
	if kinds := alerts.kinds(); len(kinds) != 0 {
		t.Fatalf("Resume raised %q when the daemon stopped", kinds)
	}
	if n := h.refusals(); n != 0 {
		t.Fatalf("logs have %d refusals when the daemon stopped:\n%s", n, h.logs)
	}
}

func TestResumeReadsTheSettingAgainAtEachCheck(t *testing.T) {
	h, alerts := newResumeHarnessWaiting(t, resumeWait{window: time.Minute, first: time.Millisecond, most: time.Millisecond})
	var turnedOff error
	h.ts.mu.Lock()
	h.ts.starting = -1
	reads := statusReads(h.ts.calls)
	h.ts.onStatus = func(n int) {
		// The setting turns off during the second check. The hook runs
		// inside that check, under s.mu, so it writes the store directly
		// rather than calling Disable; the third check must read it.
		if n == reads+2 {
			_, _, turnedOff = h.store.DisableLadoPhone(context.Background(), h.s.event(AuditDisabled, "daemon", "phone_approval", map[string]any{}))
		}
	}
	h.ts.mu.Unlock()
	if err := h.s.Resume(context.Background()); err != nil {
		t.Fatalf("Resume after phone approval was turned off: %v", err)
	}
	if turnedOff != nil {
		t.Fatal(turnedOff)
	}
	if got := statusReads(h.ts.allCalls()) - reads; got != 2 {
		t.Fatalf("Resume read tailscale's status %d times after phone approval was turned off at the 2nd", got)
	}
	if socketExists(h.socket()) || h.listening() || h.settings().Enabled {
		t.Fatal("Resume reopened phone approval turned off while it waited")
	}
	if kinds := alerts.kinds(); len(kinds) != 0 {
		t.Fatalf("Resume raised %q", kinds)
	}
}

func TestResumeDoesNotHoldTheLockWhileWaiting(t *testing.T) {
	h, alerts := newResumeHarnessWaiting(t, resumeWait{window: time.Hour, first: time.Hour, most: time.Hour})
	read := make(chan struct{}, 1)
	h.ts.mu.Lock()
	h.ts.starting = -1
	h.ts.onStatus = func(int) {
		select {
		case read <- struct{}{}:
		default:
		}
	}
	h.ts.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resumed := make(chan error, 1)
	go func() { resumed <- h.s.Resume(ctx) }()
	<-read

	// Resume now waits an hour for tailscale. The desktop app's calls must
	// not wait with it.
	type answer struct {
		st  Status
		err error
	}
	call := func(name string, do func() (Status, error)) Status {
		t.Helper()
		got := make(chan answer, 1)
		go func() {
			st, err := do()
			got <- answer{st, err}
		}()
		select {
		case a := <-got:
			if a.err != nil {
				t.Fatalf("%s while Resume waits: %v", name, a.err)
			}
			return a.st
		case <-time.After(5 * time.Second):
			t.Fatalf("%s waited for Resume waiting for tailscale", name)
		}
		return Status{}
	}
	if st := call("Status", func() (Status, error) { return h.s.Status(context.Background()) }); !st.Enabled || st.Listening {
		t.Fatalf("Status while Resume waits = %+v, want on and closed", st)
	}
	if st := call("Disable", func() (Status, error) { return h.s.Disable(context.Background()) }); st.Enabled {
		t.Fatalf("Disable while Resume waits = %+v, want off", st)
	}
	select {
	case err := <-resumed:
		t.Fatalf("Resume returned %v before its wait ended", err)
	default:
	}

	cancel()
	select {
	case err := <-resumed:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Resume stopped with %v, want %v", err, context.Canceled)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Resume kept waiting for tailscale after its context ended")
	}
	if socketExists(h.socket()) || h.listening() || h.settings().Enabled {
		t.Fatal("Resume reopened phone approval turned off while it waited")
	}
	if kinds := alerts.kinds(); len(kinds) != 0 {
		t.Fatalf("Resume raised %q", kinds)
	}
}
