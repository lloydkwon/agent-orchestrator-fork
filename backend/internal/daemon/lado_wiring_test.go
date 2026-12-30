package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aoagents/agent-orchestrator/backend/internal/caller"
	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
	"github.com/aoagents/agent-orchestrator/backend/internal/mcpserver"
	"github.com/aoagents/agent-orchestrator/backend/internal/mobilebridge"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	chatsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/chat"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladopolicy"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoproject"
	sessionsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/session"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/ladoblob"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

type ladoGateSink struct {
	gate   ports.WorkGate
	prompt sessionmanager.LadoPromptSection
}

func (s *ladoGateSink) SetWorkGate(gate ports.WorkGate) { s.gate = gate }

func (s *ladoGateSink) SetLadoPrompt(section sessionmanager.LadoPromptSection) { s.prompt = section }

// SetWorkGate, SetLadoPrompt, the setup hooks and ResolveDefaultBranch keep
// wiring_test.go's fake a sessionLifecycle.
func (f *fakeSessionLifecycle) SetWorkGate(ports.WorkGate) {}

func (f *fakeSessionLifecycle) SetLadoPrompt(sessionmanager.LadoPromptSection) {}

func (f *fakeSessionLifecycle) SetLadoSetupHome(ports.LadoSetupHome) {}

func (f *fakeSessionLifecycle) SetLadoChatServers(sessionmanager.LadoChatServers) {}

func (f *fakeSessionLifecycle) ResolveDefaultBranch(context.Context, string, string) (ports.WorkspaceDefaultBranch, error) {
	return ports.WorkspaceDefaultBranch{}, ports.ErrWorkspaceDefaultBranchUnresolved
}

func TestWireLadoInstallsOneGateOnEverySendAndSpawnPath(t *testing.T) {
	ctx := context.Background()
	store := sqlitetest.MustOpen(t)
	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "mer", Path: "/tmp/mer", RegisteredAt: time.Now().UTC().Truncate(time.Second)}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	sessions, chat := &ladoGateSink{}, &ladoGateSink{}

	projects := wireLado(store, sessions, chat, nil, nil)

	if sessions.gate == nil || sessions.gate != chat.gate {
		t.Fatalf("session manager gate %v, chat gate %v; want one gate on both", sessions.gate, chat.gate)
	}
	on := true
	if _, err := projects.UpdateSettings(ctx, "mer", ladoproject.UpdateInput{LadoMode: &on}); err != nil {
		t.Fatalf("turn LADO mode on: %v", err)
	}
	err := sessions.gate.AuthorizeSpawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) || apiErr.Code != "LADO_TASK_REQUIRED" {
		t.Fatalf("worker spawn after LADO mode on = %v, want LADO_TASK_REQUIRED", err)
	}
	if sessions.prompt == nil {
		t.Fatal("wireLado installed no LADO prompt section")
	}
	if section, err := sessions.prompt(ctx, domain.KindOrchestrator, "mer", "mer-orchestrator-1", domain.HarnessClaudeCode); err != nil || !strings.Contains(section.Text, "## LADO project") || !section.ReplacesOrchestratorRole {
		t.Fatalf("LADO prompt section for a LADO project = %+v, %v; want LADO's orchestrator role", section, err)
	}
	// A worker that LADO did not dispatch gets no LADO section, and its spawn
	// with an id shaped like a dispatch has no grant.
	if section, err := sessions.prompt(ctx, domain.KindWorker, "mer", "mer-1", domain.HarnessClaudeCode); err != nil || section != (domain.LadoStandingSection{}) {
		t.Fatalf("LADO prompt section for a worker = %+v, %v", section, err)
	}
	err = sessions.gate.AuthorizeSpawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, ClientRequestID: "lado:lado-queue-1/1", ClientRequestHash: "h"})
	if !errors.As(err, &apiErr) || apiErr.Code != "LADO_TASK_REQUIRED" {
		t.Fatalf("worker spawn without a grant = %v, want LADO_TASK_REQUIRED", err)
	}
}

