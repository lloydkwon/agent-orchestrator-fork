package sessionmanager

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// rebootChatLauncher 는 재부팅 뒤의 Chat 호스트를 흉내 낸다. 붙기만 하는
// 확인(ReconnectOnly)에는 호스트가 없다고 답하고, 그 밖의 시작은 받는다.
type rebootChatLauncher struct {
	recordingLauncher
	reconnects []ChatStart
}

func (l *rebootChatLauncher) StartChat(ctx context.Context, cfg ChatStart) (ChatStarted, error) {
	if cfg.ReconnectOnly {
		l.reconnects = append(l.reconnects, cfg)
		return ChatStarted{}, ports.ErrChatHostNotRunning
	}
	return l.recordingLauncher.StartChat(ctx, cfg)
}

// restoreRecorder 는 시작 때 다시 띄운 세션과 그 턴이 끊겼는지를 모은다.
type restoreRecorder struct {
	mu       sync.Mutex
	restored map[domain.SessionID]bool
}

func (r *restoreRecorder) record(id domain.SessionID, interrupted bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.restored == nil {
		r.restored = map[domain.SessionID]bool{}
	}
	r.restored[id] = interrupted
}

func enableStartupRestore(m *Manager, on bool) *restoreRecorder {
	rec := &restoreRecorder{}
	m.SetLadoStartupRestore(LadoStartupRestore{
		Enabled:  func(context.Context) bool { return on },
		Restored: rec.record,
	})
	return rec
}

func deadTUISession(id domain.SessionID, state domain.ActivityState) domain.SessionRecord {
	return domain.SessionRecord{
		ID: id, ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/" + string(id), Branch: "ao/" + string(id) + "/root", RuntimeHandleID: "dead-" + string(id), AgentSessionID: "native-" + string(id)},
		Activity: domain.Activity{State: state},
	}
}

// 재부팅 뒤 런타임이 사라진 세션은, 설정이 켜져 있으면 같은 세션으로 다시
// 뜬다. 종료로 바뀌지 않으므로 앱이 새 오케스트레이터를 만들지 않는다.
func TestStartupRestoreRelaunchesSessionsWhoseAgentIsGone(t *testing.T) {
	ctx := context.Background()
	m, st, rt, ws := newLifecycleManager()
	launcher := &rebootChatLauncher{}
	m.chat = launcher
	restored := enableStartupRestore(m, true)

	orchestrator := deadTUISession("mer-orch", domain.ActivityIdle)
	orchestrator.Kind = domain.KindOrchestrator
	st.sessions[orchestrator.ID] = orchestrator
	st.sessions["mer-busy"] = deadTUISession("mer-busy", domain.ActivityActive)
	// 사람의 결정을 기다리던 세션은 다시 띄우되, 턴이 끊긴 것으로 치지 않는다:
	// LADO 는 소유자 대신 답하지 않는다.
	st.sessions["mer-asking"] = deadTUISession("mer-asking", domain.ActivityBlocked)
	st.sessions["mer-chat"] = domain.SessionRecord{
		ID: "mer-chat", ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeChat,
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/chat", Branch: "ao/chat/root", ProviderConversationID: "thread-1"},
		Activity: domain.Activity{State: domain.ActivityActive},
	}

	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}

	if rt.created != 3 {
		t.Fatalf("TUI 세션 셋을 다시 띄워야 한다: runtimes=%d", rt.created)
	}
	if len(launcher.reconnects) != 1 || len(launcher.started) != 1 {
		t.Fatalf("Chat 세션은 붙기 확인 한 번 뒤 한 번 시작해야 한다: reconnects=%d started=%d", len(launcher.reconnects), len(launcher.started))
	}
	if len(ws.restoreConfigs) != 4 {
		t.Fatalf("네 세션의 작업 폴더를 확인해야 한다: restores=%d", len(ws.restoreConfigs))
	}
	for _, id := range []domain.SessionID{"mer-orch", "mer-busy", "mer-asking", "mer-chat"} {
		got := st.sessions[id]
		if got.IsTerminated || got.Activity.State == domain.ActivityExited {
			t.Fatalf("%s 는 살아 있어야 한다: %+v", id, got.Activity)
		}
	}
	if got := st.sessions["mer-orch"].Metadata.RuntimeHandleID; got == "" || got == "dead-mer-orch" {
		t.Fatalf("오케스트레이터가 새 런타임을 받아야 한다: handle=%q", got)
	}
	want := map[domain.SessionID]bool{"mer-orch": false, "mer-busy": true, "mer-asking": false, "mer-chat": true}
	if len(restored.restored) != len(want) {
		t.Fatalf("다시 띄운 세션 알림: got=%v want=%v", restored.restored, want)
	}
	for id, interrupted := range want {
		if got, ok := restored.restored[id]; !ok || got != interrupted {
			t.Fatalf("%s 의 끊긴 턴 표시: got=%v ok=%v want=%v", id, got, ok, interrupted)
		}
	}
}

