package chat_test

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	chatsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/chat"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladogate"
)

// ladoRecordingGate records what the chat service asks the LADO gate. It
// answers every send with err and every approval mode with modeErr, and caps
// every turn's approval at capTo when that is set.
type ladoRecordingGate struct {
	err      error
	origins  []ports.SendOrigin
	capTo    domain.PermissionMode
	clampErr error
	turns    []ports.ChatTurnSettings
	modeErr  error
	modes    []domain.PermissionMode
	// changeErr answers an agent switch; changes are the sessions asked about.
	changeErr error
	changes   []domain.SessionID
}

func (g *ladoRecordingGate) AuthorizeSpawn(context.Context, ports.SpawnConfig) error { return nil }

func (g *ladoRecordingGate) AuthorizeSend(_ context.Context, _ domain.SessionID, origin ports.SendOrigin) error {
	g.origins = append(g.origins, origin)
	return g.err
}

func (g *ladoRecordingGate) ClampTurnSettings(_ context.Context, _ domain.SessionID, s ports.ChatTurnSettings) (ports.ChatTurnSettings, error) {
	g.turns = append(g.turns, s)
	if g.clampErr != nil {
		return ports.ChatTurnSettings{}, g.clampErr
	}
	if g.capTo != "" {
		s.Approval = g.capTo
	}
	return s, nil
}

func (g *ladoRecordingGate) AuthorizeConfigMode(_ context.Context, _ domain.SessionID, mode domain.PermissionMode) error {
	g.modes = append(g.modes, mode)
	return g.modeErr
}

func (g *ladoRecordingGate) AuthorizeExecutionChange(_ context.Context, target domain.SessionID) error {
	g.changes = append(g.changes, target)
	return g.changeErr
}

func (g *ladoRecordingGate) AuthorizeRestore(context.Context, domain.SessionID) error {
	return nil
}

func (g *ladoRecordingGate) AuthorizeTransfer(context.Context, domain.SessionID) error { return nil }

func (g *ladoRecordingGate) AuthorizeProjectTransfer(context.Context, domain.ProjectID) error {
	return nil
}

func TestLadoGateRefusesAnotherSessionsMessageBeforeDelivery(t *testing.T) {
	refusal := errors.New("refused by LADO")
	// The conversation routes mark every request human and carry the CLI's
	// sender separately (httpd/controllers/conversation_steer.go): a session of
	// this computer, or with --host one of another computer (#114).
	senders := map[string]ports.ChatUserMessage{
		"a session here": {
			Text: "rebase now", ClientMessageID: "lado-1", Origin: domain.MessageOriginHuman,
			SenderSessionID: "p1-orchestrator-1",
		},
		"a session on another computer": {
			Text: "rebase now", ClientMessageID: "lado-1", Origin: domain.MessageOriginHuman,
			SenderDisplayName: "codex on laptop", SenderHost: domain.SenderHost{HostID: "host-a", SessionID: "lap-3"},
		},
	}
	paths := []struct {
		name    string
		deliver func(*harness, ports.ChatUserMessage) error
	}{
		{"send", func(h *harness, msg ports.ChatUserMessage) error {
			_, err := h.svc.Send(context.Background(), testSession, msg)
			return err
		}},
		{"steer", func(h *harness, msg ports.ChatUserMessage) error {
			_, err := h.svc.Steer(context.Background(), testSession, msg)
			return err
		}},
		{"steer or send", func(h *harness, msg ports.ChatUserMessage) error {
			_, err := h.svc.SteerOrSend(context.Background(), testSession, msg, false)
			return err
		}},
	}
	for sender, msg := range senders {
		for _, path := range paths {
			t.Run(sender+"/"+path.name, func(t *testing.T) {
				h := newHarness(t)
				gate := &ladoRecordingGate{err: refusal}
				h.svc.SetWorkGate(gate)

				if err := path.deliver(h, msg); !errors.Is(err, refusal) {
					t.Fatalf("error = %v, want the gate's refusal", err)
				}
				if want := []ports.SendOrigin{ports.SendOriginSession}; !reflect.DeepEqual(gate.origins, want) {
					t.Fatalf("gate saw %v, want %v", gate.origins, want)
				}
				if calls := h.conv.sendCallCount(); calls != 0 {
					t.Fatalf("provider received %d sends, want none", calls)
				}
			})
		}
	}
}

