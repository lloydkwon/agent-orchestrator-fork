package sessionmanager

// LADO fork: the MCP servers LADO manages reach a Codex Chat session among the
// tool servers AO passes to the Chat driver, next to its own ao server
// (docs/LJY-PRD/HARNESS.md §9). A Codex terminal session gets them as -c
// options from the codex adapter, and a Claude Code session from its config
// home (lado_setup_home.go).

import (
	"context"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// LadoChatServers returns the MCP servers LADO manages for a Codex session.
type LadoChatServers func(ctx context.Context, rec domain.SessionRecord) ([]ports.ChatMCPServerConfig, error)

// SetLadoChatServers installs LADO's servers for Codex Chat sessions. The
// daemon calls it before anything can spawn; nil keeps upstream behavior.
func (m *Manager) SetLadoChatServers(servers LadoChatServers) {
	m.ladoChatMCP = servers
}

// chatMCPServers is the tool servers a Chat session on harness gets: AO's own
// and the user's connectors, then the ones LADO manages (withLadoChatServers).
// It marks env first: a LADO worker with trimmed tools gets no connectors
// (session_connectors.go).
func (m *Manager) chatMCPServers(ctx context.Context, rec domain.SessionRecord, harness domain.AgentHarness, workspace string, env map[string]string) ([]ports.ChatMCPServerConfig, error) {
	m.markLadoChatEnv(ctx, rec, harness, env)
	return m.withLadoChatServers(ctx, rec, harness, m.sessionMCPServers(ctx, harness, rec.ProjectID, workspace, env))
}

// chatMCPServersWithoutConnectors is chatMCPServers for the launches upstream
// gives AO's own server and no connectors: the target of a cold provider
// switch (chat_cold_switch.go) and a bot session (bot_spawn.go,
// bot_lifecycle.go).
func (m *Manager) chatMCPServersWithoutConnectors(ctx context.Context, rec domain.SessionRecord, harness domain.AgentHarness, env map[string]string) ([]ports.ChatMCPServerConfig, error) {
	m.markLadoChatEnv(ctx, rec, harness, env)
	return m.withLadoChatServers(ctx, rec, harness, m.aoMCPServers(ctx, harness, env))
}

// markLadoChatEnv marks the base environment of a Chat launch: the Chat driver
// reads a read-only LADO session's mark from it for its session options
// (lado_setup_home.go), and a LADO worker's whose MCP servers and tools are
// trimmed (issue #67, markLadoWorkerToolsChatEnv). Only the marks, as a resume
// or reconnect must not touch a running worker's home or file.
func (m *Manager) markLadoChatEnv(ctx context.Context, rec domain.SessionRecord, harness domain.AgentHarness, env map[string]string) {
	markLadoReadOnlyEnv(rec, env)
	m.markLadoWorkerToolsChatEnv(ctx, rec, harness, env)
}

// withLadoChatServers is servers as LADO changes them for a Chat session on
// harness. A Codex session gets the ones LADO manages too, except one named
// ao, which the adoption's conflict check blocks too. An error fails the
// launch rather than start the session without its managed servers. A LADO
// worker on LADO's virtual X display gets AO's server without computer use
// (issue #72).
func (m *Manager) withLadoChatServers(ctx context.Context, rec domain.SessionRecord, harness domain.AgentHarness, servers []ports.ChatMCPServerConfig) ([]ports.ChatMCPServerConfig, error) {
	if m.ladoWithholdsComputerUse(rec) {
		// #72: AO's computer use drives the daemon's (the person's) display,
		// around the worker's own (lado_worker_display.go).
		servers = withoutAOComputerUse(servers)
	}
	if m.ladoChatMCP == nil || harness != domain.HarnessCodex {
		return servers, nil
	}
	managed, err := m.ladoChatMCP(ctx, rec)
	if err != nil {
		return nil, err
	}
	for _, server := range managed {
		if strings.EqualFold(server.Name, "ao") {
			m.logger.Warn("LADO leaves out a managed MCP server named like AO's own", "sessionID", rec.ID, "server", server.Name)
			continue
		}
		servers = append(servers, server)
	}
	return servers, nil
}