// 설정이 꺼져 있으면 지금까지처럼 멈춘 채로 두고, 사람이 복원한다.
func TestStartupRestoreOffLeavesSessionsStopped(t *testing.T) {
	m, st, rt, ws := newLifecycleManager()
	restored := enableStartupRestore(m, false)
	st.sessions["mer-tui"] = deadTUISession("mer-tui", domain.ActivityActive)

	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}

	if rt.created != 0 || len(ws.restoreConfigs) != 0 {
		t.Fatalf("꺼져 있는데 다시 띄웠다: runtimes=%d restores=%d", rt.created, len(ws.restoreConfigs))
	}
	if got := st.sessions["mer-tui"]; got.Activity.State != domain.ActivityExited || got.IsTerminated {
		t.Fatalf("멈춘 채 복원할 수 있어야 한다: %+v", got)
	}
	if len(restored.restored) != 0 {
		t.Fatalf("알림이 없어야 한다: %v", restored.restored)
	}
}

// 앱이 꺼지기 전에 이미 에이전트가 끝나 있던 세션, 종료된 세션은 건드리지
// 않는다. 재부팅이 끊은 것만 되살린다.
func TestStartupRestoreSkipsSessionsThatWereAlreadyStopped(t *testing.T) {
	m, st, rt, ws := newLifecycleManager()
	restored := enableStartupRestore(m, true)
	st.sessions["mer-exited"] = deadTUISession("mer-exited", domain.ActivityExited)
	killed := deadTUISession("mer-killed", domain.ActivityExited)
	killed.IsTerminated = true
	st.sessions[killed.ID] = killed

	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}

	if rt.created != 0 || len(ws.restoreConfigs) != 0 || len(restored.restored) != 0 {
		t.Fatalf("이미 멈춘 세션을 띄웠다: runtimes=%d restores=%d restored=%v", rt.created, len(ws.restoreConfigs), restored.restored)
	}
	if !st.sessions["mer-killed"].IsTerminated || st.sessions["mer-exited"].Activity.State != domain.ActivityExited {
		t.Fatal("이미 멈춘 세션의 상태가 바뀌었다")
	}
}

// 런타임 확인이 실패한 것은 죽었다는 증거가 아니다(AGENTS.md). 그대로 둔다.
func TestStartupRestoreDoesNotActOnAFailedProbe(t *testing.T) {
	m, st, rt, ws := newLifecycleManager()
	restored := enableStartupRestore(m, true)
	probeErr := errors.New("probe failed")
	rt.aliveErr = probeErr
	rec := deadTUISession("mer-tui", domain.ActivityActive)
	st.sessions[rec.ID] = rec

	err := m.checkSessionHealth(context.Background(), rec)

	if !errors.Is(err, probeErr) {
		t.Fatalf("error=%v, want the probe's error", err)
	}
	if st.sessions[rec.ID].Activity.State != domain.ActivityActive || rt.created != 0 || len(ws.restoreConfigs) != 0 || len(restored.restored) != 0 {
		t.Fatal("확인이 실패했는데 세션을 바꾸거나 띄웠다")
	}
}

// LADO 가 영영 멈춘 실행(시간 초과 등)은 게이트가 막고, 멈춘 채로 남는다.
func TestStartupRestoreAsksTheWorkGate(t *testing.T) {
	m, st, rt, _ := newLifecycleManager()
	restored := enableStartupRestore(m, true)
	gate := &recordingWorkGate{restoreErr: errors.New("LADO stopped this execution")}
	m.SetWorkGate(gate)
	st.sessions["mer-tui"] = deadTUISession("mer-tui", domain.ActivityActive)

	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(gate.restores) != 1 || gate.restores[0] != "mer-tui" {
		t.Fatalf("게이트에 물어야 한다: %v", gate.restores)
	}
	if rt.created != 0 || len(restored.restored) != 0 {
		t.Fatalf("게이트가 막았는데 띄웠다: runtimes=%d restored=%v", rt.created, restored.restored)
	}
	if got := st.sessions["mer-tui"]; got.Activity.State != domain.ActivityExited || got.IsTerminated {
		t.Fatalf("멈춘 채 남아야 한다: %+v", got)
	}
}

