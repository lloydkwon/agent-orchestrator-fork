package ladoknowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

var bg = context.Background()

// gardener registers the session of a gardener run's attempt in the app
// project and returns its id.
func (e *env) gardener(run string, attempt int) domain.SessionID {
	e.t.Helper()
	id := domain.SessionID(fmt.Sprintf("garden-%s-%d", run, attempt))
	e.store.sessions[id] = domain.SessionRecord{ID: id, ProjectID: "app",
		ClientRequestID: domain.LadoGardenerClientRequestID("app", run, attempt),
		Metadata:        domain.SessionMetadata{WorkspacePath: e.repo}}
	return id
}

// startRun requests a manual run of the app project, starts its first
// attempt and returns the run and its session.
func (e *env) startRun() (GardenRun, domain.SessionID) {
	e.t.Helper()
	run, err := e.svc.RequestGardenRun(bg, "app", GardenTriggerManual)
	if err != nil || run.State != GardenStateRequested {
		e.t.Fatalf("request = %+v, %v", run, err)
	}
	attempt, err := e.svc.BeginGardenAttempt(bg, "app", run.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	sess := e.gardener(run.ID, attempt)
	if err := e.svc.StartGardenRun(bg, "app", run.ID, sess, GardenAgent{Harness: "claude-code", Model: "opus", Effort: "high"}); err != nil {
		e.t.Fatal(err)
	}
	return run, sess
}

func (e *env) garden() GardenView {
	e.t.Helper()
	v, err := e.svc.Garden(bg, "app")
	if err != nil {
		e.t.Fatal(err)
	}
	return v
}

func (e *env) setGarden(mod func(*domain.LadoKnowledgeGardenSettings)) {
	e.t.Helper()
	set := domain.DefaultLadoKnowledgeGardenSettings()
	mod(&set)
	if _, err := e.svc.SetGardenSettings(bg, "app", set); err != nil {
		e.t.Fatal(err)
	}
}

// areaNotes writes three notes of one slug prefix on the same source, which
// the work list groups.
func (e *env) areaNotes() {
	e.t.Helper()
	for _, slug := range []string{"log-watch-a", "log-watch-b", "log-watch-c"} {
		e.mustWrite("app-1", slug, nil, note("로그 감시 "+slug, "map", "a/b.go"))
	}
}

func due(t *testing.T, e *env) string {
	t.Helper()
	trigger, ok, err := e.svc.GardenDue(bg, "app")
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		return ""
	}
	return trigger
}

func TestGardenSettings(t *testing.T) {
	e := newEnv(t)
	got, err := e.svc.GardenSettings(bg, "app")
	if err != nil || got != domain.DefaultLadoKnowledgeGardenSettings() {
		t.Fatalf("settings = %+v, %v", got, err)
	}
	bad := domain.DefaultLadoKnowledgeGardenSettings()
	bad.MaxChanges = 9
	_, err = e.svc.SetGardenSettings(bg, "app", bad)
	if ae := wantCode(t, err, CodeInvalidGarden); ae.Details["field"] != "maxChanges" {
		t.Fatalf("details = %v", ae.Details)
	}
	e.setGarden(func(s *domain.LadoKnowledgeGardenSettings) { s.Enabled, s.MaxChanges = false, 10 })
	got, _ = e.svc.GardenSettings(bg, "app")
	if got.Enabled || got.MaxChanges != 10 || got.NoteRatio != domain.LadoGardenNoteRatioDefault {
		t.Fatalf("settings = %+v", got)
	}
	if len(e.store.actions(AuditGardenSettings)) != 1 {
		t.Fatal("no audit")
	}
	_, err = e.svc.GardenSettings(bg, "nope")
	wantCode(t, err, CodeProjectNotFound)
}

func TestGardenDueStaleCount(t *testing.T) {
	e := newEnv(t)
	if got := due(t, e); got != "" {
		t.Fatalf("empty project is due: %s", got)
	}
	e.mustWrite("app-1", "n", nil, note("지도", "map", "a/b.go"))
	e.setGarden(func(s *domain.LadoKnowledgeGardenSettings) { s.StaleCount = 1 })
	if got := due(t, e); got != "" {
		t.Fatalf("fresh project is due: %s", got)
	}
	e.commitOnMain(map[string]string{"a/b.go": "package a\n\nfunc B() {}\n"})
	if got := due(t, e); got != GardenTriggerStaleCount {
		t.Fatalf("due = %q", got)
	}
	e.setGarden(func(s *domain.LadoKnowledgeGardenSettings) { s.Enabled = false })
	if got := due(t, e); got != "" {
		t.Fatalf("a disabled gardener is due: %s", got)
	}
}

