package daemon

// LADO fork: the processes ended LADO workers left behind (issue #249). The
// daemon reads this installation's key before anything can start a worker and
// gives the same key to the session manager, which marks every execution
// worker's launch environment with it (AO_LADO_OWNER), and to the reaper,
// which ends the marked processes of ended execution workers: once at start,
// after every session end the lifecycle reports, and every ten minutes.
// Without a key file the daemon starts without marks and without the reaper.

import (
	"context"
	"log/slog"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/observe/sentryobs"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoreap"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
)

// The store reads the session rows the reaper checks.
var _ ladoreap.SessionLookup = (*sqlite.Store)(nil)

// ladoReapSessions is the session manager's side of the reaper: the key its
// launches mark workers with and the guard the reaper signals under. Test
// doubles of the session manager need not have it.
type ladoReapSessions interface {
	SetLadoOwnerKey(key string)
	WithEndedLadoRunSession(ctx context.Context, id domain.SessionID, fn func(context.Context) error) (sessionmanager.LadoReapGuard, error)
}

var _ ladoReapSessions = (*sessionmanager.Manager)(nil)

// ladoReapLifecycle reports the sessions that ended.
type ladoReapLifecycle interface {
	SetLadoSessionEnded(fn func(domain.SessionID))
}

// ladoReapDeps holds what tests replace. Zero values pick the system's
// processes and the reaper's default times.
type ladoReapDeps struct {
	procs                  ladoreap.ProcessSource
	period, recheck, grace time.Duration
	getenv                 func(string) string
}

// ladoReapGuard turns the session manager's guard into the reaper's.
type ladoReapGuard struct{ sessions ladoReapSessions }

func (g ladoReapGuard) WithEndedRun(ctx context.Context, id domain.SessionID, fn func(context.Context) error) (ladoreap.GuardResult, error) {
	res, err := g.sessions.WithEndedLadoRunSession(ctx, id, fn)
	switch res {
	case sessionmanager.LadoReapRan:
		return ladoreap.GuardRan, err
	case sessionmanager.LadoReapNotTarget:
		return ladoreap.GuardNotTarget, err
	default:
		return ladoreap.GuardBusy, err
	}
}

// ladoReapLoop is the wired reaper. A nil loop does nothing.
type ladoReapLoop struct {
	reaper *ladoreap.Reaper
	log    *slog.Logger
}

// wireLadoReap reads the installation key, hands it to the session manager
// and builds the reaper, which the lifecycle then tells of every ended
// session. It returns nil, and leaves workers unmarked, where the system
// cannot scan processes, sessions is not the session manager, or the key
// file cannot be read or made.
func wireLadoReap(dataDir string, sessions any, lcm ladoReapLifecycle, store ladoreap.SessionLookup, log *slog.Logger, deps ladoReapDeps) *ladoReapLoop {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	procs := deps.procs
	if procs == nil {
		procs = ladoreap.DefaultProcesses()
	}
	if !procs.Supported() {
		return nil
	}
	hook, ok := sessions.(ladoReapSessions)
	if !ok || lcm == nil || store == nil {
		return nil
	}
	key, err := ladoreap.LoadInstallKey(dataDir)
	if err != nil {
		log.Warn("LADO reap is off: cannot read or make the installation key", "err", err)
		return nil
	}
	getenv := deps.getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	observe, valid := ladoreap.ParseMode(getenv(ladoreap.ModeEnv))
	if !valid {
		log.Warn("LADO reap: unknown "+ladoreap.ModeEnv+" value, only logging", "want", "observe or empty")
	}
	reaper, err := ladoreap.New(ladoreap.Config{
		InstallKey: key,
		Sessions:   store,
		Guard:      ladoReapGuard{sessions: hook},
		Processes:  procs,
		Logger:     log,
		Observe:    observe,
		Period:     deps.period,
		Recheck:    deps.recheck,
		Grace:      deps.grace,
	})
	if err != nil {
		log.Warn("LADO reap is off", "err", err)
		return nil
	}
	hook.SetLadoOwnerKey(key)
	lcm.SetLadoSessionEnded(reaper.Notify)
	log.Info("LADO reap is on", "observe", observe)
	return &ladoReapLoop{reaper: reaper, log: log}
}

// Start runs the reaper until ctx ends. The returned channel closes once it
// has returned, so the daemon can wait for a signal in progress before it
// closes the store.
func (l *ladoReapLoop) Start(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	if l == nil {
		close(done)
		return done
	}
	go func() {
		defer close(done)
		defer sentryobs.RecoverBackground()
		l.reaper.Run(ctx)
	}()
	return done
}