// 다시 띄우다 실패하면 세션을 종료하지 않고 멈춘 상태로 남겨, 사람이 Resume
// 으로 다시 시도할 수 있게 한다. 알림은 가지 않는다.
func TestStartupRestoreFailureLeavesSessionResumable(t *testing.T) {
	m, st, rt, ws := newLifecycleManager()
	restored := enableStartupRestore(m, true)
	rt.createErr = errors.New("the pty-host did not start")
	st.sessions["mer-tui"] = deadTUISession("mer-tui", domain.ActivityActive)

	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(ws.restoreConfigs) != 1 {
		t.Fatalf("다시 띄우기를 시도해야 한다: restores=%d", len(ws.restoreConfigs))
	}
	got := st.sessions["mer-tui"]
	if got.IsTerminated || got.Activity.State != domain.ActivityExited {
		t.Fatalf("실패한 세션은 멈춘 채 복원할 수 있어야 한다: %+v", got)
	}
	if len(restored.restored) != 0 {
		t.Fatalf("실패했는데 알렸다: %v", restored.restored)
	}
}

// 런타임 감시기는 5초마다 죽은 세션을 종료로 바꾼다. 시작 점검이 세션을
// 다시 띄우기 전에 감시기가 먼저 돌면 복원을 놓치므로, 점검이 끝날 때까지는
// 감시기가 종료 처리를 미루게 알려 준다. 기능을 쓰지 않으면 미루지 않는다.
func TestStartupRestoreTellsTheReaperToWaitForTheHealthPass(t *testing.T) {
	m, st, _, _ := newLifecycleManager()
	st.sessions["mer-tui"] = deadTUISession("mer-tui", domain.ActivityActive)
	if m.AwaitingStartupRestore() {
		t.Fatal("기능이 없을 때는 감시기를 기다리게 하지 않아야 한다")
	}

	off, _, _, _ := newLifecycleManager()
	enableStartupRestore(off, false)
	if off.AwaitingStartupRestore() {
		t.Fatal("스위치가 꺼져 있으면 감시기를 기다리게 하지 않아야 한다")
	}

	enableStartupRestore(m, true)
	if !m.AwaitingStartupRestore() {
		t.Fatal("시작 점검 전에는 감시기가 기다려야 한다")
	}

	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.AwaitingStartupRestore() {
		t.Fatal("시작 점검이 끝나면 감시기가 다시 평소대로 돌아야 한다")
	}
}

// 시작 점검은 세션 목록을 먼저 읽고 나중에 세션을 잠근다. 그 사이에 사람이나
// LADO 가 세션을 종료했으면, 낡은 기록만 보고 되살리면 안 된다.
func TestStartupRestoreSkipsASessionKilledSinceTheListWasRead(t *testing.T) {
	m, st, rt, ws := newLifecycleManager()
	restored := enableStartupRestore(m, true)
	stale := deadTUISession("mer-tui", domain.ActivityActive)
	killed := stale
	killed.IsTerminated = true
	killed.Activity.State = domain.ActivityExited
	st.sessions[killed.ID] = killed

	if err := m.checkSessionHealth(context.Background(), stale); err != nil {
		t.Fatal(err)
	}

	if rt.created != 0 || len(ws.restoreConfigs) != 0 || len(restored.restored) != 0 {
		t.Fatalf("그사이 종료된 세션을 되살렸다: runtimes=%d restores=%d restored=%v", rt.created, len(ws.restoreConfigs), restored.restored)
	}
	if got := st.sessions["mer-tui"]; !got.IsTerminated {
		t.Fatalf("종료된 세션이 살아났다: %+v", got)
	}
}

