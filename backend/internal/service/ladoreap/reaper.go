// Package ladoreap ends the processes a finished LADO execution worker left
// running (LADO fork, issue #249). The session manager puts an owner mark,
// domain.LadoOwnerEnv = "<installation key>:<session id>", in the start
// environment of single, part, merge and integration workers; every process
// they start inherits it, even one that left the worker's process group or
// session with setsid. The reaper scans /proc for this installation's marks
// and, under the session's operation guard, sends SIGTERM and after a grace
// period SIGKILL to the processes of sessions that are terminated LADO
// execution workers. It never goes by process name, port or folder.
//
// It runs on Linux only (pidfd signals, /proc); elsewhere Run returns at once.
package ladoreap

import (
	"context"
	"log/slog"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// ModeEnv is the daemon environment variable that switches the reaper to
// observe: it logs what it would signal and signals nothing. Unset, the
// reaper ends processes.
const ModeEnv = "AO_LADO_REAP"

// modeObserve is ModeEnv's value for observe.
const modeObserve = "observe"

// ParseMode reads ModeEnv's value. Empty means reap; "observe" means observe.
// Any other value also means observe, the safe side, and ok is false so the
// caller can warn.
func ParseMode(value string) (observe, ok bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "":
		return false, true
	case modeObserve:
		return true, true
	}
	return true, false
}

// Defaults of Config.
const (
	DefaultPeriod  = 10 * time.Minute
	DefaultRecheck = 5 * time.Second
	DefaultGrace   = 10 * time.Second
)

// GuardResult is what Guard.WithEndedRun found.
type GuardResult int

const (
	// GuardBusy means another operation holds the session (Kill still cleaning
	// up, a restore, a restart). The session stays on the waiting list.
	GuardBusy GuardResult = iota
	// GuardNotTarget means no row, not terminated, or no LADO execution
	// worker.
	GuardNotTarget
	// GuardRan means fn ran under the session's guard.
	GuardRan
)

// Guard runs fn under a session's operation guard when the session is a
// terminated LADO execution worker. It must not wait for the guard.
type Guard interface {
	WithEndedRun(ctx context.Context, id domain.SessionID, fn func(context.Context) error) (GuardResult, error)
}

// SessionLookup reads a session's row.
type SessionLookup interface {
	GetSession(ctx context.Context, id domain.SessionID) (domain.SessionRecord, bool, error)
}

// Signal is a signal the reaper sends.
type Signal int

const (
	// SigTerm asks the process to end.
	SigTerm Signal = iota
	// SigKill ends it.
	SigKill
)

// Errors of ProcessSource.Signal.
var (
	// ErrGone: the process ended before the signal.
	ErrGone = errors.New("LADO reap: process gone")
	// ErrChanged: the pid now names another process, or the process's mark
	// or terminal changed.
	ErrChanged = errors.New("LADO reap: process changed")
	// ErrUnsupported: the system cannot hold a process by handle (no pidfd).
	ErrUnsupported = errors.New("LADO reap: pidfd unsupported")
)

// ProcessSource scans and signals processes. DefaultProcesses is the system's.
type ProcessSource interface {
	// Supported reports whether this system can scan and signal at all.
	Supported() bool
	// Scan lists every process once.
	Scan(ctx context.Context) ([]Proc, error)
	// Signal holds t's process by handle, checks its start time, mark and
	// terminal again and sends sig through that handle.
	Signal(t Target, sig Signal) error
}

// Config sets up a Reaper.
type Config struct {
	// InstallKey is this installation's key (LoadInstallKey). Required.
	InstallKey string
	Sessions   SessionLookup
	Guard      Guard
	// Processes is nil for DefaultProcesses.
	Processes ProcessSource
	Logger    *slog.Logger
	// Observe logs targets and signals nothing (ModeEnv).
	Observe bool
	// Period is the time between full passes, Recheck the time between guard
	// checks of waiting sessions, Grace the time between SIGTERM and SIGKILL.
	// Zero picks the default.
	Period  time.Duration
	Recheck time.Duration
	Grace   time.Duration
}

// procKey names one process: a pid and its start time.
type procKey struct {
	pid   int
	start uint64
}

