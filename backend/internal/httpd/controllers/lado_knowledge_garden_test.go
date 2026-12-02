package controllers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoknowledge"
)

// gardenFake is the part of fakeLadoKnowledge for archiving, merging,
// confirming and the gardener: what the controller passed and what to
// answer. Errors come from fakeLadoKnowledge.err, except the GET's lists.
type gardenFake struct {
	archivedOne  domain.LadoKnowledgeArchived
	archivedList []domain.LadoKnowledgeArchived
	garden       ladoknowledge.GardenView
	mergeResult  ladoknowledge.MergeResult
	run          ladoknowledge.GardenRun
	listErr      error

	calls        []string
	archiveIn    ladoknowledge.ArchiveInput
	restoreIn    ladoknowledge.RestoreInput
	confirmIn    ladoknowledge.ConfirmInput
	mergeIn      ladoknowledge.MergeInput
	reportFrom   domain.SessionID
	report       string
	settingsIn   domain.LadoKnowledgeGardenSettings
	trigger      string
	ownerSlug    string
	ownerVersion int
}

func (f *fakeLadoKnowledge) Archive(_ context.Context, in ladoknowledge.ArchiveInput) (domain.LadoKnowledgeArchived, error) {
	f.calls, f.archiveIn = append(f.calls, "archive"), in
	return f.archivedOne, f.err
}

func (f *fakeLadoKnowledge) Restore(_ context.Context, in ladoknowledge.RestoreInput) (domain.LadoKnowledgeEntry, error) {
	f.calls, f.restoreIn = append(f.calls, "restore"), in
	return f.entry, f.err
}

func (f *fakeLadoKnowledge) OwnerRestore(_ context.Context, id domain.ProjectID, slug string, revision int) (domain.LadoKnowledgeEntry, error) {
	f.calls, f.gotProject, f.ownerSlug, f.ownerVersion = append(f.calls, "owner-restore"), id, slug, revision
	return f.entry, f.err
}

func (f *fakeLadoKnowledge) Confirm(_ context.Context, in ladoknowledge.ConfirmInput) (domain.LadoKnowledgeEntry, error) {
	f.calls, f.confirmIn = append(f.calls, "confirm"), in
	return f.entry, f.err
}

func (f *fakeLadoKnowledge) Merge(_ context.Context, in ladoknowledge.MergeInput) (ladoknowledge.MergeResult, error) {
	f.calls, f.mergeIn = append(f.calls, "merge"), in
	return f.mergeResult, f.err
}

func (f *fakeLadoKnowledge) Archived(context.Context, domain.ProjectID) ([]domain.LadoKnowledgeArchived, error) {
	return f.archivedList, f.listErr
}

func (f *fakeLadoKnowledge) Garden(context.Context, domain.ProjectID) (ladoknowledge.GardenView, error) {
	return f.garden, f.listErr
}

func (f *fakeLadoKnowledge) SetGardenSettings(_ context.Context, id domain.ProjectID, s domain.LadoKnowledgeGardenSettings) (domain.LadoKnowledgeGardenSettings, error) {
	f.calls, f.gotProject, f.settingsIn = append(f.calls, "settings"), id, s
	return s, f.err
}

func (f *fakeLadoKnowledge) RequestGardenRun(_ context.Context, id domain.ProjectID, trigger string) (ladoknowledge.GardenRun, error) {
	f.calls, f.gotProject, f.trigger = append(f.calls, "run"), id, trigger
	return f.run, f.err
}

func (f *fakeLadoKnowledge) FinishGardenRun(_ context.Context, session domain.SessionID, content []byte) (ladoknowledge.GardenRun, error) {
	f.calls, f.reportFrom, f.report = append(f.calls, "report"), session, string(content)
	return f.run, f.err
}

// gardenRoute is one new route with a body the controller accepts.
type gardenRoute struct{ method, path, body string }

