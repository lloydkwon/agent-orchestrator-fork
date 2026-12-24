package attachmentstore

// LADO fork: a relayed batch too long to send inline is written into the
// session's worktree (FitAgentText). LADO verifies a pull request in that
// worktree and waits while it holds untracked files (worktree_dirty), and AO's
// info/exclude rule covers only the files a person attaches. So the directory
// ignores itself, whatever the repository's own .gitignore says.

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// ignoreWorkspaceDir puts a .gitignore that covers everything, itself
// included, in the worktree's attachment directory. A file already there
// stays as it is.
func ignoreWorkspaceDir(ctx context.Context, workspacePath string) error {
	if strings.TrimSpace(workspacePath) == "" {
		return nil // Put reports it.
	}
	err := writeReaderAtomicUnder(ctx, workspacePath, filepath.FromSlash(WorkspaceDir), ".gitignore", strings.NewReader("*\n"), false, noLimit)
	if err != nil && !errors.Is(err, ErrExists) {
		return errors.Errorf("ignore the workspace attachment directory: %w", err)
	}
	return nil
}
