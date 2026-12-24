package lifecycle

// LADO fork (#60): 데몬이 다시 뜬 뒤에도, 병합 때 일하던 «병합되면 닫기» 세션은
// 에이전트가 쉬면 닫힌다. 병합 뒤 사람이 다시 띄운 세션, 끝내기가 걸리지 않은
// 세션은 남는다. 시험은 같은 저장소 위의 두 Manager 로 재시작을 흉내 낸다:
// m1 은 병합을 보고 끝내기를 미룬 데몬, m2 는 메모리가 빈 채 다시 뜬 데몬이다.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// listingStore 는 fakeStore 에 ListAllSessions 를 더한다. afterList 가 있으면
// 목록을 만든 뒤(돌려주기 전에) 불러, 훑기가 목록을 읽은 직후의 변화를 흉내 낸다.
type listingStore struct {
	*fakeStore
	afterList func()
}

func (s listingStore) ListAllSessions(context.Context) ([]domain.SessionRecord, error) {
	out := make([]domain.SessionRecord, 0, len(s.sessions))
	for _, rec := range s.sessions {
		out = append(out, rec)
	}
	if s.afterList != nil {
		s.afterList()
	}
	return out, nil
}

// owedAtMerge 는 병합 때 일하던 «병합되면 닫기» 세션을 심는다. PR 은 mergedAt 에
// 병합됐고, 지금 launch 의 첫 신호는 그보다 한 시간 앞이다.
func owedAtMerge(st *fakeStore, mode domain.SessionMode, mergedAt time.Time) domain.SessionID {
	id := workingOnMerge(st, mode, domain.PullRequest{URL: "pr1", Merged: true, StateChangedAt: mergedAt})
	rec := st.sessions[id]
	rec.FirstSignalAt = mergedAt.Add(-time.Hour)
	if mode == domain.SessionModeChat {
		rec.Metadata.ProviderConversationID = "conv-1"
	}
	st.sessions[id] = rec
	return id
}

// mergeBeforeRestart 는 재시작 전 데몬(m1)이 병합을 보고, 에이전트가 일하는
// 중이라 끝내기를 미룬 것을 확인한다. m1 은 돌려주어 재시작 전의 일(다시 띄우기
// 같은)에 쓸 수 있게 한다.
func mergeBeforeRestart(t *testing.T, st *fakeStore, id domain.SessionID) *Manager {
	t.Helper()
	m1 := New(st, &fakeMessenger{})
	terminator := newSignalingTerminator()
	m1.SetCompletionTerminator(terminator)
	observeMerge(t, m1, id)
	terminator.wantNotEnded(t)
	return m1
}

// restart 는 같은 저장소 위에 메모리가 빈 새 데몬(m2)을 띄운다.
func restart(st *fakeStore, afterList func()) (*Manager, *signalingTerminator) {
	m2 := New(listingStore{fakeStore: st, afterList: afterList}, &fakeMessenger{})
	terminator := newSignalingTerminator()
	m2.SetCompletionTerminator(terminator)
	return m2, terminator
}

func endAfterRestart(t *testing.T, m *Manager) {
	t.Helper()
	if err := m.EndMergedSessionsAfterRestart(ctx); err != nil {
		t.Fatal(err)
	}
}

// signalLaunch 는 launch(터미널) 또는 컨트롤러 세대(Chat)를 지정해 활동 신호를 넣는다.
func signalLaunch(t *testing.T, m *Manager, id domain.SessionID, mode domain.SessionMode, launch string, state domain.ActivityState, event string) {
	t.Helper()
	signal := ports.ActivitySignal{Valid: true, State: state, Event: event, Timestamp: time.Now()}
	if mode == domain.SessionModeChat {
		signal.ControllerGeneration = launch
	} else {
		signal.LaunchID = launch
	}
	if err := m.ApplyActivitySignal(ctx, id, signal); err != nil {
		t.Fatal(err)
	}
}

