package claudeacp

// LADO fork (#67): LADO 워커의 MCP·도구 줄이기를 실제 Claude Code Chat 으로
// 잰다. AO_LIVE_CLAUDE_ACP=1 일 때만 돌고, 사용자의 실제 설정과 로그인을 쓴다.

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/claudecode"
	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/chatdriver/persistenthost"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// liveLadoWorkerToolsPrompt 는 모델이 도구를 부르지 않고 자기 시스템 프롬프트와
// 도구 목록만 보고 답하게 한다.
const liveLadoWorkerToolsPrompt = `Answer from your system prompt and your tool list only. Do not call any tool.
Return only one JSON object, no prose and no code fence:
{"instruction_servers": [names of the MCP servers listed under the "MCP Server Instructions" heading, [] if there is no such heading],
 "tool_servers": [every distinct <server> in tool names of the form mcp__<server>__<tool>, including deferred tools, [] if none],
 "workflow": true if a tool named exactly Workflow is available to you, else false,
 "cron_create": true if a tool named exactly CronCreate is available to you, else false}`

// liveLadoWorkerAnswer 는 모델이 돌려주는 JSON 이다.
type liveLadoWorkerAnswer struct {
	InstructionServers []string `json:"instruction_servers"`
	ToolServers        []string `json:"tool_servers"`
	Workflow           bool     `json:"workflow"`
	CronCreate         bool     `json:"cron_create"`
}

