package sessionmanager

// LADO fork (#48): when the daemon starts, a live orchestrator whose
// instructions this build changed is relaunched in its own conversation;
// one whose instructions did not change is left alone.

import (
	"bytes"
	"context"
	"fmt"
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

// newBuildChatRefreshManager has a Chat orchestrator whose provider outlived
// the last daemon with the previous build's instructions. This daemon has not
// reattached to it yet.
func newBuildChatRefreshManager(t *testing.T) (*Manager, *fakeStore, *releasingChat, *lockedLog) {
	t.Helper()
	mgr, store, chat, source := newChatRefreshManager(t)
	mgr.dataDir = t.TempDir()
	source.set(chatTestProject, true)
	writeLaunchedInstructions(t, mgr, "mer-orchestrator-1", previousBuildInstructions)
	chat.live = false
	return mgr, store, chat, captureManagerLog(mgr)
}

// claimReattachedGeneration is the durable half of a reattach: the same
// provider process goes on under a new controller generation.
func claimReattachedGeneration(store *fakeStore, id domain.SessionID) {
	rec := store.sessions[id]
	rec.Metadata.ControllerGeneration = "gen-reattached"
	store.sessions[id] = rec
}

func refreshPending(t *testing.T, mgr *Manager, wantWaiting int) {
	t.Helper()
	if waiting, err := mgr.RefreshPendingInstructions(context.Background()); err != nil || waiting != wantWaiting {
		t.Fatalf("RefreshPendingInstructions = %d (%v), want %d waiting", waiting, err, wantWaiting)
	}
}

// #121: a restarted daemon reattaches to a live Chat provider under a new
// controller generation. Whether the orchestrator was queued before, during or
// after that, and whether the loop tried it in between, it is relaunched once.
func TestNewBuildInstructionsRelaunchAReattachedChatOrchestrator(t *testing.T) {
	const id = domain.SessionID("mer-orchestrator-1")
	reattach := []struct {
		name string
		step func(*fakeStore, *releasingChat)
	}{
		{"before the reattach", func(*fakeStore, *releasingChat) {}},
		{"during the reattach", func(store *fakeStore, _ *releasingChat) { claimReattachedGeneration(store, id) }},
		{"after the reattach", func(_ *fakeStore, chat *releasingChat) { chat.live = true }},
	}
	for queueAt, at := range reattach {
		for _, triedMeanwhile := range []bool{false, true} {
			t.Run(fmt.Sprintf("queued %s, tried meanwhile %t", at.name, triedMeanwhile), func(t *testing.T) {
				mgr, store, chat, log := newBuildChatRefreshManager(t)
				for i, stage := range reattach {
					stage.step(store, chat)
					if i == queueAt {
						if queued := queueOutdated(t, mgr, chatTestProject); queued != 1 {
							t.Fatalf("queued = %d, want the orchestrator whose instructions changed", queued)
						}
					}
					if triedMeanwhile && i >= queueAt && !chat.live {
						refreshPending(t, mgr, 1)
					}
				}

				refreshPending(t, mgr, 0)
				quietChat(store, id)
				refreshPending(t, mgr, 0)
				if len(chat.started) != 1 || chat.started[0].SessionID != id {
					t.Fatalf("started = %d, want the orchestrator relaunched once\nlog:\n%s", len(chat.started), log)
				}
				assertLadoOrchestratorPrompt(t, chat.started[0].SystemPrompt)
				if got := chat.started[0].ProviderConversationID; got != "thread-"+string(id) {
					t.Fatalf("relaunch resumed %q, want the orchestrator's own conversation", got)
				}
			})
		}
	}
}

func TestNewBuildInstructionsWaitForABusyReattachedChatOrchestrator(t *testing.T) {
	const id = domain.SessionID("mer-orchestrator-1")
	for _, state := range []domain.ActivityState{domain.ActivityActive, domain.ActivityWaitingInput, domain.ActivityBlocked} {
		t.Run(string(state), func(t *testing.T) {
			mgr, store, chat, _ := newBuildChatRefreshManager(t)
			queueOutdated(t, mgr, chatTestProject)
			claimReattachedGeneration(store, id)
			chat.live = true
			busy := store.sessions[id]
			busy.Activity = domain.Activity{State: state, LastActivityAt: instructionRefreshNow.Add(-time.Minute)}
			store.sessions[id] = busy

			refreshPending(t, mgr, 1)
			refreshPending(t, mgr, 1)
			if len(chat.released) != 0 || len(chat.started) != 0 {
				t.Fatalf("released %v, started %d while %s; want neither", chat.released, len(chat.started), state)
			}
			quietChat(store, id)
			refreshPending(t, mgr, 0)
			if len(chat.started) != 1 {
				t.Fatalf("started = %d, want the orchestrator relaunched once it was quiet", len(chat.started))
			}
		})
	}
}

// An orchestrator that leaves the queue without a relaunch says which and why.
func TestNewBuildInstructionsLogWhyAnOrchestratorIsNotRelaunched(t *testing.T) {
	const id = domain.SessionID("mer-orchestrator-1")
	for name, tc := range map[string]struct {
		change func(*testing.T, *Manager, *fakeStore, *releasingChat)
		why    InstructionRefreshOutcome
	}{
		"launched with this build's instructions meanwhile": {func(t *testing.T, mgr *Manager, store *fakeStore, chat *releasingChat) {
			current, err := mgr.buildSystemPrompt(context.Background(), domain.KindOrchestrator, chatTestProject, id, "", true)
			if err != nil {
				t.Fatal(err)
			}
			mgr.recordChatLaunchInstructions(store.sessions[id], current)
			rec := store.sessions[id]
			rec.Metadata.ControllerGeneration = "gen-relaunched"
			store.sessions[id] = rec
			chat.live = true
		}, InstructionRefreshReplaced},
		"its agent is gone": {func(_ *testing.T, _ *Manager, store *fakeStore, _ *releasingChat) {
			rec := store.sessions[id]
			rec.Activity.State = domain.ActivityExited
			store.sessions[id] = rec
		}, InstructionRefreshNotRunning},
		"its agent sleeps": {func(_ *testing.T, _ *Manager, store *fakeStore, _ *releasingChat) {
			rec := store.sessions[id]
			at := instructionRefreshNow
			rec.HibernatedAt = &at
			store.sessions[id] = rec
		}, InstructionRefreshNotRunning},
	} {
		t.Run(name, func(t *testing.T) {
			mgr, store, chat, log := newBuildChatRefreshManager(t)
			queueOutdated(t, mgr, chatTestProject)
			tc.change(t, mgr, store, chat)

			refreshPending(t, mgr, 0)
			if len(chat.released) != 0 || len(chat.started) != 0 {
				t.Fatalf("released %v, started %d; want the orchestrator left alone", chat.released, len(chat.started))
			}
			assertDroppedLine(t, log, id, tc.why)
		})
	}
}

func assertDroppedLine(t *testing.T, log *lockedLog, id domain.SessionID, why InstructionRefreshOutcome) {
	t.Helper()
	dropped := ""
	for _, line := range strings.Split(log.String(), "\n") {
		if strings.Contains(line, "orchestrator left the instruction refresh without a relaunch") {
			dropped = line
		}
	}
	for _, want := range []string{"sessionID=" + string(id), `reason="new build instructions"`, "outcome=" + string(why)} {
		if !strings.Contains(dropped, want) {
			t.Fatalf("log line = %q, want %s\nlog:\n%s", dropped, want, log)
		}
	}
}

// A TUI's launch id names its process for good, so another one is a relaunch.
func TestNewBuildInstructionsLeaveARelaunchedTUIOrchestratorAlone(t *testing.T) {
	mgr, store, restores, log := newBuildTUIRefreshManager(t)
	const id = domain.SessionID("session-1")
	writeLaunchedInstructions(t, mgr, id, previousBuildInstructions)
	queueOutdated(t, mgr, "proj")
	rec := store.sessions[id]
	rec.Metadata.RuntimeLaunchID = "another-launch"
	store.sessions[id] = rec

	refreshPending(t, mgr, 0)
	if got := restores(); got != 0 {
		t.Fatalf("restores = %d, want the relaunched orchestrator left alone", got)
	}
	assertDroppedLine(t, log, id, InstructionRefreshReplaced)
}

// #114 결정 8: 재시작 뒤 LADO 프로젝트의 오케스트레이터를 다시 띄우는 것이
// 둘이다 — 원본의 «돌던 오케스트레이터 다시 시작»(resume_after_quit.go)과 새
// 빌드 지시문 새로 고침. 둘이 같은 오케스트레이터를 잡아도 한 번만 뜬다.
func TestRestartLaunchesTheOrchestratorOnceBesideTheNewBuildRefresh(t *testing.T) {
	for name, agentGone := range map[string]bool{"에이전트가 살아남았다": false, "에이전트가 사라졌다": true} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			mgr, store, runtime, source, restored := newTUIRefreshManager(t)
			mgr.dataDir = t.TempDir()
			source.set("proj", true)
			restores := func() int { return len(restored()) }
			const id = domain.SessionID("session-1")
			writeLaunchedInstructions(t, mgr, id, previousBuildInstructions)

			if err := mgr.NoteInterruptedWork(ctx); err != nil {
				t.Fatal(err)
			}
			if !startMarked(t, mgr, id) || queueOutdated(t, mgr, "proj") != 1 {
				t.Fatal("원본의 시작 표지와 포크의 새로 고침 대기열이 모두 이 오케스트레이터를 잡아야 한다")
			}
			if agentGone {
				rec := store.sessions[id]
				rec.Activity.State = domain.ActivityExited
				store.sessions[id] = rec
				runtime.runtimeOccupied = false
			}
			settleIfRunning := func() {
				if store.sessions[id].Activity.State != domain.ActivityExited {
					settleTUI(store, id)
				}
			}
			for range 2 {
				if err := mgr.ResumeAfterQuit(ctx); err != nil {
					t.Fatal(err)
				}
				settleIfRunning()
				if _, err := mgr.RefreshPendingInstructions(ctx); err != nil {
					t.Fatal(err)
				}
				settleIfRunning()
			}

			if got := restores(); got != 1 {
				t.Fatalf("restores = %d, 오케스트레이터는 한 번만 떠야 한다", got)
			}
			after := store.sessions[id]
			if after.IsTerminated || after.Activity.State == domain.ActivityExited || startMarked(t, mgr, id) {
				t.Fatalf("session = %+v marker=%v, 돌고 있고 시작 표지가 치워져야 한다", after.Activity, startMarked(t, mgr, id))
			}
			if launched := launchedInstructions(t, mgr, id); !strings.Contains(launched, ladoOrchestratorSection) {
				t.Fatalf("이 빌드의 지시문으로 뜨지 않았다:\n%s", launched)
			}
		})
	}
}
