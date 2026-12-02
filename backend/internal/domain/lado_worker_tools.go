package domain

// LADO fork (#67): LADO 가 시작하는 Claude Code 워커가 받는 MCP 서버와 도구를
// 줄이는 설정. 덮는 워커는 AO 의 ao 서버와 허용 목록의 MCP 서버만 받고,
// claude.ai 커넥터·플러그인 MCP·쓰지 않는 기본 도구는 받지 않는다.

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// LadoWorkerToolsSettings 는 데몬 전체에 하나인 LADO 워커 도구 설정이다.
// Trim 이 켜져 있으면 덮는 워커가 엄격 MCP 모드로 시작해 MCPServers 에 든
// 서버만 받는다. 꺼져 있으면 워커는 지금처럼 사용자 설정을 통째로 받는다.
type LadoWorkerToolsSettings struct {
	Trim       bool     `json:"trim"`
	MCPServers []string `json:"mcpServers"`
}

// DefaultLadoWorkerToolsSettings 는 누구도 바꾸기 전의 값이다. 부를 때마다 새
// 슬라이스를 돌려준다.
func DefaultLadoWorkerToolsSettings() LadoWorkerToolsSettings {
	return LadoWorkerToolsSettings{
		Trim:       true,
		MCPServers: []string{"atuin", LadoClaudeInChromeServer, "cua-driver"},
	}
}

// LadoWorkerDisallowedTools 는 덮는 워커에게서 빼는 Claude Code 기본 도구다.
// 9일 실측에서 워커가 한 번도 쓰지 않았다. 덧붙이는 쪽은 이 변수를 바꾸지 않고
// 새 슬라이스를 만든다.
var LadoWorkerDisallowedTools = []string{
	"Workflow",
	"ScheduleWakeup",
	"ReportFindings",
	"ListAgents",
	"CronCreate",
	"RemoteTrigger",
}

const (
	// LadoClaudeInChromeServer 는 Claude Code 내장 Claude in Chrome MCP 서버의
	// 이름이다. 사용자 설정에 정의가 없어 허용 서버 파일에는 쓰지 않고, 허용
	// 목록에 있느냐가 Claude in Chrome 의 위쪽 한도가 된다(AllowsClaudeInChrome).
	LadoClaudeInChromeServer = "claude-in-chrome"
	// LadoWorkerToolTrimEnv 가 "1" 이면 Claude Code 어댑터가 엄격 MCP 모드를
	// 켜고 LadoWorkerDisallowedTools 를 뺀다.
	LadoWorkerToolTrimEnv = "AO_LADO_TOOL_TRIM"
	// LadoWorkerMCPConfigEnv 는 그 세션의 허용 서버 파일 경로다.
	LadoWorkerMCPConfigEnv = "AO_LADO_WORKER_MCP_CONFIG"
	// ClaudeAIConnectorsEnv 를 "false" 로 두면 Claude Code 가 claude.ai
	// 커넥터를 자동으로 붙이지 않는다.
	ClaudeAIConnectorsEnv = "ENABLE_CLAUDEAI_MCP_SERVERS"
	// LadoWorkerMCPFileName 은 세션 프롬프트 폴더 안 허용 서버 파일의 이름이다.
	LadoWorkerMCPFileName = "lado-mcp.json"
)

// ErrLadoWorkerToolsInvalid 는 Validate 가 돌려주는 오류가 모두 감싸는 값이다.
var ErrLadoWorkerToolsInvalid = errors.New("invalid LADO worker tools settings")

// ladoWorkerToolsMaxServers 는 허용 목록에 둘 수 있는 서버 수의 한도다.
const ladoWorkerToolsMaxServers = 32

// ladoWorkerToolsReservedServer 는 AO 자신의 MCP 서버다. 늘 ACP 로 따로 붙으므로
// 허용 목록에 둘 수 없다.
const ladoWorkerToolsReservedServer = "ao"

var ladoWorkerToolsServerName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// Validate 는 허용 목록을 검사한다. 이름마다 영문·숫자로 시작하고 영문·숫자·
// _·- 로만 된 64자 이하여야 하며, 32개 이하, 대소문자를 무시해도 겹치지 않고,
// ao 는 둘 수 없다.
func (s LadoWorkerToolsSettings) Validate() error {
	if len(s.MCPServers) > ladoWorkerToolsMaxServers {
		return fmt.Errorf("%w: at most %d MCP servers, got %d", ErrLadoWorkerToolsInvalid, ladoWorkerToolsMaxServers, len(s.MCPServers))
	}
	seen := make(map[string]bool, len(s.MCPServers))
	for _, name := range s.MCPServers {
		if !ladoWorkerToolsServerName.MatchString(name) {
			return fmt.Errorf("%w: MCP server name %q must start with a letter or digit and use only letters, digits, _ and -, up to 64 characters", ErrLadoWorkerToolsInvalid, name)
		}
		folded := strings.ToLower(name)
		if folded == ladoWorkerToolsReservedServer {
			return fmt.Errorf("%w: %q is AO's own MCP server and always attached", ErrLadoWorkerToolsInvalid, name)
		}
		if seen[folded] {
			return fmt.Errorf("%w: MCP server %q is listed twice", ErrLadoWorkerToolsInvalid, name)
		}
		seen[folded] = true
	}
	return nil
}

// Widening 은 s 에서 next 로 바꿀 때 넓어지는 부분이다. added 는 next 에만 있는
// 이름(정확히 같아야 같은 이름)을 next 의 순서로, trimOff 는 줄이기를 끄는지다.
func (s LadoWorkerToolsSettings) Widening(next LadoWorkerToolsSettings) (added []string, trimOff bool) {
	for _, name := range next.MCPServers {
		if !slices.Contains(s.MCPServers, name) && !slices.Contains(added, name) {
			added = append(added, name)
		}
	}
	return added, s.Trim && !next.Trim
}

// Widens 는 next 가 줄이기를 끄거나 지금 목록에 없는 이름을 더하는지다. 넓히는
// 변경만 데스크톱 확인을 받는다.
func (s LadoWorkerToolsSettings) Widens(next LadoWorkerToolsSettings) bool {
	added, trimOff := s.Widening(next)
	return len(added) > 0 || trimOff
}

// AllowsClaudeInChrome 은 덮는 워커가 Claude in Chrome 을 받을 수 있는지다.
// 줄이기가 꺼져 있거나 허용 목록에 claude-in-chrome 이 있으면 true 이고, 그때는
// Claude in Chrome 설정의 «LADO 워커» 값을 그대로 쓴다.
func (s LadoWorkerToolsSettings) AllowsClaudeInChrome() bool {
	return !s.Trim || slices.Contains(s.MCPServers, LadoClaudeInChromeServer)
}

// LadoWorkerToolsCovered 는 세션이 이 설정의 대상인지다: LADO 가 시작한
// 워커(client request id 가 lado: 로 시작)이면서 Claude Code 인 세션.
// 오케스트레이터·사람이 시작한 세션·Codex 세션은 대상이 아니다.
func LadoWorkerToolsCovered(harness AgentHarness, clientRequestID string) bool {
	return harness == HarnessClaudeCode && IsLadoWorkerClientRequestID(clientRequestID)
}
