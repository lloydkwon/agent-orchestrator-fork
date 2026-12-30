package daemon

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/caller"
	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
	"github.com/aoagents/agent-orchestrator/backend/internal/lifecycle"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/orchestratorevent"
	reportsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/report"
	sessionsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/session"
	settingssvc "github.com/aoagents/agent-orchestrator/backend/internal/service/settings"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

// Orchestrator V2 stays off in the LADO fork (#108): a V2 another build saved
// reads as V1 everywhere, and switching to it is refused and saves nothing.
func TestOrchestratorModeIsV1WhateverIsSaved(t *testing.T) {
	ctx := context.Background()
	store := sqlitetest.MustOpenAt(t, t.TempDir())
	svc := settingssvc.New(settingsStore{store: store}, nil, settingssvc.Offering{}, nil)
	changed := 0
	svc.SetOrchestratorModeChanged(func(context.Context, domain.OrchestratorMode) { changed++ })
	router := chi.NewRouter()
	(&controllers.SettingsController{Svc: svc}).Register(router)
	call := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		var got map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s %s: %v in %q", method, path, err, w.Body.String())
		}
		return w.Code, got
	}
	saved := func() domain.OrchestratorMode {
		t.Helper()
		row, err := store.GetAppSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return row.OrchestratorMode
	}

	for _, mode := range []domain.OrchestratorMode{domain.OrchestratorModeV1, domain.OrchestratorModeV2} {
		if err := store.SetOrchestratorMode(ctx, mode, time.Now()); err != nil {
			t.Fatal(err)
		}
		if got := svc.OrchestratorMode(ctx); got != domain.OrchestratorModeV1 {
			t.Fatalf("OrchestratorMode with %s saved = %s, want v1", mode, got)
		}
		if got, err := svc.LoadOrchestratorMode(ctx); err != nil || got != domain.OrchestratorModeV1 {
			t.Fatalf("LoadOrchestratorMode with %s saved = %s, %v, want v1", mode, got, err)
		}
		if code, got := call(http.MethodGet, "/settings", ""); code != http.StatusOK || got["orchestratorMode"] != "v1" {
			t.Fatalf("GET /settings with %s saved = %d %v, want v1", mode, code, got["orchestratorMode"])
		}
		if code, got := call(http.MethodPatch, "/settings/chat-hibernation", `{"enabled":false}`); code != http.StatusOK || got["orchestratorMode"] != "v1" {
			t.Fatalf("PATCH chat-hibernation with %s saved = %d %v, want v1", mode, code, got["orchestratorMode"])
		}
		code, got := call(http.MethodPatch, "/settings/orchestrator-mode", `{"mode":"v2"}`)
		if code != http.StatusConflict || got["code"] != "LADO_ORCHESTRATOR_V2_UNSUPPORTED" {
			t.Fatalf("PATCH v2 with %s saved = %d %v, want a 409", mode, code, got)
		}
		if saved() != mode || changed != 0 {
			t.Fatalf("after the refusal: saved %s and %d change callbacks, want %s and none", saved(), changed, mode)
		}
	}

	if code, got := call(http.MethodPatch, "/settings/orchestrator-mode", `{"mode":"v3"}`); code != http.StatusBadRequest {
		t.Fatalf("PATCH v3 = %d %v, want 400", code, got)
	}
	if code, got := call(http.MethodPatch, "/settings/orchestrator-mode", `{"mode":"v1"}`); code != http.StatusOK || got["orchestratorMode"] != "v1" {
		t.Fatalf("PATCH v1 = %d %v, want 200 v1", code, got)
	}
	if saved() != domain.OrchestratorModeV1 {
		t.Fatalf("saved after PATCH v1 = %s", saved())
	}
}

type countingRoutineWorkers struct{ started int }

func (w *countingRoutineWorkers) Start(context.Context, domain.ProjectID, domain.SessionID, domain.OrchestratorRoutine, domain.RoutineDue) (domain.SessionID, error) {
	w.started++
	return "proj-routine", nil
}
func (*countingRoutineWorkers) Stop(context.Context, domain.SessionID) error   { return nil }
func (*countingRoutineWorkers) Remove(context.Context, domain.SessionID) error { return nil }