var gardenRoutes = []gardenRoute{
	{"POST", "/api/v1/lado/knowledge/notes/old-map/archive", `{"sessionId":"app-1","baseRevision":2,"reason":"Replaced.","supersededBy":"area-map"}`},
	{"POST", "/api/v1/lado/knowledge/notes/old-map/restore", `{"sessionId":"app-1","baseRevision":2}`},
	{"POST", "/api/v1/lado/knowledge/notes/area-map/confirm", `{"sessionId":"app-1","baseRevision":5}`},
	{"POST", "/api/v1/lado/knowledge/merges", `{"sessionId":"app-1","into":"area-map","baseRevision":4,"from":[{"slug":"part-a-map","revision":2},{"slug":"part-b-map","revision":1}],"content":"note"}`},
	{"POST", "/api/v1/lado/knowledge/garden/report", `{"sessionId":"app-g","content":"summary: x\nchanges: []\n"}`},
	{"PUT", "/api/v1/lado/projects/app/knowledge/garden", `{"enabled":false,"noteRatio":90,"staleCount":40,"indexOverflow":false,"maxChanges":20,"minIntervalHours":48}`},
	{"POST", "/api/v1/lado/projects/app/knowledge/garden/runs", ""},
	{"POST", "/api/v1/lado/projects/app/knowledge/archive/old-map/restore", `{"revision":2}`},
}

func TestLadoAPI_KnowledgeGardenRoutesAnswerNotImplementedWithoutAService(t *testing.T) {
	srv := newLadoTestServer(t, httpd.APIDeps{})
	for _, route := range gardenRoutes {
		body, status, _ := doRequest(t, srv, route.method, route.path, route.body)
		if status != http.StatusNotImplemented {
			t.Fatalf("%s %s status = %d, body %s", route.method, route.path, status, body)
		}
	}
}

