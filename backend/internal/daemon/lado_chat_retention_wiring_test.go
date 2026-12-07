package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/daemonmeta"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd"
	"github.com/aoagents/agent-orchestrator/backend/internal/runfile"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoretention"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

func newWiredLadoChatRetention(t *testing.T) (config.Config, *sqlite.Store, *ladoretention.Service) {
	t.Helper()
	cfg := config.Config{DataDir: t.TempDir(), RunFilePath: filepath.Join(t.TempDir(), "running.json")}
	store := sqlitetest.MustOpenAt(t, cfg.DataDir)
	asDatabaseBeforeIncremental(t, cfg.DataDir)
	return cfg, store, wireLadoChatRetention(cfg, store, slog.New(slog.DiscardHandler))
}

// asDatabaseBeforeIncremental turns the test database back to auto_vacuum NONE
// (agent-orchestrator-fork#93). Upstream's migration 20261028124744441 makes a
// new database incremental; these tests read auto_vacuum to see whether a
// compaction ran, so they start from a file of before it.
func asDatabaseBeforeIncremental(t *testing.T, dataDir string) {
	t.Helper()
	raw, err := sql.Open("sqlite", "file:"+filepath.Join(dataDir, "ao.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	// One statement, so the pragma and VACUUM share a connection.
	if _, err := raw.Exec(`PRAGMA auto_vacuum = NONE; VACUUM`); err != nil {
		t.Fatalf("auto_vacuum NONE: %v", err)
	}
}

// TestLadoCompactAtStartup: the start makes the file smaller once when asked,
// with the database the daemon opened, and goes on with the start.
func TestLadoCompactAtStartup(t *testing.T) {
	ctx := context.Background()
	cfg, store, retention := newWiredLadoChatRetention(t)
	autoVacuum := func() int64 {
		t.Helper()
		size, err := store.LadoDBSize(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return size.AutoVacuum
	}
	// A start nobody asked anything of removes what a killed one left.
	left := filepath.Join(cfg.DataDir, "lado-compact")
	if err := os.MkdirAll(left, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := compactLadoDBAtStartup(ctx, cfg, retention); err != nil || autoVacuum() != 0 {
		t.Fatalf("start without a request = %v, auto_vacuum %d", err, autoVacuum())
	}
	if _, err := os.Stat(left); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the left folder: %v", err)
	}
	if _, err := retention.RequestCompact(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := compactLadoDBAtStartup(ctx, cfg, retention); err != nil || autoVacuum() != domain.LadoAutoVacuumIncremental {
		t.Fatalf("start = %v, auto_vacuum %d", err, autoVacuum())
	}
	view, err := retention.View(ctx)
	if err != nil || view.Settings.CompactRequestedAt != nil || view.LastCompact == nil || view.LastCompact.Outcome != domain.LadoRetentionCompleted {
		t.Fatalf("view = %+v, %v", view, err)
	}
	at := view.LastCompact.StartedAt
	if err := compactLadoDBAtStartup(ctx, cfg, retention); err != nil {
		t.Fatal(err)
	}
	if view, err = retention.View(ctx); err != nil || !view.LastCompact.StartedAt.Equal(at) {
		t.Fatalf("the next start did it again: %+v, %v", view.LastCompact, err)
	}
}

// TestLadoCompactAtStartupStopped: a daemon told to end while it makes the
// file smaller gives up at once, keeps the rows and the result, and ends
// instead of starting. The request is gone, so the next start does not try
// again; a daemon told to end before it began ends too.
func TestLadoCompactAtStartupStopped(t *testing.T) {
	cfg, store, retention := newWiredLadoChatRetention(t)
	raw, err := sql.Open("sqlite", "file:"+filepath.Join(cfg.DataDir, "ao.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if _, err := raw.Exec(`CREATE TABLE filler (b BLOB);
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1000)
		INSERT INTO filler SELECT randomblob(100000) FROM n`); err != nil {
		t.Fatal(err)
	}
	if _, err := retention.RequestCompact(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	ctx, end := context.WithCancel(context.Background())
	defer end()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(filepath.Join(cfg.DataDir, "lado-compact")); err == nil {
				end()
			}
			time.Sleep(time.Millisecond)
		}
	}()
	began := time.Now()
	if err := compactLadoDBAtStartup(ctx, cfg, retention); !errors.Is(err, errLadoCompactStopped) || time.Since(began) > 5*time.Second {
		t.Fatalf("start = %v after %v", err, time.Since(began))
	}
	view, err := retention.View(context.Background())
	if err != nil || view.Settings.CompactRequestedAt != nil || view.LastCompact == nil || view.LastCompact.Outcome != domain.LadoRetentionStopped {
		t.Fatalf("view = %+v, %v", view.LastCompact, err)
	}
	var rows int
	if err := raw.QueryRow(`SELECT count(*) FROM filler`).Scan(&rows); err != nil || rows != 1000 || view.DB.AutoVacuum != 0 {
		t.Fatalf("rows %d, auto_vacuum %d, %v", rows, view.DB.AutoVacuum, err)
	}
	if err := store.UpsertProject(context.Background(), domain.ProjectRecord{ID: "p", Path: t.TempDir(), RegisteredAt: time.Now().UTC()}); err != nil {
		t.Fatalf("a write after it: %v", err)
	}
	if err := compactLadoDBAtStartup(context.Background(), cfg, retention); err != nil {
		t.Fatalf("the next start = %v", err)
	}
	if view, err := retention.View(context.Background()); err != nil || view.LastCompact.Outcome != domain.LadoRetentionStopped || view.DB.AutoVacuum != 0 {
		t.Fatalf("the next start compacted: %+v, %v", view.LastCompact, err)
	}
	ended, end2 := context.WithCancel(context.Background())
	end2()
	if err := compactLadoDBAtStartup(ended, cfg, retention); !errors.Is(err, errLadoCompactStopped) {
		t.Fatalf("a daemon told to end before = %v", err)
	}
}

// TestLadoCompactAtStartupBesideAnotherDaemon: a daemon that another one took
// over from while it made the file smaller does not go on starting.
func TestLadoCompactAtStartupBesideAnotherDaemon(t *testing.T) {
	cfg, store, retention := newWiredLadoChatRetention(t)
	other := httptest.NewServer(healthzBody(daemonmeta.ServiceName, os.Getppid()))
	defer other.Close()
	_, port := hostPort(t, other.URL)
	if err := runfile.Write(cfg.RunFilePath, runfile.Info{PID: os.Getppid(), Port: port, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	// Without a request the check before the database was opened stands.
	if err := compactLadoDBAtStartup(context.Background(), cfg, retention); err != nil {
		t.Fatalf("start without a request = %v", err)
	}
	if _, err := retention.RequestCompact(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if err := compactLadoDBAtStartup(context.Background(), cfg, retention); err == nil || !strings.Contains(err.Error(), "another daemon started") {
		t.Fatalf("start beside another daemon = %v", err)
	}
	if runs, err := store.LadoRetentionRuns(context.Background()); err != nil || runs[domain.LadoRetentionRunCompact].Outcome != domain.LadoRetentionCompleted {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
}

// TestWiredLadoChatRetentionOverTheAPI: the API reaches the wired service,
// refuses what deletes without confirm, and the daemon's end stops a clean
// before the store closes.
func TestWiredLadoChatRetentionOverTheAPI(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg, store, retention := newWiredLadoChatRetention(t)
	now := time.Now().UTC()
	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "p", Path: t.TempDir(), RegisteredAt: now}); err != nil {
		t.Fatal(err)
	}
	session, err := store.CreateSession(ctx, domain.SessionRecord{
		ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeChat, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	conversation, err := store.CreateConversation(ctx, "c", domain.ConversationScopeSession, "p", session.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", "file:"+filepath.Join(cfg.DataDir, "ao.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if _, err := raw.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 20000)
		INSERT INTO conversation_provider_events (conversation_id, session_id, method, payload_json, received_at)
		SELECT ?, ?, 'message.delta', '{}', ? FROM n`, conversation.ID, string(session.ID), now.AddDate(0, 0, -20)); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	api := httptest.NewServer(httpd.NewRouterWithControl(config.Config{}, log, nil, httpd.APIDeps{LadoChatRetention: retention}, httpd.ControlDeps{}))
	defer api.Close()
	call := func(method, path, body string, status int) map[string]any {
		t.Helper()
		req, err := http.NewRequestWithContext(context.Background(), method, api.URL+"/api/v1/lado/chat-retention"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		text, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != status {
			t.Fatalf("%s %s = %d %s, want %d", method, path, resp.StatusCode, text, status)
		}
		var out map[string]any
		if err := json.Unmarshal(text, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	if view := call(http.MethodGet, "", "", http.StatusOK); view["enabled"] != false || view["eventDays"] != float64(14) || view["outputDays"] != float64(30) {
		t.Fatalf("view = %v", view)
	}
	for _, refused := range [][3]string{
		{http.MethodPut, "", `{"enabled":true}`},
		{http.MethodPost, "/clean", `{}`},
		{http.MethodPost, "/compact", `{"confirm":false}`},
	} {
		call(refused[0], refused[1], refused[2], http.StatusBadRequest)
	}
	if n := countLadoRetentionRows(t, raw); n != [3]int{20000, 0, 0} {
		t.Fatalf("a refused request changed %v", n)
	}
	// No job runs before the daemon started the service.
	call(http.MethodPost, "/clean", `{"confirm":true}`, http.StatusServiceUnavailable)
	retention.Start(ctx)
	if view := call(http.MethodPost, "/clean", `{"confirm":true}`, http.StatusAccepted); view["job"] == nil {
		t.Fatalf("view = %v", view)
	}
	for deadline := time.Now().Add(10 * time.Second); countLadoRetentionRows(t, raw)[0] == 20000; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the clean does not begin")
		}
	}
	cancel()
	waited := make(chan struct{})
	go func() {
		retention.Wait()
		close(waited)
	}()
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("the clean did not stop with the daemon")
	}
	runs, err := store.LadoRetentionRuns(context.Background())
	if err != nil || runs[domain.LadoRetentionRunClean].Outcome != domain.LadoRetentionStopped {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
	if n := countLadoRetentionRows(t, raw)[0]; n == 0 || int64(20000-n) != runs[domain.LadoRetentionRunClean].EventsDeleted {
		t.Fatalf("%d events are left, the result says %+v", n, runs[domain.LadoRetentionRunClean])
	}
}

// countLadoRetentionRows counts the events, the settings rows and the results.
func countLadoRetentionRows(t *testing.T, raw *sql.DB) (n [3]int) {
	t.Helper()
	if err := raw.QueryRow(`SELECT (SELECT COUNT(*) FROM conversation_provider_events),
		(SELECT COUNT(*) FROM lado_chat_retention), (SELECT COUNT(*) FROM lado_chat_retention_runs)`).Scan(&n[0], &n[1], &n[2]); err != nil {
		t.Fatal(err)
	}
	return n
}
