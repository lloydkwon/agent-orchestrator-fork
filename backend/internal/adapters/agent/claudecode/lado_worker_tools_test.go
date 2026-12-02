package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// ladoUserConfig 는 사용자 설정(.claude.json)의 최상위 mcpServers 예다. 옮길 수
// 있는 꼴(stdio·http·sse)과 옮길 수 없는 꼴이 섞여 있다.
const ladoUserConfig = `{
  "oauthAccount": {"emailAddress": "someone@example.invalid"},
  "projects": {"/work": {"mcpServers": {"local-only": {"command": "local"}}}},
  "mcpServers": {
    "atuin": {"command": "atuin", "args": ["mcp"]},
    "cua-driver": {"type": "stdio", "command": "/opt/cua/driver", "args": ["mcp"], "env": {"CUA_TOKEN": "secret-cua-value"}},
    "docs": {"type": "http", "url": "https://docs.example.invalid/mcp", "headers": {"Authorization": "Bearer secret-docs-value"}},
    "events": {"type": "sse", "url": "https://events.example.invalid/sse"},
    "agent-desktop": {"command": "agent-desktop", "args": ["mcp"]},
    "helper": {"type": "http", "url": "https://helper.example.invalid", "headersHelper": "print-secret-helper-value"},
    "socket": {"type": "ws", "url": "wss://socket.example.invalid"},
    "nocommand": {"type": "stdio", "args": ["x"]},
    "badargs": {"command": "x", "args": "not-a-list"},
    "ao": {"command": "fake-ao"}
  }
}`

// writeLadoUserConfig 는 configDir 에 사용자 설정을 쓰고 env 가 그곳을 가리키게 한다.
func writeLadoUserConfig(t *testing.T, content string) (env map[string]string, configPath string) {
	t.Helper()
	configDir := t.TempDir()
	configPath = filepath.Join(configDir, ".claude.json")
	if err := os.WriteFile(configPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return map[string]string{claudeConfigDirEnv: configDir}, configPath
}

func readLadoWorkerMCPServers(t *testing.T, path string) map[string]map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read worker MCP file: %v", err)
	}
	var root map[string]map[string]map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatalf("parse worker MCP file: %v\n%s", err, data)
	}
	if len(root) != 1 || root["mcpServers"] == nil {
		t.Fatalf("worker MCP file must hold only mcpServers: %s", data)
	}
	return root["mcpServers"]
}

// 허용 목록 중 사용자 설정에 있고 두 모드가 받는 꼴인 정의만 파일에 들어가고,
// 나머지는 이름과 까닭(값 없이)만 skipped 로 돌아온다. 사용자 설정은 그대로다.
func TestWriteLadoWorkerMCPSelectsAllowedUserServers(t *testing.T) {
	env, configPath := writeLadoUserConfig(t, ladoUserConfig)
	before, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "prompts", "sess-1", domain.LadoWorkerMCPFileName)
	names := []string{"atuin", "cua-driver", "docs", "events", "helper", "socket", "nocommand", "badargs", "missing", "ao", "AO", "Atuin"}

	written, skipped, err := New().WriteLadoWorkerMCP(env, names, path)
	if err != nil {
		t.Fatalf("WriteLadoWorkerMCP: %v", err)
	}
	if want := []string{"atuin", "cua-driver", "docs", "events"}; !reflect.DeepEqual(written, want) {
		t.Fatalf("written = %v, want %v", written, want)
	}
	for _, name := range []string{"helper", "socket", "nocommand", "badargs", "missing", "ao", "AO", "Atuin"} {
		if skipped[name] == "" {
			t.Errorf("skipped[%q] is empty; skipped = %v", name, skipped)
		}
	}
	if len(skipped) != 8 {
		t.Errorf("skipped = %v, want 8 names", skipped)
	}
	for name, reason := range skipped {
		if strings.Contains(reason, "secret") || strings.Contains(reason, "example.invalid") {
			t.Errorf("skipped[%q] = %q leaks a definition value", name, reason)
		}
	}

	servers := readLadoWorkerMCPServers(t, path)
	if got := slices.Sorted(maps.Keys(servers)); !reflect.DeepEqual(got, []string{"atuin", "cua-driver", "docs", "events"}) {
		t.Fatalf("file servers = %v", got)
	}
	if got := servers["cua-driver"]; got["command"] != "/opt/cua/driver" || got["type"] != "stdio" ||
		!reflect.DeepEqual(got["args"], []any{"mcp"}) || !reflect.DeepEqual(got["env"], map[string]any{"CUA_TOKEN": "secret-cua-value"}) {
		t.Fatalf("cua-driver = %v", got)
	}
	if got := servers["docs"]; got["type"] != "http" || got["url"] != "https://docs.example.invalid/mcp" ||
		!reflect.DeepEqual(got["headers"], map[string]any{"Authorization": "Bearer secret-docs-value"}) {
		t.Fatalf("docs = %v", got)
	}
	if _, ok := servers["atuin"]["type"]; ok {
		t.Fatalf("atuin gained a type it did not have: %v", servers["atuin"])
	}

	after, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("WriteLadoWorkerMCP changed the user's Claude config")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("worker MCP file mode = %o, want 600", perm)
		}
	}
	leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".*tmp-*"))
	if len(leftovers) != 0 {
		t.Fatalf("temp files left behind: %v", leftovers)
	}
}