func TestLadoAPI_GetKnowledgeListsArchivedNotesAndTheGarden(t *testing.T) {
	ended := knowledgeT0.Add(time.Hour)
	svc := &fakeLadoKnowledge{index: ladoknowledge.Index{ProjectID: "app", Dir: "/k/app"}}
	svc.archivedList = []domain.LadoKnowledgeArchived{{
		Slug: "old-map", Title: "옛 지도", Kind: domain.LadoKnowledgeMap, Revision: 3, ArchivedAt: knowledgeT0,
		ArchivedBy: "app-1", Reason: "area-map 에 합쳤다.", SupersededBy: "area-map",
	}}
	svc.garden = ladoknowledge.GardenView{
		Settings: domain.DefaultLadoKnowledgeGardenSettings(),
		Active: &ladoknowledge.GardenRun{
			ID: "r2", Trigger: ladoknowledge.GardenTriggerManual, State: ladoknowledge.GardenStateRunning, RequestedAt: ended,
			MaxChanges: 50, Attempts: 1, SessionID: "app-g", StartedAt: ended,
			Changes: []ladoknowledge.GardenChange{
				{Slug: "a", Action: domain.LadoGardenArchive, At: ended},
				{Slug: "b", Action: domain.LadoGardenArchive, At: ended},
				{Slug: "c", Action: domain.LadoGardenConfirm, At: ended},
			},
		},
		Runs: []ladoknowledge.GardenRun{
			{
				ID: "r1", Trigger: ladoknowledge.GardenTriggerIndexOverflow, State: ladoknowledge.GardenStateDone, RequestedAt: knowledgeT0,
				EndedAt: ended, MaxChanges: 50, HasReport: true,
				Counts: map[domain.LadoKnowledgeGardenAction]int{domain.LadoGardenMerge: 2, domain.LadoGardenUpdate: 1},
			},
			{ID: "r0", Trigger: ladoknowledge.GardenTriggerNoteCount, State: ladoknowledge.GardenStateNothingToDo, RequestedAt: knowledgeT0, EndedAt: knowledgeT0},
		},
		LastReport: &ladoknowledge.GardenReport{
			RunID: "r1", State: ladoknowledge.GardenStateDone, SessionID: "app-g0", At: ended, Summary: "합쳤다.",
			Notes: []ladoknowledge.GardenReportNote{
				{Note: "part-a-map", Action: domain.LadoGardenMerge, Into: "area-map", Reason: "같은 영역", At: ended},
				{Note: "area-map", Action: domain.LadoGardenKeep},
			},
		},
	}
	srv := newLadoTestServer(t, httpd.APIDeps{LadoKnowledge: svc})

	body, status, _ := doRequest(t, srv, "GET", "/api/v1/lado/projects/app/knowledge", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, body %s", status, body)
	}
	got := decodeLadoJSON[controllers.LadoKnowledgeResponse](t, body)
	if len(got.Archived) != 1 {
		t.Fatalf("archived = %+v", got.Archived)
	}
	if a := got.Archived[0]; a.Slug != "old-map" || a.Title != "옛 지도" || a.Kind != "map" || a.Revision != 3 || !a.ArchivedAt.Equal(knowledgeT0) ||
		a.ArchivedBy != "app-1" || a.Reason != "area-map 에 합쳤다." || a.SupersededBy != "area-map" {
		t.Fatalf("archived[0] = %+v", a)
	}
	g := got.Garden
	if !g.Settings.Enabled || g.Settings.NoteRatio != 80 || g.Settings.StaleCount != 30 || !g.Settings.IndexOverflow || g.Settings.MaxChanges != 50 || g.Settings.MinIntervalHours != 24 {
		t.Fatalf("settings = %+v", g.Settings)
	}
	// An active run counts the changes LADO recorded so far.
	if a := g.Active; a == nil || a.ID != "r2" || a.State != "running" || a.SessionID != "app-g" || a.StartedAt == nil || a.EndedAt != nil ||
		a.Counts != (controllers.LadoKnowledgeGardenCountsResponse{Archive: 2, Confirm: 1}) {
		t.Fatalf("active = %+v", g.Active)
	}
	if len(g.Runs) != 2 || g.Runs[0].ID != "r1" || !g.Runs[0].HasReport || g.Runs[0].Trigger != "index_overflow" ||
		g.Runs[0].Counts != (controllers.LadoKnowledgeGardenCountsResponse{Merge: 2, Update: 1}) || g.Runs[1].State != "nothing_to_do" || g.Runs[1].StartedAt != nil {
		t.Fatalf("runs = %+v", g.Runs)
	}
	rep := g.LastReport
	if rep == nil || rep.RunID != "r1" || rep.Summary != "합쳤다." || len(rep.Notes) != 2 {
		t.Fatalf("last report = %+v", rep)
	}
	if n := rep.Notes[0]; n.Note != "part-a-map" || n.Action != "merge" || n.Into != "area-map" || n.Reason != "같은 영역" || n.At == nil {
		t.Fatalf("report note = %+v", n)
	}
	if n := rep.Notes[1]; n.Action != "keep" || n.Reason != "" || n.At != nil {
		t.Fatalf("kept note = %+v", n)
	}

	// Without archived notes or runs the lists are empty, not null.
	var raw map[string]any
	svc.archivedList, svc.garden = nil, ladoknowledge.GardenView{Settings: domain.DefaultLadoKnowledgeGardenSettings()}
	body, _, _ = doRequest(t, srv, "GET", "/api/v1/lado/projects/app/knowledge", "")
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	garden, _ := raw["garden"].(map[string]any)
	if _, ok := raw["archived"].([]any); !ok || garden == nil {
		t.Fatalf("empty GET = %s", body)
	}
	if _, ok := garden["runs"].([]any); !ok || garden["active"] != nil || garden["lastReport"] != nil {
		t.Fatalf("empty garden = %s", body)
	}

	svc.listErr = apierr.Internal(ladoknowledge.CodeFailed, "unreadable")
	body, status, _ = doRequest(t, srv, "GET", "/api/v1/lado/projects/app/knowledge", "")
	wantLadoErrorCode(t, body, status, http.StatusInternalServerError, ladoknowledge.CodeFailed)
}

