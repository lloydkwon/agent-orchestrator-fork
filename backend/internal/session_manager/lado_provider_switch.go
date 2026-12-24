package sessionmanager

// LADO fork (#63): what a Chat provider switch's target needs from LADO.
// Upstream's switch starts the target with the source's registered launch; the
// chat service asks here for the parts LADO builds for an agent (see
// service/chat/lado_provider_switch.go). A terminal switch needs none of this:
// it publishes the target's row before the relaunch builds the prompt, and
// the codex adapter adds LADO's servers to a Codex terminal.

import (
	"context"
	"fmt"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// LadoChatSwitchTarget gives a Chat switch target the system prompt built for
// harness and the MCP servers LADO manages for it: those of a Codex target,
// none of a source's for any other. Without LADO's hooks cfg stays as it is.
func (m *Manager) LadoChatSwitchTarget(ctx context.Context, id domain.SessionID, harness domain.AgentHarness, cfg ports.ChatControllerStart) (ports.ChatControllerStart, error) {
	if m.ladoPrompt == nil && m.ladoChatMCP == nil {
		return cfg, nil
	}
	rec, found, err := m.store.GetSession(ctx, id)
	if err != nil {
		return cfg, fmt.Errorf("LADO switch target %s: %w", id, err)
	}
	if !found {
		return cfg, fmt.Errorf("LADO switch target %s: %w", id, ErrNotFound)
	}
	if m.ladoPrompt != nil {
		project, err := m.loadSessionProject(ctx, rec)
		if err != nil {
			return cfg, fmt.Errorf("LADO switch target %s: %w", id, err)
		}
		launch, err := m.launchSourceFor(ctx, rec, project)
		if err != nil {
			return cfg, fmt.Errorf("LADO switch target %s: %w", id, err)
		}
		prompt, err := m.launchSystemPrompt(withLadoPromptHarness(ctx, harness), rec, launch, true)
		if err != nil {
			return cfg, fmt.Errorf("LADO switch target %s: system prompt: %w", id, err)
		}
		cfg.SystemPrompt = prompt
	}
	if m.ladoChatMCP != nil {
		managed, err := m.ladoChatMCP(ctx, rec)
		if err != nil {
			return cfg, fmt.Errorf("LADO switch target %s: managed servers: %w", id, err)
		}
		cfg.MCPServers = ladoSwitchServers(cfg.MCPServers, managed, harness)
	}
	return cfg, nil
}

// ladoSwitchServers is servers without LADO's managed ones, then, for a Codex
// target, the managed ones again, except one named ao, as chatMCPServers adds
// them. It builds a new slice; servers stays as it is.
func ladoSwitchServers(servers, managed []ports.ChatMCPServerConfig, harness domain.AgentHarness) []ports.ChatMCPServerConfig {
	names := make(map[string]bool, len(managed))
	for _, server := range managed {
		if !strings.EqualFold(server.Name, "ao") {
			names[strings.ToLower(server.Name)] = true
		}
	}
	out := make([]ports.ChatMCPServerConfig, 0, len(servers)+len(managed))
	for _, server := range servers {
		if !names[strings.ToLower(server.Name)] {
			out = append(out, server)
		}
	}
	if harness != domain.HarnessCodex {
		return out
	}
	for _, server := range managed {
		if !strings.EqualFold(server.Name, "ao") {
			out = append(out, server)
		}
	}
	return out
}
