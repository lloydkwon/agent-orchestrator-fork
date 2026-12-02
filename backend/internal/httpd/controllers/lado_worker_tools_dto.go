package controllers

// LADO fork (#67): LADO 워커 도구 설정의 요청·응답.

import "github.com/aoagents/agent-orchestrator/backend/internal/domain"

// LadoWorkerToolsSettingsResponse is the LADO worker tools setting.
type LadoWorkerToolsSettingsResponse struct {
	// Trim starts the Claude Code workers LADO starts in strict MCP mode: they
	// get AO's own server and the servers in mcpServers only, without
	// claude.ai connectors, plugin MCP servers or the built-in tools they do
	// not use.
	Trim bool `json:"trim"`
	// MCPServers are the MCP servers those workers keep while trimming is on.
	MCPServers []string `json:"mcpServers" description:"The MCP servers LADO's Claude Code workers keep while trimming is on: names from the user's Claude Code settings or LADO's managed servers, and claude-in-chrome, which also needs the LADO workers switch of Claude in Chrome."`
}

// LadoWorkerToolsSettingsRequest replaces the setting. Both fields are
// required. Adding a server or turning trimming off needs a human-presence
// proof over these exact bytes; removing servers and turning trimming on
// need none.
type LadoWorkerToolsSettingsRequest struct {
	Trim       *bool     `json:"trim" nullable:"false"`
	MCPServers *[]string `json:"mcpServers" nullable:"false" maxItems:"32" description:"Each name starts with a letter or digit and uses only letters, digits, _ and -, up to 64 characters; names may not repeat ignoring case, and ao is AO's own server. An invalid list refuses with LADO_WORKER_TOOLS_INVALID."`
}

func ladoWorkerToolsSettingsResponse(s domain.LadoWorkerToolsSettings) LadoWorkerToolsSettingsResponse {
	return LadoWorkerToolsSettingsResponse{
		Trim:       s.Trim,
		MCPServers: append(make([]string, 0, len(s.MCPServers)), s.MCPServers...),
	}
}
