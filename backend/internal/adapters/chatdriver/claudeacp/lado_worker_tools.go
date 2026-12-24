package claudeacp

// LADO fork (#67): LADO 가 시작한 Claude Code 워커의 Chat 세션은 엄격 MCP
// 모드로 시작해 AO 의 ao 서버(ACP mcpServers)와 허용 서버 파일의 서버만 받고,
// 쓰지 않는 기본 도구 여섯 개를 받지 않는다. 세션 관리자가 기본 env 에 표식
// (domain.LadoWorkerToolTrimEnv·domain.LadoWorkerMCPConfigEnv)을 달고, 컨트롤러가
// 뜰 때 허용 서버 파일을 쓴다. 세션 옵션은 그 뒤에 만들어지므로 여기서 그
// 파일을 읽는다. 옵션은 claude-agent-acp 가 Claude Agent SDK 에 넘긴다.

import (
	"slices"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/claudecode"
	acpdriver "github.com/aoagents/agent-orchestrator/backend/internal/adapters/chatdriver/acp"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// addLadoWorkerToolTrim 은 줄이기 표식이 있는 세션의 options 에 엄격 MCP 모드와
// 빼는 도구를 더한다. 앞 갈래(ReadOnly 의 리뷰어 목록, 계획 워커 목록)가 넣은
// disallowedTools 는 그대로 두고 새 슬라이스에 여섯 도구를 덧붙인다.
//
// ReadOnly 세션(Chat 의 계획 워커)은 리뷰어 목록이 이미 mcp__* 를 막으므로
// 허용 서버를 붙이지 않는다. 붙여도 서버 안내문만 첫 요청에 더해진다. 도구를
// 모두 끈 세션(DisableTools)은 이미 가장 좁으므로 건드리지 않는다. 허용 서버
// 파일을 읽지 못하면 서버 없이(ao 만) 시작한다.
func addLadoWorkerToolTrim(cfg acpdriver.LaunchConfig, options map[string]any) {
	if cfg.DisableTools || cfg.Env[domain.LadoWorkerToolTrimEnv] != "1" {
		return
	}
	options["strictMcpConfig"] = true
	existing, _ := options["disallowedTools"].([]string)
	disallowed := slices.Clone(existing)
	for _, tool := range domain.LadoWorkerDisallowedTools {
		if !slices.Contains(disallowed, tool) {
			disallowed = append(disallowed, tool)
		}
	}
	options["disallowedTools"] = disallowed
	if cfg.ReadOnly {
		return
	}
	if cfg.Env[domain.LadoPlanWorkerEnv] != "1" {
		// Upstream allows starting AO subagents by default; LADO refuses them.
		delete(options, "allowedTools")
	}
	path := strings.TrimSpace(cfg.Env[domain.LadoWorkerMCPConfigEnv])
	if path == "" {
		return
	}
	servers, err := claudecode.ReadLadoWorkerMCPFile(path)
	if err != nil || len(servers) == 0 {
		return
	}
	options["mcpServers"] = servers
}
