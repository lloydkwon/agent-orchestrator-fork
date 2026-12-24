package claudecode

// LADO fork (#67): LADO 가 시작하는 Claude Code 워커가 AO 의 ao 서버와 허용
// 목록의 MCP 서버만 받게 하는 어댑터 쪽 코드.
//
// 세션 관리자가 시작마다 WriteLadoWorkerMCP 로 그 세션의 허용 서버 파일을 쓰고
// env 표식(domain.LadoWorkerToolTrimEnv·domain.LadoWorkerMCPConfigEnv)을 단다.
// 터미널은 ladoWorkerLaunchArgs 가 그 표식으로 --strict-mcp-config 와
// --mcp-config 를 붙이고, Chat 드라이버는 ReadLadoWorkerMCPFile 로 같은 파일을
// 읽어 세션 옵션 mcpServers 로 넘긴다. 두 모드가 같은 파일을 읽으므로 받는
// 서버가 같다.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// ladoWorkerMCPFileMaxBytes 는 ReadLadoWorkerMCPFile 이 읽는 파일 크기의 한도다.
// 허용 서버는 32개 이하라 이보다 클 까닭이 없다.
const ladoWorkerMCPFileMaxBytes = 1 << 20

// ladoWorkerReservedMCPServer 는 AO 자신의 MCP 서버다. ACP 로 따로 붙으므로
// 허용 서버 파일에 넣지 않는다.
const ladoWorkerReservedMCPServer = "ao"