// termed is a process that got SIGTERM from this reaper.
type termed struct {
	session  domain.SessionID
	deadline time.Time
}

// logKey keeps a log-only line to once per process and result.
type logKey struct {
	proc   procKey
	result string
}

// Reaper finds and ends the processes of ended LADO execution workers.
// Notify may be called from any goroutine; everything else runs on Run's.
type Reaper struct {
	key      string
	sessions SessionLookup
	guard    Guard
	procs    ProcessSource
	log      *slog.Logger
	observe  bool
	period   time.Duration
	recheck  time.Duration
	grace    time.Duration
	selfPID  int

	mu       sync.Mutex
	incoming map[domain.SessionID]struct{}
	wake     chan struct{}

	// Run's state.
	pending       map[domain.SessionID]struct{}
	termed        map[procKey]termed
	followUp      map[domain.SessionID]time.Time
	logged        map[logKey]struct{}
	warnedNoPidfd bool

	// passHook, when set, is called after every pass with the sessions it
	// was limited to (nil for a full pass). Tests only.
	passHook func(only []domain.SessionID)
	// probeHook, when set, is called after every guard check of the waiting
	// list. Tests only.
	probeHook func()
}

// New returns a Reaper. It fails without a key, a session lookup or a guard.
func New(cfg Config) (*Reaper, error) {
	if strings.TrimSpace(cfg.InstallKey) == "" {
		return nil, errors.New("LADO reap: no installation key")
	}
	if cfg.Sessions == nil || cfg.Guard == nil {
		return nil, errors.New("LADO reap: needs a session lookup and a guard")
	}
	r := &Reaper{
		key:      cfg.InstallKey,
		sessions: cfg.Sessions,
		guard:    cfg.Guard,
		procs:    cfg.Processes,
		log:      cfg.Logger,
		observe:  cfg.Observe,
		period:   orDefault(cfg.Period, DefaultPeriod),
		recheck:  orDefault(cfg.Recheck, DefaultRecheck),
		grace:    orDefault(cfg.Grace, DefaultGrace),
		selfPID:  os.Getpid(),
		incoming: map[domain.SessionID]struct{}{},
		wake:     make(chan struct{}, 1),
		pending:  map[domain.SessionID]struct{}{},
		termed:   map[procKey]termed{},
		followUp: map[domain.SessionID]time.Time{},
		logged:   map[logKey]struct{}{},
	}
	if r.procs == nil {
		r.procs = DefaultProcesses()
	}
	if r.log == nil {
		r.log = slog.New(slog.DiscardHandler)
	}
	return r, nil
}

func orDefault(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}

// Supported reports whether the reaper does anything on this system.
func (r *Reaper) Supported() bool { return r.procs.Supported() }

// Notify tells the reaper that id ended. It never blocks: many calls before
// the loop wakes are handled together.
func (r *Reaper) Notify(id domain.SessionID) {
	id = domain.SessionID(strings.TrimSpace(string(id)))
	if id == "" {
		return
	}
	r.mu.Lock()
	r.incoming[id] = struct{}{}
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Run scans once at once, then after every notification once the session's
// guard is free, and every Period. It returns when ctx ends, or at once
// where the system is not supported.
func (r *Reaper) Run(ctx context.Context) {
	if !r.procs.Supported() {
		return
	}
	r.pass(ctx, nil)
	period := time.NewTicker(r.period)
	defer period.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if !r.step(ctx, period.C) {
			return
		}
	}
}

// step waits for the next event and handles it. It reports false once ctx
// ended.
func (r *Reaper) step(ctx context.Context, periodC <-chan time.Time) bool {
	var recheckC, followC <-chan time.Time
	if len(r.pending) > 0 {
		t := time.NewTimer(r.recheck)
		defer t.Stop()
		recheckC = t.C
	}
	if next, ok := r.nextFollowUp(); ok {
		t := time.NewTimer(time.Until(next))
		defer t.Stop()
		followC = t.C
	}
	select {
	case <-ctx.Done():
		return false
	case <-r.wake:
		r.takeIncoming()
		r.probe(ctx)
	case <-recheckC:
		r.probe(ctx)
	case <-followC:
		r.runFollowUps(ctx)
	case <-periodC:
		r.pass(ctx, nil)
	}
	return true
}