func TestGardenDueNoteCount(t *testing.T) {
	e := newEnv(t)
	e.setGarden(func(s *domain.LadoKnowledgeGardenSettings) { s.NoteRatio, s.IndexOverflow = 50, false })
	e.fillNotes(249)
	if got := due(t, e); got != "" {
		t.Fatalf("due = %q under the threshold", got)
	}
	e.mustWrite("app-1", "one-more", nil, note("하나 더", "map"))
	if got := due(t, e); got != GardenTriggerNoteCount {
		t.Fatalf("due = %q", got)
	}
}

// A cut index with nothing on the work list ends its run at once, as
// nothing_to_do, and is not judged again within the interval.
func TestGardenIndexOverflowWithNothingToDo(t *testing.T) {
	e := newEnv(t)
	for i := range 30 {
		e.mustWrite("app-1", fmt.Sprintf("o%02d", i), nil, note(strings.Repeat("제목", 100), "map"))
	}
	if idx := e.index("app"); !idx.Truncated {
		t.Fatal("the index is not cut")
	}
	trigger := due(t, e)
	if trigger != GardenTriggerIndexOverflow {
		t.Fatalf("due = %q", trigger)
	}
	if list, err := e.svc.GardenWorklist(bg, "app"); err != nil || list != "" {
		t.Fatalf("work list = %q, %v", list, err)
	}
	run, err := e.svc.RequestGardenRun(bg, "app", trigger)
	if err != nil || run.State != GardenStateNothingToDo || run.EndedAt.IsZero() {
		t.Fatalf("run = %+v, %v", run, err)
	}
	v := e.garden()
	if v.Active != nil || len(v.Runs) != 1 || v.Runs[0].State != GardenStateNothingToDo || v.Runs[0].Trigger != GardenTriggerIndexOverflow {
		t.Fatalf("garden = %+v", v)
	}
	if ok, _ := e.svc.GardenSpawnGranted(bg, "app", run.ID, 1); ok {
		t.Fatal("a nothing_to_do run grants a spawn")
	}
	e.now = e.now.Add(23 * time.Hour)
	if got := due(t, e); got != "" {
		t.Fatalf("due within the interval: %q", got)
	}
	e.now = e.now.Add(2 * time.Hour)
	if got := due(t, e); got != GardenTriggerIndexOverflow {
		t.Fatalf("due after the interval = %q", got)
	}
	e.setGarden(func(s *domain.LadoKnowledgeGardenSettings) { s.IndexOverflow = false })
	if got := due(t, e); got != "" {
		t.Fatalf("due without index_overflow = %q", got)
	}
	if got := e.store.actions(AuditGardenRequested); len(got) != 1 || !strings.Contains(string(got[0].Payload), `"nothing_to_do"`) {
		t.Fatalf("audit = %+v", got)
	}
	_, err = e.svc.RequestGardenRun(bg, "app", "whenever")
	wantCode(t, err, CodeInvalidGarden)
}