// LADO mode changes without a development flag: on at once, off only with
// presence.
func TestWireLadoChangesLadoModeWithoutADevFlag(t *testing.T) {
	ctx := context.Background()
	store := sqlitetest.MustOpen(t)
	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "mer", Path: "/tmp/mer", RegisteredAt: time.Now().UTC().Truncate(time.Second)}); err != nil {
		t.Fatalf("seed project: %v", err)
	}

	projects := wireLado(store, &ladoGateSink{}, &ladoGateSink{}, nil, nil)

	on, off := true, false
	if settings, err := projects.UpdateSettings(ctx, "mer", ladoproject.UpdateInput{LadoMode: &on}); err != nil || !settings.LadoMode {
		t.Fatalf("turn LADO mode on = %+v, %v; want it on", settings, err)
	}
	_, err := projects.UpdateSettings(ctx, "mer", ladoproject.UpdateInput{LadoMode: &off})
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) || apiErr.Code != "LADO_PRESENCE_REQUIRED" {
		t.Fatalf("turn LADO mode off without presence = %v, want LADO_PRESENCE_REQUIRED", err)
	}
}

// A worker LADO dispatched gets the rules text of its queue entry's snapshot,
// found through the client request id its session was started with.
func TestWireLadoGivesADispatchedWorkerItsRules(t *testing.T) {
	ctx := context.Background()
	store := sqlitetest.MustOpen(t)
	at := time.Now().UTC().Truncate(time.Second)
	rules := "## LADO rules\n\nWrite commit messages in Korean."
	plan, snapshot := seedLadoApprovedTask(t, store, at, rules)
	worker, err := store.CreateSession(ctx, domain.SessionRecord{
		ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, ClientRequestID: domain.LadoClientRequestID("lado-queue-1", 1),
		ClientRequestHash: domain.LadoDispatchHash(plan, snapshot), CreatedAt: at, UpdatedAt: at,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	sessions := &ladoGateSink{}

	wireLado(store, sessions, &ladoGateSink{}, nil, nil)

	if section, err := sessions.prompt(ctx, domain.KindWorker, "mer", worker.ID, domain.HarnessClaudeCode); err != nil || section != (domain.LadoStandingSection{Text: rules}) {
		t.Fatalf("LADO prompt section for the dispatched worker = %+v, %v; want the snapshot's rules", section, err)
	}
}

// seedLadoApprovedTask seeds what approving a plan leaves at at: project mer
// in LADO mode, task lado-task-1 with its pinned plan, and the approval with
// a rule snapshot whose prompt is rules, which queued entry lado-queue-1. It
// returns the plan's and the snapshot's hashes.
func seedLadoApprovedTask(t *testing.T, store *sqlite.Store, at time.Time, rules string) (plan, snapshotSHA string) {
	t.Helper()
	ctx := context.Background()
	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "mer", Path: "/tmp/mer", RegisteredAt: at}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if _, err := store.SetLadoMode(ctx, "mer", true, at); err != nil {
		t.Fatalf("turn LADO mode on: %v", err)
	}
	issue, plan := strings.Repeat("1", 64), strings.Repeat("2", 64)
	if _, err := store.CreateLadoTask(ctx, domain.LadoTask{
		ID: "lado-task-1", ProjectID: "mer", Repo: domain.TrackerRepo{Provider: domain.TrackerProviderGitHub, Native: "acme/demo"},
		IssueRef: "github:acme/demo#12", CreatedAt: at, UpdatedAt: at,
		Issue: domain.LadoObservedIssue{Title: "Add login", State: domain.IssueOpen, SnapshotSHA256: issue, ObservedAt: at},
	}); err != nil {
		t.Fatalf("CreateLadoTask: %v", err)
	}
	if _, err := store.CreateLadoPlanRequest(ctx, domain.LadoPlanRequest{ID: "req-1", TaskID: "lado-task-1", SessionID: "mer-orchestrator-1", IssueSnapshotSHA256: issue, RequestedAt: at}); err != nil {
		t.Fatalf("CreateLadoPlanRequest: %v", err)
	}
	rev, _, err := store.PinLadoPlanRevision(ctx, domain.LadoPlanRevision{
		ID: "lado-plan-1", TaskID: "lado-task-1", RequestID: "req-1", SessionID: "mer-orchestrator-1", Path: domain.LadoPlanPath("lado-task-1"),
		ArtifactVersion: 1, Source: "agent", SHA256: plan, BaseRef: "main", IssueSnapshotSHA256: issue, CreatedAt: at,
	})
	if err != nil {
		t.Fatalf("PinLadoPlanRevision: %v", err)
	}
	content, err := json.Marshal(map[string]string{"permissionCeiling": "auto", "prompt": rules})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := domain.LadoPolicySnapshot{ID: "lado-snapshot-1", SHA256: strings.Repeat("3", 64), Content: content}
	proof := domain.LadoPresenceProof{Nonce: "AAAAAAAAAAAAAAAAAAAAAA", Action: domain.LadoPresencePlanApprove, SubjectID: string(rev.ID), ExpiresAt: at.Add(time.Minute), UsedAt: at}
	event := domain.LadoAuditEvent{At: at, Actor: "human", Action: "plan.approved", SubjectKind: "plan_revision", SubjectID: string(rev.ID), Payload: []byte("{}")}
	if _, _, err := store.ApproveLadoPlan(ctx, domain.LadoPlanApproval{ID: "approval-1", RevisionID: rev.ID, TaskID: rev.TaskID, SHA256: plan, ApprovedAt: at},
		proof, event, &snapshot, &domain.LadoQueueEntry{ID: "lado-queue-1"}); err != nil {
		t.Fatalf("ApproveLadoPlan: %v", err)
	}
	return plan, snapshot.SHA256
}

// ladoWorkerSessions stands for AO's session service: it starts no worker
// and records the workers LADO stops.
type ladoWorkerSessions struct {
	mu     sync.Mutex
	killed []domain.SessionID
}

func (s *ladoWorkerSessions) Spawn(context.Context, ports.SpawnConfig) (domain.Session, int, int, error) {
	return domain.Session{}, 0, 0, errors.New("this test starts no worker")
}

func (s *ladoWorkerSessions) RequestKill(_ context.Context, id domain.SessionID) (sessionmanager.KillResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.killed = append(s.killed, id)
	return sessionmanager.KillResult{Freed: true}, nil
}

func (s *ladoWorkerSessions) stopped() []domain.SessionID {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.killed)
}

