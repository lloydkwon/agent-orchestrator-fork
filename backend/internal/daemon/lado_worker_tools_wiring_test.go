package daemon

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

// 진짜 세션 관리자가 워커 도구 훅을 채우는지 컴파일 때 본다. 채우지 않으면
// wireLadoWorkerTools 의 형 단언이 조용히 건너뛰어 워커가 줄지 않는다.
var _ ladoWorkerToolsSessions = (*sessionmanager.Manager)(nil)

type workerToolsHookSessions struct {
	tools sessionmanager.LadoWorkerTools
}

func (s *workerToolsHookSessions) SetLadoWorkerTools(tools sessionmanager.LadoWorkerTools) {
	s.tools = tools
}

func TestWireLadoWorkerToolsInstallsTheSettingsSource(t *testing.T) {
	cfg := config.Config{DataDir: t.TempDir()}
	store := sqlitetest.MustOpenAt(t, t.TempDir())
	sessions := &workerToolsHookSessions{}
	tools := wireLadoWorkerTools(cfg, store, sessions, slog.New(slog.DiscardHandler))
	if sessions.tools == nil || sessions.tools != tools {
		t.Fatalf("session manager hook = %v, want the worker tools service", sessions.tools)
	}
	got, err := sessions.tools.Settings(context.Background())
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}
	want := domain.DefaultLadoWorkerToolsSettings()
	if got.Trim != want.Trim || len(got.MCPServers) != len(want.MCPServers) {
		t.Fatalf("default settings = %+v, want %+v", got, want)
	}
	if tools.Path() != filepath.Join(cfg.DataDir, "lado", "worker-tools.json") {
		t.Fatalf("settings path = %q, want under the data dir", tools.Path())
	}

	// A session double without the hook still wires.
	if wireLadoWorkerTools(cfg, store, struct{}{}, slog.New(slog.DiscardHandler)) == nil {
		t.Fatal("wireLadoWorkerTools returned nil without the hook")
	}
}

// The worker tools setting caps what LADO workers get from Claude in Chrome:
// with claude-in-chrome off the allow list, a LADO worker starts without it
// even when the switch for LADO workers is on, and its session state says
// so. Chat sessions keep their own switch.
func TestWireLadoClaudeChromeCapsLadoWorkersByWorkerTools(t *testing.T) {
	cfg := config.Config{DataDir: t.TempDir()}
	store := sqlitetest.MustOpenAt(t, t.TempDir())
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	// Claude in Chrome on for both kinds of session.
	chromeFile := filepath.Join(cfg.DataDir, "lado", "claude-chrome.json")
	if err := os.MkdirAll(filepath.Dir(chromeFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chromeFile, []byte(`{"chatSessions":true,"ladoWorkers":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	tools := wireLadoWorkerTools(cfg, store, struct{}{}, log)
	chrome := wireLadoClaudeChrome(cfg, store, struct{}{}, tools, log)

	worker := domain.SessionRecord{ID: "worker-1", Mode: domain.SessionModeChat, ClientRequestID: "lado:entry-1/1"}
	chat := domain.SessionRecord{ID: "chat-1", Mode: domain.SessionModeChat}
	launch := func(rec domain.SessionRecord) string {
		t.Helper()
		value, ok := chrome.LaunchEnv(rec, domain.HarnessClaudeCode)
		if !ok {
			t.Fatalf("LaunchEnv(%s) not covered", rec.ID)
		}
		return value
	}

	// The default allow list holds claude-in-chrome: the switch decides.
	if got := launch(worker); got != "1" {
		t.Fatalf("LADO worker with claude-in-chrome allowed = %q, want 1", got)
	}
	// Removing it is a narrowing change and needs no proof.
	if _, err := tools.SetSettings(ctx, domain.LadoWorkerToolsSettings{Trim: true, MCPServers: []string{"atuin"}}, nil); err != nil {
		t.Fatalf("SetSettings: %v", err)
	}
	if got := launch(worker); got != "0" {
		t.Fatalf("LADO worker with claude-in-chrome left out = %q, want 0", got)
	}
	if got := launch(chat); got != "1" {
		t.Fatalf("chat session = %q, want 1: the cap is for LADO workers only", got)
	}

	// Without the worker tools service there is no cap.
	uncapped := wireLadoClaudeChrome(cfg, store, struct{}{}, nil, log)
	if value, _ := uncapped.LaunchEnv(worker, domain.HarnessClaudeCode); value != "1" {
		t.Fatalf("LADO worker without a cap = %q, want 1", value)
	}
}