func TestMergeEndAfterRestartEndsOnceTheAgentRests(t *testing.T) {
	for name, tc := range map[string]struct {
		mode  domain.SessionMode
		state domain.ActivityState
		event string
	}{
		"terminal goes idle":             {mode: domain.SessionModeTUI, state: domain.ActivityIdle, event: "stop"},
		"terminal waits for the person":  {mode: domain.SessionModeTUI, state: domain.ActivityWaitingInput, event: "notification"},
		"terminal agent exits":           {mode: domain.SessionModeTUI, state: domain.ActivityExited, event: "session-end"},
		"activity observer sees it idle": {mode: domain.SessionModeTUI, state: domain.ActivityIdle, event: "terminal-idle"},
		"chat reconnects and turn ends":  {mode: domain.SessionModeChat, state: domain.ActivityIdle, event: "stop"},
	} {
		t.Run(name, func(t *testing.T) {
			st := newFakeStore()
			id := owedAtMerge(st, tc.mode, time.Now().Add(-time.Hour))
			mergeBeforeRestart(t, st, id)

			m2, terminator := restart(st, nil)
			launch := "launch-1"
			if tc.mode == domain.SessionModeChat {
				// Chat 은 살아 있는 provider 에 다시 붙지만 Chat 서비스가 새 세대를
				// 잡는다. 재연결은 활동도 첫 신호도 바꾸지 않는다.
				rec := st.sessions[id]
				rec.Metadata.ControllerGeneration = "gen-2"
				st.sessions[id] = rec
				if err := m2.MarkChatReconnected(ctx, id, rec.Metadata); err != nil {
					t.Fatal(err)
				}
				launch = "gen-2"
			}
			endAfterRestart(t, m2)
			// 아직 일하는 중이라 훑기만으로는 닫지 않는다.
			terminator.wantNotEnded(t)

			if tc.event == "terminal-idle" {
				// 활동 관측기는 화면으로 idle 을 확인하고, 읽은 행의 revision 과
				// 지금 launch 를 붙여 넣는다.
				revision := st.sessions[id].Revision
				signal := ports.ActivitySignal{
					Valid: true, State: tc.state, Event: tc.event, Timestamp: time.Now(),
					ExpectedRevision: &revision, LaunchID: launch,
				}
				if err := m2.ApplyActivitySignal(ctx, id, signal); err != nil {
					t.Fatal(err)
				}
			} else {
				signalLaunch(t, m2, id, tc.mode, launch, tc.state, tc.event)
			}
			terminator.wantEnded(t, id)
		})
	}
}

func TestMergeEndAfterRestartEndsARestingSessionAtOnce(t *testing.T) {
	for name, rest := range map[string]func(t *testing.T, m2 *Manager, st *fakeStore, id domain.SessionID){
		"idle": func(_ *testing.T, _ *Manager, st *fakeStore, id domain.SessionID) {
			rec := st.sessions[id]
			rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: time.Now()}
			st.sessions[id] = rec
		},
		"waiting for the person": func(_ *testing.T, _ *Manager, st *fakeStore, id domain.SessionID) {
			rec := st.sessions[id]
			rec.Activity = domain.Activity{State: domain.ActivityWaitingInput, LastActivityAt: time.Now()}
			st.sessions[id] = rec
		},
		// 시작 복원이 거절된 세션은 세션 관리자가 지금 launch 로 exited 를 적는다
		// (recordAgentExited). 첫 신호는 그대로다.
		"exited after a refused restore": func(t *testing.T, m2 *Manager, _ *fakeStore, id domain.SessionID) {
			signalLaunch(t, m2, id, domain.SessionModeTUI, "launch-1", domain.ActivityExited, "process-exited")
		},
	} {
		t.Run(name, func(t *testing.T) {
			st := newFakeStore()
			id := owedAtMerge(st, domain.SessionModeTUI, time.Now().Add(-time.Hour))
			mergeBeforeRestart(t, st, id)

			m2, terminator := restart(st, nil)
			rest(t, m2, st, id)
			terminator.wantNotEnded(t)

			endAfterRestart(t, m2)
			terminator.wantEnded(t, id)
		})
	}
}