// 설정 폴더 env 가 없으면 HOME 의 .claude.json 을 읽는다 — Claude Code 가 그
// env 로 읽을 바로 그 파일이다.
func TestWriteLadoWorkerMCPReadsTheConfigTheLaunchReads(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"atuin":{"command":"home-atuin"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), domain.LadoWorkerMCPFileName)
	written, _, err := New().WriteLadoWorkerMCP(map[string]string{"HOME": home, claudeConfigDirEnv: ""}, []string{"atuin"}, path)
	if err != nil || !reflect.DeepEqual(written, []string{"atuin"}) {
		t.Fatalf("written = %v, err = %v", written, err)
	}
	if got := readLadoWorkerMCPServers(t, path)["atuin"]["command"]; got != "home-atuin" {
		t.Fatalf("atuin command = %v, want the HOME config's", got)
	}
}

// 사용자 설정이 없으면 빈 목록을 쓰고, 깨졌으면 아무것도 쓰지 않고 오류다.
// 다시 쓰면 옛 파일을 통째로 바꾼다.
func TestWriteLadoWorkerMCPMissingBrokenAndRewrite(t *testing.T) {
	missingEnv := map[string]string{claudeConfigDirEnv: t.TempDir()}
	path := filepath.Join(t.TempDir(), domain.LadoWorkerMCPFileName)
	written, skipped, err := New().WriteLadoWorkerMCP(missingEnv, []string{"atuin"}, path)
	if err != nil {
		t.Fatalf("missing config: %v", err)
	}
	if len(written) != 0 || skipped["atuin"] == "" {
		t.Fatalf("missing config: written = %v, skipped = %v", written, skipped)
	}
	if servers := readLadoWorkerMCPServers(t, path); len(servers) != 0 {
		t.Fatalf("missing config wrote servers: %v", servers)
	}

	env, _ := writeLadoUserConfig(t, ladoUserConfig)
	if _, _, err := New().WriteLadoWorkerMCP(env, []string{"atuin", "docs"}, path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := New().WriteLadoWorkerMCP(env, []string{"events"}, path); err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(readLadoWorkerMCPServers(t, path))); !reflect.DeepEqual(got, []string{"events"}) {
		t.Fatalf("rewritten servers = %v, want only events", got)
	}

	brokenEnv, _ := writeLadoUserConfig(t, `{"mcpServers": {`)
	brokenPath := filepath.Join(t.TempDir(), domain.LadoWorkerMCPFileName)
	if _, _, err := New().WriteLadoWorkerMCP(brokenEnv, []string{"atuin"}, brokenPath); err == nil {
		t.Fatal("broken config: want an error")
	}
	if _, err := os.Stat(brokenPath); !os.IsNotExist(err) {
		t.Fatalf("broken config left a file: %v", err)
	}
	if _, _, err := New().WriteLadoWorkerMCP(env, []string{"atuin"}, " "); err == nil {
		t.Fatal("blank path: want an error")
	}
}