// LADO 가 다시 띄우지 말라고 한 세션(마감이 지났는데 아직 멈추지 못한 실행
// 등)은 멈춘 채로 둔다.
func TestStartupRestoreLeavesASessionLadoRefuses(t *testing.T) {
	m, st, rt, _ := newLifecycleManager()
	rec := &restoreRecorder{}
	var asked []domain.SessionID
	m.SetLadoStartupRestore(LadoStartupRestore{
		Enabled:  func(context.Context) bool { return true },
		Restored: rec.record,
		Refuse: func(_ context.Context, id domain.SessionID) string {
			asked = append(asked, id)
			return "past its maximum run time"
		},
	})
	st.sessions["mer-tui"] = deadTUISession("mer-tui", domain.ActivityActive)

	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(asked) != 1 || asked[0] != "mer-tui" {
		t.Fatalf("LADO 에 물어야 한다: %v", asked)
	}
	if rt.created != 0 || len(rec.restored) != 0 {
		t.Fatalf("LADO 가 막았는데 띄웠다: runtimes=%d restored=%v", rt.created, rec.restored)
	}
	if got := st.sessions["mer-tui"]; got.Activity.State != domain.ActivityExited || got.IsTerminated {
		t.Fatalf("멈춘 채 남아야 한다: %+v", got)
	}
}

// 에이전트를 설치·업데이트하는 중에는 그 에이전트를 띄우지 않는다. 사람이
// 누르는 Resume 과 같은 잠금을 지킨다.
func TestStartupRestoreWaitsOutAHarnessInstall(t *testing.T) {
	m, st, rt, _ := newLifecycleManager()
	restored := enableStartupRestore(m, true)
	m.SetHarnessUseGate(&rejectingHarnessUseGate{})
	st.sessions["mer-tui"] = deadTUISession("mer-tui", domain.ActivityActive)

	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}

	if rt.created != 0 || len(restored.restored) != 0 {
		t.Fatalf("설치 중인데 띄웠다: runtimes=%d restored=%v", rt.created, restored.restored)
	}
	if got := st.sessions["mer-tui"]; got.Activity.State != domain.ActivityExited || got.IsTerminated {
		t.Fatalf("멈춘 채 남아야 한다: %+v", got)
	}
}

// 예전 Scratch 터미널 세션은 다시 띄우지 않고 끝내는 세션이다. 다시 띄웠다고
// 알리지 않는다.
func TestStartupRestoreDoesNotReportASessionItEnded(t *testing.T) {
	m, st, _, _ := newLifecycleManager()
	restored := enableStartupRestore(m, true)
	st.projects["scratch"] = domain.ProjectRecord{ID: "scratch", Kind: domain.ProjectKindScratch, Config: testRoleAgents()}
	rec := deadTUISession("scratch-1", domain.ActivityActive)
	rec.ProjectID = "scratch"
	st.sessions[rec.ID] = rec

	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(restored.restored) != 0 {
		t.Fatalf("끝낸 세션을 다시 띄웠다고 알렸다: %v", restored.restored)
	}
}

// quitSweepAsks 는 원본의 «종료 뒤 재개» sweep 이 보낸 «이어서 하라» 글의 수다.
func quitSweepAsks(messenger *fakeMessenger) int {
	asks := 0
	for _, msg := range messenger.msgs {
		if strings.Contains(msg, "Pick up where you left off") {
			asks++
		}
	}
	return asks
}