// The dispatcher wireLadoWork builds runs once started: its first pass finds
// the worker a dispatch had started before the daemon stopped and links it.
// It stops with the daemon's context, and a task cancelled while its worker
// runs stops that worker through it.
func TestWireLadoWorkStartsTheDispatcher(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	useLadoStoredTokens(t, nil)
	cfg := config.Config{DataDir: t.TempDir(), StateDir: t.TempDir()}
	store := sqlitetest.MustOpen(t)
	at := time.Now().UTC().Truncate(time.Second)
	plan, snapshot := seedLadoApprovedTask(t, store, at, "")
	// A dispatch claimed the entry and AO started its worker; the daemon
	// stopped before LADO linked the two.
	claimed, err := store.ClaimLadoQueueEntries(ctx, at, at.Add(2*time.Minute), 1, nil, func() string { return "lease-1" })
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim = %+v, %v; want lado-queue-1", claimed, err)
	}
	worker, _, err := store.CreateClientRequestSession(ctx, domain.SessionRecord{
		ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, ClientRequestID: domain.LadoClientRequestID("lado-queue-1", 1),
		ClientRequestHash: domain.LadoDispatchHash(plan, snapshot), CreatedAt: at, UpdatedAt: at,
	})
	if err != nil {
		t.Fatalf("CreateClientRequestSession: %v", err)
	}
	if err := store.CommitClientRequestSession(ctx, worker.ID); err != nil {
		t.Fatalf("CommitClientRequestSession: %v", err)
	}
	sessions := &ladoWorkerSessions{}

	work := wireLadoWork(ctx, cfg, store, &recordingProjectCloner{}, ladoWorkDeps{sessions: sessions}, slog.New(slog.DiscardHandler))
	tasks, queue := work.tasks, work.queue
	done := queue.Start(ctx)

	deadline := time.Now().Add(10 * time.Second)
	for {
		exec, ok, err := store.LadoExecution(ctx, worker.ID)
		if err != nil {
			t.Fatalf("LadoExecution: %v", err)
		}
		if ok {
			if exec.TaskID != "lado-task-1" || exec.QueueEntryID != "lado-queue-1" || exec.Attempt != 1 {
				t.Fatalf("execution %+v, want attempt 1 of lado-queue-1", exec)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the dispatcher did not link the worker within 10s")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the dispatcher did not stop within 10s of the daemon's context")
	}
	if stopped := sessions.stopped(); len(stopped) != 0 {
		t.Fatalf("the dispatcher stopped %v, want the worker left running", stopped)
	}

	cancelled, err := tasks.Cancel(context.Background(), "lado-task-1")
	if err != nil || cancelled.State() != domain.LadoTaskCancelled {
		t.Fatalf("Cancel = %+v, %v", cancelled, err)
	}
	if stopped := sessions.stopped(); !slices.Equal(stopped, []domain.SessionID{worker.ID}) {
		t.Fatalf("stopped %v after the cancel, want the worker %s", stopped, worker.ID)
	}
}

