package sessionmanager

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// LADO #22 tests: a setup failure records its short summary. #63 kept them
// when the workspace asset copy tests went with the feature.

func TestLadoAsyncChatFailedStartRecordsSetupSummary(t *testing.T) {
	launcher := &recordingLauncher{}
	m, st, _ := newChatManager(t, launcher)
	deferred := deferredBackground(m)
	ws := m.workspace.(*fakeWorkspace)
	gitOutput := strings.Repeat("/very/long/managed/path ", 40) + "\ngit-lfs filter-process: git-lfs: command not found"
	ws.createErr = fmt.Errorf("gitworktree: worktree add: %w", &ports.WorkspaceSetupError{
		Repo:    "front",
		Summary: "repository front uses Git LFS (.gitattributes has filter=lfs), but git-lfs is not installed on this computer",
		Fix:     "install Git LFS (https://git-lfs.com), run git lfs install, then start the session again",
		Err:     errors.Join(ports.ErrGitLFSMissing, errors.New(gitOutput)),
	})

	rec, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("do the thing"))
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	(*deferred)[0]()

	stored := st.sessions[rec.ID]
	if stored.ProvisionState != domain.SessionProvisionFailed {
		t.Fatalf("provision state = %q, want failed", stored.ProvisionState)
	}
	want := "repository front uses Git LFS (.gitattributes has filter=lfs), but git-lfs is not installed on this computer. install Git LFS"
	if !strings.HasPrefix(stored.ProvisionError, want) {
		t.Fatalf("provision error = %q, want prefix %q", stored.ProvisionError, want)
	}
}

func TestLadoProvisionErrorWithoutSetupErrorUnchanged(t *testing.T) {
	err := errors.New("spawn mer-1: workspace: branch already checked out")
	if got := ladoProvisionError(err); got != err.Error() {
		t.Fatalf("provision error = %q, want %q", got, err.Error())
	}
}