func TestLadoGateLeavesSteerRecoveryAlone(t *testing.T) {
	h := newHarness(t)
	refusal := errors.New("refused by LADO")
	gate := &ladoRecordingGate{err: refusal}
	h.svc.SetWorkGate(gate)

	_, err := h.svc.SteerOrSend(context.Background(), testSession,
		ports.ChatUserMessage{ClientMessageID: "never-delivered"}, true)
	if errors.Is(err, refusal) || len(gate.origins) != 0 {
		t.Fatalf("recover-only: error %v, gate calls %v; want no gate call", err, gate.origins)
	}
}

func TestLadoGateLetsAPersonsMessageThrough(t *testing.T) {
	h := newHarness(t)
	gate := &ladoRecordingGate{}
	h.svc.SetWorkGate(gate)

	if _, err := h.svc.Send(context.Background(), testSession, ports.ChatUserMessage{
		Text: "make it blue", ClientMessageID: "c1", Origin: domain.MessageOriginHuman,
	}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if want := []ports.SendOrigin{ports.SendOriginHuman}; !reflect.DeepEqual(gate.origins, want) {
		t.Fatalf("gate saw %v, want %v", gate.origins, want)
	}
}

func TestSetTurnSettingsUsesTheLadoCap(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	gate := &ladoRecordingGate{capTo: domain.PermissionModeAuto}
	h.svc.SetWorkGate(gate)

	got, err := h.svc.SetTurnSettings(ctx, testSession, domain.ConversationSettings{
		Model: "gpt-5.5", ReasoningEffort: "high", ApprovalMode: domain.PermissionModeBypassPermissions,
	})
	if err != nil {
		t.Fatalf("SetTurnSettings: %v", err)
	}
	want := domain.ConversationSettings{Model: "gpt-5.5", ReasoningEffort: "high", ApprovalMode: domain.PermissionModeAuto}
	if got != want {
		t.Fatalf("settings = %+v, want %+v", got, want)
	}
	if asked := []ports.ChatTurnSettings{{Model: "gpt-5.5", Effort: "high", Approval: domain.PermissionModeBypassPermissions}}; !reflect.DeepEqual(gate.turns, asked) {
		t.Fatalf("gate saw %+v, want %+v", gate.turns, asked)
	}
	conversation, err := h.st.ConversationForSession(ctx, testSession)
	if err != nil {
		t.Fatalf("ConversationForSession: %v", err)
	}
	if conversation.Settings != want {
		t.Fatalf("stored settings = %+v, want %+v", conversation.Settings, want)
	}

	// A gate that cannot decide changes nothing.
	refusal := errors.New("LADO gate: database is locked")
	gate.clampErr = refusal
	if _, err := h.svc.SetTurnSettings(ctx, testSession, domain.ConversationSettings{Model: "gpt-5.4"}); !errors.Is(err, refusal) {
		t.Fatalf("SetTurnSettings error = %v, want the gate's", err)
	}
	if conversation, err := h.st.ConversationForSession(ctx, testSession); err != nil || conversation.Settings != want {
		t.Fatalf("stored settings after a gate error = %+v (%v), want %+v", conversation.Settings, err, want)
	}
}

// ladoModeConversation offers Claude Code's permission-mode option and records
// every option that reaches the provider.
type ladoModeConversation struct {
	*fakeConversation
	mu      sync.Mutex
	mode    string
	applied []string
}

func (c *ladoModeConversation) ListConfigOptions(context.Context) ([]ports.ChatConfigOption, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return []ports.ChatConfigOption{{
		ID: "mode", Type: ports.ChatConfigOptionSelect,
		Current: ports.ChatConfigOptionValue{Select: c.mode},
		Choices: []ports.ChatConfigOptionChoice{
			{Value: "default"}, {Value: "acceptEdits"}, {Value: "auto"}, {Value: "bypassPermissions"},
		},
	}}, nil
}

func (c *ladoModeConversation) SetConfigOption(ctx context.Context, id string, value ports.ChatConfigOptionValue) ([]ports.ChatConfigOption, error) {
	c.mu.Lock()
	c.applied = append(c.applied, id+":"+value.Select)
	if id == "mode" {
		c.mode = value.Select
	}
	c.mu.Unlock()
	return c.ListConfigOptions(ctx)
}

func (c *ladoModeConversation) appliedOptions() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.applied...)
}