// liveUserStdioServer 는 사용자 설정의 stdio 서버 하나다(프로세스 확인용).
type liveUserStdioServer struct {
	Type    string   `json:"type"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// Run explicitly with AO_LIVE_CLAUDE_ACP=1. It starts two real Claude Code
// Chats with a covered LADO worker's markers and allow-list file — a run worker
// (ReadOnly false) and a plan worker (ReadOnly true) — and checks that no MCP
// server outside the allow list and neither Workflow nor CronCreate reaches the
// model. On Linux it also checks the chat host's process tree.
func TestLiveLadoWorkerTools(t *testing.T) {
	if os.Getenv("AO_LIVE_CLAUDE_ACP") != "1" {
		t.Skip("set AO_LIVE_CLAUDE_ACP=1 to run against the local Claude Code account")
	}
	driver := New(claudecode.New(), nil, nil)
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer probeCancel()
	if _, err := driver.Probe(probeCtx); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, name := range domain.DefaultLadoWorkerToolsSettings().MCPServers {
		if name != domain.LadoClaudeInChromeServer {
			names = append(names, name)
		}
	}
	userStdio := liveUserStdioServers(t, filepath.Join(home, ".claude.json"))

	for _, shape := range []struct {
		name     string
		readOnly bool
	}{{"run-worker", false}, {"plan-worker", true}} {
		t.Run(shape.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			sessionID := "live-lado-tools-" + shape.name
			dataDir := t.TempDir()
			workspace := t.TempDir()
			mcpPath := filepath.Join(dataDir, "prompts", sessionID, domain.LadoWorkerMCPFileName)
			written, skipped, err := claudecode.New().WriteLadoWorkerMCP(map[string]string{"HOME": home, "CLAUDE_CONFIG_DIR": ""}, names, mcpPath)
			if err != nil {
				t.Fatalf("WriteLadoWorkerMCP: %v", err)
			}
			t.Logf("allowed %v: written %v, skipped %v", names, written, skipped)
			env := map[string]string{
				domain.LadoWorkerToolTrimEnv: "1", domain.LadoWorkerMCPConfigEnv: mcpPath,
				domain.ClaudeAIConnectorsEnv: "false", "CLAUDE_CODE_ENABLE_CFC": "0",
			}
			if shape.readOnly {
				env[domain.LadoPlanWorkerEnv] = "1"
			}
			t.Cleanup(func() { _ = persistenthost.Shutdown(context.Background(), dataDir, sessionID) })
			conversation, err := driver.Start(ctx, ports.ChatStartConfig{
				SessionID: domain.SessionID(sessionID), DataDir: dataDir, WorkspacePath: workspace,
				Model: "sonnet", ReadOnly: shape.readOnly, Env: env,
				SystemPrompt: "This is an AO tool-list check. Answer exactly as the user asks.",
			})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			defer conversation.(ports.ChatProviderTerminator).Terminate()

			raw := sendLiveTurn(ctx, t, conversation, "lado-tools-1", liveLadoWorkerToolsPrompt)
			t.Logf("answer: %s", raw)
			answer := parseLiveLadoWorkerAnswer(t, raw)
			allowed := written
			if shape.readOnly {
				allowed = nil // 계획 워커에는 허용 서버도 붙지 않는다
			}
			for _, server := range append(slices.Clone(answer.InstructionServers), answer.ToolServers...) {
				if !slices.Contains(allowed, server) {
					t.Errorf("MCP server %q reached the model; allowed %v", server, allowed)
				}
			}
			if answer.Workflow || answer.CronCreate {
				t.Errorf("disallowed tools reached the model: Workflow=%v CronCreate=%v", answer.Workflow, answer.CronCreate)
			}
			if runtime.GOOS == "linux" {
				checkLiveLadoWorkerProcesses(t, dataDir, userStdio, allowed)
			}
		})
	}
}

// parseLiveLadoWorkerAnswer 는 답의 JSON 객체를 모두 읽어 합친다. 스트림이 같은
// 답을 두 번 이어 보낼 수 있어, 객체마다 서버를 모으고 도구 값은 하나라도 true 면
// true 로 둔다.
func parseLiveLadoWorkerAnswer(t *testing.T, raw string) liveLadoWorkerAnswer {
	t.Helper()
	start := strings.Index(raw, "{")
	if start < 0 {
		t.Fatalf("the answer has no JSON object: %q", raw)
	}
	decoder := json.NewDecoder(strings.NewReader(raw[start:]))
	var merged liveLadoWorkerAnswer
	for objects := 0; ; objects++ {
		var answer liveLadoWorkerAnswer
		if err := decoder.Decode(&answer); err != nil {
			if objects == 0 {
				t.Fatalf("decode the answer: %v: %q", err, raw)
			}
			return merged
		}
		merged.InstructionServers = append(merged.InstructionServers, answer.InstructionServers...)
		merged.ToolServers = append(merged.ToolServers, answer.ToolServers...)
		merged.Workflow = merged.Workflow || answer.Workflow
		merged.CronCreate = merged.CronCreate || answer.CronCreate
	}
}

// liveUserStdioServers 는 사용자 설정의 stdio 서버를 이름별로 돌려준다.
func liveUserStdioServers(t *testing.T, configPath string) map[string]liveUserStdioServer {
	t.Helper()
	data, err := os.ReadFile(configPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatalf("parse %s: %v", configPath, err)
	}
	servers := map[string]liveUserStdioServer{}
	for name, raw := range root.MCPServers {
		var server liveUserStdioServer
		if json.Unmarshal(raw, &server) != nil || server.Command == "" || (server.Type != "" && server.Type != "stdio") {
			continue
		}
		servers[name] = server
	}
	return servers
}

// checkLiveLadoWorkerProcesses 는 이 시험의 DataDir 이 명령줄에 든 chat-host
// 프로세스의 자손 명령줄에 허용 목록 밖 stdio 서버의 command 가 없음을 확인한다.
func checkLiveLadoWorkerProcesses(t *testing.T, dataDir string, userStdio map[string]liveUserStdioServer, allowed []string) {
	t.Helper()
	cmdlines, parents := liveProcessTable(t)
	var hosts []int
	for pid, argv := range cmdlines {
		if slices.Contains(argv, "chat-host") && slices.Contains(argv, dataDir) {
			hosts = append(hosts, pid)
		}
	}
	if len(hosts) == 0 {
		t.Errorf("no chat-host process names %s", dataDir)
		return
	}
	descendants := liveDescendants(hosts, parents)
	t.Logf("chat-host %v has %d descendant processes", hosts, len(descendants))
	if len(descendants) == 0 {
		t.Errorf("chat-host %v has no descendant processes; the provider tree was not found", hosts)
		return
	}
	for name, server := range userStdio {
		var hits []int
		for _, pid := range descendants {
			if liveCmdlineRunsServer(cmdlines[pid], server.Command, server.Args) {
				hits = append(hits, pid)
			}
		}
		if slices.Contains(allowed, name) {
			t.Logf("allowed stdio server %s runs as %v", name, hits)
			continue
		}
		if liveSharesCommand(server, allowed, userStdio) {
			t.Logf("stdio server %s shares its command with an allowed server; not checked", name)
			continue
		}
		if len(hits) > 0 {
			t.Errorf("stdio server %s outside the allow list runs under the chat host: pids %v", name, hits)
		}
	}
}

func liveSharesCommand(server liveUserStdioServer, allowed []string, userStdio map[string]liveUserStdioServer) bool {
	for _, name := range allowed {
		other, ok := userStdio[name]
		if ok && other.Command == server.Command && slices.Equal(other.Args, server.Args) {
			return true
		}
	}
	return false
}

// liveCmdlineRunsServer 는 argv 에 command(또는 그 이름)가 있고 그 뒤에 args 가
// 차례대로 나오는지다. npx 같은 실행기는 자기 명령줄에 원래 인자를 남긴다.
func liveCmdlineRunsServer(argv []string, command string, args []string) bool {
	base := filepath.Base(command)
	for i, token := range argv {
		if token != command && filepath.Base(token) != base {
			continue
		}
		rest, matched := argv[i+1:], 0
		for _, token := range rest {
			if matched < len(args) && token == args[matched] {
				matched++
			}
		}
		if matched == len(args) {
			return true
		}
	}
	return false
}

// liveProcessTable 은 /proc 에서 pid 별 명령줄과 부모 pid 를 읽는다.
func liveProcessTable(t *testing.T) (map[int][]string, map[int]int) {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatalf("read /proc: %v", err)
	}
	cmdlines, parents := map[int][]string{}, map[int]int{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil {
			continue
		}
		cmdlines[pid] = strings.Split(string(bytes.TrimRight(raw, "\x00")), "\x00")
		stat, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if err != nil {
			continue
		}
		// comm 은 괄호 안에 있고 공백을 가질 수 있으므로 마지막 ')' 뒤를 읽는다.
		fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
		if len(fields) > 1 {
			if ppid, err := strconv.Atoi(fields[1]); err == nil {
				parents[pid] = ppid
			}
		}
	}
	return cmdlines, parents
}

func liveDescendants(roots []int, parents map[int]int) []int {
	children := map[int][]int{}
	for pid, ppid := range parents {
		children[ppid] = append(children[ppid], pid)
	}
	var out []int
	queue := slices.Clone(roots)
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		for _, child := range children[pid] {
			out = append(out, child)
			queue = append(queue, child)
		}
	}
	return out
}