func TestWireLadoWorkSeedsBuiltinRules(t *testing.T) {
	ctx := context.Background()
	useLadoStoredTokens(t, nil)
	cfg := config.Config{DataDir: t.TempDir(), StateDir: t.TempDir()}
	cfg.Telemetry.AppVersion = "0.12.0"
	store := sqlitetest.MustOpen(t)
	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "mer", Path: t.TempDir(), RegisteredAt: time.Now().UTC().Truncate(time.Second)}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	log := slog.New(slog.DiscardHandler)

	work := wireLadoWork(ctx, cfg, store, &recordingProjectCloner{}, ladoWorkDeps{}, log)
	tasks, rules := work.tasks, work.rules

	if tasks == nil || rules == nil {
		t.Fatalf("wireLadoWork returned tasks %v, rules %v", tasks, rules)
	}
	// stored maps each rule in the store to its active version.
	stored := func() map[domain.LadoRuleID]int {
		t.Helper()
		list, err := store.ListLadoRules(ctx, true)
		if err != nil {
			t.Fatalf("ListLadoRules: %v", err)
		}
		got := map[domain.LadoRuleID]int{}
		for _, rule := range list {
			if !rule.Builtin {
				t.Fatalf("rule %s is not built-in", rule.ID)
			}
			got[rule.ID] = rule.Version.Number
		}
		return got
	}
	want := map[domain.LadoRuleID]int{
		domain.LadoRulePlanApproval: 1, domain.LadoRulePermissionCeiling: 1, domain.LadoRuleKoreanCommits: 1, domain.LadoRuleSetupPresence: 1,
		domain.LadoRuleIntegrationApproval: 1, domain.LadoRuleNoDirectWrite: 1, domain.LadoRuleTestsMustPass: 1, domain.LadoRuleProtectedPaths: 1,
		domain.LadoRulePlanDesigner: 1, domain.LadoRulePlanCritic: 1,
	}
	if got := stored(); !reflect.DeepEqual(got, want) {
		t.Fatalf("rules after wiring = %v, want the ten built-ins at version 1", got)
	}

	// A restart seeds nothing again.
	wireLadoWork(ctx, cfg, store, &recordingProjectCloner{}, ladoWorkDeps{}, log)
	if got := stored(); !reflect.DeepEqual(got, want) {
		t.Fatalf("rules after a second wiring = %v, want %v", got, want)
	}

	// The returned service resolves the seeded rules and stamps the running
	// AO build into every snapshot.
	view, err := rules.Effective(ctx, ladopolicy.EffectiveInput{ProjectID: "mer"})
	if err != nil || len(view.Entries) != 8 || view.Ceiling != domain.PermissionModeAuto || view.Content.AOBuild != "0.12.0" {
		t.Fatalf("Effective = %d rules, ceiling %q, AO build %q, err %v", len(view.Entries), view.Ceiling, view.Content.AOBuild, err)
	}
}