func TestMergeEndAfterRestartKeepsASessionRelaunchedAfterTheMerge(t *testing.T) {
	t.Run("restored after the merge and signalled", func(t *testing.T) {
		st := newFakeStore()
		id := owedAtMerge(st, domain.SessionModeTUI, time.Now().Add(-time.Hour))
		m1 := mergeBeforeRestart(t, st, id)
		// 사람이 병합 뒤 다시 띄웠고, 새 launch 의 첫 신호가 병합 뒤에 왔다.
		if err := m1.MarkSpawned(ctx, id, domain.SessionMetadata{RuntimeLaunchID: "launch-2"}); err != nil {
			t.Fatal(err)
		}
		signalLaunch(t, m1, id, domain.SessionModeTUI, "launch-2", domain.ActivityActive, "user-prompt-submit")

		m2, terminator := restart(st, nil)
		endAfterRestart(t, m2)
		signalLaunch(t, m2, id, domain.SessionModeTUI, "launch-2", domain.ActivityIdle, "stop")
		terminator.wantNotEnded(t)
	})

	t.Run("restored after the merge, no first signal yet", func(t *testing.T) {
		st := newFakeStore()
		id := owedAtMerge(st, domain.SessionModeTUI, time.Now().Add(-time.Hour))
		m1 := mergeBeforeRestart(t, st, id)
		// 다시 띄운 launch 는 아직 신호가 없다: 첫 신호가 비고 활동은 idle 이다.
		if err := m1.MarkSpawned(ctx, id, domain.SessionMetadata{RuntimeLaunchID: "launch-2"}); err != nil {
			t.Fatal(err)
		}

		m2, terminator := restart(st, nil)
		endAfterRestart(t, m2)
		terminator.wantNotEnded(t)
		signalLaunch(t, m2, id, domain.SessionModeTUI, "launch-2", domain.ActivityActive, "user-prompt-submit")
		signalLaunch(t, m2, id, domain.SessionModeTUI, "launch-2", domain.ActivityIdle, "stop")
		terminator.wantNotEnded(t)
	})

	// 훑기가 옛 행(launch-1)을 읽은 바로 뒤, 사람이 다시 띄웠다. 옛 행이 쉬고 있던
	// 경우(시작 복원이 거절돼 exited)도 끝내기 직전에 launch 를 다시 맞춰 남긴다.
	for name, restedAtList := range map[string]bool{
		"relaunched right after the scan read the list, working": false,
		"relaunched right after the scan read the list, exited":  true,
	} {
		t.Run(name, func(t *testing.T) {
			st := newFakeStore()
			id := owedAtMerge(st, domain.SessionModeTUI, time.Now().Add(-time.Hour))
			mergeBeforeRestart(t, st, id)

			m2, terminator := restart(st, func() {
				rec := st.sessions[id]
				rec.Metadata.RuntimeLaunchID = "launch-2"
				rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: time.Now()}
				rec.FirstSignalAt = time.Time{}
				rec.Revision++
				st.sessions[id] = rec
			})
			if restedAtList {
				signalLaunch(t, m2, id, domain.SessionModeTUI, "launch-1", domain.ActivityExited, "process-exited")
			}
			endAfterRestart(t, m2)
			terminator.wantNotEnded(t)
			signalLaunch(t, m2, id, domain.SessionModeTUI, "launch-2", domain.ActivityActive, "user-prompt-submit")
			signalLaunch(t, m2, id, domain.SessionModeTUI, "launch-2", domain.ActivityIdle, "stop")
			terminator.wantNotEnded(t)
		})
	}
}

