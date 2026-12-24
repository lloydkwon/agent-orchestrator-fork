package sessionmanager

// LADO fork (#67): LADO 가 시작하는 Claude Code 워커가 받는 MCP 서버와 도구를
// 줄인다. 덮는 세션(domain.LadoWorkerToolsCovered)이 시작할 때마다 허용 서버
// 파일 <DataDir>/prompts/<id>/lado-mcp.json 을 쓰고, 시작 env 에 표식 두 개를
// 넣는다. Claude Code 어댑터는 그 표식으로 터미널 argv 에 엄격 MCP 모드와 그
// 파일을, Chat 드라이버는 세션 옵션에 엄격 모드와 그 파일의 서버를 넣는다.
//
// 터미널 env 와 Chat 컨트롤러 env 는 applyLadoSetupHome 끝에서
// applyLadoWorkerTools 가 맞춘다. Chat 의 기본 env 는 chatMCPServers 가 표식만
// 넣는다(lado_setup_codex.go): 재개·다시 붙기에서 실행 중인 워커의 홈과 파일을
// 건드리지 않기 위해서다.

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// LadoWorkerTools 는 데몬 전체에 하나인 LADO 워커 도구 설정을 읽는다.
type LadoWorkerTools interface {
	Settings(ctx context.Context) (domain.LadoWorkerToolsSettings, error)
}

// LadoWorkerMCPAgent 는 허용 서버 파일을 쓰는 에이전트 어댑터다(Claude Code).
// env 는 그 세션이 시작할 env 이고, 어댑터는 그 env 로 Claude Code 가 읽을 사용자
// 설정에서 names 의 정의만 골라 path 에 쓴다. written 은 파일에 든 이름, skipped
// 는 빠진 이름과 그 까닭(값은 담지 않는다)이다.
type LadoWorkerMCPAgent interface {
	WriteLadoWorkerMCP(env map[string]string, names []string, path string) (written []string, skipped map[string]string, err error)
}

// SetLadoWorkerTools 는 LADO 워커 도구 설정의 소스를 둔다. 데몬이 무엇이든
// 시작하기 전에 부른다. nil 이면 기준 동작 그대로다.
func (m *Manager) SetLadoWorkerTools(tools LadoWorkerTools) {
	m.ladoWorkerTools = tools
}

// ladoWorkerMCPPath 는 세션 id 의 허용 서버 파일 경로다. 데이터 폴더가 없으면
// 빈 문자열이다.
func (m *Manager) ladoWorkerMCPPath(id domain.SessionID) string {
	dir := m.systemPromptDir(id)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, domain.LadoWorkerMCPFileName)
}

// clearLadoWorkerToolMarks 는 env 에서 표식 두 개를 지운다. 프로젝트나 데몬에서
// 물려받은 값이 엄격 모드를 켜거나 다른 파일을 가리키지 못하게 한다.
func clearLadoWorkerToolMarks(env map[string]string) {
	deleteProtectedEnv(env, domain.LadoWorkerToolTrimEnv, envKeysCaseInsensitive)
	deleteProtectedEnv(env, domain.LadoWorkerMCPConfigEnv, envKeysCaseInsensitive)
}

// ladoTrimsWorkerTools 는 도구를 줄인 워커의 시작 env 인지 알린다. 원본의
// 커넥터(session_connectors.go)는 허용 서버 파일을 거치지 않고 붙으므로, 그런
// 워커에는 붙이지 않는다(#108). 줄이기는 Claude Code 에만 있다.
func ladoTrimsWorkerTools(harness domain.AgentHarness, env map[string]string) bool {
	return harness == domain.HarnessClaudeCode && env[domain.LadoWorkerToolTrimEnv] == "1"
}

// ladoWorkerToolsTrim 은 harness 로 시작하는 rec 가 줄이기 대상이면 그 설정과
// true 를 돌려준다. 설정을 읽지 못하면 가장 좁은 값(줄이기 켬, 허용 서버 없음)을
// 쓴다: 줄이기가 일을 멈추게 해서도, 넓게 풀려서도 안 된다.
func (m *Manager) ladoWorkerToolsTrim(ctx context.Context, rec domain.SessionRecord, harness domain.AgentHarness) (domain.LadoWorkerToolsSettings, bool) {
	if !domain.LadoWorkerToolsCovered(harness, rec.ClientRequestID) {
		return domain.LadoWorkerToolsSettings{}, false
	}
	settings, err := m.ladoWorkerTools.Settings(ctx)
	if err != nil {
		m.logger.Error("LADO could not read its worker tools setting; the worker starts with no allowed MCP servers",
			"sessionID", rec.ID, "err", err)
		return domain.LadoWorkerToolsSettings{Trim: true, MCPServers: []string{}}, true
	}
	return settings, settings.Trim
}

