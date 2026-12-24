package chat_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	chatsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/chat"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/store"
)

// LADO fork (#63): upstream's provider switch replaced the session manager's
// SwitchAgent, so the switch asks the LADO gate itself. It asks before it looks
// for the running agent, so a stopped chat, which upstream hands over cold, is
// refused as a live one is and its agent is not woken first (#108).
func TestLadoGateRefusesAProviderSwitchOfAnExecution(t *testing.T) {
	for _, chat := range []struct {
		name    string
		stopped bool
	}{{name: "live chat"}, {name: "stopped chat", stopped: true}} {
		t.Run(chat.name, func(t *testing.T) {
			h, _, driver := newEditHarness(t, false)
			ctx := context.Background()
			before, err := h.svc.Snapshot(ctx, testSession)
			if err != nil {
				t.Fatal(err)
			}
			source := domain.HarnessCodex
			woken := 0
			if chat.stopped {
				if err := h.svc.Stop(ctx, testSession); err != nil {
					t.Fatal(err)
				}
				h.svc.SetResumeAgentCallback(func(context.Context, domain.SessionID) error {
					woken++
					return errors.New("agent will not start")
				})
				h.svc.SetColdSwitchLauncher(func(ctx context.Context, id domain.SessionID, target domain.AgentHarness, start func(context.Context, chatsvc.StartConfig) error) error {
					return start(ctx, chatsvc.StartConfig{SessionID: id, ProjectID: testProject, Harness: target, WorkspacePath: t.TempDir(), Permissions: ports.PermissionModeAuto})
				})
			}
			refusal := errors.New("refused by LADO")
			gate := &ladoRecordingGate{changeErr: refusal}
			h.svc.SetWorkGate(gate)
			other := domain.ProviderSwitchRequest{TargetHarness: domain.HarnessClaudeCode}
			queued := domain.ProviderSwitchRequest{TargetHarness: domain.HarnessClaudeCode, IdempotencyKey: "lado-queued", QueueWhenBusy: true}

			for _, entry := range []struct {
				name string
				call func() error
			}{
				{"SwitchProvider", func() error { return h.svc.SwitchProvider(ctx, testSession, other) }},
				// Picks for the agent already running are refused too: they would set
				// the approval mode without the gate's ceiling.
				{"SwitchProviderReport with picks", func() error {
					_, err := h.svc.SwitchProviderReport(ctx, testSession, domain.ProviderSwitchRequest{TargetHarness: source, PermissionMode: domain.PermissionModeBypassPermissions})
					return err
				}},
				{"SwitchProviderAndSend", func() error {
					_, err := h.svc.SwitchProviderAndSend(ctx, testSession, other, ports.ChatUserMessage{Text: "go on", ClientMessageID: "lado-switch-1"})
					return err
				}},
				{"SwitchProviderAndSend queueing the switch", func() error {
					_, err := h.svc.SwitchProviderAndSend(ctx, testSession, queued, ports.ChatUserMessage{Text: "later", ClientMessageID: "lado-switch-2"})
					return err
				}},
			} {
				gate.changes = nil
				if err := entry.call(); !errors.Is(err, refusal) || !reflect.DeepEqual(gate.changes, []domain.SessionID{testSession}) {
					t.Fatalf("%s = %v after the gate saw %v, want its refusal", entry.name, err, gate.changes)
				}
			}
			driver.mu.Lock()
			starts := driver.startCalls
			driver.mu.Unlock()
			if starts != 1 || woken != 0 {
				t.Fatalf("driver started %d times and the agent was woken %d times, want the first start only", starts, woken)
			}
			after, _, err := h.st.GetSession(ctx, testSession)
			if err != nil {
				t.Fatal(err)
			}
			conversation, err := h.st.ConversationForSession(ctx, testSession)
			if err != nil {
				t.Fatal(err)
			}
			if after.Harness != before.Harness || conversation.Settings.ApprovalMode != before.Conversation.Settings.ApprovalMode {
				t.Fatalf("after the refusals the chat runs %q with %+v, want %q with %+v", after.Harness, conversation.Settings, before.Harness, before.Conversation.Settings)
			}

			// Without a refusal the switch goes through.
			gate.changeErr = nil
			if err := h.svc.SwitchProvider(ctx, testSession, other); err != nil {
				t.Fatalf("SwitchProvider without a refusal: %v", err)
			}
		})
	}
}

