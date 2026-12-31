package daemon

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ladoheavy"
	reviewcore "github.com/aoagents/agent-orchestrator/backend/internal/review"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/ladoblob"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

// LADO fork (#118): every wire of the heavy run turn fails quietly when it is
// missing, so each is checked here: the daemon's own environment, the session
// manager's source of plan commands, the policy file at start and on every
// watch pass, and the board the watch and the queue read.

// ladoHeavySink stands for the session manager and keeps the source of a
// worker's plan test commands.
type ladoHeavySink struct {
	ladoWatchSink
	heavy sessionmanager.LadoHeavyCommands
}

func (s *ladoHeavySink) SetLadoHeavy(commands sessionmanager.LadoHeavyCommands) { s.heavy = commands }

func stubLadoHeavyNumCPU(t *testing.T, n int) {
	t.Helper()
	old := ladoHeavyNumCPU
	ladoHeavyNumCPU = func() int { return n }
	t.Cleanup(func() { ladoHeavyNumCPU = old })
}

// seedLadoHeavyWorker gives project mer a task whose approved plan, pinned in
// the blobs under cfg's state folder, lists commands as its test_commands,
// and the session the dispatcher started for the plan's queue entry.
func seedLadoHeavyWorker(t *testing.T, store *sqlite.Store, cfg config.Config, commands string) domain.SessionRecord {
	t.Helper()
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Second)
	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "mer", Path: t.TempDir(), RegisteredAt: at}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	blobs := ladoblob.New(cfg.StateDir)
	t.Cleanup(func() { _ = blobs.Close() })
	plan, err := blobs.Put([]byte(strings.Replace(ladoVerifyPlan, "test_commands: []", "test_commands: "+commands, 1)))
	if err != nil {
		t.Fatalf("pin the plan: %v", err)
	}
	issue := strings.Repeat("1", 64)
	if _, err := store.CreateLadoTask(ctx, domain.LadoTask{
		ID: "lado-task-1", ProjectID: "mer", IssueRef: "gitlab:acme/demo#12", CreatedAt: at, UpdatedAt: at,
		Repo:  domain.TrackerRepo{Provider: domain.TrackerProviderGitLab, Native: "acme/demo"},
		Issue: domain.LadoObservedIssue{Title: "Add login", State: domain.IssueOpen, SnapshotSHA256: issue, ObservedAt: at},
	}); err != nil {
		t.Fatalf("CreateLadoTask: %v", err)
	}
	if _, err := store.CreateLadoPlanRequest(ctx, domain.LadoPlanRequest{ID: "req-1", TaskID: "lado-task-1", SessionID: "mer-1", IssueSnapshotSHA256: issue, RequestedAt: at}); err != nil {
		t.Fatalf("CreateLadoPlanRequest: %v", err)
	}
	rev, _, err := store.PinLadoPlanRevision(ctx, domain.LadoPlanRevision{
		ID: "lado-plan-1", TaskID: "lado-task-1", RequestID: "req-1", SessionID: "mer-1", Path: domain.LadoPlanPath("lado-task-1"),
		ArtifactVersion: 1, Source: "agent", SHA256: plan, BaseRef: "main", IssueSnapshotSHA256: issue, CreatedAt: at,
	})
	if err != nil {
		t.Fatalf("PinLadoPlanRevision: %v", err)
	}
	if _, _, err := store.ApproveLadoPlan(ctx, domain.LadoPlanApproval{ID: "approval-1", RevisionID: rev.ID, TaskID: rev.TaskID, SHA256: plan, ApprovedAt: at},
		domain.LadoPresenceProof{Nonce: "AAAAAAAAAAAAAAAAAAAAAA", Action: domain.LadoPresencePlanApprove, SubjectID: string(rev.ID), ExpiresAt: at.Add(time.Minute), UsedAt: at},
		domain.LadoAuditEvent{At: at, Actor: "human", Action: "plan.approved", SubjectKind: "plan_revision", SubjectID: string(rev.ID), Payload: []byte("{}")},
		&domain.LadoPolicySnapshot{ID: "lado-snapshot-1", SHA256: strings.Repeat("3", 64), Content: []byte("{}")},
		&domain.LadoQueueEntry{ID: "lado-queue-1"}); err != nil {
		t.Fatalf("ApproveLadoPlan: %v", err)
	}
	worker, err := store.CreateSession(ctx, domain.SessionRecord{
		ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		ClientRequestID: domain.LadoClientRequestID("lado-queue-1", 1), ClientRequestHash: strings.Repeat("e", 64), CreatedAt: at, UpdatedAt: at,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return worker
}

func TestLadoHeavyWiringGivesTheSessionManagerThePinnedPlansCommands(t *testing.T) {
	ctx := context.Background()
	useLadoStoredTokens(t, nil)
	cfg := config.Config{DataDir: t.TempDir(), StateDir: t.TempDir()}
	store := sqlitetest.MustOpen(t)
	worker := seedLadoHeavyWorker(t, store, cfg, `["go test ./...", "npm run lint"]`)
	marks := []string{domain.LadoHeavyEnv, domain.LadoHeavyTurnEnv}
	for _, name := range marks {
		t.Setenv(name, "inherited")
	}
	sessions := &ladoHeavySink{}

	wireLadoWork(ctx, cfg, store, &recordingProjectCloner{}, ladoWorkDeps{setup: ladoSetupDeps{
		sessions:    sessions,
		reviewers:   func(reviewcore.LadoSystemSection) {},
		reviewerEnv: func(reviewcore.LadoReviewerEnv) {},
	}}, slog.New(slog.DiscardHandler))

	for _, name := range marks {
		if value, ok := os.LookupEnv(name); ok {
			t.Errorf("the daemon kept %s=%s in its own environment", name, value)
		}
	}
	if sessions.heavy == nil {
		t.Fatal("the session manager got no source of plan commands: no worker would take a turn")
	}
	if got, ok, err := sessions.heavy(ctx, worker); err != nil || !ok || !slices.Equal(got, []string{"go test ./...", "npm run lint"}) {
		t.Fatalf("plan commands = %q, %v, %v; want the pinned plan's", got, ok, err)
	}
	if got, ok, err := sessions.heavy(ctx, domain.SessionRecord{ID: "mer-9", ProjectID: "mer"}); err != nil || ok || got != nil {
		t.Fatalf("plan commands of a session outside a run = %q, %v, %v; want none", got, ok, err)
	}
	if err := os.RemoveAll(cfg.StateDir); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := sessions.heavy(ctx, worker); err == nil || ok {
		t.Fatalf("a plan LADO cannot read = %v, %v; want an error", ok, err)
	}

	var logged bytes.Buffer
	wireLadoHeavy(struct{}{}, nil, nil, slog.New(slog.NewTextHandler(&logged, nil)))
	if !strings.Contains(logged.String(), "level=ERROR") {
		t.Fatalf("a session manager without the setter logged %q, want an error", logged.String())
	}
}

// A plan without test commands is a plan LADO read: the session manager must
// not warn of one it could not.
func TestLadoHeavyWiringTellsAnEmptyListFromAMissingPlan(t *testing.T) {
	ctx := context.Background()
	useLadoStoredTokens(t, nil)
	cfg := config.Config{DataDir: t.TempDir(), StateDir: t.TempDir()}
	store := sqlitetest.MustOpen(t)
	worker := seedLadoHeavyWorker(t, store, cfg, "[]")
	sessions := &ladoHeavySink{}
	wireLadoWork(ctx, cfg, store, &recordingProjectCloner{}, ladoWorkDeps{setup: ladoSetupDeps{
		sessions:    sessions,
		reviewers:   func(reviewcore.LadoSystemSection) {},
		reviewerEnv: func(reviewcore.LadoReviewerEnv) {},
	}}, slog.New(slog.DiscardHandler))
	if got, ok, err := sessions.heavy(ctx, worker); err != nil || !ok || len(got) != 0 {
		t.Fatalf("plan commands = %q, %v, %v; want an empty list of a plan that was read", got, ok, err)
	}
}

// ladoHeavyTestSettings are dispatch settings whose read may fail.
type ladoHeavyTestSettings struct {
	settings domain.LadoDispatchSettings
	err      error
}

func (s *ladoHeavyTestSettings) LadoDispatchSettings(context.Context) (domain.LadoDispatchSettings, error) {
	return s.settings, s.err
}

func wantLadoHeavyPolicy(t *testing.T, when, dataDir string, want int) {
	t.Helper()
	policy, err := ladoheavy.ReadPolicy(dataDir)
	if err != nil {
		t.Fatalf("%s: read policy: %v", when, err)
	}
	if policy.MaxRuns != want {
		t.Fatalf("%s: %d turns at once, want %d", when, policy.MaxRuns, want)
	}
}

// The policy file follows the setting, comes back when removed and keeps its
// last value while the setting cannot be read; old wait records go.
func TestLadoHeavyPolicyFollowsTheSetting(t *testing.T) {
	ctx := context.Background()
	stubLadoHeavyNumCPU(t, 20)
	dataDir := t.TempDir()
	settings := &ladoHeavyTestSettings{settings: domain.DefaultLadoDispatchSettings()}
	now := time.Now()
	policy := &ladoHeavyPolicy{dataDir: dataDir, store: settings, now: func() time.Time { return now }, log: slog.New(slog.DiscardHandler)}

	policy.sync(ctx)
	wantLadoHeavyPolicy(t, "automatic on 20 cores", dataDir, 2)
	settings.settings.MaxHeavyRuns = 0
	policy.sync(ctx)
	wantLadoHeavyPolicy(t, "turned off", dataDir, 0)
	settings.settings.MaxHeavyRuns = 3
	if err := os.RemoveAll(ladoheavy.Dir(dataDir)); err != nil {
		t.Fatal(err)
	}
	policy.sync(ctx)
	wantLadoHeavyPolicy(t, "set to 3 after the folder went", dataDir, 3)
	settings.err = errors.New("disk gone")
	policy.sync(ctx)
	wantLadoHeavyPolicy(t, "with an unreadable setting", dataDir, 3)

	waited := filepath.Join(ladoheavy.Dir(dataDir), "waited")
	if err := os.MkdirAll(waited, 0o750); err != nil {
		t.Fatal(err)
	}
	for name, age := range map[string]time.Duration{"old": ladoHeavyWaitKeep + time.Hour, "recent": time.Hour} {
		path := filepath.Join(waited, name)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	policy.sync(ctx)
	if _, err := os.Stat(filepath.Join(waited, "old")); !os.IsNotExist(err) {
		t.Fatalf("an old wait record stayed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(waited, "recent")); err != nil {
		t.Fatalf("a recent wait record went: %v", err)
	}
}

// The watch loop writes the policy as it starts and on every pass, from the
// stored setting, and the watch and the queue read the turn board of the
// daemon's data folder.
func TestLadoHeavyWatchKeepsThePolicyAndTheBoardIsRead(t *testing.T) {
	stubLadoHeavyNumCPU(t, 20)
	useLadoStoredTokens(t, nil)
	cfg := config.Config{DataDir: t.TempDir(), StateDir: t.TempDir()}
	store := sqlitetest.MustOpen(t)
	log := slog.New(slog.DiscardHandler)
	work := wireLadoWork(context.Background(), cfg, store, &recordingProjectCloner{}, ladoWorkDeps{}, log)
	want := ladoheavy.Board{DataDir: cfg.DataDir}
	for name, service := range map[string]any{"worker watch": work.watch.watch, "queue": work.queue} {
		board := reflect.ValueOf(service).Elem().FieldByName("deps").FieldByName("HeavyRuns")
		if board.IsNil() {
			t.Errorf("the %s reads no turn board: a waiting worker would count as slow", name)
			continue
		}
		if got := board.Elem(); got.Type() != reflect.TypeOf(want) || got.FieldByName("DataDir").String() != want.DataDir {
			t.Errorf("the %s reads %v, want the board of %s", name, got, want.DataDir)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := startLadoWatch(ctx, work.watch, time.Hour, log)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := ladoheavy.ReadPolicy(cfg.DataDir); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("the watch loop wrote no policy at start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done
	wantLadoHeavyPolicy(t, "at start", cfg.DataDir, 2)

	settings, err := store.LadoDispatchSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	settings.MaxHeavyRuns = 5
	if _, err := store.SetLadoDispatchSettings(context.Background(), settings, domain.LadoAuditEvent{
		At: time.Now().UTC(), Actor: "api", Action: "dispatch_settings.changed", SubjectKind: "dispatch_settings", SubjectID: "1", Payload: []byte("{}"),
	}); err != nil {
		t.Fatalf("SetLadoDispatchSettings: %v", err)
	}
	runLadoWatchPass(context.Background(), work.watch, log)
	wantLadoHeavyPolicy(t, "after a pass with 5 stored", cfg.DataDir, 5)
}
