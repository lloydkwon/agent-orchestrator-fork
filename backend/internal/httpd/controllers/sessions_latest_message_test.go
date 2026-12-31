package controllers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	sessionsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/session"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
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
// up: a row with a transcript line or an assistant update is not, and neither
// is a chat that answers with nothing to show.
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
		fakeLatestMessages: fakeLatestMessages{texts: map[domain.SessionID]string{"chat-line": "transcript reply", "chat-unshown": ""}},
		prompts:            map[domain.SessionID]string{"tui-empty": "## Fix the **login**\nmore", "chat-empty": "chat prompt", "chat-unshown": "hidden wake prompt"},
	}
	c := &SessionsController{LatestMessages: reader}
	views := []SessionView{
		row("tui-empty", domain.SessionModeTUI, "", true, ""),
		row("tui-reply", domain.SessionModeTUI, "agent reply", true, "agent reply"),
		row("chat-line", domain.SessionModeChat, "", true, ""),
		row("chat-empty", domain.SessionModeChat, "", true, ""),
		row("chat-unshown", domain.SessionModeChat, "", true, ""),
		row("live-empty", domain.SessionModeTUI, "", false, ""),
	}
	got := c.withOmittedPrompts(r, c.withLatestMessages(r, views))
	want := map[domain.SessionID]string{"tui-empty": "Fix the login", "tui-reply": "agent reply", "chat-line": "transcript reply", "chat-empty": "chat prompt", "chat-unshown": "", "live-empty": ""}
	for _, v := range got {
		if v.LatestMessage != want[v.ID] {
			t.Errorf("%s latestMessage = %q, want %q", v.ID, v.LatestMessage, want[v.ID])
		}
	}
	if len(reader.asked) != 2 || reader.asked[0] != "tui-empty" || reader.asked[1] != "chat-empty" {
		t.Fatalf("prompt lookups = %v, want only tui-empty and chat-empty", reader.asked)
	}
	// withLatestMessages asks about every chat; the second ask names only the chats still without a line.
	chatAsks := reader.fakeLatestMessages.asked
	if len(chatAsks) != 5 || chatAsks[3] != "chat-empty" || chatAsks[4] != "chat-unshown" {
		t.Fatalf("chat lookups = %v, want the three chats and then chat-empty and chat-unshown", chatAsks)
	}
	c.withOmittedPrompts(r, []SessionView{row("tui-empty", domain.SessionModeTUI, "", true, "")})
	if len(reader.fakeLatestMessages.asked) != 5 {
		t.Fatalf("chat lookups = %v, want none for a list with no chat to fill", reader.fakeLatestMessages.asked)
	}

	reader.fakeLatestMessages.err = errors.New("db closed")
	if got := c.withOmittedPrompts(r, []SessionView{row("chat-empty", domain.SessionModeChat, "", true, "")}); got[0].LatestMessage != "" {
		t.Fatalf("failed chat read line = %q, want the row unchanged", got[0].LatestMessage)
	}
	reader.fakeLatestMessages.err = nil

	reader.err = errors.New("db closed")
	got = c.withOmittedPrompts(r, []SessionView{row("tui-empty", domain.SessionModeTUI, "", true, "")})
	if got[0].LatestMessage != "" {
		t.Fatalf("failed read line = %q, want the row unchanged", got[0].LatestMessage)
	}
	if got := (&SessionsController{LatestMessages: &fakeLatestMessages{}}).withOmittedPrompts(r, []SessionView{row("tui-empty", domain.SessionModeTUI, "", true, "")}); got[0].LatestMessage != "" {
		t.Fatal("a reader without the prompt lookup must leave the row alone")
	}
}

// sessionRoutes serves the session routes from the real session service over st.
func sessionRoutes(t *testing.T, st *sqlite.Store) http.Handler {
	t.Helper()
	svc := sessionsvc.New(sessionmanager.New(sessionmanager.Deps{Store: st, DataDir: t.TempDir()}), st)
	routes := chi.NewRouter()
	(&SessionsController{Svc: svc, LatestMessages: st}).Register(routes)
	return routes
}