// A switch that waits in the queue asks the gate again when its message's turn
// comes, and the chat stays on its agent when the gate refuses then.
func TestLadoGateRefusesAQueuedProviderSwitch(t *testing.T) {
	h, _, driver := newEditHarness(t, false)
	ctx := context.Background()
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: "long task", Origin: domain.MessageOriginHuman}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1"})
	h.awaitSnapshot(t, func(snapshot store.ConversationSnapshot) bool {
		return len(snapshot.Turns) == 1 && snapshot.Turns[0].State == domain.TurnStateRunning
	})
	request := domain.ProviderSwitchRequest{TargetHarness: domain.HarnessClaudeCode, IdempotencyKey: "queued", QueueWhenBusy: true}
	turn, switched, err := switchAndSend(ctx, h, testSession, request, ports.ChatUserMessage{Text: "over to Claude", Origin: domain.MessageOriginHuman, ClientMessageID: "for-claude"})
	if err != nil || switched || turn.State != domain.TurnStateQueued {
		t.Fatalf("switch and send while working = %+v, switched %v, %v; want the message queued with its switch", turn, switched, err)
	}
	driver.mu.Lock()
	claude := driver.fresh
	driver.mu.Unlock()
	h.svc.SetWorkGate(&ladoRecordingGate{changeErr: errors.New("refused by LADO")})

	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-1", TurnState: domain.TurnStateCompleted})
	h.awaitSnapshot(t, func(snapshot store.ConversationSnapshot) bool {
		return slices.ContainsFunc(snapshot.Turns, func(turn domain.ConversationTurn) bool {
			return turn.State == domain.TurnStateFailed && strings.Contains(turn.ErrorMessage, "refused by LADO")
		})
	})
	if record, _, err := h.st.GetSession(ctx, testSession); err != nil || record.Harness != domain.HarnessCodex || len(claude.sentTexts()) != 0 {
		t.Fatalf("session runs %q (%v) and Claude got %q, want it on Codex and nothing sent", record.Harness, err, claude.sentTexts())
	}
}

// A switch target starts with LADO's parts of the launch built for its agent;
// the rest is the source's launch, as upstream copies it.
func TestProviderSwitchTargetGetsLadosLaunchForItsAgent(t *testing.T) {
	h, _, driver := newEditHarness(t, false)
	ctx := context.Background()
	var asked []domain.AgentHarness
	h.svc.SetLadoSwitchTarget(func(_ context.Context, id domain.SessionID, harness domain.AgentHarness, cfg chatsvc.StartConfig) (chatsvc.StartConfig, error) {
		if id != testSession {
			t.Errorf("LADO switch target asked for %q, want %q", id, testSession)
		}
		asked = append(asked, harness)
		cfg.SystemPrompt = "LADO prompt for " + string(harness)
		cfg.MCPServers = append(append([]ports.ChatMCPServerConfig(nil), cfg.MCPServers...), ports.ChatMCPServerConfig{Name: "docs", Type: "http", URL: "https://docs"})
		return cfg, nil
	})

	if err := h.svc.SwitchProvider(ctx, testSession, domain.ProviderSwitchRequest{TargetHarness: domain.HarnessClaudeCode}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(asked, []domain.AgentHarness{domain.HarnessClaudeCode}) {
		t.Fatalf("LADO switch target asked for %v, want Claude Code", asked)
	}
	driver.mu.Lock()
	started := driver.startConfigs[len(driver.startConfigs)-1]
	driver.mu.Unlock()
	// A handoff note, if any, follows the standing instructions.
	if !strings.HasPrefix(started.SystemPrompt, "LADO prompt for claude-code") {
		t.Fatalf("target started with prompt %q, want LADO's for Claude Code", started.SystemPrompt)
	}
	if n := len(started.MCPServers); n == 0 || started.MCPServers[n-1].Name != "docs" {
		t.Fatalf("target started with servers %+v, want LADO's docs server", started.MCPServers)
	}
}

// A failing build refuses the switch and the source keeps the chat.
func TestProviderSwitchKeepsTheSourceWhenLadosLaunchFails(t *testing.T) {
	h, _, driver := newEditHarness(t, false)
	ctx := context.Background()
	before, err := h.svc.Snapshot(ctx, testSession)
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("LADO_SETUP_CODEX_FAILED")
	h.svc.SetLadoSwitchTarget(func(context.Context, domain.SessionID, domain.AgentHarness, chatsvc.StartConfig) (chatsvc.StartConfig, error) {
		return chatsvc.StartConfig{}, failure
	})

	if err := h.svc.SwitchProvider(ctx, testSession, domain.ProviderSwitchRequest{TargetHarness: domain.HarnessClaudeCode}); !errors.Is(err, failure) {
		t.Fatalf("SwitchProvider = %v, want LADO's failure", err)
	}
	driver.mu.Lock()
	starts := driver.startCalls
	driver.mu.Unlock()
	if starts != 1 {
		t.Fatalf("driver started %d times, want no target", starts)
	}
	after, err := h.svc.Snapshot(ctx, testSession)
	if err != nil {
		t.Fatal(err)
	}
	if after.Harness != before.Harness {
		t.Fatalf("harness after a failed switch = %q, want the source's %q", after.Harness, before.Harness)
	}
}
