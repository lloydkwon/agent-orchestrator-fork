package controllers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

func TestLatestMessageLineReadsFirstPlainLine(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"\n\n  \n", ""},
		{"## Done\n\nAll **green** now", "Done"},
		{"```go\nfunc x() {}\n```", "func x() {}"},
		{"> - Fixed `ao report`   spacing", "Fixed ao report spacing"},
		{"\x1b[31mred\x1b[0m", "[31mred[0m"},
		{strings.Repeat("a", 400), strings.Repeat("a", latestMessageMaxRunes-1) + "…"},
	} {
		if got := latestMessageLine(tc.in); got != tc.want {
			t.Errorf("latestMessageLine(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

type fakeLatestMessages struct {
	texts map[domain.SessionID]string
	err   error
	asked []domain.SessionID
}

func (f *fakeLatestMessages) SessionLatestMessages(_ context.Context, ids []domain.SessionID) (map[domain.SessionID]string, error) {
	f.asked = append(f.asked, ids...)
	return f.texts, f.err
}

// Only chat sessions are looked up, and a failed read keeps each row's own
// metadata line instead of failing the list.
func TestWithLatestMessagesFillsChatRows(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/api/v1/sessions", nil)
	views := func() []SessionView {
		chat := SessionView{LatestMessage: "from hooks"}
		chat.ID, chat.Mode = "chat-1", domain.SessionModeChat
		tui := SessionView{LatestMessage: "terminal reply"}
		tui.ID, tui.Mode = "tui-1", domain.SessionModeTUI
		return []SessionView{chat, tui}
	}

	reader := &fakeLatestMessages{texts: map[domain.SessionID]string{"chat-1": "# Shipped\nmore", "tui-1": "ignored"}}
	got := (&SessionsController{LatestMessages: reader}).withLatestMessages(r, views())
	if got[0].LatestMessage != "Shipped" || got[1].LatestMessage != "terminal reply" {
		t.Fatalf("lines = %q, %q", got[0].LatestMessage, got[1].LatestMessage)
	}
	if len(reader.asked) != 1 || reader.asked[0] != "chat-1" {
		t.Fatalf("asked = %v, want only the chat session", reader.asked)
	}

	failing := &fakeLatestMessages{err: errors.New("db closed")}
	got = (&SessionsController{LatestMessages: failing}).withLatestMessages(r, views())
	if got[0].LatestMessage != "from hooks" {
		t.Fatalf("failed read line = %q, want the metadata line", got[0].LatestMessage)
	}
}

type fakeLatestUserPrompts struct {
	fakeLatestMessages
	prompts map[domain.SessionID]string
	err     error
	asked   []domain.SessionID
}

func (f *fakeLatestUserPrompts) SessionLatestUserPrompts(_ context.Context, ids []domain.SessionID) (map[domain.SessionID]string, error) {
	f.asked = append(f.asked, ids...)
	return f.prompts, f.err
}

// Only rows still without a line whose prompts the list left out are looked
// up: a row with a transcript line or an assistant update is not.
func TestWithOmittedPromptsFillsOnlyEmptyOmittedRows(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/api/v1/sessions", nil)
	row := func(id domain.SessionID, mode domain.SessionMode, line string, omitted bool, assistant string) SessionView {
		v := SessionView{LatestMessage: line}
		v.ID, v.Mode, v.IsTerminated = id, mode, omitted
		v.Metadata.PromptsOmitted = omitted
		v.Metadata.LatestAssistantUpdate = assistant
		return v
	}
	reader := &fakeLatestUserPrompts{
		fakeLatestMessages: fakeLatestMessages{texts: map[domain.SessionID]string{"chat-line": "transcript reply"}},
		prompts:            map[domain.SessionID]string{"tui-empty": "## Fix the **login**\nmore", "chat-empty": "chat prompt"},
	}
	c := &SessionsController{LatestMessages: reader}
	views := []SessionView{
		row("tui-empty", domain.SessionModeTUI, "", true, ""),
		row("tui-reply", domain.SessionModeTUI, "agent reply", true, "agent reply"),
		row("chat-line", domain.SessionModeChat, "", true, ""),
		row("chat-empty", domain.SessionModeChat, "", true, ""),
		row("live-empty", domain.SessionModeTUI, "", false, ""),
	}
	got := c.withOmittedPrompts(r, c.withLatestMessages(r, views))
	want := map[domain.SessionID]string{"tui-empty": "Fix the login", "tui-reply": "agent reply", "chat-line": "transcript reply", "chat-empty": "chat prompt", "live-empty": ""}
	for _, v := range got {
		if v.LatestMessage != want[v.ID] {
			t.Errorf("%s latestMessage = %q, want %q", v.ID, v.LatestMessage, want[v.ID])
		}
	}
	if len(reader.asked) != 2 || reader.asked[0] != "tui-empty" || reader.asked[1] != "chat-empty" {
		t.Fatalf("prompt lookups = %v, want only tui-empty and chat-empty", reader.asked)
	}

	reader.err = errors.New("db closed")
	got = c.withOmittedPrompts(r, []SessionView{row("tui-empty", domain.SessionModeTUI, "", true, "")})
	if got[0].LatestMessage != "" {
		t.Fatalf("failed read line = %q, want the row unchanged", got[0].LatestMessage)
	}
	if got := (&SessionsController{LatestMessages: &fakeLatestMessages{}}).withOmittedPrompts(r, []SessionView{row("tui-empty", domain.SessionModeTUI, "", true, "")}); got[0].LatestMessage != "" {
		t.Fatal("a reader without the prompt lookup must leave the row alone")
	}
}

// A terminated session listed from the real store shows the latestMessage its
// single read shows, though the list carries no prompt body.
func TestListedTerminatedSessionLatestMessageMatchesSingleRead(t *testing.T) {
	ctx := context.Background()
	st := sqlitetest.MustOpen(t)
	if err := st.UpsertProject(ctx, domain.ProjectRecord{ID: "mer", Path: "/tmp/mer", RegisteredAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	seed := func(prompt, assistant string) domain.SessionID {
		now := time.Now().UTC().Truncate(time.Second)
		rec, err := st.CreateSession(ctx, domain.SessionRecord{
			ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeTUI,
			Activity: domain.Activity{State: domain.ActivityIdle, LastActivityAt: now}, CreatedAt: now, UpdatedAt: now,
			Metadata: domain.SessionMetadata{Prompt: "opening task", LatestUserPrompt: prompt, LatestAssistantUpdate: assistant},
		})
		if err != nil {
			t.Fatal(err)
		}
		rec.IsTerminated = true
		if err := st.UpdateSession(ctx, rec); err != nil {
			t.Fatal(err)
		}
		return rec.ID
	}
	promptOnly := seed("\n\n> - Ship the **#224** fix\nand more\n"+strings.Repeat("긴 본문 ", 3000), "")
	withReply := seed("asked something", "## Done, all green")

	c := &SessionsController{LatestMessages: st}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/sessions", nil)
	recs, err := st.ListSessions(ctx, "mer")
	if err != nil {
		t.Fatal(err)
	}
	listed := make([]domain.Session, 0, len(recs))
	for _, rec := range recs {
		listed = append(listed, domain.Session{SessionRecord: rec})
	}
	views := c.withOmittedPrompts(r, c.withLatestMessages(r, sessionViews(r, "", listed)))
	for _, id := range []domain.SessionID{promptOnly, withReply} {
		rec, _, err := st.GetSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		single := c.withLatestMessages(r, []SessionView{sessionView(r, "", domain.Session{SessionRecord: rec})})[0]
		var list SessionView
		for _, v := range views {
			if v.ID == id {
				list = v
			}
		}
		if list.LatestMessage == "" || list.LatestMessage != single.LatestMessage {
			t.Fatalf("%s list latestMessage = %q, single = %q", id, list.LatestMessage, single.LatestMessage)
		}
	}
}