// A routine starts a worker without LADO's queue. The pinned mode keeps the
// loop from running any; the unpinned one shows the routine was really due.
func TestRoutineWorkersNeverStartWhateverModeIsSaved(t *testing.T) {
	ctx := context.Background()
	store := sqlitetest.MustOpenAt(t, t.TempDir())
	now := time.Date(2026, 12, 24, 9, 0, 30, 0, time.UTC)
	config := domain.ProjectConfig{Routines: []domain.OrchestratorRoutine{{
		ID: "rt_brief", Name: "Brief", Schedule: "0 9 * * *", Instruction: "report", CreatedAt: now.Add(-48 * time.Hour),
	}}}
	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "proj", Path: t.TempDir(), RegisteredAt: now, Config: config}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateSession(ctx, domain.SessionRecord{
		ProjectID: "proj", Kind: domain.KindOrchestrator, Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeChat,
		Activity: domain.Activity{State: domain.ActivityIdle, LastActivityAt: now}, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetOrchestratorMode(ctx, domain.OrchestratorModeV2, now); err != nil {
		t.Fatal(err)
	}
	svc := settingssvc.New(settingsStore{store: store}, nil, settingssvc.Offering{}, nil)
	handle := func(context.Context, domain.OrchestratorEvent) error { return nil }
	started := func(mode func(context.Context) domain.OrchestratorMode) int {
		t.Helper()
		workers := &countingRoutineWorkers{}
		loop := orchestratorevent.NewHealthLoop(store, handle, mode, func() time.Time { return now }, nil)
		loop.SetRoutineWorkers(workers)
		if err := loop.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		return workers.started
	}
	if got := started(svc.OrchestratorMode); got != 0 {
		t.Fatalf("routine workers started = %d, want none", got)
	}
	if got := started(func(context.Context) domain.OrchestratorMode { return domain.OrchestratorModeV2 }); got != 1 {
		t.Fatalf("routine workers started without the pin = %d, want 1", got)
	}
}

// The guards upstream runs only in Orchestrator V2 read the mode through the
// settings service, as daemon.go wires them, so a saved V2 switches none on: a
// worker keeps the reports LADO's instructions teach, and no agent is refused
// a route for V2's reason. Each case runs again with the saved mode read as it
// is, which shows V2 would refuse it.
func TestV2GuardsStayOffWhateverModeIsSaved(t *testing.T) {
	ctx := context.Background()
	store := sqlitetest.MustOpenAt(t, t.TempDir())
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "proj", Path: t.TempDir(), RegisteredAt: now}); err != nil {
		t.Fatal(err)
	}
	session := func(kind domain.SessionKind, parent domain.SessionID) domain.SessionID {
		t.Helper()
		rec, err := store.CreateSession(ctx, domain.SessionRecord{
			ProjectID: "proj", Kind: kind, ParentSessionID: parent, Harness: domain.HarnessClaudeCode,
			Activity: domain.Activity{State: domain.ActivityIdle, LastActivityAt: now}, CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		return rec.ID
	}
	orchestrator := session(domain.KindOrchestrator, "")
	worker := session(domain.KindWorker, orchestrator)
	if err := store.SetOrchestratorMode(ctx, domain.OrchestratorModeV2, now); err != nil {
		t.Fatal(err)
	}
	pinned := settingssvc.New(settingsStore{store: store}, nil, settingssvc.Offering{}, nil)
	savedLoad := func(ctx context.Context) (domain.OrchestratorMode, error) {
		row, err := store.GetAppSettings(ctx)
		return row.OrchestratorMode, err
	}
	saved := func(ctx context.Context) domain.OrchestratorMode {
		mode, _ := savedLoad(ctx)
		return mode
	}

	log := slog.New(slog.DiscardHandler)
	sessions := sessionsvc.New(sessionmanager.New(sessionmanager.Deps{
		Runtime: promptRuntime{}, Agents: &promptAgent{}, Workspace: promptWorkspace{}, Store: store,
		Lifecycle: lifecycle.New(store, &captureMessenger{}),
		DataDir:   t.TempDir(), LookPath: func(string) (string, error) { return "/usr/bin/true", nil },
	}), store)
	refusal := func(mode func(context.Context) domain.OrchestratorMode, load func(context.Context) (domain.OrchestratorMode, error), from domain.SessionID, method, path string) string {
		t.Helper()
		router := httpd.NewRouterWithControl(config.Config{}, log, nil, httpd.APIDeps{
			Sessions: sessions, OrchestratorMode: mode, LoadOrchestratorMode: load,
		}, httpd.ControlDeps{})
		req := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader("{}"))
		req.Header.Set(caller.Header, string(from))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		var got struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		return got.Code
	}
	for _, tc := range []struct {
		name         string
		from         domain.SessionID
		method, path string
		v2Refusal    string
	}{
		{"a worker starting a session", worker, http.MethodPost, "/api/v1/sessions", "ORCHESTRATOR_ONLY"},
		{"a worker setting a follow-up", worker, http.MethodPost, "/api/v1/sessions/" + string(worker) + "/follow-ups", "ORCHESTRATOR_ONLY"},
		{"an agent adding a project", orchestrator, http.MethodPost, "/api/v1/projects", "PROJECT_ADMIN_USER_ONLY"},
		{"an orchestrator listing automations", orchestrator, http.MethodGet, "/api/v1/automations", "AUTOMATIONS_NOT_FOR_ORCHESTRATOR"},
	} {
		if got := refusal(pinned.OrchestratorMode, pinned.LoadOrchestratorMode, tc.from, tc.method, tc.path); got == tc.v2Refusal {
			t.Errorf("%s with V2 saved was refused as %s", tc.name, got)
		}
		if got := refusal(saved, savedLoad, tc.from, tc.method, tc.path); got != tc.v2Refusal {
			t.Errorf("%s with the saved mode read as it is = %q, want %s", tc.name, got, tc.v2Refusal)
		}
	}

	checkpoint := func(mode func(context.Context) domain.OrchestratorMode) error {
		reports := reportsvc.New(reportsvc.Deps{Store: store, Mode: mode, Orchestrated: func(context.Context, domain.ProjectID) bool { return true }})
		_, err := reports.Create(ctx, reportsvc.CreateInput{SessionID: worker, State: domain.ReportCheckpoint, Note: "halfway"})
		return err
	}
	if err := checkpoint(pinned.OrchestratorMode); err != nil {
		t.Errorf("a worker's checkpoint report with V2 saved: %v", err)
	}
	if err := checkpoint(saved); err == nil {
		t.Error("a worker's checkpoint report with the saved mode read as it is was taken, want V2's refusal")
	}
}