func TestSetConfigOptionAsksTheLadoGate(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	const worker = domain.SessionID("p1-2")
	if _, err := st.CreateSession(ctx, domain.SessionRecord{
		ID: worker, ProjectID: testProject, Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		Mode: domain.SessionModeChat, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed worker: %v", err)
	}
	conv := &ladoModeConversation{fakeConversation: newFakeConversation(), mode: "acceptEdits"}
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return "lado-config-option-id" },
	})
	t.Cleanup(func() { _ = svc.Stop(ctx, worker) })
	if _, err := svc.Start(ctx, chatsvc.StartConfig{
		SessionID: worker, ProjectID: testProject, Harness: domain.HarnessClaudeCode, WorkspacePath: t.TempDir(),
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	started := len(conv.appliedOptions())
	refusal := errors.New("refused by LADO")
	gate := &ladoRecordingGate{modeErr: refusal}
	svc.SetWorkGate(gate)

	if _, err := svc.SetConfigOption(ctx, worker, "mode", ports.ChatConfigOptionValue{Select: "bypassPermissions"}); !errors.Is(err, refusal) {
		t.Fatalf("SetConfigOption error = %v, want the gate's refusal", err)
	}
	if want := []domain.PermissionMode{domain.PermissionModeBypassPermissions}; !reflect.DeepEqual(gate.modes, want) {
		t.Fatalf("gate saw %v, want %v", gate.modes, want)
	}
	if applied := conv.appliedOptions()[started:]; len(applied) != 0 {
		t.Fatalf("provider received %v after a refusal, want nothing", applied)
	}

	// An option that selects no approval mode does not ask the gate, and a
	// mode the gate allows reaches the provider and is recorded.
	gate.modeErr = nil
	if _, err := svc.SetConfigOption(ctx, worker, "model", ports.ChatConfigOptionValue{Select: "opus"}); err != nil {
		t.Fatalf("SetConfigOption model: %v", err)
	}
	if _, err := svc.SetConfigOption(ctx, worker, "mode", ports.ChatConfigOptionValue{Select: "auto"}); err != nil {
		t.Fatalf("SetConfigOption mode: %v", err)
	}
	if want := []domain.PermissionMode{domain.PermissionModeBypassPermissions, domain.PermissionModeAuto}; !reflect.DeepEqual(gate.modes, want) {
		t.Fatalf("gate saw %v, want %v", gate.modes, want)
	}
	if applied, want := conv.appliedOptions()[started:], []string{"model:opus", "mode:auto"}; !reflect.DeepEqual(applied, want) {
		t.Fatalf("provider received %v, want %v", applied, want)
	}
	if conversation, err := st.ConversationForSession(ctx, worker); err != nil || conversation.Settings.ApprovalMode != domain.PermissionModeAuto {
		t.Fatalf("stored approval = %q (%v), want auto", conversation.Settings.ApprovalMode, err)
	}
}

// ladoReadOnlyGate marks one session read-only, as LADO's gate marks a plan
// worker.
type ladoReadOnlyGate struct {
	ladoRecordingGate
	readOnly domain.SessionID
}

func (g *ladoReadOnlyGate) ReadOnlySession(_ context.Context, id domain.SessionID) bool {
	return id == g.readOnly
}

// A session LADO keeps read-only, a plan worker, starts its provider in the
// read-only sandbox, as a reviewer does; another session does not.
func TestLadoReadOnlySessionStartsReadOnly(t *testing.T) {
	for _, readOnly := range []bool{true, false} {
		st := openStore(t)
		provider := newFakeConversation()
		var started ports.ChatStartConfig
		svc := chatsvc.New(chatsvc.Options{
			Store: st, Sessions: st,
			Drivers: fakeRegistry{driver: fakeDriver{conv: provider, startCfg: &started}},
			Log:     slog.New(slog.DiscardHandler),
			NewID:   func() string { return "plan-conversation" },
		})
		gate := &ladoReadOnlyGate{}
		if readOnly {
			gate.readOnly = testSession
		}
		svc.SetWorkGate(gate)
		if _, err := svc.Start(context.Background(), chatsvc.StartConfig{
			SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex, WorkspacePath: t.TempDir(),
		}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if started.ReadOnly != readOnly {
			t.Fatalf("read-only %v: provider started with ReadOnly %v", readOnly, started.ReadOnly)
		}
		svc.StopAll(context.Background())
	}
}

// ladoModelConversation offers a model and an effort option, as Claude Code's
// provider does, and records every option that reaches the provider.
type ladoModelConversation struct {
	*fakeConversation
	mu      sync.Mutex
	modelID string
	current map[string]string
	applied []string
	listErr error
}

func (c *ladoModelConversation) ListConfigOptions(context.Context) ([]ports.ChatConfigOption, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.listErr != nil {
		return nil, c.listErr
	}
	return []ports.ChatConfigOption{
		{
			ID: c.modelID, Category: "model", Type: ports.ChatConfigOptionSelect,
			Current: ports.ChatConfigOptionValue{Select: c.current[c.modelID]},
			Choices: []ports.ChatConfigOptionChoice{{Value: "default"}, {Value: "opus"}, {Value: "sonnet"}},
		},
		{
			ID: "effort", Category: "thought_level", Type: ports.ChatConfigOptionSelect,
			Current: ports.ChatConfigOptionValue{Select: c.current["effort"]},
			Choices: []ports.ChatConfigOptionChoice{{Value: "low"}, {Value: "high"}},
		},
	}, nil
}

func (c *ladoModelConversation) SetConfigOption(ctx context.Context, id string, value ports.ChatConfigOptionValue) ([]ports.ChatConfigOption, error) {
	c.mu.Lock()
	c.applied = append(c.applied, id+":"+value.Select)
	c.current[id] = value.Select
	c.mu.Unlock()
	return c.ListConfigOptions(ctx)
}

func (c *ladoModelConversation) appliedOptions() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.applied...)
}