// TestWireLadoWorkGivesTasksTheRules checks that tasks read the rules: an
// approval given before LADO had rules carries no snapshot, so once the rules
// apply the task needs a new approval.
func TestWireLadoWorkGivesTasksTheRules(t *testing.T) {
	ctx := context.Background()
	useLadoStoredTokens(t, nil)
	cfg := config.Config{DataDir: t.TempDir(), StateDir: t.TempDir()}
	store := sqlitetest.MustOpen(t)
	at := time.Now().UTC().Truncate(time.Second)
	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "mer", Path: t.TempDir(), RegisteredAt: at}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	issue := strings.Repeat("1", 64)
	blobs := ladoblob.New(cfg.StateDir)
	t.Cleanup(func() { _ = blobs.Close() })
	sum, err := blobs.Put([]byte("---\npermission_ceiling: accept-edits\n---\n\nPlan.\n"))
	if err != nil {
		t.Fatalf("pin the plan: %v", err)
	}
	if _, err := store.CreateLadoTask(ctx, domain.LadoTask{
		ID: "lado-task-1", ProjectID: "mer", Repo: domain.TrackerRepo{Provider: domain.TrackerProviderGitHub, Native: "acme/demo"},
		IssueRef: "github:acme/demo#12", Agent: "claude-code", CreatedAt: at, UpdatedAt: at,
		Issue: domain.LadoObservedIssue{Title: "Add login", State: domain.IssueOpen, URL: "https://github.com/acme/demo/issues/12", SnapshotSHA256: issue, ObservedAt: at},
	}); err != nil {
		t.Fatalf("CreateLadoTask: %v", err)
	}
	if _, err := store.CreateLadoPlanRequest(ctx, domain.LadoPlanRequest{ID: "req-1", TaskID: "lado-task-1", SessionID: "mer-orchestrator-1", IssueSnapshotSHA256: issue, RequestedAt: at}); err != nil {
		t.Fatalf("CreateLadoPlanRequest: %v", err)
	}
	rev, _, err := store.PinLadoPlanRevision(ctx, domain.LadoPlanRevision{
		ID: "lado-plan-1", TaskID: "lado-task-1", RequestID: "req-1", SessionID: "mer-orchestrator-1", Path: domain.LadoPlanPath("lado-task-1"),
		ArtifactVersion: 1, Source: "agent", SHA256: sum, BaseRef: "main", BaseSHA: strings.Repeat("c", 40), IssueSnapshotSHA256: issue, CreatedAt: at,
	})
	if err != nil {
		t.Fatalf("PinLadoPlanRevision: %v", err)
	}
	proof := domain.LadoPresenceProof{Nonce: "AAAAAAAAAAAAAAAAAAAAAA", Action: domain.LadoPresencePlanApprove, SubjectID: string(rev.ID), ExpiresAt: at.Add(time.Minute), UsedAt: at}
	event := domain.LadoAuditEvent{At: at, Actor: "human", Action: "plan.approved", SubjectKind: "plan_revision", SubjectID: string(rev.ID), Payload: []byte("{}")}
	if _, _, err := store.ApproveLadoPlan(ctx, domain.LadoPlanApproval{ID: "approval-1", RevisionID: rev.ID, TaskID: rev.TaskID, SHA256: sum, ApprovedAt: at}, proof, event, nil, nil); err != nil {
		t.Fatalf("ApproveLadoPlan: %v", err)
	}

	work := wireLadoWork(ctx, cfg, store, &recordingProjectCloner{}, ladoWorkDeps{}, slog.New(slog.DiscardHandler))
	tasks, rules := work.tasks, work.rules

	listed, err := tasks.List(ctx, "mer", false)
	if err != nil || len(listed) != 1 {
		t.Fatalf("List = %v, %v", listed, err)
	}
	want, err := rules.CurrentSHA256(ctx, listed[0])
	if err != nil {
		t.Fatalf("CurrentSHA256: %v", err)
	}
	if got := listed[0]; got.Plan.PolicySHA256 != want || got.State() != domain.LadoTaskReviewRequired {
		t.Fatalf("task rules %q state %q, want %q and %q", got.Plan.PolicySHA256, got.State(), want, domain.LadoTaskReviewRequired)
	}
}

// ladoToolCallerConversation answers the one read a tool makes before it
// calls the daemon: its caller's conversation, here one with full access, so
// the tool itself holds nothing back.
type ladoToolCallerConversation struct {
	controllers.ConversationService
}

func (ladoToolCallerConversation) Snapshot(context.Context, domain.SessionID) (chatsvc.Snapshot, error) {
	conversation := domain.ConversationRecord{Settings: domain.ConversationSettings{ApprovalMode: domain.PermissionModeBypassPermissions}}
	return chatsvc.Snapshot{Conversation: conversation, Harness: domain.HarnessClaudeCode}, nil
}

type ladoHeaderTransport map[string]string