// takeIncoming moves notified sessions to the waiting list.
func (r *Reaper) takeIncoming() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id := range r.incoming {
		r.pending[id] = struct{}{}
	}
	clear(r.incoming)
}

// probe checks only the guard of each waiting session, never /proc. A
// session whose guard is free and that is an ended LADO execution worker
// leaves the list and is scanned for, all such sessions in one pass; one
// that is no target leaves the list; a busy one stays.
func (r *Reaper) probe(ctx context.Context) {
	if len(r.pending) == 0 {
		return
	}
	ready := map[domain.SessionID]bool{}
	for _, id := range sortedIDs(r.pending) {
		if ctx.Err() != nil {
			return
		}
		res, err := r.guard.WithEndedRun(ctx, id, func(context.Context) error { return nil })
		switch res {
		case GuardRan:
			delete(r.pending, id)
			ready[id] = true
		case GuardNotTarget:
			delete(r.pending, id)
		case GuardBusy:
			if err != nil && ctx.Err() == nil {
				r.log.Debug("LADO reap guard check failed; trying again", "session", string(id), "err", err)
			}
		}
	}
	if r.probeHook != nil {
		r.probeHook()
	}
	if len(ready) > 0 {
		r.pass(ctx, ready)
	}
}

// nextFollowUp is the earliest grace deadline still to check.
func (r *Reaper) nextFollowUp() (time.Time, bool) {
	var next time.Time
	for _, at := range r.followUp {
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	return next, !next.IsZero()
}

// runFollowUps passes over the sessions whose grace period ended.
func (r *Reaper) runFollowUps(ctx context.Context) {
	now := time.Now()
	due := map[domain.SessionID]bool{}
	for id, at := range r.followUp {
		if !at.After(now) {
			due[id] = true
			delete(r.followUp, id)
		}
	}
	if len(due) > 0 {
		r.pass(ctx, due)
	}
}

// pass scans /proc once outside any guard, then for each ended session with
// targets takes its guard, which rechecks the row, and signals there. A busy
// session goes on the waiting list. only limits the pass to some sessions.
func (r *Reaper) pass(ctx context.Context, only map[domain.SessionID]bool) {
	if ctx.Err() != nil {
		return
	}
	began := time.Now()
	procs, err := r.procs.Scan(ctx)
	scanTook := time.Since(began)
	if err != nil {
		if ctx.Err() == nil {
			r.log.Warn("LADO reap scan failed", "err", err)
		}
		r.afterPass(only)
		return
	}
	plan := r.plan(ctx, procs, only)
	r.forgetGone(procs)
	for _, e := range plan.logOnly {
		r.logOnce(e.proc.PID, e.proc.Start, e.session, e.result)
	}
	// A process that got SIGTERM gets SIGKILL only while its session is still
	// an ended target; a restore in the grace period clears it.
	for key, t := range r.termed {
		if only != nil && !only[t.session] {
			continue
		}
		if _, ok := plan.targets[t.session]; !ok {
			delete(r.termed, key)
			delete(r.followUp, t.session)
		}
	}
	signaled := 0
	for _, id := range sortedIDs(plan.targets) {
		if ctx.Err() != nil {
			break
		}
		targets := plan.targets[id]
		res, err := r.guard.WithEndedRun(ctx, id, func(context.Context) error {
			signaled += r.signalSession(id, targets)
			return nil
		})
		switch res {
		case GuardBusy:
			r.pending[id] = struct{}{}
			if err != nil && ctx.Err() == nil {
				r.log.Debug("LADO reap guard check failed; trying again", "session", string(id), "err", err)
			}
		case GuardNotTarget:
			r.forgetSession(id)
		}
	}
	if signaled > 0 || len(plan.targets) > 0 {
		r.log.Info("LADO reap pass", "processes", len(procs), "sessions", len(plan.targets), "signaled", signaled, "scan_took", scanTook.String(), "observe", r.observe)
	}
	r.afterPass(only)
}

func (r *Reaper) afterPass(only map[domain.SessionID]bool) {
	if r.passHook == nil {
		return
	}
	if only == nil {
		r.passHook(nil)
		return
	}
	ids := make([]domain.SessionID, 0, len(only))
	for id := range only {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	r.passHook(ids)
}

// signalSession runs under id's guard: SIGTERM for a process seen for the
// first time, SIGKILL once its grace period has passed. It returns how many
// signals went out. In observe mode it only logs.
func (r *Reaper) signalSession(id domain.SessionID, targets []Target) int {
	sent := 0
	now := time.Now()
	for _, t := range targets {
		key := procKey{pid: t.PID, start: t.Start}
		if r.observe {
			r.logOnce(t.PID, t.Start, id, resultObserve)
			continue
		}
		prev, wasTermed := r.termed[key]
		switch {
		case !wasTermed:
			if r.send(id, t, SigTerm) {
				sent++
				deadline := now.Add(r.grace)
				r.termed[key] = termed{session: id, deadline: deadline}
				if at, ok := r.followUp[id]; !ok || deadline.Before(at) {
					r.followUp[id] = deadline
				}
			}
		case !now.Before(prev.deadline):
			if r.send(id, t, SigKill) {
				sent++
			}
		default:
			if at, ok := r.followUp[id]; !ok || prev.deadline.Before(at) {
				r.followUp[id] = prev.deadline
			}
		}
	}
	return sent
}

// send signals one target and logs the outcome. It reports whether the
// signal went out.
func (r *Reaper) send(id domain.SessionID, t Target, sig Signal) bool {
	err := r.procs.Signal(t, sig)
	switch {
	case err == nil:
		result := resultSigterm
		if sig == SigKill {
			result = resultSigkill
		}
		r.log.Info("LADO reap signaled a leftover process", "pid", t.PID, "start", t.Start, "session", string(id), "result", result)
		return true
	case errors.Is(err, ErrGone):
		delete(r.termed, procKey{pid: t.PID, start: t.Start})
	case errors.Is(err, ErrChanged):
		r.logOnce(t.PID, t.Start, id, resultIdentityChanged)
	case errors.Is(err, ErrUnsupported):
		if !r.warnedNoPidfd {
			r.warnedNoPidfd = true
			r.log.Warn("LADO reap cannot hold processes by pidfd on this kernel; it signals nothing", "pid", t.PID, "start", t.Start, "session", string(id), "result", resultPidfdUnavailable)
		}
	default:
		if r.markLogged(t.PID, t.Start, resultSignalFailed) {
			r.log.Warn("LADO reap could not signal a leftover process", "pid", t.PID, "start", t.Start, "session", string(id), "result", resultSignalFailed, "err", err)
		}
	}
	return false
}

// logOnce logs a process left alone once per process and result.
func (r *Reaper) logOnce(pid int, start uint64, id domain.SessionID, result string) {
	if !r.markLogged(pid, start, result) {
		return
	}
	msg := "LADO reap left a process alone"
	if result == resultObserve {
		msg = "LADO reap would signal a leftover process (observe)"
	}
	r.log.Info(msg, "pid", pid, "start", start, "session", string(id), "result", result)
}

// markLogged records a (process, result) line and reports whether it is new.
func (r *Reaper) markLogged(pid int, start uint64, result string) bool {
	k := logKey{proc: procKey{pid: pid, start: start}, result: result}
	if _, ok := r.logged[k]; ok {
		return false
	}
	r.logged[k] = struct{}{}
	return true
}

// forgetGone drops what Run remembers about processes the scan no longer
// sees, so the maps stay as small as the process table.
func (r *Reaper) forgetGone(procs []Proc) {
	alive := make(map[procKey]bool, len(procs))
	for i := range procs {
		alive[procKey{pid: procs[i].PID, start: procs[i].Start}] = true
	}
	for k := range r.termed {
		if !alive[k] {
			delete(r.termed, k)
		}
	}
	for k := range r.logged {
		if !alive[k.proc] {
			delete(r.logged, k)
		}
	}
}

// forgetSession drops the SIGTERM records of a session that is no target any
// more, e.g. restored during the grace period.
func (r *Reaper) forgetSession(id domain.SessionID) {
	for k, t := range r.termed {
		if t.session == id {
			delete(r.termed, k)
		}
	}
	delete(r.followUp, id)
}

func sortedIDs[V any](m map[domain.SessionID]V) []domain.SessionID {
	ids := make([]domain.SessionID, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
