package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/orchestratorevent"
	settingssvc "github.com/aoagents/agent-orchestrator/backend/internal/service/settings"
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
