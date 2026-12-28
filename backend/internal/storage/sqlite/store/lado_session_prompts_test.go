package store_test

import (
	"context"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
)

// ladoPromptSession creates a session in project with both prompt bodies set,
// terminated when ended is true.
func ladoPromptSession(t *testing.T, s *sqlite.Store, project, prompt, latest string, ended bool) domain.SessionRecord {
	t.Helper()
	ctx := context.Background()
	rec := sampleRecord(project)
	rec.Metadata.Prompt = prompt
	rec.Metadata.LatestUserPrompt = latest
	created, err := s.CreateSession(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}
	if ended {
		created.IsTerminated = true
		if err := s.UpdateSession(ctx, created); err != nil {
			t.Fatal(err)
		}
	}
	got, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("get %s = %v, %v", created.ID, ok, err)
	}
	if got.Metadata.Prompt != prompt || got.Metadata.LatestUserPrompt != latest || got.IsTerminated != ended {
		t.Fatalf("seeded %s = %q, %q, ended %v", created.ID, got.Metadata.Prompt, got.Metadata.LatestUserPrompt, got.IsTerminated)
	}
	return got
}

func ladoFindSession(t *testing.T, recs []domain.SessionRecord, id domain.SessionID) domain.SessionRecord {
	t.Helper()
	for _, rec := range recs {
		if rec.ID == id {
			return rec
		}
	}
	t.Fatalf("session %s not listed", id)
	return domain.SessionRecord{}
}

// A body that crosses SQLite overflow pages, with text the bytes must keep.
func ladoLongBody(tag string) string {
	return tag + " 첫 줄\n\n" + strings.Repeat("본문 body ", 4000) + "\n끝 \t"
}

func TestLadoSessionListsOmitTerminatedPrompts(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	seedProject(t, s, "two")
	live := ladoPromptSession(t, s, "mer", ladoLongBody("live prompt"), "live latest", false)
	ended := ladoPromptSession(t, s, "mer", ladoLongBody("ended prompt"), ladoLongBody("ended latest"), true)
	other := ladoPromptSession(t, s, "two", "other prompt", "other latest", true)

	all, err := s.ListAllSessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byProject, err := s.ListSessions(ctx, "mer")
	if err != nil {
		t.Fatal(err)
	}
	for name, recs := range map[string][]domain.SessionRecord{"ListAllSessions": all, "ListSessions": byProject} {
		got := ladoFindSession(t, recs, live.ID)
		if got.Metadata.Prompt != live.Metadata.Prompt || got.Metadata.LatestUserPrompt != live.Metadata.LatestUserPrompt || got.Metadata.PromptsOmitted {
			t.Fatalf("%s live = %d, %q, omitted %v; want the stored bodies", name, len(got.Metadata.Prompt), got.Metadata.LatestUserPrompt, got.Metadata.PromptsOmitted)
		}
		got = ladoFindSession(t, recs, ended.ID)
		if got.Metadata.Prompt != "" || got.Metadata.LatestUserPrompt != "" || !got.Metadata.PromptsOmitted {
			t.Fatalf("%s ended = %d, %d bytes, omitted %v; want empty bodies marked omitted", name, len(got.Metadata.Prompt), len(got.Metadata.LatestUserPrompt), got.Metadata.PromptsOmitted)
		}
		if !got.IsTerminated || got.Metadata.Branch != ended.Metadata.Branch || got.Metadata.WorkspacePath != ended.Metadata.WorkspacePath {
			t.Fatalf("%s ended lost other fields: %+v", name, got)
		}
	}
	if got := ladoFindSession(t, all, other.ID); got.Metadata.Prompt != "" || !got.Metadata.PromptsOmitted {
		t.Fatalf("other project ended = %q, omitted %v", got.Metadata.Prompt, got.Metadata.PromptsOmitted)
	}
	for _, rec := range byProject {
		if rec.ID == other.ID {
			t.Fatal("ListSessions(mer) listed a session of another project")
		}
	}

	got, ok, err := s.GetSession(ctx, ended.ID)
	if err != nil || !ok {
		t.Fatalf("get ended = %v, %v", ok, err)
	}
	if got.Metadata.Prompt != ended.Metadata.Prompt || got.Metadata.LatestUserPrompt != ended.Metadata.LatestUserPrompt || got.Metadata.PromptsOmitted {
		t.Fatal("GetSession must return the stored bodies of a terminated session")
	}
}