func TestLadoAPI_KnowledgeGardenRoutesPassTheRequest(t *testing.T) {
	entry := domain.LadoKnowledgeEntry{Slug: "old-map", Title: "옛 지도", Kind: domain.LadoKnowledgeMap, Revision: 3, UpdatedAt: knowledgeT0, Author: "app-1", State: domain.LadoKnowledgeFresh}
	archived := domain.LadoKnowledgeArchived{Slug: "old-map", Revision: 2, ArchivedAt: knowledgeT0, ArchivedBy: "app-1", Reason: "Replaced.", SupersededBy: "area-map"}
	svc := &fakeLadoKnowledge{entry: entry}
	svc.archivedOne = archived
	svc.mergeResult = ladoknowledge.MergeResult{
		Note: domain.LadoKnowledgeEntry{Slug: "area-map", Revision: 5, Author: "app-1"},
		Archived: []domain.LadoKnowledgeArchived{
			{Slug: "part-a-map", Revision: 2, Reason: "area-map 에 합쳤다.", SupersededBy: "area-map"},
			{Slug: "part-b-map", Revision: 1, Reason: "area-map 에 합쳤다.", SupersededBy: "area-map"},
		},
	}
	svc.run = ladoknowledge.GardenRun{ID: "r1", Trigger: ladoknowledge.GardenTriggerManual, State: ladoknowledge.GardenStateDone, RequestedAt: knowledgeT0,
		Counts: map[domain.LadoKnowledgeGardenAction]int{domain.LadoGardenRestore: 1}}
	srv := newLadoTestServer(t, httpd.APIDeps{LadoKnowledge: svc})

	do := func(r gardenRoute) []byte {
		t.Helper()
		body, status, _ := doRequest(t, srv, r.method, r.path, r.body)
		if status != http.StatusOK {
			t.Fatalf("%s %s status = %d, body %s", r.method, r.path, status, body)
		}
		return body
	}

	body := do(gardenRoutes[0])
	if in := svc.archiveIn; in.SessionID != "app-1" || in.Slug != "old-map" || in.BaseRevision != 2 || in.Reason != "Replaced." || in.SupersededBy != "area-map" {
		t.Fatalf("archive input = %+v", in)
	}
	if got := decodeLadoJSON[controllers.LadoKnowledgeArchivedResponse](t, body); got.Slug != "old-map" || got.Revision != 2 || got.SupersededBy != "area-map" || got.Reason != "Replaced." {
		t.Fatalf("archive response = %+v", got)
	}

	body = do(gardenRoutes[1])
	if in := svc.restoreIn; in.SessionID != "app-1" || in.Slug != "old-map" || in.BaseRevision != 2 {
		t.Fatalf("restore input = %+v", in)
	}
	if got := decodeLadoJSON[controllers.LadoKnowledgeNoteResponse](t, body); got.Slug != "old-map" || got.Revision != 3 || got.State != "fresh" {
		t.Fatalf("restore response = %+v", got)
	}

	do(gardenRoutes[2])
	if in := svc.confirmIn; in.SessionID != "app-1" || in.Slug != "area-map" || in.BaseRevision != 5 {
		t.Fatalf("confirm input = %+v", in)
	}

	body = do(gardenRoutes[3])
	in := svc.mergeIn
	if in.SessionID != "app-1" || in.Into != "area-map" || in.BaseRevision == nil || *in.BaseRevision != 4 || string(in.Content) != "note" ||
		len(in.From) != 2 || in.From[0] != (domain.LadoKnowledgeRevisionRef{Slug: "part-a-map", Revision: 2}) || in.From[1] != (domain.LadoKnowledgeRevisionRef{Slug: "part-b-map", Revision: 1}) {
		t.Fatalf("merge input = %+v", in)
	}
	if got := decodeLadoJSON[controllers.LadoKnowledgeMergeResponse](t, body); got.Note.Slug != "area-map" || got.Note.Revision != 5 || len(got.Archived) != 2 || got.Archived[1].Slug != "part-b-map" {
		t.Fatalf("merge response = %+v", got)
	}
	// A new into note leaves baseRevision out.
	do(gardenRoute{"POST", "/api/v1/lado/knowledge/merges", `{"sessionId":"app-1","into":"area-map","from":[{"slug":"a","revision":1}],"content":"note"}`})
	if svc.mergeIn.BaseRevision != nil {
		t.Fatalf("new into note got base %d", *svc.mergeIn.BaseRevision)
	}

	body = do(gardenRoutes[4])
	if svc.reportFrom != "app-g" || svc.report != "summary: x\nchanges: []\n" {
		t.Fatalf("report from %q: %q", svc.reportFrom, svc.report)
	}
	if got := decodeLadoJSON[controllers.LadoKnowledgeGardenRunResponse](t, body); got.ID != "r1" || got.State != "done" || got.Counts.Restore != 1 {
		t.Fatalf("report response = %+v", got)
	}

	body = do(gardenRoutes[5])
	want := domain.LadoKnowledgeGardenSettings{Enabled: false, NoteRatio: 90, StaleCount: 40, IndexOverflow: false, MaxChanges: 20, MinIntervalHours: 48}
	if svc.gotProject != "app" || svc.settingsIn != want {
		t.Fatalf("settings for %q = %+v", svc.gotProject, svc.settingsIn)
	}
	if got := decodeLadoJSON[controllers.LadoKnowledgeGardenSettingsResponse](t, body); got.NoteRatio != 90 || got.Enabled || got.MinIntervalHours != 48 {
		t.Fatalf("settings response = %+v", got)
	}

	// "Tidy now" is the owner's manual trigger; a body is ignored.
	svc.gotProject = ""
	do(gardenRoutes[6])
	if svc.gotProject != "app" || svc.trigger != ladoknowledge.GardenTriggerManual {
		t.Fatalf("run for %q, trigger %q", svc.gotProject, svc.trigger)
	}

	svc.gotProject = ""
	body = do(gardenRoutes[7])
	if svc.gotProject != "app" || svc.ownerSlug != "old-map" || svc.ownerVersion != 2 {
		t.Fatalf("owner restore %q %q %d", svc.gotProject, svc.ownerSlug, svc.ownerVersion)
	}
	if got := decodeLadoJSON[controllers.LadoKnowledgeNoteResponse](t, body); got.Revision != 3 {
		t.Fatalf("owner restore response = %+v", got)
	}
}