func TestMergeEndAfterRestartKeepsSessionsNotOwed(t *testing.T) {
	t.Run("end on merge is off", func(t *testing.T) {
		st := newFakeStore()
		id := owedAtMerge(st, domain.SessionModeTUI, time.Now().Add(-time.Hour))
		rec := st.sessions[id]
		rec.TerminateOnPRMerge = false
		st.sessions[id] = rec
		mergeBeforeRestart(t, st, id)

		m2, terminator := restart(st, nil)
		endAfterRestart(t, m2)
		signalLaunch(t, m2, id, domain.SessionModeTUI, "launch-1", domain.ActivityIdle, "stop")
		terminator.wantNotEnded(t)
	})

	t.Run("a PR is still open", func(t *testing.T) {
		st := newFakeStore()
		mergedAt := time.Now().Add(-time.Hour)
		id := owedAtMerge(st, domain.SessionModeTUI, mergedAt)
		// 에이전트가 다음 PR 을 올렸다.
		st.prs[id] = append(st.prs[id], domain.PullRequest{URL: "pr2"})
		mergeBeforeRestart(t, st, id)

		m2, terminator := restart(st, nil)
		endAfterRestart(t, m2)
		signalLaunch(t, m2, id, domain.SessionModeTUI, "launch-1", domain.ActivityIdle, "stop")
		terminator.wantNotEnded(t)
	})

	t.Run("the agent stays active", func(t *testing.T) {
		st := newFakeStore()
		id := owedAtMerge(st, domain.SessionModeTUI, time.Now().Add(-time.Hour))
		mergeBeforeRestart(t, st, id)

		m2, terminator := restart(st, nil)
		endAfterRestart(t, m2)
		terminator.wantNotEnded(t)
		signalLaunch(t, m2, id, domain.SessionModeTUI, "launch-1", domain.ActivityActive, "post-tool-use")
		terminator.wantNotEnded(t)
	})

	t.Run("blocked on a permission prompt", func(t *testing.T) {
		st := newFakeStore()
		id := owedAtMerge(st, domain.SessionModeTUI, time.Now().Add(-time.Hour))
		mergeBeforeRestart(t, st, id)
		// 데몬이 꺼진 동안 권한을 묻는 중이 됐다. 권한 묻기는 턴의 일부다.
		rec := st.sessions[id]
		rec.Activity = domain.Activity{State: domain.ActivityBlocked, LastActivityAt: time.Now()}
		st.sessions[id] = rec

		m2, terminator := restart(st, nil)
		endAfterRestart(t, m2)
		terminator.wantNotEnded(t)
		signalLaunch(t, m2, id, domain.SessionModeTUI, "launch-1", domain.ActivityActive, "post-tool-use")
		terminator.wantNotEnded(t)
		// 턴이 끝나면 그때 닫힌다(기다렸을 뿐 버리지 않았다).
		signalLaunch(t, m2, id, domain.SessionModeTUI, "launch-1", domain.ActivityIdle, "stop")
		terminator.wantEnded(t, id)
	})
}

// 저장소가 세션 목록을 줄 수 없으면 조용히 넘어가지 않는다. 세션 하나의 PR 을
// 읽지 못하면 그 세션만 건너뛴다.
func TestMergeEndAfterRestartReportsWhatItCannotRead(t *testing.T) {
	m, _, _ := newManager()
	if err := m.EndMergedSessionsAfterRestart(ctx); err == nil {
		t.Fatal("a store that cannot list sessions was taken for one with no session to end")
	}

	st := newFakeStore()
	id := owedAtMerge(st, domain.SessionModeTUI, time.Now().Add(-time.Hour))
	rec := st.sessions[id]
	rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: time.Now()}
	st.sessions[id] = rec
	st.listPRsErr = errors.New("database is locked")
	m2, terminator := restart(st, nil)
	endAfterRestart(t, m2)
	terminator.wantNotEnded(t)
}

