package daemon

import (
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

type chromeHookSessions struct {
	chrome sessionmanager.LadoClaudeChrome
}

func (s *chromeHookSessions) SetLadoClaudeChrome(chrome sessionmanager.LadoClaudeChrome) {
	s.chrome = chrome
}

func TestWireLadoClaudeChromeInstallsTheLaunchSource(t *testing.T) {
	cfg := config.Config{DataDir: t.TempDir()}
	store := sqlitetest.MustOpenAt(t, t.TempDir())
	sessions := &chromeHookSessions{}
	chrome := wireLadoClaudeChrome(cfg, store, sessions, nil, slog.New(slog.DiscardHandler))
	if sessions.chrome == nil || sessions.chrome != chrome {
		t.Fatalf("session manager hook = %v, want the Chrome service", sessions.chrome)
	}
	rec := domain.SessionRecord{ID: "s-1", Mode: domain.SessionModeChat}
	if value, ok := sessions.chrome.LaunchEnv(rec, domain.HarnessClaudeCode); value != "1" || !ok {
		t.Fatalf("default launch value = %q, %v; want 1", value, ok)
	}

	// A session double without the hook still wires.
	if wireLadoClaudeChrome(cfg, store, struct{}{}, nil, slog.New(slog.DiscardHandler)) == nil {
		t.Fatal("wireLadoClaudeChrome returned nil without the hook")
	}
}

// 원본의 Claude in Chrome 설정이 바뀌어도 세션을 다시 띄우지 않는다(#108).
// 동기화가 원본의 배선을 다시 붙이면 여기서 드러난다.
func TestDaemonDoesNotRestartChatsForUpstreamsClaudeInChrome(t *testing.T) {
	src, err := os.ReadFile("daemon.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range []string{".RefreshClaudeInChrome(", ".SetClaudeInChromeObserver("} {
		if strings.Contains(string(src), call) {
			t.Errorf("daemon.go calls %s...): upstream's choice would restart open chats", call)
		}
	}
	if !strings.Contains(string(src), ".SetClaudeInChrome(") {
		t.Error("daemon.go no longer wires upstream's Claude in Chrome choice; check this test")
	}
}
