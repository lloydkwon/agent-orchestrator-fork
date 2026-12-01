package ladophone

// Reopening phone approval when the daemon starts. The setting outlives the
// daemon and so does tailscale serve (--bg); the socket and the phone's
// sessions do not. Resume reopens the socket only when what turning it on
// checked still holds, and never changes tailscale serve: a port that no
// longer points at the socket, or has funnel on, stays as it is, and so does
// the setting, while the socket stays closed until the developer turns phone
// approval on again.
//
// After a reboot the daemon can start before tailscale has joined the
// tailnet, so a tailscale that has not answered yet is checked again for a
// while before Resume gives up. Every other refusal is final at once.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// AlertResumeRefused is raised when phone approval is on but the daemon did
// not reopen its socket when it started.
const AlertResumeRefused = "phone_approval.resume_refused"

// ErrResumeRefused means phone approval is on but Resume left its socket
// closed.
var ErrResumeRefused = errors.New("phone approval stays closed")

// resumeWait is how long and how often Resume checks again when tailscale
// has not answered.
type resumeWait struct {
	// window is how long after its first check Resume keeps checking.
	window time.Duration
	// first is the wait before the second check; each later wait doubles,
	// up to most.
	first, most time.Duration
}

// defaultResumeWait fits the developer's machine: after the reboot of
// 2026-11-30 tailscaled started at 13:59:33, had a network at 13:59:40 and
// was Running at 13:59:47, while the daemon checked at 13:59:44. Three
// minutes leave room for a slower network; waits from 2 seconds doubling to
// 15 seconds reopen within 15 seconds of tailscale answering, in about 15
// checks.
var defaultResumeWait = resumeWait{window: 3 * time.Minute, first: 2 * time.Second, most: 15 * time.Second}

// resumeCheck is what one check of Resume found.
type resumeCheck struct {
	// settings are the phone approval settings the check read.
	settings domain.LadoPhoneSettings
	// reopened says the check opened the socket again.
	reopened bool
	// why says why the socket stays closed, with the error behind it when
	// there is one. Empty with reopened false, there was nothing to reopen.
	why string
	err error
	// tailscaleSilent says tailscale did not answer, which it may still do
	// after a reboot.
	tailscaleSilent bool
}

// Resume reopens the socket of phone approval left on by an earlier daemon.
// Off, it does nothing and asks tailscale nothing. On, it checks again what
// Enable checked: Linux, tailscaled running as another uid, this machine
// still the MagicDNS name and owner recorded, the socket in the same place,
// and the serve port pointing at it without funnel. Then it reopens the
// socket behind a gate with this machine's current tailnet addresses. It
// needs no presence proof, since it opens nothing turning it on did not.
//
// When tailscale does not answer, Resume checks everything again with
// growing waits for s.resumeWait.window, holding s.mu only while it checks.
// It stops at once when ctx ends and returns ctx's error, raising nothing.
// When a check fails otherwise, or tailscale never answers, it logs, raises
// AlertResumeRefused and returns an error wrapping ErrResumeRefused; the
// daemon keeps starting.
func (s *Service) Resume(ctx context.Context) error {
	started := time.Now()
	wait := s.resumeWait.first
	for waited := false; ; waited = true {
		check, err := s.resumeOnce(ctx)
		if err != nil {
			return err
		}
		if !check.tailscaleSilent {
			return s.resumeEnd(ctx, check)
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("stopped waiting for tailscale: %w", err)
		}
		left := s.resumeWait.window - time.Since(started)
		if left <= 0 {
			return s.resumeEnd(ctx, check)
		}
		if !waited {
			s.log.Info("lado phone: tailscale has not answered yet; checking again", "for", left.Round(time.Second), "error", check.err)
		}
		if err := sleepCtx(ctx, min(wait, left)); err != nil {
			return fmt.Errorf("stopped waiting for tailscale: %w", err)
		}
		wait = min(2*wait, s.resumeWait.most)
	}
}