// 읽기 함수는 ao(대소문자 무시)와 옮길 수 없는 정의를 빼고, 1 MiB 를 넘는 파일과
// 없는 파일은 오류다.
func TestReadLadoWorkerMCPFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, domain.LadoWorkerMCPFileName)
	content := `{"mcpServers":{
	  "atuin":{"command":"atuin","args":["mcp"]},
	  "docs":{"type":"http","url":"https://docs.example.invalid/mcp","headers":{"X":"y"}},
	  "ao":{"command":"fake-ao"},
	  "Ao":{"command":"fake-ao"},
	  "socket":{"type":"ws","url":"wss://x"}
	}}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	servers, err := ReadLadoWorkerMCPFile(path)
	if err != nil {
		t.Fatalf("ReadLadoWorkerMCPFile: %v", err)
	}
	want := map[string]any{
		"atuin": map[string]any{"command": "atuin", "args": []any{"mcp"}},
		"docs":  map[string]any{"type": "http", "url": "https://docs.example.invalid/mcp", "headers": map[string]any{"X": "y"}},
	}
	if !reflect.DeepEqual(servers, want) {
		t.Fatalf("servers = %#v\nwant %#v", servers, want)
	}

	big := filepath.Join(dir, "big.json")
	if err := os.WriteFile(big, append([]byte(`{"mcpServers":{}, "pad":"`), bytes.Repeat([]byte("x"), ladoWorkerMCPFileMaxBytes)...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadLadoWorkerMCPFile(big); err == nil {
		t.Fatal("oversized file: want an error")
	}
	if _, err := ReadLadoWorkerMCPFile(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing file: want an error")
	}
	broken := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(broken, []byte(`{"mcpServers":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadLadoWorkerMCPFile(broken); err == nil {
		t.Fatal("broken file: want an error")
	}
}

// 표식이 있으면 --strict-mcp-config 와 --mcp-config <path> 가 ProviderArgs 끝에
// 붙고, path 다음 토큰은 플래그이거나 argv 끝이다. --disallowedTools 는 받은
// 목록에 여섯 도구를 겹치지 않게 더한다.
func TestLadoWorkerLaunchArgsMarkTerminalCommands(t *testing.T) {
	const mcpPath = "/data/prompts/sess-1/lado-mcp.json"
	marked := map[string]string{domain.LadoWorkerToolTrimEnv: "1", domain.LadoWorkerMCPConfigEnv: mcpPath}
	callerDisallowed := []string{"Edit", "Workflow"}
	packageBefore := slices.Clone(domain.LadoWorkerDisallowedTools)
	wantDisallowed := strings.Join(append([]string{"Edit"}, domain.LadoWorkerDisallowedTools...), ",")
	p := &Plugin{resolvedBinary: "claude"}

	launches := map[string]ports.LaunchConfig{
		"model and prompt": {
			Permissions: ports.PermissionModeBypassPermissions, Config: ports.AgentConfig{Model: "claude-opus-4-5"},
			Prompt: "-start", DisallowedTools: callerDisallowed, Env: marked,
		},
		"nothing after provider args": {DisallowedTools: callerDisallowed, Env: marked},
	}
	for name, cfg := range launches {
		t.Run("launch "+name, func(t *testing.T) {
			cmd, err := p.GetLaunchCommand(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			assertLadoWorkerArgv(t, cmd, mcpPath, wantDisallowed)
		})
	}
	t.Run("restore", func(t *testing.T) {
		cmd, ok, err := p.GetRestoreCommand(context.Background(), ports.RestoreConfig{
			Permissions: ports.PermissionModeAuto, DisallowedTools: callerDisallowed, Env: marked,
			Session: ports.SessionRef{ID: "sess-1", Metadata: map[string]string{ports.MetadataKeyAgentSessionID: "claude-native-1"}},
		})
		if err != nil || !ok {
			t.Fatalf("restore = (ok=%v, err=%v)", ok, err)
		}
		assertLadoWorkerArgv(t, cmd, mcpPath, wantDisallowed)
	})
	t.Run("trim without a file", func(t *testing.T) {
		cmd, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{Env: map[string]string{domain.LadoWorkerToolTrimEnv: "1"}})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(cmd, "--strict-mcp-config") || slices.Contains(cmd, "--mcp-config") {
			t.Fatalf("cmd = %v, want strict mode without --mcp-config", cmd)
		}
	})

	if !reflect.DeepEqual(callerDisallowed, []string{"Edit", "Workflow"}) {
		t.Fatalf("caller's disallowed tools changed: %v", callerDisallowed)
	}
	if !reflect.DeepEqual(domain.LadoWorkerDisallowedTools, packageBefore) {
		t.Fatalf("domain.LadoWorkerDisallowedTools changed: %v", domain.LadoWorkerDisallowedTools)
	}
}

func assertLadoWorkerArgv(t *testing.T, cmd []string, mcpPath, wantDisallowed string) {
	t.Helper()
	strict := slices.Index(cmd, "--strict-mcp-config")
	at := slices.Index(cmd, "--mcp-config")
	if strict < 0 || at != strict+1 || at+1 >= len(cmd) || cmd[at+1] != mcpPath {
		t.Fatalf("cmd = %q, want --strict-mcp-config --mcp-config %s", cmd, mcpPath)
	}
	if next := at + 2; next < len(cmd) && !strings.HasPrefix(cmd[next], "-") {
		t.Fatalf("token after the --mcp-config path is %q, which Claude would read as another config", cmd[next])
	}
	flag := slices.Index(cmd, "--disallowedTools")
	if flag < 0 || cmd[flag+1] != wantDisallowed {
		t.Fatalf("cmd = %q, want --disallowedTools %s", cmd, wantDisallowed)
	}
}

// 표식이 없으면(오케스트레이터·사람 세션·Codex 에서 바꾼 세션·trim 꺼짐) 두
// 플래그가 없고 --disallowedTools 는 받은 목록 그대로다. 표식 값이 1 이 아니어도
// 같다.
func TestLadoWorkerLaunchArgsLeaveOtherSessionsAlone(t *testing.T) {
	p := &Plugin{resolvedBinary: "claude"}
	for name, env := range map[string]map[string]string{
		"no env":         nil,
		"file only":      {domain.LadoWorkerMCPConfigEnv: "/data/lado-mcp.json"},
		"trim not 1":     {domain.LadoWorkerToolTrimEnv: "0", domain.LadoWorkerMCPConfigEnv: "/data/lado-mcp.json"},
		"other env only": {"AO_SESSION_ID": "orchestrator"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := ports.LaunchConfig{Prompt: "go", DisallowedTools: []string{"Edit"}, Env: env}
			cmd, err := p.GetLaunchCommand(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			base, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{Prompt: "go", DisallowedTools: []string{"Edit"}})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(cmd, base) {
				t.Fatalf("cmd = %q, want the unmarked command %q", cmd, base)
			}
			if slices.Contains(cmd, "--strict-mcp-config") || slices.Contains(cmd, "--mcp-config") {
				t.Fatalf("cmd = %q carries LADO worker flags", cmd)
			}
			if flag := slices.Index(cmd, "--disallowedTools"); flag < 0 || cmd[flag+1] != "Edit" {
				t.Fatalf("cmd = %q, want --disallowedTools Edit", cmd)
			}
		})
	}
	cmd, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{Prompt: "go"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"claude", "--", "go"}; !reflect.DeepEqual(cmd, want) {
		t.Fatalf("cmd = %q, want %q", cmd, want)
	}
}
