package sessionmanager

import (
	"context"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// ladoListOmitsPromptsStore lists terminated sessions the way the SQLite store
// does since #116 (LJY 224): without their prompt bodies, marked PromptsOmitted.
// GetSession still returns the stored record.
type ladoListOmitsPromptsStore struct {
	*fakeStore
	gets []domain.SessionID
}

func (s *ladoListOmitsPromptsStore) ListAllSessions(ctx context.Context) ([]domain.SessionRecord, error) {
	recs, err := s.fakeStore.ListAllSessions(ctx)
	if err != nil {
		return nil, err
	}
	for i := range recs {
		if recs[i].IsTerminated {
			recs[i].Metadata.Prompt = ""
			recs[i].Metadata.LatestUserPrompt = ""
			recs[i].Metadata.PromptsOmitted = true
		}
	}
	return recs, nil
}

func (s *ladoListOmitsPromptsStore) GetSession(ctx context.Context, id domain.SessionID) (domain.SessionRecord, bool, error) {
	s.gets = append(s.gets, id)
	return s.fakeStore.GetSession(ctx, id)
}

// RestoreAll launches a saved session with the stored opening prompt, not the
// empty one the session list carries for terminated rows.
func TestLadoRestoreAllLaunchesWithStoredPrompt(t *testing.T) {
	const prompt = "원문 그대로의 작업 지시\n\n둘째 줄 \t"
	fake := newFakeStore()
	fake.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	st := &ladoListOmitsPromptsStore{fakeStore: fake}
	rt := &fakeRuntime{}
	agent := &recordingAgent{}
	m := New(Deps{
		Runtime:   rt,
		Agents:    singleAgent{agent: agent},
		Workspace: &fakeWorkspace{},
		Store:     st,
		Messenger: &fakeMessenger{},
		Lifecycle: &fakeLCM{store: fake},
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})
	fake.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessCodex,
		Metadata: domain.SessionMetadata{
			WorkspacePath: "/ws/mer-1", Branch: "ao/mer-1/root", RuntimeHandleID: "h1",
			Prompt: prompt, LatestUserPrompt: "latest direction",
		},
		Activity: domain.Activity{State: domain.ActivityActive},
	}
	// Killed by the user before shutdown: no saved marker, so never reread.
	fake.sessions["mer-2"] = domain.SessionRecord{
		ID: "mer-2", ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessCodex, IsTerminated: true,
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-2", Branch: "b2", Prompt: "killed"},
	}

	if err := m.SaveAndTeardownAll(ctx); err != nil {
		t.Fatalf("SaveAndTeardownAll: %v", err)
	}
	if !fake.sessions["mer-1"].IsTerminated {
		t.Fatal("the saved session must be terminated before RestoreAll")
	}
	st.gets = nil
	if err := m.RestoreAll(ctx); err != nil {
		t.Fatalf("RestoreAll: %v", err)
	}
	if agent.launchCalls != 1 || agent.lastLaunch.Prompt != prompt {
		t.Fatalf("launch calls %d with prompt %q; want one launch with the stored prompt", agent.launchCalls, agent.lastLaunch.Prompt)
	}
	if got := fake.sessions["mer-1"]; got.IsTerminated || got.Metadata.Prompt != prompt || got.Metadata.LatestUserPrompt != "latest direction" {
		t.Fatalf("restored session = terminated %v, prompt %q, latest %q", got.IsTerminated, got.Metadata.Prompt, got.Metadata.LatestUserPrompt)
	}
	for _, id := range st.gets {
		if id == "mer-2" {
			t.Fatal("RestoreAll reread a terminated session that has no saved marker")
		}
	}
}

// A saved session RestoreAll cannot reread is skipped like any other failed
// restore, and the loop goes on.
func TestLadoRestoreAllSkipsSessionItCannotReread(t *testing.T) {
	fake := newFakeStore()
	fake.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	st := &ladoListOmitsPromptsStore{fakeStore: fake}
	rt := &fakeRuntime{}
	agent := &recordingAgent{}
	m := New(Deps{
		Runtime:   rt,
		Agents:    singleAgent{agent: agent},
		Workspace: &fakeWorkspace{},
		Store:     st,
		Messenger: &fakeMessenger{},
		Lifecycle: &fakeLCM{store: fake},
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})
	fake.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessCodex,
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "ao/mer-1/root", RuntimeHandleID: "h1", Prompt: "task"},
		Activity: domain.Activity{State: domain.ActivityActive},
	}
	if err := m.SaveAndTeardownAll(ctx); err != nil {
		t.Fatalf("SaveAndTeardownAll: %v", err)
	}
	fake.getSessionErr = context.DeadlineExceeded
	if err := m.RestoreAll(ctx); err != nil {
		t.Fatalf("RestoreAll: %v", err)
	}
	if agent.launchCalls != 0 || rt.created != 0 {
		t.Fatalf("launches %d, runtimes %d; want the unreadable session skipped", agent.launchCalls, rt.created)
	}
}
