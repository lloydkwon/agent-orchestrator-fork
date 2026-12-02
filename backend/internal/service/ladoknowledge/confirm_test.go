package ladoknowledge

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

func (e *env) confirm(session domain.SessionID, slug string, base int) (domain.LadoKnowledgeEntry, error) {
	return e.svc.Confirm(context.Background(), ConfirmInput{SessionID: session, Slug: slug, BaseRevision: base})
}

// commitOnMain commits files on main and moves origin/main to it.
func (e *env) commitOnMain(files map[string]string) string {
	e.t.Helper()
	for path, content := range files {
		writeFile(e.t, e.repo+"/"+path, content)
	}
	gitIn(e.t, e.repo, "add", "-A")
	gitIn(e.t, e.repo, "commit", "-q", "-m", "change")
	gitIn(e.t, e.repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	return gitIn(e.t, e.repo, "rev-parse", "HEAD")
}

func TestConfirm(t *testing.T) {
	e := newEnv(t)
	f := e.svc.folder("app")
	e.mustWrite("app-1", "n", nil, note("지도", "map", "a/b.go", "README.md"))
	tip := e.commitOnMain(map[string]string{"a/b.go": "package a\n\nfunc B() {}\n"})
	if idx := e.index("app"); stateOf(idx, "n") != domain.LadoKnowledgeStale {
		t.Fatalf("index = %+v", idx.Notes)
	}
	// The session's folder has an edit not on the base branch: confirm
	// still records the base branch's blob.
	writeFile(t, e.repo+"/a/b.go", "package a\n\n// 커밋 안 한 고침\n")
	before := e.folderFiles("app")
	_, err := e.confirm("app-1", "n", 2)
	if ae := wantCode(t, err, CodeChanged); ae.Details["currentRevision"] != 1 {
		t.Fatalf("details = %v", ae.Details)
	}
	_, err = e.confirm("app-1", "none", 1)
	wantCode(t, err, CodeChanged)
	e.wantUnchanged("app", before)

	entry, err := e.confirm("app-1", "n", 1)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Revision != 2 || entry.Author != "app-1" || entry.State != domain.LadoKnowledgeFresh {
		t.Fatalf("entry = %+v", entry)
	}
	data, _ := os.ReadFile(f.notePath("n"))
	n, err := domain.ParseLadoKnowledgeNote("n", data)
	if err != nil {
		t.Fatal(err)
	}
	if n.Commit != tip || n.Revision != 2 || n.Body != "지도 본문\n" || n.Title != "지도" ||
		n.Sources[0].Blob != gitIn(t, e.repo, "rev-parse", "origin/main:a/b.go") {
		t.Fatalf("note = %+v", n)
	}
	if idx := e.index("app"); stateOf(idx, "n") != domain.LadoKnowledgeFresh {
		t.Fatalf("index = %+v", idx.Notes)
	}
	if got := e.store.actions(AuditConfirmed); len(got) != 1 || !strings.Contains(string(got[0].Payload), `"commit":"`+tip) {
		t.Fatalf("audit = %+v", got)
	}
}

func TestConfirmRefusals(t *testing.T) {
	e := newEnv(t)
	// new.go is in the session's folder, not on the base branch.
	writeFile(t, e.repo+"/new.go", "package a\n")
	e.mustWrite("app-1", "n", nil, note("새 파일 노트", "map", "a/b.go", "new.go"))
	e.mustWrite("app-1", "bare", nil, note("근거 없음", "convention"))
	f := e.svc.folder("app")
	writeFile(t, f.notePath("loose"), "그냥 글\n")
	e.index("app")
	before := e.folderFiles("app")

	_, err := e.confirm("app-1", "n", 1)
	if ae := wantCode(t, err, CodeInvalidNote); !slices.Equal(ae.Details["missing"].([]string), []string{"new.go"}) {
		t.Fatalf("details = %v", ae.Details)
	}
	_, err = e.confirm("app-1", "bare", 1)
	wantCode(t, err, CodeInvalidNote)
	_, err = e.confirm("app-1", "loose", 1)
	wantCode(t, err, CodeInvalidNote)
	_, err = e.confirm("app-1", "n", 0)
	wantCode(t, err, CodeInvalidNote)

	// git cannot read the base branch.
	e.git.reset(true)
	_, err = e.confirm("app-1", "n", 1)
	wantCode(t, err, CodeUncheckable)
	e.git.reset(false)
	e.wantUnchanged("app", before)

	// A workspace project never compares.
	ws := t.TempDir()
	writeFile(t, ws+"/x.go", "package x\n")
	e.store.projects["ws"] = domain.ProjectRecord{ID: "ws", Path: ws, Kind: domain.ProjectKindWorkspace}
	e.store.lado["ws"] = true
	e.store.sessions["ws-1"] = domain.SessionRecord{ID: "ws-1", ProjectID: "ws", Metadata: domain.SessionMetadata{WorkspacePath: ws}}
	e.mustWrite("ws-1", "w", nil, note("워크스페이스", "map", "x.go"))
	before = e.folderFiles("ws")
	_, err = e.confirm("ws-1", "w", 1)
	wantCode(t, err, CodeUncheckable)
	e.wantUnchanged("ws", before)
}

func TestFreshnessNamesChangedAndMissingSources(t *testing.T) {
	e := newEnv(t)
	blob := gitIn(t, e.repo, "rev-parse", "HEAD:a/b.go")
	got, ok := e.svc.freshness(context.Background(), e.store.projects["app"], map[string][]domain.LadoKnowledgeSource{
		"fresh":     {{Path: "a/b.go", Blob: blob}},
		"stale":     {{Path: "README.md", Blob: "x"}, {Path: "gone.go", Blob: "y"}, {Path: "a/b.go", Blob: blob}},
		"unchecked": {{Path: "a/b.go"}},
		"none":      nil,
	})
	if !ok {
		t.Fatal("not compared")
	}
	if f := got["fresh"]; f.State != domain.LadoKnowledgeFresh || f.Changed != nil || f.Missing != nil {
		t.Fatalf("fresh = %+v", f)
	}
	if f := got["stale"]; f.State != domain.LadoKnowledgeStale || !slices.Equal(f.Changed, []string{"README.md"}) || !slices.Equal(f.Missing, []string{"gone.go"}) {
		t.Fatalf("stale = %+v", f)
	}
	if got["unchecked"].State != domain.LadoKnowledgeUnchecked || got["none"].State != domain.LadoKnowledgeUnchecked {
		t.Fatalf("got = %+v", got)
	}
}