func TestLadoAPI_KnowledgeGardenRoutesValidateTheBody(t *testing.T) {
	svc := &fakeLadoKnowledge{}
	srv := newLadoTestServer(t, httpd.APIDeps{LadoKnowledge: svc})
	const (
		archive  = "/api/v1/lado/knowledge/notes/old-map/archive"
		restore  = "/api/v1/lado/knowledge/notes/old-map/restore"
		confirm  = "/api/v1/lado/knowledge/notes/old-map/confirm"
		merges   = "/api/v1/lado/knowledge/merges"
		report   = "/api/v1/lado/knowledge/garden/report"
		garden   = "/api/v1/lado/projects/app/knowledge/garden"
		ownerRes = "/api/v1/lado/projects/app/knowledge/archive/old-map/restore"
	)
	big := strings.Repeat("a", 600<<10)
	for _, tc := range []struct {
		name, method, path, body, code, field string
	}{
		{"archive without session", "POST", archive, `{"baseRevision":2,"reason":"x"}`, ladoknowledge.CodeInvalidNote, "sessionId"},
		{"archive without base", "POST", archive, `{"sessionId":"app-1","reason":"x"}`, ladoknowledge.CodeInvalidNote, "baseRevision"},
		{"archive base zero", "POST", archive, `{"sessionId":"app-1","baseRevision":0,"reason":"x"}`, ladoknowledge.CodeInvalidNote, "baseRevision"},
		{"archive without reason", "POST", archive, `{"sessionId":"app-1","baseRevision":2,"reason":" \n"}`, ladoknowledge.CodeInvalidNote, "reason"},
		{"archive over the cap", "POST", archive, `{"sessionId":"app-1","baseRevision":2,"reason":"` + big + `"}`, ladoknowledge.CodeInvalidNote, "reason"},
		{"restore without session", "POST", restore, `{"baseRevision":2}`, ladoknowledge.CodeInvalidNote, "sessionId"},
		{"restore without base", "POST", restore, `{"sessionId":"app-1"}`, ladoknowledge.CodeInvalidNote, "baseRevision"},
		{"confirm without base", "POST", confirm, `{"sessionId":"app-1","baseRevision":-1}`, ladoknowledge.CodeInvalidNote, "baseRevision"},
		{"merge without session", "POST", merges, `{"into":"a","from":[{"slug":"b","revision":1}],"content":"x"}`, ladoknowledge.CodeInvalidNote, "sessionId"},
		{"merge without into", "POST", merges, `{"sessionId":"app-1","from":[{"slug":"b","revision":1}],"content":"x"}`, ladoknowledge.CodeInvalidNote, "into"},
		{"merge without from", "POST", merges, `{"sessionId":"app-1","into":"a","from":[],"content":"x"}`, ladoknowledge.CodeInvalidNote, "from"},
		{"merge without content", "POST", merges, `{"sessionId":"app-1","into":"a","from":[{"slug":"b","revision":1}]}`, ladoknowledge.CodeInvalidNote, "content"},
		{"merge over the cap", "POST", merges, `{"sessionId":"app-1","into":"a","from":[{"slug":"b","revision":1}],"content":"` + big + `"}`, ladoknowledge.CodeInvalidNote, "content"},
		{"report without session", "POST", report, `{"content":"x"}`, ladoknowledge.CodeInvalidGarden, "sessionId"},
		{"report without content", "POST", report, `{"sessionId":"app-g","content":""}`, ladoknowledge.CodeInvalidGarden, "content"},
		{"report over the cap", "POST", report, `{"sessionId":"app-g","content":"` + big + `"}`, ladoknowledge.CodeInvalidGarden, "content"},
		{"settings missing a field", "PUT", garden, `{"enabled":true,"noteRatio":80,"staleCount":30,"indexOverflow":true,"maxChanges":50}`, ladoknowledge.CodeInvalidGarden, "minIntervalHours"},
		{"settings missing enabled", "PUT", garden, `{"noteRatio":80,"staleCount":30,"indexOverflow":true,"maxChanges":50,"minIntervalHours":24}`, ladoknowledge.CodeInvalidGarden, "enabled"},
		{"owner restore without revision", "POST", ownerRes, `{}`, ladoknowledge.CodeInvalidNote, "revision"},
	} {
		body, status, _ := doRequest(t, srv, tc.method, tc.path, tc.body)
		wantLadoErrorCode(t, body, status, http.StatusBadRequest, tc.code)
		if got := decodeLadoAPIError(t, body); got.Details["field"] != tc.field {
			t.Fatalf("%s: details = %v, want field %s", tc.name, got.Details, tc.field)
		}
	}
	for _, tc := range []struct{ method, path, body string }{
		{"POST", archive, `{"sessionId":"app-1","baseRevision":2,"reason":"x","project":"other"}`},
		{"POST", restore, `not json`},
		{"POST", confirm, `{"sessionId":"app-1","baseRevision":"2"}`},
		{"POST", merges, `{"sessionId":"app-1","into":"a","from":["b@1"],"content":"x"}`},
		{"POST", report, `{"sessionId":"app-g","content":"x","runId":"r1"}`},
		{"PUT", garden, `{"enabled":"yes"}`},
		{"POST", ownerRes, `{"revision":2,"sessionId":"app-1"}`},
	} {
		body, status, _ := doRequest(t, srv, tc.method, tc.path, tc.body)
		wantLadoErrorCode(t, body, status, http.StatusBadRequest, "INVALID_JSON")
	}
	if len(svc.calls) != 0 {
		t.Fatalf("a refused request reached the service: %v", svc.calls)
	}
}