// #114 결정 8: 원본 v0.16.3 은 턴이 끊긴 세션을 표지 파일에 적어 두고 sweep 이
// 다시 켜 «이어서 하라»를 보낸다(resume_after_quit.go). 재부팅 뒤 시작 점검이
// 먼저 켠 세션은 한 번만 켜진다. LADO 가 시작한 세션은 표지에 오르지 않아
// 원본의 글을 받지 않고(라도 감시의 글만 받는다), 사람의 세션은 원본의 글을
// 한 번 받는다.
func TestRebootStartsAnInterruptedSessionOnceAndAsksItOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		requestID string
		lado      bool
	}{
		"LADO 실행 워커": {domain.LadoClientRequestID("entry-1", 1), true},
		"LADO 계획 워커": {domain.LadoPlanWorkerClientRequestID("request-1", domain.LadoPlanRoleDesigner, 1), true},
		"사람의 세션":     {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st := newFakeStore()
			st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
			rt, messenger := &fakeRuntime{}, &fakeMessenger{}
			m := New(Deps{
				Runtime: rt, Agents: fakeAgents{}, Workspace: &fakeWorkspace{}, Store: st, Messenger: messenger,
				Lifecycle: &fakeLCM{store: st}, DataDir: t.TempDir(),
				LookPath: func(string) (string, error) { return "/bin/true", nil },
			})
			restored := enableStartupRestore(m, true)
			rec := deadTUISession("mer-busy", domain.ActivityActive)
			rec.ClientRequestID = tc.requestID
			rec.Activity.LastActivityAt = time.Now().Add(-time.Hour)
			st.sessions[rec.ID] = rec

			if err := m.NoteInterruptedWork(ctx); err != nil {
				t.Fatal(err)
			}
			if got := resumeMarked(t, m, rec.ID); got == tc.lado {
				t.Fatalf("원본의 재개 표지 = %v, LADO 가 시작한 세션(%v)만 표지가 없어야 한다", got, tc.lado)
			}
			if err := m.Reconcile(ctx); err != nil {
				t.Fatal(err)
			}
			if interrupted, ok := restored.restored[rec.ID]; rt.created != 1 || !ok || !interrupted {
				t.Fatalf("시작 점검이 한 번 켜고 끊긴 턴으로 알려야 한다: runtimes=%d restored=%v", rt.created, restored.restored)
			}

			settle := func(state domain.ActivityState) {
				after := pastStartupGate(st.sessions[rec.ID])
				after.Activity.State = state
				st.sessions[rec.ID] = after
			}
			settle(domain.ActivityIdle)
			for range 2 {
				if err := m.ResumeAfterQuit(ctx); err != nil {
					t.Fatal(err)
				}
			}
			want := 1
			if tc.lado {
				want = 0
			}
			if got := quitSweepAsks(messenger); got != want {
				t.Fatalf("원본의 «이어서 하라» = %d번, want %d번: %q", got, want, messenger.msgs)
			}

			// 다시 켠 에이전트가 또 멈춰도 sweep 이 한 번 더 켜지 않는다.
			settle(domain.ActivityExited)
			for range 2 {
				if err := m.ResumeAfterQuit(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if rt.created != 1 || quitSweepAsks(messenger) != want || resumeMarked(t, m, rec.ID) {
				t.Fatalf("한 번만 켜고 한 번만 물어야 한다: runtimes=%d asks=%d marker=%v", rt.created, quitSweepAsks(messenger), resumeMarked(t, m, rec.ID))
			}
		})
	}
}

// #114 결정 8: 완전히 끌 때 일하던 LADO 세션은 표지에 오르지 않고, 표지가
// 있어도 sweep 이 켜거나 묻지 않는다. LADO 가 멈춰 둔 실행(마감이 지났거나
// PR 이 병합돼 닫을 차례)을 sweep 은 LADO 에 묻지 않고 켜기 때문이다.
func TestQuitSweepLeavesALadoSessionStopped(t *testing.T) {
	ctx := context.Background()
	requestID := domain.LadoClientRequestID("entry-1", 1)

	quitting, store, runtime, _ := newManager()
	quitting.dataDir = t.TempDir()
	store.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessCodex, ClientRequestID: requestID,
		Activity: domain.Activity{State: domain.ActivityActive},
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", RuntimeHandleID: "pane-mer-1", RuntimeLaunchID: "launch-current"},
	}
	runtime.aliveByHandle = map[string]bool{"pane-mer-1": true}
	quitting.SetShellTerminalCloser(&fakeShellTerminalCloser{})
	if err := quitting.StopAgentsForQuit(ctx); err != nil {
		t.Fatal(err)
	}
	if resumeMarked(t, quitting, "mer-1") {
		t.Fatal("끌 때 일하던 LADO 세션이 원본의 재개 표지에 올랐다")
	}

	m, st, messenger := crashedResumeManager(t, func(rec *domain.SessionRecord) {
		rec.ClientRequestID = requestID
		rec.Activity = domain.Activity{State: domain.ActivityExited, LastActivityAt: time.Now().Add(-time.Hour)}
	})
	if err := m.NoteInterruptedWork(ctx); err != nil {
		t.Fatal(err)
	}
	if err := m.noteResumeAfterQuit("mer-1"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := m.ResumeAfterQuit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := st.sessions["mer-1"].Activity.State; got != domain.ActivityExited || len(messenger.msgs) != 0 || resumeMarked(t, m, "mer-1") {
		t.Fatalf("sweep 이 LADO 세션을 건드렸다: state=%q msgs=%q marker=%v", got, messenger.msgs, resumeMarked(t, m, "mer-1"))
	}
}
