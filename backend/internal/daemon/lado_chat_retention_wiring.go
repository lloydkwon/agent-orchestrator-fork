package daemon

// LADO fork: wiring of the chat retention (issue #110,
// docs/LJY-PRD/adr/0014-chat-retention.md): the clean of raw provider events
// and old activity output, and making the database file smaller at a start.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os/signal"
	"syscall"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
	"github.com/aoagents/agent-orchestrator/backend/internal/runfile"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoqueue"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoretention"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
)

var (
	_ controllers.LadoChatRetentionService = (*ladoretention.Service)(nil)
	_ ladoretention.Store                  = (*sqlite.Store)(nil)
)

// errLadoCompactStopped means the daemon was told to end while it made the
// database file smaller.
var errLadoCompactStopped = errors.New("told to end while the database file was made smaller")

// wireLadoChatRetention builds the chat retention. The daemon runs
// CompactAtStartup right after it opened the database (see
// compactLadoDBAtStartup), starts the loop with Start, and calls Wait after
// the loop's context ended and before the store closes.
func wireLadoChatRetention(cfg config.Config, store *sqlite.Store, log *slog.Logger) *ladoretention.Service {
	return ladoretention.New(ladoretention.Deps{
		Store: store, DataDir: cfg.DataDir, FreeDisk: ladoqueue.FreeDiskBytes, Log: log,
	})
}

// compactLadoDBAtStartup makes the database file smaller when the developer
// asked for it. Nothing else runs yet, so it listens for the end signals
// itself. Its time limit and whatever else goes wrong in it let the daemon go
// on starting. It returns an error when the daemon must not start:
//   - errLadoCompactStopped: a signal stopped it. The app is being closed and
//     the daemon has nothing to shut down yet, so it ends instead of starting
//     and leaves no daemon behind. The request was taken before the work, so
//     the developer asks again to have the file made smaller.
//   - another daemon took over in the meantime. This one has no run-file while
//     it compacts, so a new app may have started another.
func compactLadoDBAtStartup(ctx context.Context, cfg config.Config, retention *ladoretention.Service) error {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	settings, err := retention.Settings(ctx)
	asked := err == nil && settings.CompactRequestedAt != nil
	// Called either way: it also removes the files of one that died.
	retention.CompactAtStartup(ctx)
	if ctx.Err() != nil {
		return errLadoCompactStopped
	}
	if !asked {
		return nil
	}
	live, err := runfile.CheckStale(cfg.RunFilePath)
	if err != nil {
		return fmt.Errorf("inspect run-file: %w", err)
	}
	if live != nil && runFileOwnerServing(&http.Client{Timeout: staleProbeTimeout}, config.LoopbackHost, live) {
		return fmt.Errorf("another daemon started while the database file was made smaller (pid %d, port %d); refusing to start", live.PID, live.Port)
	}
	return nil
}
