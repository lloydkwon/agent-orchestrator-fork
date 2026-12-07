package ladoknowledge

import (
	"context"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

func refs(pairs ...any) []domain.LadoKnowledgeRevisionRef {
	var out []domain.LadoKnowledgeRevisionRef
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, domain.LadoKnowledgeRevisionRef{Slug: pairs[i].(string), Revision: pairs[i+1].(int)})
	}
	return out
}

func (e *env) merge(session domain.SessionID, into string, base *int, from []domain.LadoKnowledgeRevisionRef, content []byte) (MergeResult, error) {
	return e.svc.Merge(context.Background(), MergeInput{SessionID: session, Into: into, BaseRevision: base, From: from, Content: content})
}

func TestMerge(t *testing.T) {
	e := newEnv(t)
	f := e.svc.folder("app")
	e.mustWrite("app-1", "a", nil, note("a 파트 지도", "map"))
	e.mustWrite("app-1", "b", nil, note("b 파트 지도", "map"))
	e.mustWrite("app-1", "b", intp(1), note("b 파트 지도 2", "map"))
	e.mustWrite("app-1", "c", nil, note("c 파트 지도", "map"))
	before := e.folderFiles("app")

	// One stale from: nothing is written, nothing moves.
	_, err := e.merge("app-1", "area", nil, refs("a", 1, "b", 1), note("영역 지도", "map", "a/b.go"))
	if ae := wantCode(t, err, CodeChanged); ae.Details["slug"] != "b" || ae.Details["currentRevision"] != 2 {
		t.Fatalf("details = %v", ae.Details)
	}
	_, err = e.merge("app-1", "c", intp(2), refs("a", 1), note("영역 지도", "map"))
	if ae := wantCode(t, err, CodeChanged); ae.Details["slug"] != "c" || ae.Details["currentRevision"] != 1 {
		t.Fatalf("details = %v", ae.Details)
	}
	_, err = e.merge("app-1", "c", nil, refs("a", 1), note("영역 지도", "map"))
	wantCode(t, err, CodeExists)
	for _, bad := range [][]domain.LadoKnowledgeRevisionRef{nil, refs("area", 1), refs("a", 1, "a", 1), refs("a", 0)} {
		_, err = e.merge("app-1", "area", nil, bad, note("영역 지도", "map"))
		wantCode(t, err, CodeInvalidNote)
	}
	_, err = e.merge("app-1", "area", nil, refs("a", 1), note("영역 지도", "map", "no/such.go"))
	wantCode(t, err, CodeInvalidNote)
	e.wantUnchanged("app", before)

	res, err := e.merge("app-1", "area", nil, refs("a", 1, "b", 2), note("영역 지도", "map", "a/b.go"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Note.Slug != "area" || res.Note.Revision != 1 || res.Note.State != domain.LadoKnowledgeFresh || len(res.Archived) != 2 ||
		res.Archived[0].Slug != "a" || res.Archived[1].Revision != 2 || res.Archived[1].SupersededBy != "area" || res.Archived[1].Title != "b 파트 지도 2" {
		t.Fatalf("result = %+v", res)
	}
	for _, a := range res.Archived {
		if _, err := os.Stat(f.notePath(a.Slug)); !os.IsNotExist(err) {
			t.Fatalf("notes/%s.md is still there", a.Slug)
		}
		if _, err := os.Stat(f.archivePath(a.Slug, a.Revision)); err != nil {
			t.Fatal(err)
		}
	}
	idx := e.index("app")
	if len(idx.Notes) != 2 || stateOf(idx, "area") != domain.LadoKnowledgeFresh || stateOf(idx, "c") != domain.LadoKnowledgeUnchecked {
		t.Fatalf("index = %+v", idx.Notes)
	}
	if log := e.readLog("app"); len(log.Notes) != 2 || log.Notes[0].Reason == "" {
		t.Fatalf("archive.json = %+v", log)
	}
	got := e.store.actions(AuditMerged)
	if len(got) != 1 || !strings.Contains(string(got[0].Payload), `"from":["a@1","b@2"]`) || !strings.Contains(string(got[0].Payload), `"into":"area"`) {
		t.Fatalf("audit = %+v", got)
	}

	// Into an existing note.
	res, err = e.merge("app-1", "area", intp(1), refs("c", 1), note("영역 지도 2", "map"))
	if err != nil || res.Note.Revision != 2 || len(res.Archived) != 1 {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if idx := e.index("app"); len(idx.Notes) != 1 || idx.Notes[0].Title != "영역 지도 2" {
		t.Fatalf("index = %+v", idx.Notes)
	}
}

// When the archive cannot be saved, the moved notes and the merged note are
// put back.
func TestMergeUndoesOnFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no POSIX modes")
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only folder")
	}
	e := newEnv(t)
	f := e.svc.folder("app")
	e.mustWrite("app-1", "area", nil, note("영역", "map"))
	e.mustWrite("app-1", "a", nil, note("a", "map"))
	e.mustWrite("app-1", "b", nil, note("b", "map"))
	// A fresh note into a new slug, to check it is removed again.
	before := e.folderFiles("app")
	if err := os.Chmod(f.metaDir(), 0o500); err != nil {
		t.Fatal(err)
	}
	_, err := e.merge("app-1", "area", intp(1), refs("a", 1, "b", 1), note("합친 영역", "map"))
	wantCode(t, err, CodeFailed)
	_, err = e.merge("app-1", "fresh", nil, refs("a", 1), note("새 영역", "map"))
	wantCode(t, err, CodeFailed)
	if err := os.Chmod(f.metaDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	e.wantUnchanged("app", before)
	if idx := e.index("app"); len(idx.Notes) != 3 {
		t.Fatalf("index = %+v", idx.Notes)
	}
	if got := e.store.actions(AuditMerged); len(got) != 0 {
		t.Fatalf("audit = %+v", got)
	}
}

func TestNotesCreatedByRun(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	session := func(id domain.SessionID, req string) {
		e.store.sessions[id] = domain.SessionRecord{ID: id, ProjectID: "app", ClientRequestID: req, Metadata: domain.SessionMetadata{WorkspacePath: e.repo}}
	}
	session("part-1", domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: "e1", Role: domain.LadoRolePart, Part: "store", Attempt: 1}))
	session("part-2", domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: "e1", Role: domain.LadoRolePart, Part: "store", Attempt: 2}))
	session("integ", domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: "e1", Role: domain.LadoRoleIntegration, Attempt: 1}))
	session("single", domain.LadoClientRequestID("e1", 1))
	session("other", domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: "e2", Role: domain.LadoRolePart, Part: "store", Attempt: 1}))
	session("garden", domain.LadoGardenerClientRequestID("app", "run1", 1))
	session("planner", domain.LadoPlanWorkerClientRequestID("req-1", domain.LadoPlanRoleDesigner, 1))

	e.mustWrite("app-1", "old", nil, note("기존 영역 노트", "map"))
	e.mustWrite("part-1", "old", intp(1), note("파트가 고친 영역 노트", "map"))
	e.mustWrite("part-1", "store-map", nil, note("store 파트 지도", "map"))
	e.mustWrite("part-2", "store-map-2", nil, note("둘째 시도", "map"))
	e.mustWrite("single", "single-note", nil, note("단일 실행", "map"))
	e.mustWrite("other", "e2-note", nil, note("다른 실행", "map"))
	// A gardener writes within its active run (garden.go).
	if err := saveGarden(e.svc.folder("app"), &gardenFile{Active: &GardenRun{ID: "run1", State: GardenStateRunning, MaxChanges: 50, Attempts: 1}}); err != nil {
		t.Fatal(err)
	}
	e.mustWrite("garden", "garden-note", nil, note("정원사", "map"))
	e.mustWrite("planner", "plan-note", nil, note("계획", "map"))
	if _, err := e.merge("integ", "integ-area", nil, refs("store-map-2", 1), note("통합 영역", "map")); err != nil {
		t.Fatal(err)
	}
	// The integration worker updates a part's note: it stays the part's.
	e.mustWrite("integ", "store-map", intp(1), note("통합이 고친 지도", "map"))
	// An edit outside LADO keeps who created the note.
	f := e.svc.folder("app")
	writeFile(t, f.notePath("single-note"), "---\ntitle: 손으로 고침\nkind: map\n---\n")
	// A session AO no longer knows.
	e.mustWrite("part-1", "gone-session", nil, note("t", "map"))
	delete(e.store.sessions, "part-1")

	got, err := e.svc.NotesCreatedByRun(ctx, "app", "e1")
	if err != nil {
		t.Fatal(err)
	}
	var slugs []string
	for _, n := range got {
		slugs = append(slugs, n.Slug)
	}
	if strings.Join(slugs, ",") != "integ-area,single-note" {
		t.Fatalf("notes = %v", slugs)
	}
	// With part-1 known again, its notes are listed, the updated one is not.
	session("part-1", domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: "e1", Role: domain.LadoRolePart, Part: "store", Attempt: 1}))
	got, _ = e.svc.NotesCreatedByRun(ctx, "app", "e1")
	slugs = nil
	for _, n := range got {
		slugs = append(slugs, n.Slug)
	}
	if strings.Join(slugs, ",") != "gone-session,integ-area,single-note,store-map" {
		t.Fatalf("notes = %v", slugs)
	}
	if got[3].Revision != 2 || got[3].Title != "통합이 고친 지도" {
		t.Fatalf("store-map = %+v", got[3])
	}
	if got, err := e.svc.NotesCreatedByRun(ctx, "app", "e3"); err != nil || len(got) != 0 {
		t.Fatalf("e3 = %+v, %v", got, err)
	}
	if got, err := e.svc.NotesCreatedByRun(ctx, "app", ""); err != nil || len(got) != 0 {
		t.Fatalf("empty entry = %+v, %v", got, err)
	}
	_, err = e.svc.NotesCreatedByRun(ctx, "nope", "e1")
	wantCode(t, err, CodeProjectNotFound)

	var records map[string]noteRecord
	if _, err := readJSON(f.recordsPath(), &records); err != nil {
		t.Fatal(err)
	}
	if records["old"].CreatedBy != "app-1" || records["store-map"].CreatedBy != "part-1" || records["integ-area"].CreatedBy != "integ" ||
		records["single-note"].CreatedBy != "single" || records["single-note"].Author != domain.LadoKnowledgeAuthorExternal {
		t.Fatalf("records = %+v", records)
	}
}
