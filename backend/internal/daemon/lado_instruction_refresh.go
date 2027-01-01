package daemon

// LADO fork (#4): a project's live orchestrators take the standing
// instructions of its new LADO mode. LADO fork (#48): when the daemon starts,
// the live orchestrators of LADO projects take the instructions of this
// build where they differ from the ones their launch wrote.

import (
	"context"
	"log/slog"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
)

// ladoInstructionRefreshTick is how often queued orchestrators are tried
// again while they are busy.
const ladoInstructionRefreshTick = 2 * time.Second

// ladoInstructionRefresher is the session manager: it queues a project's live
// orchestrators and relaunches each one in its own session once it is quiet.
type ladoInstructionRefresher interface {
	NoteLadoModeChanged(domain.ProjectID)
	QueueOutdatedInstructions(context.Context, []domain.ProjectID) (int, error)
	RefreshPendingInstructions(context.Context) (int, error)
}

// ladoModeProjects lists the projects whose LADO mode is on; archived ones
// are among them, which the session manager leaves out.
type ladoModeProjects interface {
	ListLadoModeProjectIDs(context.Context) ([]domain.ProjectID, error)
}

// The daemon hands wireLadoInstructionRefresh the session manager behind an
// interface; a signature that drifts would turn the refresh off silently.
var _ ladoInstructionRefresher = (*sessionmanager.Manager)(nil)

// The session manager finds this on the Chat launcher by type assertion too:
// without it no Chat orchestrator is ever relaunched (#121).
var _ sessionmanager.ChatQuietRestarter = chatLauncher{}

func (c chatLauncher) RestartQuietChat(ctx context.Context, id domain.SessionID, quiet time.Duration) (bool, error) {
	return c.svc.RestartQuietChat(ctx, id, quiet)
}

// ladoModeChangeHook is LADO's project settings service, which tells who is
// interested that a project's LADO mode changed.
type ladoModeChangeHook interface {
	SetOnLadoModeChanged(func(domain.ProjectID, bool))
}

// wireLadoInstructionRefresh queues a project's live orchestrators whenever
// its LADO mode changes, and returns the loop that relaunches them, which the
// daemon starts once it serves. The loop first queues the orchestrators of
// the projects modeProjects lists whose instructions this build changed. It
// returns nil when the session manager cannot relaunch orchestrators.
func wireLadoInstructionRefresh(projects ladoModeChangeHook, modeProjects ladoModeProjects, sessions any, log *slog.Logger) func(context.Context) {
	refresher, ok := sessions.(ladoInstructionRefresher)
	if !ok {
		return nil
	}
	kick := make(chan struct{}, 1)
	projects.SetOnLadoModeChanged(func(projectID domain.ProjectID, _ bool) {
		refresher.NoteLadoModeChanged(projectID)
		select {
		case kick <- struct{}{}:
		default:
		}
	})
	return func(ctx context.Context) {
		queueOutdatedLadoInstructions(ctx, refresher, modeProjects, log)
		runLadoInstructionRefresh(ctx, refresher, kick, ladoInstructionRefreshTick, log)
	}
}

// queueOutdatedLadoInstructions queues the live orchestrators of LADO
// projects whose instructions this build changed. It runs once, when the
// daemon starts: a build changes only when the daemon restarts, and a mode
// change queues its orchestrators by itself.
func queueOutdatedLadoInstructions(ctx context.Context, refresher ladoInstructionRefresher, modeProjects ladoModeProjects, log *slog.Logger) {
	if modeProjects == nil {
		return
	}
	projectIDs, err := modeProjects.ListLadoModeProjectIDs(ctx)
	if err != nil {
		log.Warn("LADO orchestrators: cannot list LADO projects to compare instructions", "err", err)
		return
	}
	queued, err := refresher.QueueOutdatedInstructions(ctx, projectIDs)
	if err != nil && ctx.Err() == nil {
		log.Warn("LADO orchestrators: comparing instructions failed for some", "err", err)
	}
	if queued > 0 {
		log.Info("LADO orchestrators queued for this build's instructions", "count", queued)
	}
}

// runLadoInstructionRefresh tries the queued orchestrators when a mode
// changes and on every tick, until ctx ends.
func runLadoInstructionRefresh(ctx context.Context, refresher ladoInstructionRefresher, kick <-chan struct{}, tick time.Duration, log *slog.Logger) {
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-kick:
		case <-ticker.C:
		}
		if _, err := refresher.RefreshPendingInstructions(ctx); err != nil && ctx.Err() == nil {
			log.Warn("LADO orchestrator instruction refresh failed", "err", err)
		}
	}
}