func (h ladoHeaderTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for name, value := range h {
		r.Header.Set(name, value)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// The built-in "ao" tools reach the daemon as the calling session on both
// transports (#114): the stdio server a session starts itself, and the
// loopback Streamable HTTP endpoint upstream v0.16.3 gives Claude Code and
// Codex. LADO's gate so refuses a tool call the same way on either one.
func TestAOToolsGetTheSameLadoRefusalOnBothTransports(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	store := sqlitetest.MustOpen(t)
	at := time.Now().UTC().Truncate(time.Second)
	worker := seedLadoConflictWorker(t, store, "single", domain.HarnessClaudeCode, domain.ActivityIdle, at)
	orchestrator, err := store.CreateSession(ctx, domain.SessionRecord{
		ProjectID: "mer", Kind: domain.KindOrchestrator, Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeChat,
		Activity: domain.Activity{State: domain.ActivityIdle, LastActivityAt: at}, FirstSignalAt: at, CreatedAt: at, UpdatedAt: at,
	})
	if err != nil {
		t.Fatal(err)
	}
	d := newLadoConflictDaemon(t, store)
	aoMCP := newAOMCPService(config.Config{DataDir: t.TempDir()}, "test", aoMCPDeps{getSession: store.GetSession})
	api := httptest.NewServer(httpd.NewRouterWithControl(config.Config{}, slog.New(slog.DiscardHandler), nil, httpd.APIDeps{
		Sessions: sessionsvc.New(d.sessions, store), AOMCP: aoMCP,
		Conversations: ladoToolCallerConversation{},
	}, httpd.ControlDeps{}))
	t.Cleanup(api.Close)
	aoMCP.SetBaseURL(api.URL)
	t.Cleanup(aoMCP.Wait)

	t.Setenv("AO_SESSION_ID", string(orchestrator.ID))
	for _, name := range []string{caller.ShellTerminalEnv, "AO_TOKEN", "AO_SIDE_CONVERSATION_ID", "AO_BROWSER_CAPABILITY"} {
		t.Setenv(name, "")
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "agent", Version: "1"}, nil)
	transports := map[string]func(t *testing.T) mcp.Transport{
		"stdio": func(t *testing.T) mcp.Transport {
			serverIn, agentOut := io.Pipe()
			agentIn, serverOut := io.Pipe()
			daemon := mcpserver.NewLoopbackDaemonClient(api.URL, nil, nil, mcpserver.SessionConfigFromEnv())
			go func() { _ = mcpserver.Serve(ctx, serverIn, serverOut, daemon, "test") }()
			t.Cleanup(func() { _ = agentOut.Close() })
			return &mcp.IOTransport{Reader: agentIn, Writer: agentOut}
		},
		"http": func(t *testing.T) mcp.Transport {
			endpoint, headers, ok := aoMCP.ForSession(string(orchestrator.ID))
			if !ok {
				t.Fatal("the HTTP endpoint has no address for the session")
			}
			return &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: &http.Client{Transport: ladoHeaderTransport(headers)}}
		},
	}
	calls := []struct {
		tool string
		args map[string]any
		want string
	}{
		{"session_spawn", map[string]any{"projectId": "mer", "prompt": "fix the login page"}, "LADO_TASK_REQUIRED"},
		{"session_send", map[string]any{"sessionId": string(worker), "message": "keep going"}, "LADO_SEND_REFUSED"},
	}
	for name, transport := range transports {
		t.Run(name, func(t *testing.T) {
			session, err := client.Connect(ctx, transport(t), nil)
			if err != nil {
				t.Fatalf("connect: %v", err)
			}
			t.Cleanup(func() { _ = session.Close() })
			for _, call := range calls {
				res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: call.tool, Arguments: call.args})
				if err != nil {
					t.Fatalf("%s: %v", call.tool, err)
				}
				var text strings.Builder
				for _, content := range res.Content {
					if part, ok := content.(*mcp.TextContent); ok {
						text.WriteString(part.Text)
					}
				}
				if !res.IsError || !strings.Contains(text.String(), "("+call.want+")") {
					t.Errorf("%s answered %q, want the refusal %s", call.tool, text.String(), call.want)
				}
			}
		})
	}
	if len(d.chat.relayed()) != 0 || d.pane.count() != 0 {
		t.Errorf("the worker got %+v and %d terminal messages, want nothing", d.chat.relayed(), d.pane.count())
	}
}

