package daemon

// LADO fork: the heavy-run turn in the daemon (docs/LJY-PRD/TDD.md §5.13;
// issue #257 in the LJY981008 fork, #118 here). The daemon removes the two
// marks from its own environment, which every session's environment is merged
// over (processenv.Merge), gives the session manager each execution worker's
// plan test commands, and keeps the turn's policy file in step with the
// setting: at start and on every watch pass, so a removed file comes back and
// a changed setting reaches running workers at their next heavy run. The
// watch and the queue read the turn board (ladoheavy.Board) to keep waiting
// workers out of stalls and deadlines. Each wire fails quietly when it is
// missing, so lado_heavy_wiring_test.go checks them.

import (
	"context"
	"log/slog"
	"os"
	"runtime"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ladoheavy"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoqueue"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladotask"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladowatch"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
)

// ladoHeavyWaitKeep is how long the record of a session's waits for a turn
// stays after its last wait: longer than any run's deadline, which the queue
// moves by the time waited.
const ladoHeavyWaitKeep = 7 * 24 * time.Hour

// ladoHeavyNumCPU is the computer's processor count the automatic number of
// turns is sized by. Tests replace it.
var ladoHeavyNumCPU = runtime.NumCPU

// ladoHeavySessions is the session manager's side of the turn.
type ladoHeavySessions interface {
	SetLadoHeavy(sessionmanager.LadoHeavyCommands)
}

// ladoHeavySettings reads the dispatch settings that hold the number of turns.
type ladoHeavySettings interface {
	LadoDispatchSettings(ctx context.Context) (domain.LadoDispatchSettings, error)
}

// A signature that drifts fails the build rather than leaving every worker's
// heavy runs out of turn at run time.
var (
	_ ladoHeavySessions   = (*sessionmanager.Manager)(nil)
	_ ladoHeavySettings   = (*sqlite.Store)(nil)
	_ ladowatch.HeavyRuns = ladoheavy.Board{}
	_ ladoqueue.HeavyRuns = ladoheavy.Board{}
)

// wireLadoHeavy removes the marks from the daemon's own environment and gives
// the session manager each execution worker's plan test commands, read from
// the pinned plan. Call it before anything spawns or restores. Nil sessions
// installs nothing, as in tests of other parts.
func wireLadoHeavy(sessions any, plans *ladotask.PlanDirResolver, tasks *ladotask.Service, log *slog.Logger) {
	for _, name := range []string{domain.LadoHeavyEnv, domain.LadoHeavyTurnEnv} {
		if err := os.Unsetenv(name); err != nil {
			log.Warn("LADO could not remove a worker mark from the daemon's environment", "name", name, "err", err)
		}
	}
	if sessions == nil {
		return
	}
	manager, ok := sessions.(ladoHeavySessions)
	if !ok {
		log.Error("LADO cannot hold its workers' heavy runs to a turn: the session manager takes no plan commands")
		return
	}
	manager.SetLadoHeavy(func(ctx context.Context, rec domain.SessionRecord) ([]string, bool, error) {
		rev, ok, err := plans.Revision(ctx, rec)
		if err != nil || !ok {
			return nil, false, err
		}
		commands, err := tasks.RevisionTestCommands(ctx, rev)
		if err != nil {
			return nil, false, err
		}
		return commands, true, nil
	})
}

// ladoHeavyBoard is the turn board of the daemon's data folder, which the
// watch and the queue read.
func ladoHeavyBoard(cfg config.Config) ladoheavy.Board {
	return ladoheavy.Board{DataDir: cfg.DataDir}
}

// ladoHeavyPolicy keeps the turn's policy file in step with the setting and
// clears what dead runs left on the board. A nil policy does nothing.
type ladoHeavyPolicy struct {
	dataDir string
	store   ladoHeavySettings
	now     func() time.Time
	log     *slog.Logger
}

func newLadoHeavyPolicy(cfg config.Config, store ladoHeavySettings, log *slog.Logger) *ladoHeavyPolicy {
	return &ladoHeavyPolicy{dataDir: cfg.DataDir, store: store, now: time.Now, log: log}
}

// sync writes the policy file from the setting and prunes the board. A
// setting that cannot be read leaves the file as it is; a failure is logged
// and tried again on the next pass.
func (p *ladoHeavyPolicy) sync(ctx context.Context) {
	if p == nil {
		return
	}
	settings, err := p.store.LadoDispatchSettings(ctx)
	if err != nil {
		if ctx.Err() == nil {
			p.log.Warn("LADO could not read how many heavy runs may run at once; the turn keeps its last policy", "err", err)
		}
	} else if err := ladoheavy.WritePolicy(p.dataDir, ladoheavy.Policy{MaxRuns: settings.HeavyRunsFor(ladoHeavyNumCPU())}); err != nil {
		p.log.Warn("LADO could not write the heavy run policy; the turn keeps its last policy", "err", err)
	}
	if err := (ladoheavy.Board{DataDir: p.dataDir}).Prune(p.now().Add(-ladoHeavyWaitKeep)); err != nil {
		p.log.Warn("LADO could not clear what finished heavy runs left", "err", err)
	}
}
