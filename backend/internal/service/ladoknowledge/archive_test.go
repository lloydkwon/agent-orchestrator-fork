package ladoknowledge

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// folderFiles reads every file of the project's knowledge folder, so a
// refused change can be checked to leave it as it was.
func (e *env) folderFiles(projectID domain.ProjectID) map[string]string {
	e.t.Helper()
	out := map[string]string{}
	root := e.svc.Dir(projectID)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		out[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *env) wantUnchanged(projectID domain.ProjectID, before map[string]string) {
	e.t.Helper()
	after := e.folderFiles(projectID)
	if !maps.Equal(before, after) {
		var diff []string
		for k := range maps.Keys(before) {
			if before[k] != after[k] {
				diff = append(diff, k)
			}
		}
		for k := range maps.Keys(after) {
			if _, ok := before[k]; !ok {
				diff = append(diff, k)
			}
		}
		slices.Sort(diff)
		e.t.Fatalf("the folder changed: %v", diff)
	}
}

func (e *env) archive(session domain.SessionID, slug string, base int, reason, supersededBy string) (domain.LadoKnowledgeArchived, error) {
	return e.svc.Archive(context.Background(), ArchiveInput{SessionID: session, Slug: slug, BaseRevision: base, Reason: reason, SupersededBy: supersededBy})
}

func (e *env) restore(session domain.SessionID, slug string, base int) (domain.LadoKnowledgeEntry, error) {
	return e.svc.Restore(context.Background(), RestoreInput{SessionID: session, Slug: slug, BaseRevision: base})
}

func (e *env) readLog(projectID domain.ProjectID) archiveLog {
	e.t.Helper()
	var log archiveLog
	if _, err := readJSONLimit(e.svc.folder(projectID).archiveLogPath(), &log, archiveMaxReadBytes); err != nil {
		e.t.Fatal(err)
	}
	return log
}

// fillNotes puts n notes n0000… in the app's folder as LADO wrote them.
func (e *env) fillNotes(n int) {
	e.t.Helper()
	e.mustWrite("app-1", "first", nil, note("t", "map"))
	f := e.svc.folder("app")
	records := map[string]noteRecord{}
	for i := range n {
		slug := fmt.Sprintf("n%04d", i)
		data := domain.RenderLadoKnowledgeNote(domain.LadoKnowledgeNote{Slug: slug, Title: "t", Kind: domain.LadoKnowledgeMap, Revision: 1})
		writeFile(e.t, f.notePath(slug), string(data))
		records[slug] = noteRecord{Revision: 1, SHA256: sha256Hex(data)}
	}
	if err := os.Remove(f.notePath("first")); err != nil {
		e.t.Fatal(err)
	}
	if err := writeJSON(f.recordsPath(), records); err != nil {
		e.t.Fatal(err)
	}
}

func TestArchiveAndRestore(t *testing.T) {
	e := newEnv(t)
	e.mustWrite("app-1", "x", nil, note("옛 지도", "map", "a/b.go"))
	e.mustWrite("app-1", "x", intp(1), note("옛 지도 2", "map", "a/b.go"))
	e.mustWrite("app-1", "y", nil, note("새 지도", "map"))
	f := e.svc.folder("app")
	before := e.folderFiles("app")

	_, err := e.archive("app-1", "x", 1, "낡았다", "")
	if ae := wantCode(t, err, CodeChanged); ae.Details["currentRevision"] != 2 || ae.Details["slug"] != "x" {
		t.Fatalf("details = %v", ae.Details)
	}
	_, err = e.archive("app-1", "x", 2, "낡았다", "nope")
	wantCode(t, err, CodeInvalidNote)
	_, err = e.archive("app-1", "x", 2, "낡았다", "x")
	wantCode(t, err, CodeInvalidNote)
	_, err = e.archive("app-1", "x", 2, "", "")
	wantCode(t, err, CodeInvalidNote)
	_, err = e.archive("app-1", "x", 2, "한 줄\n\n두 문단", "")
	wantCode(t, err, CodeInvalidNote)
	_, err = e.archive("app-1", "x", 2, "token ghp_"+strings.Repeat("x1", 20), "")
	wantCode(t, err, CodeInvalidNote)
	e.wantUnchanged("app", before)

	e.now = t0.Add(time.Hour)
	archived, err := e.archive("app-1", "x", 2, "  y 가 대신한다  ", "y")
	if err != nil {
		t.Fatal(err)
	}
	want := domain.LadoKnowledgeArchived{Slug: "x", Title: "옛 지도 2", Kind: domain.LadoKnowledgeMap, Revision: 2,
		ArchivedAt: e.now, ArchivedBy: "app-1", Reason: "y 가 대신한다", SupersededBy: "y"}
	if archived != want {
		t.Fatalf("archived = %+v", archived)
	}
	if _, err := os.Stat(f.notePath("x")); !os.IsNotExist(err) {
		t.Fatalf("notes/x.md is still there: %v", err)
	}
	if data, err := os.ReadFile(f.archivePath("x", 2)); err != nil || !strings.Contains(string(data), "title: 옛 지도 2") {
		t.Fatalf("archive/x.r2.md = %q, %v", data, err)
	}
	if log := e.readLog("app"); len(log.Notes) != 1 || log.Notes[0] != want {
		t.Fatalf("archive.json = %+v", log)
	}
	idx := e.index("app")
	if stateOf(idx, "x") != "missing" || strings.Contains(idx.Prompt, "[[x]]") || len(idx.Notes) != 1 {
		t.Fatalf("index = %+v\n%s", idx.Notes, idx.Prompt)
	}
	var records map[string]noteRecord
	if _, err := readJSON(f.recordsPath(), &records); err != nil || len(records) != 1 {
		t.Fatalf("records = %+v, %v", records, err)
	}
	disk, _ := os.ReadFile(f.indexPath())
	if !strings.Contains(string(disk), domain.LadoKnowledgeArchiveHeading) || !strings.Contains(string(disk), "- x — 옛 지도 2 (rev 2) → [[y]]: y 가 대신한다") {
		t.Fatalf("index.md:\n%s", disk)
	}
	if got := e.store.actions(AuditArchived); len(got) != 1 || got[0].Actor != "session:app-1" ||
		!strings.Contains(string(got[0].Payload), `"supersededBy":"y"`) {
		t.Fatalf("audit = %+v", got)
	}
	if got := e.store.actions(AuditExternalEdit); len(got) != 0 {
		t.Fatalf("archiving was taken as an external edit: %+v", got)
	}
	list, err := e.svc.Archived(context.Background(), "app")
	if err != nil || len(list) != 1 || list[0] != want {
		t.Fatalf("archived = %+v, %v", list, err)
	}
	// Archived again: the note is not in notes/.
	_, err = e.archive("app-1", "x", 2, "또", "")
	wantCode(t, err, CodeChanged)

	// Restore.
	before = e.folderFiles("app")
	_, err = e.restore("app-1", "x", 1)
	if ae := wantCode(t, err, CodeChanged); ae.Details["currentRevision"] != 2 {
		t.Fatalf("details = %v", ae.Details)
	}
	_, err = e.restore("app-1", "nothing", 1)
	if ae := wantCode(t, err, CodeChanged); ae.Details["currentRevision"] != 0 {
		t.Fatalf("details = %v", ae.Details)
	}
	e.wantUnchanged("app", before)

	entry, err := e.restore("app-1", "x", 2)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Revision != 3 || entry.Author != "app-1" || entry.Title != "옛 지도 2" || entry.State != domain.LadoKnowledgeFresh {
		t.Fatalf("restored = %+v", entry)
	}
	data, _ := os.ReadFile(f.notePath("x"))
	n, err := domain.ParseLadoKnowledgeNote("x", data)
	if err != nil || n.Revision != 3 || n.Author != "app-1" || n.Body != "옛 지도 2 본문\n" || len(n.Sources) != 1 || n.Sources[0].Blob == "" {
		t.Fatalf("restored note = %+v, %v", n, err)
	}
	if _, err := os.Stat(f.archivePath("x", 2)); !os.IsNotExist(err) {
		t.Fatalf("archive/x.r2.md is still there: %v", err)
	}
	if log := e.readLog("app"); len(log.Notes) != 0 {
		t.Fatalf("archive.json = %+v", log)
	}
	if idx := e.index("app"); stateOf(idx, "x") != domain.LadoKnowledgeFresh {
		t.Fatalf("index = %+v", idx.Notes)
	}
	disk, _ = os.ReadFile(f.indexPath())
	if strings.Contains(string(disk), domain.LadoKnowledgeArchiveHeading) {
		t.Fatalf("index.md keeps the archive section:\n%s", disk)
	}
	if got := e.store.actions(AuditRestored); len(got) != 1 || !strings.Contains(string(got[0].Payload), `"revision":3`) {
		t.Fatalf("audit = %+v", got)
	}
	e.mustWrite("app-1", "x", intp(3), note("되살린 뒤 고침", "map"))

	// A slug notes/ holds is not restored over.
	e.mustArchive("app-1", "y", 1, "보관")
	e.mustWrite("app-1", "y", nil, note("같은 이름의 새 노트", "map"))
	before = e.folderFiles("app")
	_, err = e.restore("app-1", "y", 1)
	if ae := wantCode(t, err, CodeExists); ae.Details["currentRevision"] != 2 {
		t.Fatalf("details = %v", ae.Details)
	}
	e.wantUnchanged("app", before)
}

func (e *env) mustArchive(session domain.SessionID, slug string, base int, reason string) domain.LadoKnowledgeArchived {
	e.t.Helper()
	a, err := e.archive(session, slug, base, reason, "")
	if err != nil {
		e.t.Fatalf("archive %s: %v", slug, err)
	}
	return a
}

// A slug archived and written again goes on from the archived revision, so
// archiving it again meets no copy of the same name; a file put in the
// folder by hand starts at 1 and is refused until a write moves it on.
func TestArchivedRevisionsDoNotCollide(t *testing.T) {
	e := newEnv(t)
	f := e.svc.folder("app")
	e.mustWrite("app-1", "x", nil, note("하나", "map"))
	e.mustArchive("app-1", "x", 1, "첫 보관")
	if entry := e.mustWrite("app-1", "x", nil, note("둘", "map")); entry.Revision != 2 {
		t.Fatalf("entry = %+v", entry)
	}
	e.mustArchive("app-1", "x", 2, "둘째 보관")
	if log := e.readLog("app"); len(log.Notes) != 2 {
		t.Fatalf("archive.json = %+v", log)
	}
	// Restoring the older copy comes after the latest archived one.
	if entry, err := e.restore("app-1", "x", 1); err != nil || entry.Revision != 3 {
		t.Fatalf("restore = %+v, %v", entry, err)
	}
	e.mustArchive("app-1", "x", 3, "셋째 보관")

	writeFile(t, f.notePath("z"), "---\ntitle: 손으로\nkind: map\n---\n본문\n")
	e.index("app")
	e.mustArchive("app-1", "z", 1, "보관")
	writeFile(t, f.notePath("z"), "---\ntitle: 손으로 다시\nkind: map\n---\n본문\n")
	e.index("app")
	before := e.folderFiles("app")
	_, err := e.archive("app-1", "z", 1, "또", "")
	if ae := wantCode(t, err, CodeExists); ae.Details["archived"] != true {
		t.Fatalf("details = %v", ae.Details)
	}
	e.wantUnchanged("app", before)
	e.mustWrite("app-1", "z", intp(1), note("손으로 다시", "map"))
	e.mustArchive("app-1", "z", 2, "또")
}

func TestWriteSessionsOnlyRefusals(t *testing.T) {
	e := newEnv(t)
	e.store.sessions["critic"] = domain.SessionRecord{ID: "critic", ProjectID: "app",
		ClientRequestID: domain.LadoPlanWorkerClientRequestID("req-1", domain.LadoPlanRoleCritic, 1)}
	e.store.sessions["ended"] = domain.SessionRecord{ID: "ended", ProjectID: "app", IsTerminated: true}
	e.mustWrite("app-1", "a", nil, note("a", "map", "a/b.go"))
	e.mustWrite("app-1", "b", nil, note("b", "map"))
	e.mustWrite("app-1", "c", nil, note("c", "map"))
	e.mustArchive("app-1", "c", 1, "보관")
	before := e.folderFiles("app")
	ctx := context.Background()
	for _, c := range []struct {
		session domain.SessionID
		code    string
	}{{"critic", CodeReadOnly}, {"ended", CodeSessionEnded}, {"nope", CodeSessionNotFound}} {
		_, err := e.archive(c.session, "a", 1, "보관", "")
		wantCode(t, err, c.code)
		_, err = e.restore(c.session, "c", 1)
		wantCode(t, err, c.code)
		_, err = e.svc.Merge(ctx, MergeInput{SessionID: c.session, Into: "a", BaseRevision: intp(1), From: []domain.LadoKnowledgeRevisionRef{{Slug: "b", Revision: 1}}, Content: note("a", "map")})
		wantCode(t, err, c.code)
		_, err = e.svc.Confirm(ctx, ConfirmInput{SessionID: c.session, Slug: "a", BaseRevision: 1})
		wantCode(t, err, c.code)
	}
	e.wantUnchanged("app", before)
}

// A project at the note cap writes no new note, and does once a note is
// archived; a merge into a new note fits when it archives one.
func TestNoteCapAfterArchive(t *testing.T) {
	e := newEnv(t)
	e.fillNotes(domain.LadoKnowledgeMaxNotes)
	_, err := e.write("app-1", "one-more", nil, note("t", "map"))
	wantCode(t, err, CodeInvalidNote)
	e.mustArchive("app-1", "n0000", 1, "자리를 낸다")
	e.mustWrite("app-1", "one-more", nil, note("t", "map"))
	if idx := e.index("app"); len(idx.Notes) != domain.LadoKnowledgeMaxNotes {
		t.Fatalf("%d notes", len(idx.Notes))
	}
	// At the cap: restoring is refused, a merge of one into a new note is not.
	_, err = e.restore("app-1", "n0000", 1)
	wantCode(t, err, CodeInvalidNote)
	_, err = e.svc.Merge(context.Background(), MergeInput{SessionID: "app-1", Into: "area",
		From: []domain.LadoKnowledgeRevisionRef{{Slug: "n0001", Revision: 1}}, Content: note("영역", "map")})
	if err != nil {
		t.Fatal(err)
	}
	if idx := e.index("app"); len(idx.Notes) != domain.LadoKnowledgeMaxNotes {
		t.Fatalf("%d notes", len(idx.Notes))
	}
}

func TestOwnerRestore(t *testing.T) {
	e := newEnv(t)
	e.mustWrite("app-1", "x", nil, note("x", "decision"))
	e.mustArchive("app-1", "x", 1, "잘못 보관")
	// The owner restores even when the project left LADO mode.
	e.store.lado["app"] = false
	_, err := e.svc.OwnerRestore(context.Background(), "app", "x", 2)
	wantCode(t, err, CodeChanged)
	_, err = e.svc.OwnerRestore(context.Background(), "nope", "x", 1)
	wantCode(t, err, CodeProjectNotFound)
	entry, err := e.svc.OwnerRestore(context.Background(), "app", "x", 1)
	if err != nil || entry.Revision != 2 || entry.Author != "api" {
		t.Fatalf("restore = %+v, %v", entry, err)
	}
	if got := e.store.actions(AuditRestored); len(got) != 1 || got[0].Actor != "api" || strings.Contains(string(got[0].Payload), "sessionId") {
		t.Fatalf("audit = %+v", got)
	}
}

func TestArchiveRetention(t *testing.T) {
	e := newEnv(t)
	f := e.svc.folder("app")
	for _, slug := range []string{"old", "kept", "new"} {
		e.mustWrite("app-1", slug, nil, note(slug, "map"))
	}
	e.mustArchive("app-1", "old", 1, "오래된 보관")
	e.now = t0.Add(100 * 24 * time.Hour)
	e.mustArchive("app-1", "kept", 1, "남는 보관")
	e.now = t0.Add(181 * 24 * time.Hour)
	e.mustArchive("app-1", "new", 1, "새 보관")
	log := e.readLog("app")
	if len(log.Notes) != 2 || log.Notes[0].Slug != "kept" || log.Notes[1].Slug != "new" {
		t.Fatalf("archive.json = %+v", log)
	}
	if _, err := os.Stat(f.archivePath("old", 1)); !os.IsNotExist(err) {
		t.Fatalf("archive/old.r1.md is still there: %v", err)
	}
	got := e.store.actions(AuditArchivePurged)
	if len(got) != 1 || got[0].Actor != actorLADO || !strings.Contains(string(got[0].Payload), `"slug":"old"`) {
		t.Fatalf("audit = %+v", got)
	}
}

// An archive log at its largest (archiveMaxNotes records, each with the
// longest reason) is read and written, and one more archive drops the
// oldest record.
func TestLargestArchiveLog(t *testing.T) {
	e := newEnv(t)
	f := e.svc.folder("app")
	e.mustWrite("app-1", "live", nil, note("살아 있는 노트", "convention"))
	e.mustWrite("app-1", "last", nil, note("마지막", "map"))
	reason := strings.Repeat("가", domain.LadoKnowledgeArchiveReasonMaxRunes)
	if _, err := domain.ValidateLadoKnowledgeArchiveReason(reason); err != nil {
		t.Fatal(err)
	}
	notes := make([]domain.LadoKnowledgeArchived, archiveMaxNotes)
	for i := range notes {
		notes[i] = domain.LadoKnowledgeArchived{Slug: fmt.Sprintf("old-%04d-%s", i, strings.Repeat("s", 50)), Title: strings.Repeat("제목", 50),
			Kind: domain.LadoKnowledgeMap, Revision: 1, ArchivedAt: t0.Add(time.Duration(i) * time.Minute), ArchivedBy: "app-1", Reason: reason, SupersededBy: "live"}
	}
	writeFile(t, f.archivePath(notes[0].Slug, 1), "---\ntitle: t\nkind: map\n---\n")
	if err := writeJSON(f.archiveLogPath(), archiveLog{Notes: notes}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(f.archiveLogPath()); err != nil || info.Size() <= 1<<20 {
		t.Fatalf("archive.json is %v bytes, %v", info.Size(), err)
	}

	idx := e.index("app")
	if len(idx.Notes) != 2 || idx.Prompt == "" {
		t.Fatalf("index = %+v", idx)
	}
	list, err := e.svc.Archived(context.Background(), "app")
	if err != nil || len(list) != archiveMaxNotes || list[0].Slug != notes[archiveMaxNotes-1].Slug {
		t.Fatalf("archived = %d, %v", len(list), err)
	}
	e.now = t0.Add(48 * time.Hour)
	e.mustArchive("app-1", "last", 1, reason)
	log := e.readLog("app")
	if len(log.Notes) != archiveMaxNotes || log.Notes[0].Slug != notes[1].Slug || log.Notes[archiveMaxNotes-1].Slug != "last" {
		t.Fatalf("archive.json has %d notes, first %s", len(log.Notes), log.Notes[0].Slug)
	}
	if _, err := os.Stat(f.archivePath(notes[0].Slug, 1)); !os.IsNotExist(err) {
		t.Fatalf("the oldest copy is still there: %v", err)
	}
	if got := e.store.actions(AuditArchivePurged); len(got) != 1 {
		t.Fatalf("audit = %+v", got)
	}
	e.mustWrite("app-1", "after", nil, note("그 뒤", "map"))
	disk, _ := os.ReadFile(f.indexPath())
	if !strings.Contains(string(disk), "[[after]]") || !strings.Contains(string(disk), "- last — 마지막 (rev 1)") {
		t.Fatalf("index.md has %d bytes without the expected lines", len(disk))
	}
}

// An archive log LADO cannot read is never written over: archiving refuses,
// writing goes on, and the index leaves the archive section out.
func TestUnreadableArchiveLog(t *testing.T) {
	e := newEnv(t)
	f := e.svc.folder("app")
	e.mustWrite("app-1", "x", nil, note("x", "map"))
	writeFile(t, f.archiveLogPath(), "{broken")
	before := e.folderFiles("app")
	_, err := e.archive("app-1", "x", 1, "보관", "")
	wantCode(t, err, CodeFailed)
	_, err = e.restore("app-1", "x", 1)
	wantCode(t, err, CodeFailed)
	e.wantUnchanged("app", before)
	e.mustWrite("app-1", "y", nil, note("y", "map"))
	if data, _ := os.ReadFile(f.archiveLogPath()); string(data) != "{broken" {
		t.Fatalf("archive.json = %q", data)
	}
	_, err = e.svc.Archived(context.Background(), "app")
	wantCode(t, err, CodeFailed)
}

func TestArchivePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no POSIX modes")
	}
	e := newEnv(t)
	e.mustWrite("app-1", "x", nil, note("x", "map"))
	e.mustArchive("app-1", "x", 1, "보관")
	f := e.svc.folder("app")
	if info, err := os.Stat(f.archiveDir()); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("archive: %v %v", info.Mode(), err)
	}
	if info, err := os.Stat(f.archiveLogPath()); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("archive.json: %v %v", info.Mode(), err)
	}
}