// A terminated record read from a list and written back keeps both stored
// bodies byte for byte.
func TestLadoUpdateSessionFromListKeepsStoredPrompts(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	ended := ladoPromptSession(t, s, "mer", ladoLongBody("ended prompt"), ladoLongBody("ended latest"), true)

	for name, list := range map[string]func() ([]domain.SessionRecord, error){
		"ListAllSessions": func() ([]domain.SessionRecord, error) { return s.ListAllSessions(ctx) },
		"ListSessions":    func() ([]domain.SessionRecord, error) { return s.ListSessions(ctx, "mer") },
	} {
		recs, err := list()
		if err != nil {
			t.Fatal(err)
		}
		rec := ladoFindSession(t, recs, ended.ID)
		rec.Metadata.Branch = "feat/" + name
		rec.IsPinned = !rec.IsPinned
		if err := s.UpdateSession(ctx, rec); err != nil {
			t.Fatal(err)
		}
		got, _, err := s.GetSession(ctx, ended.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Metadata.Branch != "feat/"+name {
			t.Fatalf("%s: branch = %q; the write did not land", name, got.Metadata.Branch)
		}
		if got.Metadata.Prompt != ended.Metadata.Prompt || got.Metadata.LatestUserPrompt != ended.Metadata.LatestUserPrompt {
			t.Fatalf("%s: bodies changed to %d, %d bytes; want %d, %d", name,
				len(got.Metadata.Prompt), len(got.Metadata.LatestUserPrompt), len(ended.Metadata.Prompt), len(ended.Metadata.LatestUserPrompt))
		}
	}
}

// A body the caller sets on a list-sourced record is the one written; an
// unset one keeps the stored value.
func TestLadoUpdateSessionFromListWritesNewPrompt(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	ended := ladoPromptSession(t, s, "mer", "old prompt", "old latest", true)

	recs, err := s.ListAllSessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rec := ladoFindSession(t, recs, ended.ID)
	rec.Metadata.LatestUserPrompt = "new latest"
	if err := s.UpdateSession(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, _, err := s.GetSession(ctx, ended.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Metadata.Prompt != "old prompt" || got.Metadata.LatestUserPrompt != "new latest" {
		t.Fatalf("bodies = %q, %q; want the stored prompt and the new latest", got.Metadata.Prompt, got.Metadata.LatestUserPrompt)
	}
}

// A record from GetSession is not marked, so clearing a body still clears it.
func TestLadoUpdateSessionUnmarkedClearsPrompt(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	ended := ladoPromptSession(t, s, "mer", "old prompt", "old latest", true)
	ended.Metadata.LatestUserPrompt = ""
	if err := s.UpdateSession(ctx, ended); err != nil {
		t.Fatal(err)
	}
	got, _, err := s.GetSession(ctx, ended.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Metadata.Prompt != "old prompt" || got.Metadata.LatestUserPrompt != "" {
		t.Fatalf("bodies = %q, %q", got.Metadata.Prompt, got.Metadata.LatestUserPrompt)
	}
}

func TestLadoListLiveSessionsSkipsTerminated(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	seedProject(t, s, "two")
	liveA := ladoPromptSession(t, s, "two", "a", "a latest", false)
	ladoPromptSession(t, s, "mer", "b", "b latest", true)
	liveC := ladoPromptSession(t, s, "mer", "c", "c latest", false)
	ladoPromptSession(t, s, "two", "d", "d latest", true)

	live, err := s.ListLiveSessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(live) != 2 {
		t.Fatalf("live sessions = %d; want 2", len(live))
	}
	for _, rec := range live {
		if rec.IsTerminated {
			t.Fatalf("ListLiveSessions returned terminated %s", rec.ID)
		}
	}
	// ListAllSessions order: project, then num.
	if live[0].ID != liveC.ID || live[1].ID != liveA.ID {
		t.Fatalf("order = %s, %s; want %s, %s", live[0].ID, live[1].ID, liveC.ID, liveA.ID)
	}
	if live[0].Metadata.Prompt != "c" || live[0].Metadata.LatestUserPrompt != "c latest" || live[0].Metadata.PromptsOmitted {
		t.Fatalf("live record = %+v", live[0].Metadata)
	}
}

func TestLadoSessionLatestUserPromptsReadsTerminated(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	live := ladoPromptSession(t, s, "mer", "p", "live latest", false)
	ended := ladoPromptSession(t, s, "mer", "p", ladoLongBody("ended latest"), true)
	empty := ladoPromptSession(t, s, "mer", "p", "", true)

	got, err := s.SessionLatestUserPrompts(ctx, []domain.SessionID{live.ID, ended.ID, empty.ID, "missing-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[ended.ID] != ended.Metadata.LatestUserPrompt {
		t.Fatalf("latest prompts = %d entries (%v); want only the terminated session's body", len(got), ladoKeysOf(got))
	}
	if none, err := s.SessionLatestUserPrompts(ctx, nil); err != nil || len(none) != 0 {
		t.Fatalf("no ids = %v, %v", none, err)
	}
}

func ladoKeysOf(m map[domain.SessionID]string) []domain.SessionID {
	out := make([]domain.SessionID, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	return out
}