func TestMergeEndOwed(t *testing.T) {
	closedAt := time.Date(2026, 12, 1, 8, 3, 16, 0, time.UTC)
	before := closedAt.Add(-time.Hour)
	merged := domain.PullRequest{URL: "pr1", Merged: true, StateChangedAt: closedAt}
	for name, tc := range map[string]struct {
		edit func(*domain.SessionRecord)
		prs  []domain.PullRequest
		want bool
	}{
		"launch ran when its PR merged": {prs: []domain.PullRequest{merged}, want: true},
		"not a session LADO started": {
			edit: func(r *domain.SessionRecord) { r.ClientRequestID = "" },
			prs:  []domain.PullRequest{merged},
		},
		"end on merge is off": {
			edit: func(r *domain.SessionRecord) { r.TerminateOnPRMerge = false },
			prs:  []domain.PullRequest{merged},
		},
		"already terminated": {
			edit: func(r *domain.SessionRecord) { r.IsTerminated = true },
			prs:  []domain.PullRequest{merged},
		},
		"no PR":              {},
		"a PR is still open": {prs: []domain.PullRequest{merged, {URL: "pr2"}}},
		"a draft is open":    {prs: []domain.PullRequest{merged, {URL: "pr2", Draft: true}}},
		"closed, none merged": {
			prs: []domain.PullRequest{{URL: "pr1", Closed: true, StateChangedAt: closedAt}},
		},
		"no first signal in this launch": {
			edit: func(r *domain.SessionRecord) { r.FirstSignalAt = time.Time{} },
			prs:  []domain.PullRequest{merged},
		},
		"launch began after the merge": {
			edit: func(r *domain.SessionRecord) { r.FirstSignalAt = closedAt.Add(time.Minute) },
			prs:  []domain.PullRequest{merged},
		},
		"launch began at the merge": {
			edit: func(r *domain.SessionRecord) { r.FirstSignalAt = closedAt },
			prs:  []domain.PullRequest{merged},
		},
		"merge time from the provider": {
			prs:  []domain.PullRequest{{URL: "pr1", Merged: true, MergedAtProvider: closedAt}},
			want: true,
		},
		"close time from the provider": {
			prs: []domain.PullRequest{
				{URL: "pr1", Merged: true},
				{URL: "pr2", Closed: true, ClosedAtProvider: closedAt},
			},
			want: true,
		},
		"no closing time known": {
			prs: []domain.PullRequest{{URL: "pr1", Merged: true}},
		},
		// 아는 시각의 최댓값이 C 다. 앞 PR 은 launch 전에 닫혔어도 마지막 PR 이 launch
		// 뒤에 닫혔으면 걸린다.
		"two PRs, the last known close after the launch began": {
			prs: []domain.PullRequest{
				{URL: "pr1", Merged: true, StateChangedAt: before.Add(-time.Hour)},
				{URL: "pr2", Merged: true, MergedAtProvider: closedAt},
			},
			want: true,
		},
		// 시각을 모르는 PR 은 C 를 키우지 않는다. 아는 시각이 launch 앞뿐이면 남긴다.
		"two PRs, the last known close before the launch began": {
			prs: []domain.PullRequest{
				{URL: "pr1", Merged: true, StateChangedAt: before.Add(-time.Hour)},
				{URL: "pr2", Closed: true},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, st, _ := newManager()
			rec := working("mer-1")
			rec.ClientRequestID = "lado:lado-queue-1/1"
			rec.TerminateOnPRMerge = true
			rec.FirstSignalAt = before
			if tc.edit != nil {
				tc.edit(&rec)
			}
			st.sessions[rec.ID] = rec
			st.prs[rec.ID] = tc.prs

			got, err := m.MergeEndOwed(ctx, rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("MergeEndOwed = %v, want %v", got, tc.want)
			}
		})
	}

	t.Run("unknown session", func(t *testing.T) {
		m, _, _ := newManager()
		got, err := m.MergeEndOwed(ctx, "nobody")
		if err != nil || got {
			t.Fatalf("MergeEndOwed = %v, %v, want false, nil", got, err)
		}
	})

	t.Run("PRs cannot be read", func(t *testing.T) {
		m, st, _ := newManager()
		rec := working("mer-1")
		rec.ClientRequestID = "lado:lado-queue-1/1"
		rec.TerminateOnPRMerge = true
		rec.FirstSignalAt = before
		st.sessions[rec.ID] = rec
		st.prs[rec.ID] = []domain.PullRequest{merged}
		st.listPRsErr = errors.New("database is locked")
		if _, err := m.MergeEndOwed(ctx, rec.ID); err == nil {
			t.Fatal("a PR read error was taken for an answer")
		}
	})
}