// A command another computer runs with --host (upstream v0.16.3) reaches this
// daemon through the authenticated remote listener and the router every local
// request uses, so LADO's gate answers it as it answers a local one (#114).
// `ao send --host` from an agent session marks its message user-authored and
// names its session only as the sender host's, which the gate reads as a
// session. A request this daemon would have to forward runs nothing.
func TestRemoteListenerRequestsPassTheLadoGate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	store := sqlitetest.MustOpen(t)
	at := time.Now().UTC().Truncate(time.Second)
	worker := seedLadoConflictWorker(t, store, "single", domain.HarnessClaudeCode, domain.ActivityIdle, at)
	d := newLadoConflictDaemon(t, store)
	router := httpd.NewRouterWithControl(config.Config{}, slog.New(slog.DiscardHandler), nil, httpd.APIDeps{
		Sessions: sessionsvc.New(d.sessions, store),
	}, httpd.ControlDeps{})
	remote := httpd.NewMobileLAN(router, "host-b", 0, slog.New(slog.DiscardHandler), nil)
	remote.SetPasswordHash(mobilebridge.HashPassword("secret12"))
	port, err := remote.StartLoopback(0)
	if err != nil {
		t.Fatalf("start the remote listener: %v", err)
	}
	t.Cleanup(func() { _ = remote.Stop(context.Background()) })

	call := func(t *testing.T, path string, body any, headers map[string]string) (int, string) {
		t.Helper()
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-AO-Expected-Host-ID", "host-b")
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		var answer struct {
			Code string `json:"code"`
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = json.Unmarshal(raw, &answer)
		return resp.StatusCode, answer.Code
	}
	signedIn := map[string]string{"Authorization": "Bearer secret12"}
	forwarded := map[string]string{"Authorization": "Bearer secret12", caller.HostHeader: "desk"}
	spawn := map[string]any{"projectId": "mer", "kind": "worker", "prompt": "fix the login page"}
	cloudSpawn := map[string]any{"projectId": "mer", "prompt": "fix the login page", "walled": true, "origin": map[string]any{"sessionId": "cloud-1", "name": "Planner"}}
	sendPath := "/api/v1/sessions/" + string(worker) + "/send"
	fromAgent := map[string]any{
		"message": "[via codex on laptop] keep going", "userAuthored": true, "senderName": "codex on laptop",
		"senderHost": map[string]any{"hostId": "host-a", "sessionId": "lap-3", "projectId": "lap"},
	}
	fromPerson := map[string]any{"message": "[via ao send on laptop] keep going", "userAuthored": true, "senderName": "ao send on laptop"}

	refusals := []struct {
		name    string
		path    string
		body    any
		headers map[string]string
		status  int
		code    string
	}{
		{"a spawn without the token", "/api/v1/sessions", spawn, nil, http.StatusUnauthorized, "BAD_PASSWORD"},
		{"a spawn LADO did not approve", "/api/v1/sessions", spawn, signedIn, http.StatusConflict, "LADO_TASK_REQUIRED"},
		{"a start Orchestrator Cloud asks for", "/api/v1/cloud-spawns", cloudSpawn, signedIn, http.StatusConflict, "LADO_TASK_REQUIRED"},
		{"a send from an agent session there", sendPath, fromAgent, signedIn, http.StatusConflict, "LADO_SEND_REFUSED"},
		{"a spawn to forward", "/api/v1/sessions", spawn, forwarded, http.StatusBadRequest, "HOST_NOT_RESOLVED"},
		{"a send to forward", sendPath, fromPerson, forwarded, http.StatusBadRequest, "HOST_NOT_RESOLVED"},
	}
	for _, refusal := range refusals {
		t.Run(refusal.name, func(t *testing.T) {
			if status, code := call(t, refusal.path, refusal.body, refusal.headers); status != refusal.status || code != refusal.code {
				t.Fatalf("answer = %d %s, want %d %s", status, code, refusal.status, refusal.code)
			}
		})
	}
	sessions, err := store.ListSessions(ctx, "mer")
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || len(d.chat.relayed()) != 0 || d.pane.count() != 0 {
		t.Fatalf("after the refusals: %d sessions, the worker got %+v and %d terminal messages; want the worker alone and nothing sent",
			len(sessions), d.chat.relayed(), d.pane.count())
	}
	if want := []ports.SendOrigin{ports.SendOriginSession}; !reflect.DeepEqual(d.gate.asked(), want) {
		t.Fatalf("the gate was asked about %v, want %v", d.gate.asked(), want)
	}

	if status, code := call(t, sendPath, fromPerson, signedIn); status != http.StatusOK {
		t.Fatalf("a person's send from the other computer = %d %s, want it delivered", status, code)
	}
	if got := d.chat.relayed(); len(got) != 1 || got[0].id != worker {
		t.Fatalf("the worker got %+v, want the person's message", got)
	}
}