func TestLadoAPI_KnowledgeGardenRoutesKeepServiceErrorEnvelopes(t *testing.T) {
	svc := &fakeLadoKnowledge{}
	srv := newLadoTestServer(t, httpd.APIDeps{LadoKnowledge: svc})

	// A stale base on archive, restore, confirm and merge carries the
	// current revision (and the slug that changed) for the session to read
	// again.
	svc.err = apierr.Conflict(ladoknowledge.CodeChanged, "changed", map[string]any{"slug": "part-a-map", "currentRevision": 3})
	for _, r := range gardenRoutes[:4] {
		body, status, _ := doRequest(t, srv, r.method, r.path, r.body)
		wantLadoErrorCode(t, body, status, http.StatusConflict, ladoknowledge.CodeChanged)
		if got := decodeLadoAPIError(t, body); got.Details["currentRevision"] != float64(3) || got.Details["slug"] != "part-a-map" {
			t.Fatalf("%s CHANGED details = %v", r.path, got.Details)
		}
	}
	for _, tc := range []struct {
		route  gardenRoute
		err    *apierr.Error
		status int
	}{
		{gardenRoutes[0], apierr.Conflict(ladoknowledge.CodeReadOnly, "critic", nil), http.StatusConflict},
		{gardenRoutes[0], apierr.Conflict(ladoknowledge.CodeGardenLimit, "limit", map[string]any{"maxChanges": 50}), http.StatusConflict},
		{gardenRoutes[1], apierr.Conflict(ladoknowledge.CodeExists, "exists", nil), http.StatusConflict},
		{gardenRoutes[2], apierr.Conflict(ladoknowledge.CodeUncheckable, "workspace", nil), http.StatusConflict},
		{gardenRoutes[2], apierr.Invalid(ladoknowledge.CodeInvalidNote, "not in base", map[string]any{"field": "sources"}), http.StatusBadRequest},
		{gardenRoutes[3], apierr.Invalid(ladoknowledge.CodeSecret, "secret", nil), http.StatusBadRequest},
		{gardenRoutes[3], apierr.NotFound(ladoknowledge.CodeSessionNotFound, "Session not found"), http.StatusNotFound},
		{gardenRoutes[4], apierr.Conflict(ladoknowledge.CodeGardenClosed, "closed", nil), http.StatusConflict},
		{gardenRoutes[4], apierr.Invalid(ladoknowledge.CodeInvalidGarden, "bad report", map[string]any{"field": "changes"}), http.StatusBadRequest},
		{gardenRoutes[5], apierr.Invalid(ladoknowledge.CodeInvalidGarden, "noteRatio is 50 to 100", map[string]any{"field": "noteRatio"}), http.StatusBadRequest},
		{gardenRoutes[6], apierr.Conflict(ladoknowledge.CodeForeign, "foreign", map[string]any{"ownerPath": "/src/other"}), http.StatusConflict},
		{gardenRoutes[6], apierr.NotFound(ladoknowledge.CodeProjectNotFound, "no project"), http.StatusNotFound},
		{gardenRoutes[7], apierr.Conflict(ladoknowledge.CodeExists, "exists", nil), http.StatusConflict},
	} {
		svc.err = tc.err
		body, status, _ := doRequest(t, srv, tc.route.method, tc.route.path, tc.route.body)
		wantLadoErrorCode(t, body, status, tc.status, tc.err.Code)
	}
}