// applyLadoWorkerTools 는 Claude Code 로 시작하는 rec 의 env 를 워커 도구
// 설정에 맞춘다. applyLadoSetupHome 이 홈 변수를 넣은 뒤 부르므로 어댑터는
// 그 세션이 실제로 읽을 사용자 설정에서 서버를 고른다. 터미널은 Claude in
// Chrome 서비스가 덮지 않으므로 그 한도도 여기서 정한다. 파일을 못 써도 시작은
// 막지 않고 경로 없이 엄격 모드만 둔다(가장 좁은 쪽).
func (m *Manager) applyLadoWorkerTools(ctx context.Context, agent ports.Agent, rec domain.SessionRecord, env map[string]string) {
	if m.ladoWorkerTools == nil || env == nil {
		return
	}
	clearLadoWorkerToolMarks(env)
	settings, trim := m.ladoWorkerToolsTrim(ctx, rec, domain.HarnessClaudeCode)
	if !trim {
		return
	}
	setProtectedEnv(env, domain.LadoWorkerToolTrimEnv, "1", envKeysCaseInsensitive)
	setProtectedEnv(env, domain.ClaudeAIConnectorsEnv, "false", envKeysCaseInsensitive)
	if !settings.AllowsClaudeInChrome() {
		setProtectedEnv(env, domain.LadoClaudeChromeEnv, "0", envKeysCaseInsensitive)
	}
	if path := m.writeLadoWorkerMCP(agent, rec.ID, ladoWorkerMCPFileServers(settings.MCPServers), env); path != "" {
		setProtectedEnv(env, domain.LadoWorkerMCPConfigEnv, path, envKeysCaseInsensitive)
	}
}

// ladoWorkerMCPFileServers 는 허용 서버 파일에 쓸 이름이다. claude-in-chrome 은
// Claude Code 내장 서버라 사용자 설정에 정의가 없으므로 뺀다.
func ladoWorkerMCPFileServers(allowed []string) []string {
	names := make([]string, 0, len(allowed))
	for _, name := range allowed {
		if name != domain.LadoClaudeInChromeServer {
			names = append(names, name)
		}
	}
	return names
}

// writeLadoWorkerMCP 는 세션 id 의 옛 허용 서버 파일을 지우고 어댑터로 새로
// 쓴다. 쓴 경로를, 쓰지 못하면 빈 문자열을 돌려준다. 옛 파일을 먼저 지우므로
// 실패하면 파일이 없고, Chat 드라이버도 서버 없이(ao 만) 시작한다.
func (m *Manager) writeLadoWorkerMCP(agent ports.Agent, id domain.SessionID, names []string, env map[string]string) string {
	path := m.ladoWorkerMCPPath(id)
	if path == "" {
		m.logger.Warn("LADO has no data folder for a worker's MCP file; it starts with no allowed MCP servers", "sessionID", id)
		return ""
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		m.logger.Error("LADO could not make the folder of a worker's MCP file; it starts with no allowed MCP servers",
			"sessionID", id, "path", path, "err", err)
		return ""
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		m.logger.Error("LADO could not remove a worker's old MCP file; it starts with no allowed MCP servers",
			"sessionID", id, "path", path, "err", err)
		return ""
	}
	writer, ok := agent.(LadoWorkerMCPAgent)
	if !ok {
		m.logger.Error("the Claude Code adapter cannot write a worker's MCP file; it starts with no allowed MCP servers", "sessionID", id)
		return ""
	}
	written, skipped, err := writer.WriteLadoWorkerMCP(env, names, path)
	if err != nil {
		_ = os.Remove(path)
		m.logger.Error("LADO could not write a worker's MCP file; it starts with no allowed MCP servers",
			"sessionID", id, "path", path, "err", err)
		return ""
	}
	if len(skipped) > 0 {
		// 이름과 까닭만 남긴다. 서버 정의의 값(비밀값일 수 있다)은 남기지 않는다.
		m.logger.Warn("LADO left allowed MCP servers out of a worker's MCP file", "sessionID", id, "skipped", skipped)
	}
	m.logger.Debug("LADO wrote a worker's MCP file", "sessionID", id, "path", path, "servers", written)
	return path
}

// markLadoWorkerToolsChatEnv 는 Chat 의 기본 env 에 표식만 맞춘다. Chat
// 드라이버는 세션 옵션을 이 env 로 만들고, 파일은 컨트롤러가 뜰 때
// applyLadoSetupHome 이 쓴다. 홈과 파일은 건드리지 않는다.
func (m *Manager) markLadoWorkerToolsChatEnv(ctx context.Context, rec domain.SessionRecord, harness domain.AgentHarness, env map[string]string) {
	if m.ladoWorkerTools == nil || env == nil || harness != domain.HarnessClaudeCode {
		return
	}
	clearLadoWorkerToolMarks(env)
	if _, trim := m.ladoWorkerToolsTrim(ctx, rec, harness); !trim {
		return
	}
	setProtectedEnv(env, domain.LadoWorkerToolTrimEnv, "1", envKeysCaseInsensitive)
	if path := m.ladoWorkerMCPPath(rec.ID); path != "" {
		setProtectedEnv(env, domain.LadoWorkerMCPConfigEnv, path, envKeysCaseInsensitive)
	}
}
