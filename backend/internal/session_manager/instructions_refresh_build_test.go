package sessionmanager

// LADO fork (#48): when the daemon starts, a live orchestrator whose
// instructions this build changed is relaunched in its own conversation;
// one whose instructions did not change is left alone.

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// lockedLog collects a manager's log lines.
type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func captureManagerLog(mgr *Manager) *lockedLog {
	log := &lockedLog{}
	mgr.logger = slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return log
}

// writeLaunchedInstructions puts the instructions a launch of an earlier
// build wrote in the session's system prompt file.
func writeLaunchedInstructions(t *testing.T, mgr *Manager, id domain.SessionID, text string) {
	t.Helper()
	path := mgr.systemPromptFilePath(id)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func launchedInstructions(t *testing.T, mgr *Manager, id domain.SessionID) string {
	t.Helper()
	data, err := os.ReadFile(mgr.systemPromptFilePath(id))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func queueOutdated(t *testing.T, mgr *Manager, projectIDs ...domain.ProjectID) int {
	t.Helper()
	queued, err := mgr.QueueOutdatedInstructions(context.Background(), projectIDs)
	if err != nil {
		t.Fatalf("QueueOutdatedInstructions: %v", err)
	}
	return queued
}

const previousBuildInstructions = "## Orchestrator\n\nThe instructions of the previous build.\n"

func newBuildTUIRefreshManager(t *testing.T) (*Manager, *transitionStore, func() int, *lockedLog) {
	t.Helper()
	mgr, store, _, source, restored := newTUIRefreshManager(t)
	mgr.dataDir = t.TempDir()
	source.set("proj", true)
	log := captureManagerLog(mgr)
	return mgr, store, func() int { return len(restored()) }, log
}

func TestNewBuildInstructionsRelaunchTheTUIOrchestrator(t *testing.T) {
	mgr, store, restores, log := newBuildTUIRefreshManager(t)
	const id = domain.SessionID("session-1")
	writeLaunchedInstructions(t, mgr, id, previousBuildInstructions)

	if queued := queueOutdated(t, mgr, "proj"); queued != 1 {
		t.Fatalf("queued = %d, want the orchestrator whose instructions changed", queued)
	}
	if waiting, err := mgr.RefreshPendingInstructions(context.Background()); err != nil || waiting != 0 {
		t.Fatalf("RefreshPendingInstructions = %d (%v), want 0 waiting", waiting, err)
	}
	if got := restores(); got != 1 {
		t.Fatalf("restores = %d, want the orchestrator relaunched once", got)
	}
	after := store.sessions[id]
	if after.IsTerminated || after.Activity.State == domain.ActivityExited || after.Metadata.RuntimeLaunchID == "old-tui-generation" {
		t.Fatalf("session after refresh = %+v, want the same session on a new launch", after)
	}
	launched := launchedInstructions(t, mgr, id)
	if !strings.Contains(launched, ladoOrchestratorSection) {
		t.Fatalf("the relaunch wrote instructions without LADO's section:\n%s", launched)
	}
	line := ""
	for _, l := range strings.Split(log.String(), "\n") {
		if strings.Contains(l, "orchestrator relaunched with refreshed instructions") {
			line = l
		}
	}
	if !strings.Contains(line, "sessionID=session-1") || !strings.Contains(line, `reason="new build instructions"`) {
		t.Fatalf("log line = %q, want the session and the reason «new build instructions»\nlog:\n%s", line, log.String())
	}

	// The file now holds what the relaunch got, so the next daemon start
	// finds nothing to do.
	settleTUI(store, id)
	if queued := queueOutdated(t, mgr, "proj"); queued != 0 {
		t.Fatalf("queued = %d after the relaunch, want 0", queued)
	}
	if _, err := mgr.RefreshPendingInstructions(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := restores(); got != 1 {
		t.Fatalf("restores = %d, want no second relaunch", got)
	}
}

func TestSameBuildInstructionsLeaveTheTUIOrchestratorAlone(t *testing.T) {
	mgr, _, restores, log := newBuildTUIRefreshManager(t)
	const id = domain.SessionID("session-1")
	current, err := mgr.buildSystemPrompt(context.Background(), domain.KindOrchestrator, "proj", id, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.writeSystemPromptFile(id, current); err != nil {
		t.Fatal(err)
	}

	if queued := queueOutdated(t, mgr, "proj"); queued != 0 {
		t.Fatalf("queued = %d, want 0 when the instructions did not change", queued)
	}
	if waiting, err := mgr.RefreshPendingInstructions(context.Background()); err != nil || waiting != 0 {
		t.Fatalf("RefreshPendingInstructions = %d (%v), want 0 waiting", waiting, err)
	}
	if got := restores(); got != 0 {
		t.Fatalf("restores = %d, want the orchestrator left alone", got)
	}
	if strings.Contains(log.String(), "relaunched") {
		t.Fatalf("log mentions a relaunch:\n%s", log.String())
	}
}

func TestNewBuildInstructionsWaitForABusyTUIOrchestrator(t *testing.T) {
	mgr, store, restores, _ := newBuildTUIRefreshManager(t)
	const id = domain.SessionID("session-1")
	writeLaunchedInstructions(t, mgr, id, previousBuildInstructions)
	working := store.sessions[id]
	working.Activity = domain.Activity{State: domain.ActivityActive, LastActivityAt: instructionRefreshNow}
	store.sessions[id] = working

	if queued := queueOutdated(t, mgr, "proj"); queued != 1 {
		t.Fatalf("queued = %d, want the working orchestrator queued", queued)
	}
	if waiting, err := mgr.RefreshPendingInstructions(context.Background()); err != nil || waiting != 1 {
		t.Fatalf("RefreshPendingInstructions during a turn = %d (%v), want 1 waiting", waiting, err)
	}
	if got := restores(); got != 0 {
		t.Fatalf("restores = %d during a turn, want 0", got)
	}

	settleTUI(store, id)
	if waiting, err := mgr.RefreshPendingInstructions(context.Background()); err != nil || waiting != 0 {
		t.Fatalf("RefreshPendingInstructions once quiet = %d (%v), want 0 waiting", waiting, err)
	}
	if got := restores(); got != 1 {
		t.Fatalf("restores = %d, want the orchestrator relaunched once it was quiet", got)
	}
}

func TestNewBuildInstructionsSkipWhatTheyCannotCompare(t *testing.T) {
	mgr, store, restores, _ := newBuildTUIRefreshManager(t)
	const id = domain.SessionID("session-1")

	// No file: what the launch got is not known.
	if queued := queueOutdated(t, mgr, "proj"); queued != 0 {
		t.Fatalf("queued = %d without a launch file, want 0", queued)
	}
	writeLaunchedInstructions(t, mgr, id, previousBuildInstructions)
	// A project that is not listed, or is archived, is not looked at.
	if queued := queueOutdated(t, mgr, "other"); queued != 0 {
		t.Fatalf("queued = %d for another project, want 0", queued)
	}
	project := store.projects["proj"]
	project.ArchivedAt = instructionRefreshNow
	store.projects["proj"] = project
	if queued := queueOutdated(t, mgr, "proj"); queued != 0 {
		t.Fatalf("queued = %d for an archived project, want 0", queued)
	}
	project.ArchivedAt = time.Time{}
	store.projects["proj"] = project
	// A worker is not an orchestrator.
	worker := store.sessions[id]
	worker.Kind = domain.KindWorker
	store.sessions[id] = worker
	if queued := queueOutdated(t, mgr, "proj"); queued != 0 {
		t.Fatalf("queued = %d for a worker, want 0", queued)
	}
	if got := restores(); got != 0 {
		t.Fatalf("restores = %d, want nothing relaunched", got)
	}
}

func TestNewBuildInstructionsRelaunchTheChatOrchestrator(t *testing.T) {
	mgr, store, chat, source := newChatRefreshManager(t)
	mgr.dataDir = t.TempDir()
	source.set(chatTestProject, true)
	const id = domain.SessionID("mer-orchestrator-1")
	writeLaunchedInstructions(t, mgr, id, previousBuildInstructions)
	writeLaunchedInstructions(t, mgr, "other-orchestrator-1", previousBuildInstructions)

	if queued := queueOutdated(t, mgr, chatTestProject); queued != 1 {
		t.Fatalf("queued = %d, want the LADO project's orchestrator only", queued)
	}
	if waiting, err := mgr.RefreshPendingInstructions(context.Background()); err != nil || waiting != 0 {
		t.Fatalf("RefreshPendingInstructions = %d (%v), want 0 waiting", waiting, err)
	}
	if len(chat.started) != 1 || chat.started[0].SessionID != id {
		t.Fatalf("started = %+v, want the mer orchestrator relaunched once", chat.started)
	}
	assertLadoOrchestratorPrompt(t, chat.started[0].SystemPrompt)
	if got := chat.started[0].ProviderConversationID; got != "thread-"+string(id) {
		t.Fatalf("relaunch resumed %q, want the orchestrator's own conversation", got)
	}
	// A Chat resume hands the instructions to the provider; the launch
	// records them so the next daemon start compares with them.
	if got, want := launchedInstructions(t, mgr, id), systemPromptFileText(chat.started[0].SystemPrompt); got != want {
		t.Fatalf("recorded instructions =\n%s\nwant what the provider got:\n%s", got, want)
	}

	quietChat(store, id)
	if queued := queueOutdated(t, mgr, chatTestProject); queued != 0 {
		t.Fatalf("queued = %d after the relaunch, want 0", queued)
	}
	if _, err := mgr.RefreshPendingInstructions(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(chat.started) != 1 {
		t.Fatalf("started = %d, want no second relaunch", len(chat.started))
	}
}

func TestNewBuildInstructionsWaitForTheChatOrchestratorTurn(t *testing.T) {
	mgr, store, chat, source := newChatRefreshManager(t)
	mgr.dataDir = t.TempDir()
	source.set(chatTestProject, true)
	const id = domain.SessionID("mer-orchestrator-1")
	writeLaunchedInstructions(t, mgr, id, previousBuildInstructions)
	working := store.sessions[id]
	working.Activity = domain.Activity{State: domain.ActivityActive, LastActivityAt: instructionRefreshNow}
	store.sessions[id] = working

	if queued := queueOutdated(t, mgr, chatTestProject); queued != 1 {
		t.Fatalf("queued = %d, want the working orchestrator queued", queued)
	}
	if waiting, err := mgr.RefreshPendingInstructions(context.Background()); err != nil || waiting != 1 {
		t.Fatalf("RefreshPendingInstructions during a turn = %d (%v), want 1 waiting", waiting, err)
	}
	if len(chat.released) != 0 || len(chat.started) != 0 {
		t.Fatalf("released %v, started %d during a turn; want neither", chat.released, len(chat.started))
	}
	quietChat(store, id)
	if waiting, err := mgr.RefreshPendingInstructions(context.Background()); err != nil || waiting != 0 {
		t.Fatalf("RefreshPendingInstructions once quiet = %d (%v), want 0 waiting", waiting, err)
	}
	if len(chat.started) != 1 {
		t.Fatalf("started = %d, want the orchestrator relaunched once it was quiet", len(chat.started))
	}
}