// TestLadoAPI_KnowledgeGardenRoutesWithTheRealService archives a note over
// the real store, lists it, refuses a stale base without changing a file,
// restores it for the owner, sets the gardener and asks it to run with
// nothing to do.
func TestLadoAPI_KnowledgeGardenRoutesWithTheRealService(t *testing.T) {
	state, projectDir := t.TempDir(), t.TempDir()
	store := &knowledgeStore{
		projects: map[string]domain.ProjectRecord{"app": {ID: "app", Path: projectDir}},
		sessions: map[domain.SessionID]domain.SessionRecord{
			"app-1": {ID: "app-1", ProjectID: "app", Metadata: domain.SessionMetadata{WorkspacePath: projectDir}},
		},
		lado: map[domain.ProjectID]bool{"app": true},
	}
	svc := ladoknowledge.New(ladoknowledge.Options{StateDir: state, Store: store, ClaudeDir: filepath.Join(state, "claude")})
	srv := newLadoTestServer(t, httpd.APIDeps{LadoKnowledge: svc})
	dir := filepath.Join(state, "lado", "knowledge", "app")

	content := "---\ntitle: 옛 지도\nkind: map\n---\n지도.\n"
	data, _ := json.Marshal(map[string]any{"sessionId": "app-1", "content": content})
	if body, status, _ := doRequest(t, srv, "PUT", "/api/v1/lado/knowledge/notes/old-map", string(data)); status != http.StatusOK {
		t.Fatalf("write status = %d, body %s", status, body)
	}

	// A stale base changes nothing.
	body, status, _ := doRequest(t, srv, "POST", "/api/v1/lado/knowledge/notes/old-map/archive", `{"sessionId":"app-1","baseRevision":2,"reason":"낡았다."}`)
	wantLadoErrorCode(t, body, status, http.StatusConflict, ladoknowledge.CodeChanged)
	if _, err := os.Stat(filepath.Join(dir, "notes", "old-map.md")); err != nil {
		t.Fatalf("a refused archive moved the note: %v", err)
	}

	body, status, _ = doRequest(t, srv, "POST", "/api/v1/lado/knowledge/notes/old-map/archive", `{"sessionId":"app-1","baseRevision":1,"reason":"낡았다."}`)
	if status != http.StatusOK {
		t.Fatalf("archive status = %d, body %s", status, body)
	}
	if got := decodeLadoJSON[controllers.LadoKnowledgeArchivedResponse](t, body); got.Slug != "old-map" || got.Revision != 1 || got.Reason != "낡았다." || got.ArchivedBy != "app-1" {
		t.Fatalf("archived = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "archive", "old-map.r1.md")); err != nil {
		t.Fatalf("archived copy: %v", err)
	}

	body, _, _ = doRequest(t, srv, "GET", "/api/v1/lado/projects/app/knowledge", "")
	got := decodeLadoJSON[controllers.LadoKnowledgeResponse](t, body)
	if len(got.Notes) != 0 || len(got.Archived) != 1 || got.Archived[0].Slug != "old-map" || got.Archived[0].Title != "옛 지도" {
		t.Fatalf("GET after archive: notes %+v, archived %+v", got.Notes, got.Archived)
	}
	if !got.Garden.Settings.Enabled || got.Garden.Settings.MaxChanges != domain.LadoGardenMaxChangesDefault || len(got.Garden.Runs) != 0 {
		t.Fatalf("default garden = %+v", got.Garden)
	}

	body, status, _ = doRequest(t, srv, "POST", "/api/v1/lado/projects/app/knowledge/archive/old-map/restore", `{"revision":1}`)
	if status != http.StatusOK {
		t.Fatalf("owner restore status = %d, body %s", status, body)
	}
	if got := decodeLadoJSON[controllers.LadoKnowledgeNoteResponse](t, body); got.Slug != "old-map" || got.Revision != 2 || got.Author != "api" {
		t.Fatalf("restored = %+v", got)
	}
	// The copy went back to notes/: the archive no longer holds it.
	body, status, _ = doRequest(t, srv, "POST", "/api/v1/lado/projects/app/knowledge/archive/old-map/restore", `{"revision":1}`)
	wantLadoErrorCode(t, body, status, http.StatusConflict, ladoknowledge.CodeChanged)

	body, status, _ = doRequest(t, srv, "PUT", "/api/v1/lado/projects/app/knowledge/garden", `{"enabled":true,"noteRatio":49,"staleCount":30,"indexOverflow":true,"maxChanges":50,"minIntervalHours":24}`)
	wantLadoErrorCode(t, body, status, http.StatusBadRequest, ladoknowledge.CodeInvalidGarden)
	body, status, _ = doRequest(t, srv, "PUT", "/api/v1/lado/projects/app/knowledge/garden", `{"enabled":false,"noteRatio":60,"staleCount":10,"indexOverflow":false,"maxChanges":20,"minIntervalHours":12}`)
	if status != http.StatusOK {
		t.Fatalf("settings status = %d, body %s", status, body)
	}

	// One note with nothing to tidy: the run ends at once.
	body, status, _ = doRequest(t, srv, "POST", "/api/v1/lado/projects/app/knowledge/garden/runs", "")
	if status != http.StatusOK {
		t.Fatalf("run status = %d, body %s", status, body)
	}
	if run := decodeLadoJSON[controllers.LadoKnowledgeGardenRunResponse](t, body); run.State != "nothing_to_do" || run.Trigger != "manual" || run.MaxChanges != 20 || run.EndedAt == nil {
		t.Fatalf("run = %+v", run)
	}
	body, _, _ = doRequest(t, srv, "GET", "/api/v1/lado/projects/app/knowledge", "")
	got = decodeLadoJSON[controllers.LadoKnowledgeResponse](t, body)
	if g := got.Garden; g.Settings.Enabled || g.Settings.NoteRatio != 60 || g.Active != nil || len(g.Runs) != 1 || g.Runs[0].State != "nothing_to_do" {
		t.Fatalf("garden after the run = %+v", g)
	}

	// Only a gardener session reports.
	body, status, _ = doRequest(t, srv, "POST", "/api/v1/lado/knowledge/garden/report", `{"sessionId":"app-1","content":"summary: x\nchanges: []\n"}`)
	wantLadoErrorCode(t, body, status, http.StatusConflict, ladoknowledge.CodeGardenClosed)
}