func TestGardenRunLifecycle(t *testing.T) {
	e := newEnv(t)
	e.areaNotes()
	e.mustWrite("app-1", "other", nil, note("다른 노트", "convention", "README.md"))

	run, err := e.svc.RequestGardenRun(bg, "app", GardenTriggerManual)
	if err != nil || run.State != GardenStateRequested || run.MaxChanges != domain.LadoGardenMaxChangesDefault {
		t.Fatalf("run = %+v, %v", run, err)
	}
	if again, _ := e.svc.RequestGardenRun(bg, "app", GardenTriggerManual); again.ID != run.ID {
		t.Fatalf("a second request made run %s", again.ID)
	}
	if got := due(t, e); got != "" {
		t.Fatalf("due with an active run: %q", got)
	}
	if ok, _ := e.svc.GardenSpawnGranted(bg, "app", run.ID, 1); ok {
		t.Fatal("granted before an attempt began")
	}
	if err := e.svc.SetGardenWaiting(bg, "app", run.ID, "메모리 부족"); err != nil {
		t.Fatal(err)
	}
	if v := e.garden(); v.Active == nil || v.Active.WaitingReason != "메모리 부족" {
		t.Fatalf("garden = %+v", v)
	}
	attempt, err := e.svc.BeginGardenAttempt(bg, "app", run.ID)
	if err != nil || attempt != 1 {
		t.Fatalf("attempt = %d, %v", attempt, err)
	}
	for _, c := range []struct {
		project, run string
		attempt      int
		want         bool
	}{{"app", run.ID, 1, true}, {"app", run.ID, 2, false}, {"app", "other", 1, false}, {"nope", run.ID, 1, false}, {"../x", run.ID, 1, false}} {
		if got, err := e.svc.GardenSpawnGranted(bg, c.project, c.run, c.attempt); err != nil || got != c.want {
			t.Fatalf("granted(%s, %s, %d) = %v, %v", c.project, c.run, c.attempt, got, err)
		}
	}
	sess := e.gardener(run.ID, attempt)
	if err := e.svc.StartGardenRun(bg, "app", run.ID, sess, GardenAgent{Model: "opus", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.StartGardenRun(bg, "app", run.ID, sess, GardenAgent{}); err != nil {
		t.Fatalf("starting again: %v", err)
	}
	if ok, _ := e.svc.GardenSpawnGranted(bg, "app", run.ID, 1); ok {
		t.Fatal("granted after the session started")
	}
	if _, err := e.svc.BeginGardenAttempt(bg, "app", run.ID); err == nil {
		t.Fatal("a started run took another attempt")
	}
	v := e.garden()
	if v.Active.State != GardenStateRunning || v.Active.SessionID != string(sess) || v.Active.WaitingReason != "" {
		t.Fatalf("active = %+v", v.Active)
	}
	if got := e.store.actions(AuditGardenStarted); len(got) != 1 || !strings.Contains(string(got[0].Payload), `"model":"opus"`) {
		t.Fatalf("audit = %+v", got)
	}
	runs, err := e.svc.ActiveGardenRuns(bg)
	if err != nil || len(runs) != 1 || runs[0].ProjectID != "app" || runs[0].Run.ID != run.ID {
		t.Fatalf("active runs = %+v, %v", runs, err)
	}

	// The gardener's changes count on the run.
	if _, err := e.svc.Write(bg, WriteInput{SessionID: sess, Slug: "log-watch-a", BaseRevision: intp(1), Content: note("로그 감시 영역", "map", "a/b.go")}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Merge(bg, MergeInput{SessionID: sess, Into: "log-watch-a", BaseRevision: intp(2),
		From: refs("log-watch-b", 1, "log-watch-c", 1), Content: note("로그 감시 영역 합본", "map", "a/b.go")}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Confirm(bg, ConfirmInput{SessionID: sess, Slug: "other", BaseRevision: 1}); err != nil {
		t.Fatal(err)
	}
	v = e.garden()
	counts := v.Active.Counts
	if len(v.Active.Changes) != 5 || counts[domain.LadoGardenUpdate] != 2 || counts[domain.LadoGardenMerge] != 2 || counts[domain.LadoGardenConfirm] != 1 {
		t.Fatalf("active = %+v", v.Active)
	}
	if _, err := e.svc.Archive(bg, ArchiveInput{SessionID: sess, Slug: "other", BaseRevision: 2, Reason: "낡았다."}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Restore(bg, RestoreInput{SessionID: sess, Slug: "other", BaseRevision: 2}); err != nil {
		t.Fatal(err)
	}

	report := "summary: 로그 감시 노트를 합쳤다.\nchanges:\n" +
		"  - note: log-watch-b\n    action: merge\n    into: log-watch-a\n    reason: 같은 영역\n" +
		"  - note: log-watch-a\n    action: update\n    reason: 합본\n" +
		"  - note: other\n    action: confirm\n    reason: 맞다\n" +
		"  - note: kept-one\n    action: keep\n    reason: 그대로 둔다\n"
	_, err = e.svc.FinishGardenRun(bg, "app-1", []byte(report))
	wantCode(t, err, CodeGardenClosed)
	_, err = e.svc.FinishGardenRun(bg, sess, []byte("summary: [\n"))
	wantCode(t, err, CodeInvalidGarden)
	done, err := e.svc.FinishGardenRun(bg, sess, []byte(report))
	if err != nil {
		t.Fatal(err)
	}
	if done.State != GardenStateDone || !done.HasReport || done.Counts[domain.LadoGardenArchive] != 1 || done.Counts[domain.LadoGardenRestore] != 1 || done.Changes != nil {
		t.Fatalf("done = %+v", done)
	}
	v = e.garden()
	if v.Active != nil || len(v.Runs) != 1 || v.Runs[0].ID != run.ID || v.LastReport == nil || v.LastReport.Summary != "로그 감시 노트를 합쳤다." {
		t.Fatalf("garden = %+v", v)
	}
	reasons := map[string]string{}
	for _, n := range v.LastReport.Notes {
		reasons[n.Note+"/"+string(n.Action)] = n.Reason
	}
	want := map[string]string{
		"log-watch-a/update": "합본", "log-watch-b/merge": "같은 영역", "log-watch-c/merge": "",
		"other/confirm": "맞다", "other/archive": "맞다", "other/restore": "맞다", "kept-one/keep": "그대로 둔다",
	}
	for k, r := range want {
		if got, ok := reasons[k]; !ok || got != r {
			t.Fatalf("report notes = %+v, want %s = %q", v.LastReport.Notes, k, r)
		}
	}
	if got := e.store.actions(AuditGardenFinished); len(got) != 1 || !strings.Contains(string(got[0].Payload), `"reason":"합본"`) {
		t.Fatalf("audit = %+v", got)
	}

	// The run has ended: the session changes nothing more.
	before := e.folderFiles("app")
	_, err = e.svc.Write(bg, WriteInput{SessionID: sess, Slug: "log-watch-a", BaseRevision: intp(3), Content: note("또", "map")})
	wantCode(t, err, CodeGardenClosed)
	_, err = e.svc.FinishGardenRun(bg, sess, []byte(report))
	wantCode(t, err, CodeGardenClosed)
	e.wantUnchanged("app", before)
	if runs, _ := e.svc.ActiveGardenRuns(bg); len(runs) != 0 {
		t.Fatalf("active runs = %+v", runs)
	}
}

// A gardener's note takes its sources from the base branch, so it is fresh
// at once though the session's worktree differs.
func TestGardenerWriteIsFresh(t *testing.T) {
	e := newEnv(t)
	e.areaNotes()
	e.commitOnMain(map[string]string{"a/b.go": "package a\n\nfunc B() {}\n"})
	if stateOf(e.index("app"), "log-watch-a") != domain.LadoKnowledgeStale {
		t.Fatal("not stale")
	}
	_, sess := e.startRun()
	writeFile(t, e.repo+"/a/b.go", "package a\n\n// 커밋 안 한 고침\n")
	writeFile(t, e.repo+"/new.go", "package a\n")
	entry, err := e.svc.Write(bg, WriteInput{SessionID: sess, Slug: "log-watch-a", BaseRevision: intp(1), Content: note("고친 지도", "map", "a/b.go")})
	if err != nil {
		t.Fatal(err)
	}
	if entry.State != domain.LadoKnowledgeFresh || stateOf(e.index("app"), "log-watch-a") != domain.LadoKnowledgeFresh {
		t.Fatalf("entry = %+v", entry)
	}
	data, _ := os.ReadFile(e.svc.folder("app").notePath("log-watch-a"))
	n, _ := domain.ParseLadoKnowledgeNote("log-watch-a", data)
	if n.Commit != gitIn(t, e.repo, "rev-parse", "origin/main") {
		t.Fatalf("commit = %s", n.Commit)
	}
	// A source only the worktree has is refused for a gardener.
	before := e.folderFiles("app")
	_, err = e.svc.Write(bg, WriteInput{SessionID: sess, Slug: "log-watch-b", BaseRevision: intp(1), Content: note("새 파일", "map", "new.go")})
	wantCode(t, err, CodeInvalidNote)
	e.wantUnchanged("app", before)
}

func TestGardenChangeLimit(t *testing.T) {
	e := newEnv(t)
	e.areaNotes()
	e.setGarden(func(s *domain.LadoKnowledgeGardenSettings) { s.MaxChanges = domain.LadoGardenMaxChangesMin })
	run, sess := e.startRun()
	if run.MaxChanges != 10 {
		t.Fatalf("run = %+v", run)
	}
	for i := range 8 {
		if _, err := e.svc.Write(bg, WriteInput{SessionID: sess, Slug: "log-watch-a", BaseRevision: intp(i + 1), Content: note(fmt.Sprintf("판 %d", i), "map", "a/b.go")}); err != nil {
			t.Fatal(err)
		}
	}
	before := e.folderFiles("app")
	// A merge of two notes counts three.
	_, err := e.svc.Merge(bg, MergeInput{SessionID: sess, Into: "log-watch-a", BaseRevision: intp(9),
		From: refs("log-watch-b", 1, "log-watch-c", 1), Content: note("합본", "map", "a/b.go")})
	if ae := wantCode(t, err, CodeGardenLimit); ae.Details["maxChanges"] != 10 || ae.Details["changes"] != 8 {
		t.Fatalf("details = %v", ae.Details)
	}
	e.wantUnchanged("app", before)
	if _, err := e.svc.Merge(bg, MergeInput{SessionID: sess, Into: "log-watch-a", BaseRevision: intp(9),
		From: refs("log-watch-b", 1), Content: note("합본", "map", "a/b.go")}); err != nil {
		t.Fatal(err)
	}
	before = e.folderFiles("app")
	_, err = e.svc.Archive(bg, ArchiveInput{SessionID: sess, Slug: "log-watch-c", BaseRevision: 1, Reason: "합쳤다."})
	wantCode(t, err, CodeGardenLimit)
	e.wantUnchanged("app", before)
	// Other sessions are not capped.
	e.mustWrite("app-1", "log-watch-c", intp(1), note("다른 세션", "map", "a/b.go"))
}

func TestGardenFailedRunKeepsChanges(t *testing.T) {
	e := newEnv(t)
	e.areaNotes()
	run, sess := e.startRun()
	if _, err := e.svc.Archive(bg, ArchiveInput{SessionID: sess, Slug: "log-watch-c", BaseRevision: 1, Reason: "낡았다."}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.FailGardenRun(bg, "app", run.ID, "timed_out", "60분을 넘겼다."); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.FailGardenRun(bg, "app", run.ID, "no_report", ""); err != nil {
		t.Fatalf("failing an ended run: %v", err)
	}
	v := e.garden()
	if v.Active != nil || len(v.Runs) != 1 || v.Runs[0].State != GardenStateFailed || v.Runs[0].FailureCode != "timed_out" ||
		v.Runs[0].Counts[domain.LadoGardenArchive] != 1 || v.LastReport == nil || v.LastReport.State != GardenStateFailed ||
		len(v.LastReport.Notes) != 1 || v.LastReport.Notes[0].Note != "log-watch-c" {
		t.Fatalf("garden = %+v", v)
	}
	if got := e.store.actions(AuditGardenFailed); len(got) != 1 {
		t.Fatalf("audit = %+v", got)
	}
	if list, _ := e.svc.Archived(bg, "app"); len(list) != 1 {
		t.Fatalf("the archived note came back: %+v", list)
	}
	_, err := e.svc.Archive(bg, ArchiveInput{SessionID: sess, Slug: "log-watch-b", BaseRevision: 1, Reason: "낡았다."})
	wantCode(t, err, CodeGardenClosed)
	if err := e.svc.SetGardenWaiting(bg, "app", run.ID, "x"); err == nil {
		t.Fatal("an ended run took a waiting reason")
	}
}

// A session of an earlier attempt or another run changes nothing; one LADO
// has not recorded yet is the run's when its attempt is the latest.
func TestGardenAttemptSessions(t *testing.T) {
	e := newEnv(t)
	e.areaNotes()
	run, err := e.svc.RequestGardenRun(bg, "app", GardenTriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.BeginGardenAttempt(bg, "app", run.ID)
	if n, _ := e.svc.BeginGardenAttempt(bg, "app", run.ID); n != 2 {
		t.Fatalf("attempt = %d", n)
	}
	first, second, stranger := e.gardener(run.ID, 1), e.gardener(run.ID, 2), e.gardener("19990101T000000-abcdef", 1)
	before := e.folderFiles("app")
	for _, sess := range []domain.SessionID{first, stranger} {
		_, err := e.svc.Write(bg, WriteInput{SessionID: sess, Slug: "log-watch-a", BaseRevision: intp(1), Content: note("x", "map")})
		wantCode(t, err, CodeGardenClosed)
	}
	e.wantUnchanged("app", before)
	if _, err := e.svc.Write(bg, WriteInput{SessionID: second, Slug: "log-watch-a", BaseRevision: intp(1), Content: note("x", "map")}); err != nil {
		t.Fatal(err)
	}
	if v := e.garden(); v.Active.SessionID != string(second) {
		t.Fatalf("active = %+v", v.Active)
	}
	if err := e.svc.StartGardenRun(bg, "app", run.ID, first, GardenAgent{}); err == nil {
		t.Fatal("another session started the run")
	}
	if err := e.svc.StartGardenRun(bg, "app", run.ID, second, GardenAgent{}); err != nil {
		t.Fatal(err)
	}
	if v := e.garden(); v.Active.State != GardenStateRunning || v.Active.StartedAt.IsZero() {
		t.Fatalf("active = %+v", v.Active)
	}
}

func TestGardenWorklistGroups(t *testing.T) {
	e := newEnv(t)
	writeFile(t, e.repo+"/gone.go", "package a\n")
	e.commitOnMain(map[string]string{"c.go": "package a\n"})
	e.areaNotes()
	e.mustWrite("app-1", "gone", nil, note("사라질 근거", "map", "gone.go", "c.go"))
	e.mustWrite("app-1", "solo", nil, note("혼자", "decision", "README.md"))
	gitIn(t, e.repo, "rm", "-q", "gone.go")
	e.commitOnMain(map[string]string{"a/b.go": "package a\n\nfunc B() {}\n"})

	list, err := e.svc.GardenWorklist(bg, "app")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"### Notes needing checking",
		"- [[log-watch-a]] (rev 1) — 로그 감시 log-watch-a. Changed on the base branch: a/b.go",
		"### Notes whose sources the base branch no longer has",
		"- [[gone]] (rev 1) — 사라질 근거. Not on the base branch: gone.go",
		"### Notes on the same sources",
		"- Group 1, sharing a/b.go:",
		"  - [[log-watch-c]] (rev 1)",
		"### Notes of one area",
		"- log-watch-*:",
	} {
		if !strings.Contains(list, want) {
			t.Fatalf("work list lacks %q:\n%s", want, list)
		}
	}
	if strings.Contains(list, "[[solo]]") || strings.Contains(list, "does not compare") {
		t.Fatalf("work list:\n%s", list)
	}
}

// In a workspace project LADO does not compare: stale_count never starts a
// run and the work list has only the overlap and prefix groups.
func TestGardenWorkspaceProject(t *testing.T) {
	e := newEnv(t)
	ws := t.TempDir()
	writeFile(t, ws+"/x.go", "package x\n")
	e.store.projects["ws"] = domain.ProjectRecord{ID: "ws", Path: ws, Kind: domain.ProjectKindWorkspace}
	e.store.lado["ws"] = true
	e.store.sessions["ws-1"] = domain.SessionRecord{ID: "ws-1", ProjectID: "ws", Metadata: domain.SessionMetadata{WorkspacePath: ws}}
	for _, slug := range []string{"area-one", "area-two"} {
		e.mustWrite("ws-1", slug, nil, note(slug, "map", "x.go"))
	}
	set := domain.DefaultLadoKnowledgeGardenSettings()
	set.StaleCount, set.IndexOverflow = 1, false
	if _, err := e.svc.SetGardenSettings(bg, "ws", set); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := e.svc.GardenDue(bg, "ws"); err != nil || ok {
		t.Fatalf("due = %v, %v", ok, err)
	}
	list, err := e.svc.GardenWorklist(bg, "ws")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(list, "does not compare") || !strings.Contains(list, "### Notes on the same sources") ||
		strings.Contains(list, "needing checking") || strings.Contains(list, "no longer has") {
		t.Fatalf("work list:\n%s", list)
	}
}

func TestCutWorklist(t *testing.T) {
	var lines []worklistLine
	for i := range 1000 {
		lines = append(lines, worklistLine{text: fmt.Sprintf("- [[note-%04d]] (rev 1) — %s", i, strings.Repeat("x", 40)), note: true})
	}
	out := cutWorklist(lines)
	if len(out) > gardenWorklistMaxBytes {
		t.Fatalf("%d bytes", len(out))
	}
	written := strings.Count(out, "- [[")
	if !strings.Contains(out, fmt.Sprintf("… %d more note lines are left out", 1000-written)) {
		t.Fatalf("no cut line: %s", out[len(out)-200:])
	}
}

// After gardenMaxRuns runs each ending with the largest report, one more
// keeps gardenMaxRuns report files, and the state, the due check and a
// gardener's write still read.
func TestGardenLargestReports(t *testing.T) {
	e := newEnv(t)
	e.areaNotes()
	var b strings.Builder
	b.WriteString("summary: " + strings.Repeat("요", domain.LadoGardenReportSummaryMaxRunes) + "\nchanges:\n")
	for i := 0; i < domain.LadoGardenReportMaxChanges; i++ {
		entry := fmt.Sprintf("  - note: kept-%03d\n    action: keep\n    reason: %s\n", i, strings.Repeat("r", domain.LadoGardenReportReasonMaxRunes))
		if b.Len()+len(entry) > domain.LadoGardenReportMaxBytes {
			break
		}
		b.WriteString(entry)
	}
	report := []byte(b.String())
	if _, err := domain.ParseLadoKnowledgeGardenReport(report); err != nil || len(report) < domain.LadoGardenReportMaxBytes-1024 {
		t.Fatalf("report of %d bytes: %v", len(report), err)
	}
	f := e.svc.folder("app")
	var first string
	for i := range gardenMaxRuns + 1 {
		e.now = e.now.Add(time.Minute)
		run, sess := e.startRun()
		if i == 0 {
			first = run.ID
		}
		if err := e.svc.FailGardenRun(bg, "app", "other", "x", strings.Repeat("d", 1000)); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.FinishGardenRun(bg, sess, report); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(f.gardenReportDir())
	if err != nil || len(entries) != gardenMaxRuns {
		t.Fatalf("%d report files, %v", len(entries), err)
	}
	if _, err := os.Stat(f.gardenReportPath(first)); !os.IsNotExist(err) {
		t.Fatalf("the oldest report is still there: %v", err)
	}
	info, err := os.Stat(f.gardenPath())
	if err != nil || info.Size() > 1<<20 {
		t.Fatalf("garden.json: %v, %v", info, err)
	}
	var raw gardenFile
	data, _ := os.ReadFile(f.gardenPath())
	if err := json.Unmarshal(data, &raw); err != nil || len(raw.Runs) != gardenMaxRuns {
		t.Fatalf("garden.json: %d runs, %v", len(raw.Runs), err)
	}
	v := e.garden()
	if v.LastReport == nil || len(v.LastReport.Notes) < 150 || len(v.Runs) != gardenMaxRuns {
		t.Fatalf("garden: %d runs, report %v", len(v.Runs), v.LastReport != nil)
	}
	e.now = e.now.Add(25 * time.Hour)
	if _, _, err := e.svc.GardenDue(bg, "app"); err != nil {
		t.Fatal(err)
	}
	_, sess := e.startRun()
	if _, err := e.svc.Write(bg, WriteInput{SessionID: sess, Slug: "log-watch-a", BaseRevision: intp(1), Content: note("고침", "map", "a/b.go")}); err != nil {
		t.Fatal(err)
	}
}

// A damaged garden.json starts over from the defaults.
func TestGardenDamagedState(t *testing.T) {
	e := newEnv(t)
	e.areaNotes()
	writeFile(t, e.svc.folder("app").gardenPath(), "{")
	if v := e.garden(); v.Settings != domain.DefaultLadoKnowledgeGardenSettings() || v.Active != nil {
		t.Fatalf("garden = %+v", v)
	}
	e.startRun()
}

// A project out of LADO mode gets no run, manual or not: its gardener could
// write nothing, and its run would wait and hold every other project's runs
// (review of #117).
func TestGardenRunNeedsLadoMode(t *testing.T) {
	e := newEnv(t)
	e.areaNotes()
	e.store.mu.Lock()
	e.store.lado["app"] = false
	e.store.mu.Unlock()
	for _, trigger := range []string{GardenTriggerManual, GardenTriggerNoteCount} {
		_, err := e.svc.RequestGardenRun(bg, "app", trigger)
		wantCode(t, err, CodeNotLadoProject)
	}
	if v := e.garden(); v.Active != nil || len(v.Runs) != 0 {
		t.Fatalf("garden = %+v; want no run", v)
	}
}