// ladoWorkerMCPServer 는 허용 서버 파일에 옮겨 쓰는 MCP 서버 정의다.
// --mcp-config 와 Claude Agent SDK 의 mcpServers 옵션이 둘 다 받는 꼴(stdio·
// http·sse)만 담는다.
type ladoWorkerMCPServer struct {
	Type    string            `json:"type,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// ladoWorkerMCPServerKeys 는 옮길 수 있는 정의가 가질 수 있는 키다. 이 밖의 키
// (headersHelper·oauth 등)가 있는 정의는 두 모드가 같게 받는다고 장담할 수
// 없어 옮기지 않는다.
var ladoWorkerMCPServerKeys = []string{"type", "command", "args", "env", "url", "headers"}

// parseLadoWorkerMCPServer 는 사용자 설정의 정의 하나를 옮길 수 있는 꼴로
// 읽는다. 옮길 수 없으면 까닭을 돌려준다. 까닭에는 정의의 값을 넣지 않는다
// (env·headers 에 비밀값이 있을 수 있다).
func parseLadoWorkerMCPServer(raw json.RawMessage) (ladoWorkerMCPServer, string) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil || keys == nil {
		return ladoWorkerMCPServer{}, "definition is not a JSON object"
	}
	for key := range keys {
		if !slices.Contains(ladoWorkerMCPServerKeys, key) {
			return ladoWorkerMCPServer{}, fmt.Sprintf("unsupported key %q", key)
		}
	}
	var server ladoWorkerMCPServer
	if err := json.Unmarshal(raw, &server); err != nil {
		return ladoWorkerMCPServer{}, "a field has the wrong JSON type"
	}
	switch server.Type {
	case "", "stdio":
		if strings.TrimSpace(server.Command) == "" {
			return ladoWorkerMCPServer{}, "stdio server without a command"
		}
		if server.URL != "" || server.Headers != nil {
			return ladoWorkerMCPServer{}, "stdio server with url or headers"
		}
	case "http", "sse":
		if strings.TrimSpace(server.URL) == "" {
			return ladoWorkerMCPServer{}, server.Type + " server without a url"
		}
		if server.Command != "" || server.Args != nil || server.Env != nil {
			return ladoWorkerMCPServer{}, server.Type + " server with command, args or env"
		}
	default:
		return ladoWorkerMCPServer{}, fmt.Sprintf("unsupported server type %q", server.Type)
	}
	return server, ""
}

// WriteLadoWorkerMCP 는 env 로 시작하는 Claude Code 가 읽을 사용자 설정 파일
// (claudeLaunchConfigPaths 가 고르는 .claude.json, LADO 홈이면 홈의 사본)의
// 최상위 mcpServers 에서 names 와 이름이 정확히 같은 정의만 골라, mcpServers
// 하나만 든 JSON 을 path 에 0600 으로 쓴다(임시 파일과 rename).
//
// 없는 이름, 옮길 수 없는 정의, AO 자신의 ao 서버는 빼고 이름과 까닭만 skipped
// 로 돌려준다. 설정 파일이 없으면 빈 목록을 쓰고, JSON 이 깨졌으면 아무것도
// 쓰지 않고 오류를 돌려준다. 사용자 설정 파일은 읽기만 한다.
func (*Plugin) WriteLadoWorkerMCP(env map[string]string, names []string, path string) (written []string, skipped map[string]string, err error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil, errors.New("claude-code: LADO worker MCP file path is empty")
	}
	_, configPath, err := claudeLaunchConfigPaths(env, "")
	if err != nil {
		return nil, nil, err
	}
	defined, err := readUserMCPServers(configPath)
	if err != nil {
		return nil, nil, err
	}
	servers := map[string]ladoWorkerMCPServer{}
	skipped = map[string]string{}
	written = []string{}
	for _, name := range names {
		if _, done := servers[name]; done {
			continue
		}
		if strings.EqualFold(name, ladoWorkerReservedMCPServer) {
			skipped[name] = "AO's own MCP server is attached separately"
			continue
		}
		raw, ok := defined[name]
		if !ok {
			skipped[name] = "not defined in the user's Claude Code config"
			continue
		}
		server, reason := parseLadoWorkerMCPServer(raw)
		if reason != "" {
			skipped[name] = reason
			continue
		}
		servers[name] = server
		written = append(written, name)
	}
	out, err := json.MarshalIndent(map[string]any{"mcpServers": servers}, "", "  ")
	if err != nil {
		return nil, nil, fmt.Errorf("claude-code: encode LADO worker MCP file: %w", err)
	}
	if err := writePrivateFileAtomic(path, out); err != nil {
		return nil, nil, err
	}
	return written, skipped, nil
}

// readUserMCPServers 는 사용자 설정 파일의 최상위 mcpServers 를 정의 그대로
// 돌려준다. 파일이 없으면 빈 맵이다.
func readUserMCPServers(configPath string) (map[string]json.RawMessage, error) {
	data, err := os.ReadFile(configPath) //nolint:gosec // the Claude config the launched session reads
	if errors.Is(err, os.ErrNotExist) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claude-code: read %s: %w", configPath, err)
	}
	var root struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("claude-code: parse %s: %w", configPath, err)
	}
	if root.MCPServers == nil {
		return map[string]json.RawMessage{}, nil
	}
	return root.MCPServers, nil
}

// writePrivateFileAtomic 은 data 를 path 에 0600 으로 쓴다. 같은 폴더의 임시
// 파일에 쓰고 rename 하므로 읽는 쪽은 옛 파일이나 새 파일 하나만 본다.
func writePrivateFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("claude-code: create LADO worker MCP directory: %w", err)
	}
	// CreateTemp 는 0600 으로 만든다. 같은 폴더라 rename 이 원자적이다.
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("claude-code: create temp LADO worker MCP file: %w", err)
	}
	defer func(name string) { _ = os.Remove(name) }(tmp.Name()) // rename 뒤에는 아무 일도 하지 않는다

	_, writeErr := tmp.Write(data)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return fmt.Errorf("claude-code: write temp LADO worker MCP file: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("claude-code: replace LADO worker MCP file: %w", err)
	}
	return nil
}

// ReadLadoWorkerMCPFile 은 WriteLadoWorkerMCP 가 쓴 파일의 mcpServers 를 Claude
// Agent SDK 의 mcpServers 옵션에 넘길 새 맵으로 돌려준다. ao(대소문자 무시)와
// 옮길 수 없는 정의는 빠진다. 1 MiB 를 넘는 파일은 읽지 않는다.
func ReadLadoWorkerMCPFile(path string) (map[string]any, error) {
	file, err := os.Open(path) //nolint:gosec // AO's own per-session file under the data dir
	if err != nil {
		return nil, fmt.Errorf("claude-code: open LADO worker MCP file: %w", err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, ladoWorkerMCPFileMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("claude-code: read LADO worker MCP file: %w", err)
	}
	if len(data) > ladoWorkerMCPFileMaxBytes {
		return nil, fmt.Errorf("claude-code: LADO worker MCP file %s is larger than %d bytes", path, ladoWorkerMCPFileMaxBytes)
	}
	var root struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("claude-code: parse LADO worker MCP file: %w", err)
	}
	servers := make(map[string]any, len(root.MCPServers))
	for name, raw := range root.MCPServers {
		if strings.EqualFold(name, ladoWorkerReservedMCPServer) {
			continue
		}
		server, reason := parseLadoWorkerMCPServer(raw)
		if reason != "" {
			continue
		}
		encoded, err := json.Marshal(server)
		if err != nil {
			continue
		}
		var generic map[string]any
		if err := json.Unmarshal(encoded, &generic); err != nil {
			continue
		}
		servers[name] = generic
	}
	return servers, nil
}

// ladoWorkerLaunchArgs 는 env 에 줄이기 표식이 있으면 providerArgs 끝에
// --strict-mcp-config 를, 허용 서버 파일 표식이 있으면 그 뒤에 --mcp-config
// <path> 를 붙이고, disallowed 에 domain.LadoWorkerDisallowedTools 를 겹치지 않게
// 더한 새 슬라이스를 돌려준다. 표식이 없으면 받은 값을 그대로 돌려준다.
//
// --mcp-config 는 값을 여러 개 받으므로 ProviderArgs 끝에 둔다. 그 뒤에는 늘
// 플래그(--model·지시문·--resume·--)가 오거나 argv 가 끝난다.
func ladoWorkerLaunchArgs(env map[string]string, providerArgs, disallowed []string) ([]string, []string) {
	if env[domain.LadoWorkerToolTrimEnv] != "1" {
		return providerArgs, disallowed
	}
	args := append(slices.Clone(providerArgs), "--strict-mcp-config")
	if path := strings.TrimSpace(env[domain.LadoWorkerMCPConfigEnv]); path != "" {
		args = append(args, "--mcp-config", path)
	}
	return args, appendMissing(disallowed, domain.LadoWorkerDisallowedTools)
}

// appendMissing 은 base 뒤에 base 에 없는 extra 항목을 더한 새 슬라이스다.
func appendMissing(base, extra []string) []string {
	out := slices.Clone(base)
	for _, item := range extra {
		if !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	return out
}