func (c *ladoModelConversation) failCatalog(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.listErr = err
}

type ladoModelPolicies map[string]domain.LadoEntryPolicy

func (p ladoModelPolicies) LadoEntryPolicyByClientRequest(_ context.Context, id string) (domain.LadoEntryPolicy, bool, error) {
	policy, ok := p[id]
	return policy, ok, nil
}

const ladoModelSession = domain.SessionID("p1-2")

type ladoModelFixture struct {
	svc  *chatsvc.Service
	conv *ladoModelConversation
	// started is how many options the provider had taken before the test.
	started int
	stored  func() domain.ConversationSettings
}

func (f ladoModelFixture) sent() []string { return f.conv.appliedOptions()[f.started:] }

// startLadoGatedChat runs a Claude Code Chat on opus for conv behind LADO's own
// gate, for the kind of session clientRequestID and kind make it. It returns
// the service and a read of the stored settings.
func startLadoGatedChat(t *testing.T, kind domain.SessionKind, clientRequestID string, conv ports.ChatConversation) (*chatsvc.Service, func() domain.ConversationSettings) {
	t.Helper()
	st := openStore(t)
	ctx := context.Background()
	if _, err := st.CreateSession(ctx, domain.SessionRecord{
		ID: ladoModelSession, ProjectID: testProject, Kind: kind, Harness: domain.HarnessClaudeCode,
		Mode: domain.SessionModeChat, ClientRequestID: clientRequestID, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return "lado-model-id" },
	})
	t.Cleanup(func() { _ = svc.Stop(ctx, ladoModelSession) })
	if _, err := svc.Start(ctx, chatsvc.StartConfig{
		SessionID: ladoModelSession, ProjectID: testProject, Harness: domain.HarnessClaudeCode, WorkspacePath: t.TempDir(),
		Model: "opus", Effort: "high", Permissions: domain.PermissionModeAuto,
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	policies := ladoModelPolicies{"lado:entry-1/1": {Ceiling: domain.PermissionModeAuto}}
	svc.SetWorkGate(ladogate.New(st, st, st, policies, st))
	return svc, func() domain.ConversationSettings {
		conversation, err := st.ConversationForSession(ctx, ladoModelSession)
		if err != nil {
			t.Fatalf("ConversationForSession: %v", err)
		}
		return conversation.Settings
	}
}

// startLadoModelSession runs that Chat with a model and an effort option.
func startLadoModelSession(t *testing.T, kind domain.SessionKind, clientRequestID, modelOptionID string) ladoModelFixture {
	t.Helper()
	conv := &ladoModelConversation{
		fakeConversation: newFakeConversation(), modelID: modelOptionID,
		current: map[string]string{modelOptionID: "opus", "effort": "high"},
	}
	svc, stored := startLadoGatedChat(t, kind, clientRequestID, conv)
	return ladoModelFixture{svc: svc, conv: conv, started: len(conv.appliedOptions()), stored: stored}
}

func startLadoModelExecution(t *testing.T) ladoModelFixture {
	t.Helper()
	return startLadoModelSession(t, domain.KindWorker, "lado:entry-1/1", "model")
}

func requireLadoModelRefusal(t *testing.T, err error) {
	t.Helper()
	requireLadoFixed(t, err, "model")
}

// requireLadoFixed wants the gate's refusal naming change, or no change at all
// when change is empty.
func requireLadoFixed(t *testing.T, err error, change string) {
	t.Helper()
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Kind != apierr.KindConflict || refusal.Code != "LADO_EXECUTION_FIXED" {
		t.Fatalf("error = %v, want a 409 LADO_EXECUTION_FIXED", err)
	}
	want := map[string]any{"sessionId": string(ladoModelSession)}
	if change != "" {
		want["change"] = change
	}
	if !reflect.DeepEqual(refusal.Details, want) {
		t.Fatalf("details = %v, want %v", refusal.Details, want)
	}
}

// ladoFixedSessions are the sessions LADO starts, which keep what they were
// started with, beside the ones a person or the orchestrator starts.
var ladoFixedSessions = []struct {
	name            string
	kind            domain.SessionKind
	clientRequestID string
	fixed           bool
}{
	{"execution", domain.KindWorker, "lado:entry-1/1", true},
	{"plan worker", domain.KindWorker, domain.LadoPlanWorkerClientRequestID("req-1", domain.LadoPlanRoleDesigner, 1), true},
	{"gardener", domain.KindWorker, domain.LadoGardenerClientRequestID(testProject, "run-1", 1), true},
	{"plain worker", domain.KindWorker, "", false},
	{"orchestrator", domain.KindOrchestrator, "", false},
}

// Every LADO session keeps the model it was started with on both of the
// chat's ways to change it (#111); other sessions change it as upstream.
func TestLadoSessionsKeepTheirModel(t *testing.T) {
	routes := []struct {
		name string
		pick func(*chatsvc.Service) error
	}{
		{"turn settings", func(svc *chatsvc.Service) error {
			_, err := svc.SetTurnSettings(context.Background(), ladoModelSession, domain.ConversationSettings{
				Model: "sonnet", ReasoningEffort: "high", ApprovalMode: domain.PermissionModeAuto,
			})
			return err
		}},
		{"config option", func(svc *chatsvc.Service) error {
			_, err := svc.SetConfigOption(context.Background(), ladoModelSession, "model", ports.ChatConfigOptionValue{Select: "sonnet"})
			return err
		}},
	}
	for _, session := range ladoFixedSessions {
		for _, route := range routes {
			t.Run(session.name+"/"+route.name, func(t *testing.T) {
				f := startLadoModelSession(t, session.kind, session.clientRequestID, "model")
				before := f.stored()
				err := route.pick(f.svc)
				if !session.fixed {
					if err != nil || f.stored().Model != "sonnet" {
						t.Fatalf("model = %q (%v), want sonnet", f.stored().Model, err)
					}
					return
				}
				requireLadoModelRefusal(t, err)
				if got := f.stored(); got != before || got.Model != "opus" {
					t.Fatalf("stored settings = %+v after a refusal, want %+v", got, before)
				}
				if sent := f.sent(); len(sent) != 0 {
					t.Fatalf("provider received %v after a refusal, want nothing", sent)
				}
			})
		}
	}
}

func TestLadoExecutionTurnSettingsKeepTheModel(t *testing.T) {
	f := startLadoModelExecution(t)
	ctx := context.Background()
	before := f.stored()
	_, err := f.svc.SetTurnSettings(ctx, ladoModelSession, domain.ConversationSettings{ReasoningEffort: "low"})
	requireLadoModelRefusal(t, err)
	if got := f.stored(); got != before {
		t.Fatalf("stored settings = %+v after a refusal, want %+v", got, before)
	}

	want := domain.ConversationSettings{Model: "opus", ReasoningEffort: "low", ApprovalMode: domain.PermissionModeAuto}
	got, err := f.svc.SetTurnSettings(ctx, ladoModelSession, domain.ConversationSettings{
		Model: "opus", ReasoningEffort: "low", ApprovalMode: domain.PermissionModeBypassPermissions,
	})
	if err != nil || got != want || f.stored() != want {
		t.Fatalf("an effort change = %+v (%v), stored %+v; want %+v", got, err, f.stored(), want)
	}
}

func TestLadoExecutionConfigOptionsKeepTheModel(t *testing.T) {
	ctx := context.Background()
	pick := func(f ladoModelFixture, option, value string) error {
		_, err := f.svc.SetConfigOption(ctx, ladoModelSession, option, ports.ChatConfigOptionValue{Select: value})
		return err
	}
	t.Run("the current model and another effort pass", func(t *testing.T) {
		f := startLadoModelExecution(t)
		for _, option := range [][2]string{{"model", "opus"}, {"effort", "low"}} {
			if err := pick(f, option[0], option[1]); err != nil {
				t.Fatalf("pick %v: %v", option, err)
			}
		}
		if sent, want := f.sent(), []string{"model:opus", "effort:low"}; !reflect.DeepEqual(sent, want) {
			t.Fatalf("provider received %v, want %v", sent, want)
		}
	})
	t.Run("a model option under another id is refused", func(t *testing.T) {
		f := startLadoModelSession(t, domain.KindWorker, "lado:entry-1/1", "llm")
		requireLadoModelRefusal(t, pick(f, "llm", "sonnet"))
		if sent := f.sent(); len(sent) != 0 {
			t.Fatalf("provider received %v after a refusal, want nothing", sent)
		}
	})
	t.Run("an unreadable catalog refuses the model", func(t *testing.T) {
		f := startLadoModelExecution(t)
		f.conv.failCatalog(errors.New("catalog unavailable"))
		requireLadoModelRefusal(t, pick(f, "model", "opus"))
		if sent := f.sent(); len(sent) != 0 {
			t.Fatalf("provider received %v after a refusal, want nothing", sent)
		}
	})
}

// A gate that cannot decide refuses with its own error, not as a fixed model.
func TestLadoModelChangePassesOtherGateErrors(t *testing.T) {
	h := newHarness(t)
	unreadable := errors.New("LADO gate: database is locked")
	h.svc.SetWorkGate(&ladoRecordingGate{changeErr: unreadable})
	_, err := h.svc.SetTurnSettings(context.Background(), testSession, domain.ConversationSettings{Model: "gpt-5.4"})
	var refusal *apierr.Error
	if !errors.Is(err, unreadable) || errors.As(err, &refusal) {
		t.Fatalf("SetTurnSettings error = %v, want the gate's own", err)
	}
}

func ladoFixedRefusal(err error) bool {
	var refusal *apierr.Error
	return errors.As(err, &refusal) && refusal.Code == "LADO_EXECUTION_FIXED"
}

// Switch-and-continue sets a running turn's agent, model and approval past
// the checks of #111, so a LADO session refuses it before anything changes
// (#114), whichever of them the request names.
func TestLadoSessionsRefuseSwitchAndContinue(t *testing.T) {
	requests := map[string]chatsvc.SwitchAndContinueRequest{
		"another model":  {Model: "sonnet"},
		"another effort": {Model: "opus", ReasoningEffort: "low"},
		"another agent":  {TargetHarness: domain.HarnessCodex},
		"bypass":         {Model: "opus", PermissionMode: domain.PermissionModeBypassPermissions},
	}
	for _, session := range ladoFixedSessions {
		for name, request := range requests {
			t.Run(session.name+"/"+name, func(t *testing.T) {
				f := startLadoModelSession(t, session.kind, session.clientRequestID, "model")
				before := f.stored()
				request.ExpectedTurnID, request.IdempotencyKey = "turn-1", "switch-1"
				_, err := f.svc.SwitchAndContinue(context.Background(), ladoModelSession, request)
				if !session.fixed {
					if ladoFixedRefusal(err) {
						t.Fatalf("error = %v, want upstream's own answer", err)
					}
					return
				}
				requireLadoFixed(t, err, "")
				if got := f.stored(); got != before {
					t.Fatalf("stored settings = %+v after a refusal, want %+v", got, before)
				}
				if sent := f.sent(); len(sent) != 0 {
					t.Fatalf("provider received %v after a refusal, want nothing", sent)
				}
			})
		}
	}
}

// A goal keeps the agent working on its own, so a LADO session starts and
// resumes none (#114). It can still pause, read and clear one.
func TestLadoSessionsTakeNoGoal(t *testing.T) {
	ctx := context.Background()
	for _, session := range ladoFixedSessions {
		t.Run(session.name, func(t *testing.T) {
			conv := &goalConversation{fakeConversation: newFakeConversation()}
			svc, _ := startLadoGatedChat(t, session.kind, session.clientRequestID, conv)
			_, startErr := svc.StartGoal(ctx, ladoModelSession, "Ship the release", nil)
			_, resumeErr := svc.SetGoalStatus(ctx, ladoModelSession, ports.ChatGoalActive)
			if session.fixed {
				requireLadoFixed(t, startErr, "goal")
				requireLadoFixed(t, resumeErr, "goal")
				if conv.objective != "" || len(conv.statuses) != 0 {
					t.Fatalf("the agent got objective %q and statuses %v after a refusal, want nothing", conv.objective, conv.statuses)
				}
			} else if startErr != nil || resumeErr != nil || conv.objective != "Ship the release" {
				t.Fatalf("start = %v, resume = %v, objective %q; want upstream's goal", startErr, resumeErr, conv.objective)
			}

			asked := len(conv.statuses)
			if _, err := svc.SetGoalStatus(ctx, ladoModelSession, ports.ChatGoalPaused); err != nil {
				t.Fatalf("pause: %v", err)
			}
			if _, err := svc.Goal(ctx, ladoModelSession); err != nil {
				t.Fatalf("read: %v", err)
			}
			if err := svc.ClearGoal(ctx, ladoModelSession); err != nil {
				t.Fatalf("clear: %v", err)
			}
			if got := conv.statuses[asked:]; len(got) != 1 || got[0] != ports.ChatGoalPaused || conv.cleared != 1 {
				t.Fatalf("the agent saw statuses %v and %d clears, want one pause and one clear", got, conv.cleared)
			}
		})
	}
}
