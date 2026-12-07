package daemon

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoknowledge"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

// The gate wireLado installs reads the knowledge store's gardener runs
// (issue #113): a gardener's spawn is granted only while its project's run
// starts that attempt, and the gardener's session then runs read-only.
func TestWireLadoGatesKnowledgeGardenersOnTheirRun(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DataDir: t.TempDir(), StateDir: t.TempDir()}
	store := sqlitetest.MustOpen(t)
	at := time.Now().UTC().Truncate(time.Second)
	repo := ladoGardenRepo(t)
	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "mer", Path: repo, RegisteredAt: at, Config: domain.ProjectConfig{DefaultBranch: "main"}}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if _, err := store.SetLadoMode(ctx, "mer", true, at); err != nil {
		t.Fatalf("turn LADO mode on: %v", err)
	}
	writer, err := store.CreateSession(ctx, domain.SessionRecord{ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		Metadata: domain.SessionMetadata{WorkspacePath: repo}, CreatedAt: at, UpdatedAt: at})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	knowledge := newLadoKnowledge(cfg, store, "", slog.New(slog.DiscardHandler))
	// Three notes of one slug prefix give the gardener a work list.
	for _, slug := range []string{"log-watch-a", "log-watch-b", "log-watch-c"} {
		content := "---\ntitle: 로그 감시 " + slug + "\nkind: map\n---\n\n본문\n"
		if _, err := knowledge.Write(ctx, ladoknowledge.WriteInput{SessionID: writer.ID, Slug: slug, Content: []byte(content)}); err != nil {
			t.Fatalf("write %s: %v", slug, err)
		}
	}
	sessions := &ladoGateSink{}
	wireLado(store, sessions, &ladoGateSink{}, knowledge, nil)
	gate := sessions.gate.(interface {
		ports.WorkGate
		ReadOnlySession(context.Context, domain.SessionID) bool
	})

	run, err := knowledge.RequestGardenRun(ctx, "mer", ladoknowledge.GardenTriggerManual)
	if err != nil || run.State != ladoknowledge.GardenStateRequested {
		t.Fatalf("request a run = %+v, %v; want a requested run", run, err)
	}
	spawn := func(attempt int) error {
		id := domain.LadoGardenerClientRequestID("mer", run.ID, attempt)
		return gate.AuthorizeSpawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, ClientRequestID: id, ClientRequestHash: domain.LadoGardenerHash(id)})
	}
	wantRefused := func(what string, err error) {
		t.Helper()
		var apiErr *apierr.Error
		if !errors.As(err, &apiErr) || apiErr.Code != "LADO_GARDENER_REQUIRED" {
			t.Fatalf("%s = %v, want LADO_GARDENER_REQUIRED", what, err)
		}
	}
	wantRefused("gardener spawn before its attempt began", spawn(1))

	attempt, err := knowledge.BeginGardenAttempt(ctx, "mer", run.ID)
	if err != nil || attempt != 1 {
		t.Fatalf("begin attempt = %d, %v", attempt, err)
	}
	if err := spawn(attempt); err != nil {
		t.Fatalf("gardener spawn of the starting attempt = %v, want granted", err)
	}
	wantRefused("gardener spawn of another attempt", spawn(attempt+1))

	id := domain.LadoGardenerClientRequestID("mer", run.ID, attempt)
	gardener, err := store.CreateSession(ctx, domain.SessionRecord{ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		ClientRequestID: id, ClientRequestHash: domain.LadoGardenerHash(id), CreatedAt: at, UpdatedAt: at})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if !gate.ReadOnlySession(ctx, gardener.ID) {
		t.Fatal("the gardener's session is not read-only")
	}
	if err := knowledge.StartGardenRun(ctx, "mer", run.ID, gardener.ID, ladoknowledge.GardenAgent{}); err != nil {
		t.Fatalf("start the run: %v", err)
	}
	wantRefused("gardener spawn after the session started", spawn(attempt))
}

// ladoGardenRepo is a repository with one commit on main and origin/main.
func ladoGardenRepo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "mer")
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main", dir)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# mer\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("-C", dir, "add", "-A")
	run("-C", dir, "-c", "user.name=LADO", "-c", "user.email=lado@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "start")
	run("-C", dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	return dir
}