// resumeOnce is one check of Resume. It reads the setting again, so a
// developer who turned phone approval off or on while Resume waited is
// left as they are.
func (s *Service) resumeOnce(ctx context.Context) (resumeCheck, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings, err := s.store.LadoPhoneSettings(ctx)
	if err != nil {
		return resumeCheck{}, fmt.Errorf("read the phone approval settings: %w", err)
	}
	if !settings.Enabled || s.server != nil {
		// Off, or turned on again while Resume waited: nothing to reopen.
		return resumeCheck{settings: settings}, nil
	}
	gate, why, err := s.resumeGate(ctx, settings)
	if why == "" {
		if err = s.restartLocked(gate); err != nil {
			why = "its socket could not be opened"
		}
	}
	return resumeCheck{settings: settings, reopened: why == "", why: why, err: err, tailscaleSilent: why == tailscaleSilentReason}, nil
}

// resumeEnd logs and raises what Resume's last check found.
func (s *Service) resumeEnd(ctx context.Context, check resumeCheck) error {
	switch {
	case check.why != "":
		s.log.Warn("lado phone: phone approval is on but stays closed", "reason", check.why, "error", check.err)
		s.alert(ctx, AlertResumeRefused, "Phone approval is on but stays closed: "+check.why+". Turn it on again in Settings.")
		return fmt.Errorf("%w: %s", ErrResumeRefused, check.why)
	case check.reopened:
		s.log.Info("lado phone: phone approval reopened", "origin", check.settings.Origin, "owner", check.settings.OwnerLogin)
	}
	return nil
}

// sleepCtx waits for d, or returns ctx's error when ctx ends first.
func sleepCtx(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// tailscaleSilentReason is resumeGate's reason when tailscale did not
// answer, the one reason Resume checks again for.
const tailscaleSilentReason = "tailscale is not running or did not answer"

// resumeGate checks what Resume checks before it opens anything and returns
// the gate to open, or why it must not open, with the error behind it when
// there is one. The caller holds s.mu.
func (s *Service) resumeGate(ctx context.Context, settings domain.LadoPhoneSettings) (GateConfig, string, error) {
	if s.goos != "linux" {
		return GateConfig{}, "it works on Linux only", nil
	}
	uid, err := s.tailscaledUID()
	if err != nil {
		return GateConfig{}, "tailscaled's uid is unknown", err
	}
	if uid == s.selfUID() {
		return GateConfig{}, "tailscaled runs as your own user", nil
	}
	self, err := s.ts.Self(ctx)
	if err != nil {
		return GateConfig{}, tailscaleSilentReason, err
	}
	port := settings.ServePort
	if port == 0 {
		port = s.port
	}
	gate := GateConfig{Host: fmt.Sprintf("%s:%d", self.DNSName, port), OwnerLogin: settings.OwnerLogin, SelfIPs: self.IPs}
	switch {
	case self.DNSName != settings.RPID || gate.Origin() != settings.Origin:
		return GateConfig{}, "this machine's MagicDNS name is not the one it was turned on for", nil
	case !strings.EqualFold(self.Login, settings.OwnerLogin):
		return GateConfig{}, "this machine's tailnet owner is not the one who turned it on", nil
	case settings.SocketPath != "" && settings.SocketPath != s.socketPath:
		return GateConfig{}, "its socket is not where it was turned on", nil
	}
	target, err := s.ts.ServeTarget(ctx, port)
	if err != nil {
		return GateConfig{}, "tailscale serve status could not be read", err
	}
	if target != ServeTargetFor(s.socketPath) {
		return GateConfig{}, fmt.Sprintf("tailscale serve port %d no longer points at it", port), nil
	}
	funnel, err := s.ts.FunnelOn(ctx, port)
	if err != nil {
		return GateConfig{}, "tailscale serve status could not be read", err
	}
	if funnel {
		return GateConfig{}, fmt.Sprintf("tailscale funnel is on for port %d", port), nil
	}
	return gate, "", nil
}