// latestMessagesAt returns the latestMessage of every session GET path answers with.
func latestMessagesAt(t *testing.T, routes http.Handler, path string) map[domain.SessionID]string {
	t.Helper()
	w := httptest.NewRecorder()
	routes.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", path, w.Code, w.Body.String())
	}
	type row struct {
		ID            domain.SessionID `json:"id"`
		LatestMessage string           `json:"latestMessage"`
	}
	var body struct {
		Session  *row  `json:"session"`
		Sessions []row `json:"sessions"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	if body.Session != nil {
		body.Sessions = append(body.Sessions, *body.Session)
	}
	lines := make(map[domain.SessionID]string, len(body.Sessions))
	for _, session := range body.Sessions {
		lines[session.ID] = session.LatestMessage
	}
	return lines
}

// terminatedSession stores a session of project mer with its bodies and ends it.
func terminatedSession(t *testing.T, st *sqlite.Store, rec domain.SessionRecord) domain.SessionID {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	rec.ProjectID, rec.Harness = "mer", domain.HarnessClaudeCode
	rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: now}
	rec.CreatedAt, rec.UpdatedAt = now, now
	created, err := st.CreateSession(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}
	if created.Mode == domain.SessionModeChat {
		if _, err := st.CreateConversation(ctx, "conversation-"+string(created.ID), domain.ConversationScopeProject, "mer", created.ID, now); err != nil {
			t.Fatal(err)
		}
	}
	created.IsTerminated = true
	if err := st.UpdateSession(ctx, created); err != nil {
		t.Fatal(err)
	}
	return created.ID
}

// A terminated session listed by GET /sessions or GET /orchestrators shows the
// latestMessage its single read shows, though the lists carry no prompt body.
func TestListedTerminatedSessionLatestMessageMatchesSingleRead(t *testing.T) {
	st := sqlitetest.MustOpen(t)
	if err := st.UpsertProject(context.Background(), domain.ProjectRecord{ID: "mer", Path: "/tmp/mer", RegisteredAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	seed := func(kind domain.SessionKind, prompt, assistant string) domain.SessionID {
		return terminatedSession(t, st, domain.SessionRecord{
			Kind: kind, Mode: domain.SessionModeTUI,
			Metadata: domain.SessionMetadata{Prompt: "opening task", LatestUserPrompt: prompt, LatestAssistantUpdate: assistant},
		})
	}
	promptOnly := seed(domain.KindWorker, "\n\n> - Ship the **#116** fix\nand more\n"+strings.Repeat("긴 본문 ", 3000), "")
	withReply := seed(domain.KindWorker, "asked something", "## Done, all green")
	orchestrator := seed(domain.KindOrchestrator, "> Plan the **release**\nthen report", "")

	routes := sessionRoutes(t, st)
	for path, ids := range map[string][]domain.SessionID{
		"/sessions":             {promptOnly, withReply, orchestrator},
		"/sessions?project=mer": {promptOnly, withReply, orchestrator},
		"/orchestrators":        {orchestrator},
	} {
		listed := latestMessagesAt(t, routes, path)
		for _, id := range ids {
			single := latestMessagesAt(t, routes, "/sessions/"+string(id))[id]
			if line, ok := listed[id]; !ok || line == "" || line != single {
				t.Fatalf("GET %s: %s latestMessage = %q (listed %v), single read = %q", path, id, line, ok, single)
			}
		}
	}
}

// A terminated chat orchestrator whose project chat shows nothing yet keeps an
// empty latestMessage in both lists, as in its single read: the stored prompt
// the lists leave out is not shown in its place.
func TestListedTerminatedChatOrchestratorWithNothingShownStaysEmpty(t *testing.T) {
	ctx := context.Background()
	st := sqlitetest.MustOpen(t)
	if err := st.UpsertProject(ctx, domain.ProjectRecord{ID: "mer", Path: "/tmp/mer", RegisteredAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	orchestrator := terminatedSession(t, st, domain.SessionRecord{
		Kind: domain.KindOrchestrator, Mode: domain.SessionModeChat,
		Metadata: domain.SessionMetadata{Prompt: "opening task", LatestUserPrompt: "Why you woke: a worker reported"},
	})
	shown, err := st.SessionLatestMessages(ctx, []domain.SessionID{orchestrator})
	if text, answered := shown[orchestrator]; err != nil || !answered || text != "" {
		t.Fatalf("chat answer = %q (answered %v), %v; want an empty text", text, answered, err)
	}
	stored, err := st.SessionLatestUserPrompts(ctx, []domain.SessionID{orchestrator})
	if err != nil || stored[orchestrator] == "" {
		t.Fatalf("stored latest prompt = %q, %v; want the body the lists leave out", stored[orchestrator], err)
	}

	routes := sessionRoutes(t, st)
	for _, path := range []string{"/sessions", "/orchestrators", "/sessions/" + string(orchestrator)} {
		lines := latestMessagesAt(t, routes, path)
		if line, ok := lines[orchestrator]; !ok || line != "" {
			t.Fatalf("GET %s latestMessage = %q (listed %v); want it listed and empty", path, line, ok)
		}
	}
}
