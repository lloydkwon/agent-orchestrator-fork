package lifecycle

import (
	"context"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// Upstream archives a merged worker unless its session is pinned, was used
// after the merge, still runs something, or Archive on merge is off. A LADO
// session held that way would keep its concurrency slot, so none of these
// holds one, while each still holds a worker of the user's own (#108).
func TestLadoSessionsEndOnMergeWhateverHoldsAPlainOne(t *testing.T) {
	const ladoRun = "lado:lado-queue-1/1"
	mergedAt := time.Now().Add(-time.Hour)
	type holder struct {
		edit       func(*domain.SessionRecord)
		settingOff bool
		runs       bool
		holdsPlain bool
	}
	holders := map[string]holder{
		"nothing":              {},
		"Archive on merge off": {settingOff: true, holdsPlain: true},
		"pinned":               {edit: func(r *domain.SessionRecord) { r.IsPinned = true }, holdsPlain: true},
		"background command":   {runs: true, holdsPlain: true},
		"used after the merge": {edit: func(r *domain.SessionRecord) { r.Metadata.LatestUserPromptAt = mergedAt.Add(time.Minute) }, holdsPlain: true},
	}
	seed := func(st *fakeStore, request string, h holder, state domain.ActivityState) domain.SessionID {
		id := workingOnMerge(st, domain.SessionModeTUI, domain.PullRequest{URL: "pr1", Merged: true, StateChangedAt: mergedAt})
		rec := st.sessions[id]
		rec.Kind, rec.ClientRequestID, rec.FirstSignalAt = domain.KindWorker, request, mergedAt.Add(-time.Hour)
		rec.Activity.State = state
		if h.edit != nil {
			h.edit(&rec)
		}
		st.sessions[id] = rec
		return id
	}
	paths := map[string]func(*testing.T, *fakeStore, string, holder) (*signalingTerminator, domain.SessionID, *Manager){
		"at rest when it merges": func(t *testing.T, st *fakeStore, request string, h holder) (*signalingTerminator, domain.SessionID, *Manager) {
			id := seed(st, request, h, domain.ActivityIdle)
			m, terminator := restart(st, nil)
			applyHolder(m, terminator, h.settingOff, h.runs)
			observeMerge(t, m, id)
			return terminator, id, m
		},
		"working when it merges": func(t *testing.T, st *fakeStore, request string, h holder) (*signalingTerminator, domain.SessionID, *Manager) {
			id := seed(st, request, h, domain.ActivityActive)
			m, terminator := restart(st, nil)
			applyHolder(m, terminator, h.settingOff, h.runs)
			observeMerge(t, m, id)
			terminator.wantNotEnded(t)
			signalFrom(t, m, id, domain.SessionModeTUI, domain.ActivityIdle, "stop")
			return terminator, id, m
		},
		// Upstream v0.16.3 archives a merged worker the moment its finished
		// turn asks for input, before any merge is reported (#114).
		"a finished turn asks for input": func(t *testing.T, st *fakeStore, request string, h holder) (*signalingTerminator, domain.SessionID, *Manager) {
			id := seed(st, request, h, domain.ActivityIdle)
			rec := st.sessions[id]
			rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
			rec.Metadata.LatestAssistantUpdateAt = rec.Activity.LastActivityAt
			st.sessions[id] = rec
			m, terminator := restart(st, nil)
			applyHolder(m, terminator, h.settingOff, h.runs)
			signalFrom(t, m, id, domain.SessionModeTUI, domain.ActivityWaitingInput, "notification")
			if request != "" {
				terminator.wantNotEnded(t)
				observeMerge(t, m, id)
			}
			return terminator, id, m
		},
		"after a daemon restart": func(t *testing.T, st *fakeStore, request string, h holder) (*signalingTerminator, domain.SessionID, *Manager) {
			id := seed(st, request, h, domain.ActivityIdle)
			m, terminator := restart(st, nil)
			applyHolder(m, terminator, h.settingOff, h.runs)
			endAfterRestart(t, m)
			rec, _, _ := st.GetSession(ctx, id)
			m.ArchiveMergedWorkers(ctx, []domain.SessionRecord{rec})
			return terminator, id, m
		},
	}
	for path, run := range paths {
		for name, h := range holders {
			t.Run(path+"/"+name+"/LADO", func(t *testing.T) {
				terminator, id, _ := run(t, newFakeStore(), ladoRun, h)
				terminator.wantEnded(t, id)
				terminator.wantNotEnded(t)
			})
			t.Run(path+"/"+name+"/plain", func(t *testing.T) {
				terminator, id, m := run(t, newFakeStore(), "", h)
				defer func() { terminator.holds.Store(false); m.deferredWG.Wait() }()
				if h.holdsPlain {
					terminator.wantNotEnded(t)
					return
				}
				terminator.wantEnded(t, id)
			})
		}
	}
}

func applyHolder(m *Manager, terminator *signalingTerminator, settingOff, runs bool) {
	terminator.holds.Store(runs)
	m.SetArchiveOnMergeEnabled(func(context.Context) bool { return !settingOff })
}

// A LADO session whose value stayed off (a run over several repositories, a
// part, a plan worker, a gardener) outlives its merged PR.
func TestLadoSessionSetToStayOutlivesItsMerge(t *testing.T) {
	for name, terminate := range map[string]bool{"stays": false, "ends when turned on": true} {
		t.Run(name, func(t *testing.T) {
			st := newFakeStore()
			id := workingOnMerge(st, domain.SessionModeTUI)
			rec := st.sessions[id]
			rec.TerminateOnPRMerge, rec.Activity.State = terminate, domain.ActivityIdle
			st.sessions[id] = rec
			m, terminator := restart(st, nil)
			observeMerge(t, m, id)
			if terminate {
				terminator.wantEnded(t, id)
				return
			}
			endAfterRestart(t, m)
			m.ArchiveMergedWorkers(ctx, []domain.SessionRecord{rec})
			terminator.wantNotEnded(t)
		})
	}
}
