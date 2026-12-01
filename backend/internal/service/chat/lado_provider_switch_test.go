package chat_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	chatsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/chat"
)

// LADO fork (#63): upstream's provider switch replaced the session manager's
// SwitchAgent, so the switch asks the LADO gate itself.
func TestLadoGateRefusesAProviderSwitchOfAnExecution(t *testing.T) {
	h, _, driver := newEditHarness(t, false)
	ctx := context.Background()
	refusal := errors.New("refused by LADO")
	gate := &ladoRecordingGate{changeErr: refusal}
	h.svc.SetWorkGate(gate)
	before, err := h.svc.Snapshot(ctx, testSession)
	if err != nil {
		t.Fatal(err)
	}

	if err := h.svc.SwitchProvider(ctx, testSession, domain.ProviderSwitchRequest{TargetHarness: domain.HarnessClaudeCode}); !errors.Is(err, refusal) {
		t.Fatalf("SwitchProvider = %v, want the gate's refusal", err)
	}
	// Picks for the agent already running are refused too: they would set the
	// approval mode without the gate's ceiling.
	if _, err := h.svc.SwitchProviderReport(ctx, testSession, domain.ProviderSwitchRequest{
		TargetHarness: before.Harness, PermissionMode: domain.PermissionModeBypassPermissions,
	}); !errors.Is(err, refusal) {
		t.Fatalf("SwitchProviderReport with picks = %v, want the gate's refusal", err)
	}
	if _, _, err := h.svc.SwitchProviderAndSend(ctx, testSession, domain.ProviderSwitchRequest{TargetHarness: domain.HarnessClaudeCode},
		ports.ChatUserMessage{Text: "go on", ClientMessageID: "lado-switch-1"}); !errors.Is(err, refusal) {
		t.Fatalf("SwitchProviderAndSend = %v, want the gate's refusal", err)
	}
	if want := []domain.SessionID{testSession, testSession, testSession}; !reflect.DeepEqual(gate.changes, want) {
		t.Fatalf("gate saw %v, want %v", gate.changes, want)
	}
	driver.mu.Lock()
	starts := driver.startCalls
	driver.mu.Unlock()
	if starts != 1 {
		t.Fatalf("driver started %d times, want the source only", starts)
	}
	after, err := h.svc.Snapshot(ctx, testSession)
	if err != nil {
		t.Fatal(err)
	}
	if after.Harness != before.Harness || after.Conversation.Settings.ApprovalMode != before.Conversation.Settings.ApprovalMode {
		t.Fatalf("after the refusals the chat runs %q with %+v, want %q with %+v", after.Harness, after.Conversation.Settings, before.Harness, before.Conversation.Settings)
	}

	// Without a refusal the switch goes through.
	gate.changeErr = nil
	if err := h.svc.SwitchProvider(ctx, testSession, domain.ProviderSwitchRequest{TargetHarness: domain.HarnessClaudeCode}); err != nil {
		t.Fatalf("SwitchProvider without a refusal: %v", err)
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
	// The driver puts the handoff note after the standing instructions.
	if !strings.HasPrefix(started.SystemPrompt, "LADO prompt for claude-code\n") {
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
