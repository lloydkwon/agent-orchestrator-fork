package probe

// LADO fork (#67): LADO 워커의 MCP·도구 줄이기를 설치된 claude 로 실측한다.
// 사용자의 실제 설정(~/.claude.json, ~/.claude/, 플러그인, claude.ai 로그인)
// 그대로, Claude Code 어댑터가 덮는 워커에게 만드는 argv 조각
// (--disallowedTools·--strict-mcp-config·--mcp-config <path>)을 print 모드에
// 붙여 돌린다. AO_LADO_SETUP_PROBE=1 일 때만 돈다.
//
// 대화형 터미널은 재지 않는다. 터미널 워커는 같은 argv 조각과 env 를 받고,
// 그 판단은 print 모드 결과와 실행 파일 읽기에 기댄다.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/claudecode"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
)

const (
	// workerProbeSystemPromptEnv 가 파일을 가리키면 두 쪽(지금의 워커, 줄인
	// 워커)에 같은 지시문으로 붙여, LADO 지시문이 있는 워커의 첫 요청에 가깝게 잰다.
	workerProbeSystemPromptEnv = "AO_LADO_PROBE_SYSTEM_PROMPT"
	// workerProbeModelEnv 는 잴 모델이다. 비우면 sonnet 이다. 지연 도구(도구
	// 찾기)를 쓰는 모델이어야 워커와 같은 꼴로 잰다.
	workerProbeModelEnv = "AO_LADO_PROBE_MODEL"
	workerProbePrompt   = "Reply with the single word OK. Do not use any tool."
	claudeCFCEnv        = "CLAUDE_CODE_ENABLE_CFC"
)

// workerProbeRun 은 print 모드 한 번이다. untilInit 이면 init 이벤트를 받은 뒤
// 끊어 모델 요청을 하지 않는다.
type workerProbeRun struct {
	name      string
	flags     []string
	env       []string
	untilInit bool
}

// workerProbeResult 는 한 번의 결과다.
type workerProbeResult struct {
	init   map[string]any
	usage  map[string]float64
	result map[string]any
}

func TestLadoWorkerToolsProbe(t *testing.T) {
	requireProbe(t)
	claude := claudeBinary(t)
	work := workerProbeWorkdir(t)
	model := strings.TrimSpace(os.Getenv(workerProbeModelEnv))
	if model == "" {
		model = "sonnet"
	}
	promptFile := strings.TrimSpace(os.Getenv(workerProbeSystemPromptEnv))
	if promptFile != "" {
		if info, err := os.Stat(promptFile); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("%s=%s is not a readable file: %v", workerProbeSystemPromptEnv, promptFile, err)
		}
	}
	t.Logf("model %s, cwd %s, system prompt file %q", model, work, promptFile)

	// 세션 관리자처럼 claude-in-chrome(내장 서버)을 뺀 이름으로 파일을 쓴다.
	var names []string
	for _, name := range domain.DefaultLadoWorkerToolsSettings().MCPServers {
		if name != domain.LadoClaudeInChromeServer {
			names = append(names, name)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	userConfig := filepath.Join(home, ".claude.json")
	configBefore := ""
	if _, err := os.Stat(userConfig); err == nil {
		configBefore = fileSHA256(t, userConfig)
	}
	mcpPath := filepath.Join(t.TempDir(), "prompts", "probe-worker", domain.LadoWorkerMCPFileName)
	written, skipped, err := claudecode.New().WriteLadoWorkerMCP(map[string]string{"HOME": home, claudeConfigDirEnv: ""}, names, mcpPath)
	if err != nil {
		t.Fatalf("WriteLadoWorkerMCP: %v", err)
	}
	t.Logf("allowed %v: written %v, skipped %v", names, written, skipped)
	if configBefore != "" && fileSHA256(t, userConfig) != configBefore {
		t.Errorf("WriteLadoWorkerMCP changed %s", userConfig)
	}

	workerFlags := workerProbeLaunchFlags(t, mcpPath)
	t.Logf("covered worker argv fragment: %q", workerFlags)

	base := workerProbeEnv()
	before := append(slices.Clone(base), claudeCFCEnv+"=0")
	after := append(slices.Clone(base), domain.ClaudeAIConnectorsEnv+"=false", claudeCFCEnv+"=0")
	runs := []workerProbeRun{
		{name: "before-1", env: before},
		{name: "before-2", env: before},
		{name: "after-1", flags: workerFlags, env: after},
		{name: "after-2", flags: workerFlags, env: after},
		{name: "after-cfc", flags: workerFlags, env: append(slices.Clone(base), domain.ClaudeAIConnectorsEnv+"=false", claudeCFCEnv+"=1"), untilInit: true},
		{name: "strict-only", flags: workerFlags, env: append(slices.Clone(base), claudeCFCEnv+"=0"), untilInit: true},
	}
	results := map[string]workerProbeResult{}
	for _, run := range runs {
		res := runWorkerProbe(t, claude, work, model, promptFile, run)
		results[run.name] = res
		servers := workerProbeServers(res.init)
		tools := workerProbeStrings(res.init["tools"])
		t.Logf("%s: %d MCP servers %v; %d tools; plugin servers %v; claude.ai servers %v; six tools present %v",
			run.name, len(servers), servers, len(tools), workerProbePrefixed(servers, "plugin:"),
			workerProbePrefixed(servers, "claude.ai"), workerProbeIntersect(tools, domain.LadoWorkerDisallowedTools))
		if len(res.usage) > 0 {
			t.Logf("%s: first request input=%.0f cache_creation=%.0f cache_read=%.0f total=%.0f",
				run.name, res.usage["input_tokens"], res.usage["cache_creation_input_tokens"],
				res.usage["cache_read_input_tokens"], workerProbeInputTotal(res.usage))
		}
	}

	for _, name := range []string{"after-1", "after-2"} {
		assertWorkerProbeTrimmed(t, name, results[name].init, written)
	}
	// 워커가 쓴 적 있는 도구는 이 기능이 막지 않는다. print 모드에서 원래 없는
	// 도구는 기준(before-1)에도 없으므로 기준에 있는 것만 확인한다.
	beforeTools := workerProbeStrings(results["before-1"].init["tools"])
	afterTools := workerProbeStrings(results["after-1"].init["tools"])
	for _, tool := range []string{"AskUserQuestion", "Agent", "Monitor", "SendMessage"} {
		inBefore, inAfter := slices.Contains(beforeTools, tool), slices.Contains(afterTools, tool)
		t.Logf("%s: before-1 %v, after-1 %v", tool, inBefore, inAfter)
		if inBefore && !inAfter {
			t.Errorf("%s was offered before trimming but not after", tool)
		}
	}
	t.Logf("tools only before-1 offers, without MCP tools: %v", workerProbeBuiltinOnly(beforeTools, afterTools))

	cfcServers := workerProbeServers(results["after-cfc"].init)
	t.Logf("with %s=1 in strict mode, %s is attached: %v (servers %v)", claudeCFCEnv,
		domain.LadoClaudeInChromeServer, slices.Contains(cfcServers, domain.LadoClaudeInChromeServer), cfcServers)
	strictOnly := workerProbeServers(results["strict-only"].init)
	t.Logf("strict mode without %s: claude.ai servers %v (before-1 had %v)", domain.ClaudeAIConnectorsEnv,
		workerProbePrefixed(strictOnly, "claude.ai"), workerProbePrefixed(workerProbeServers(results["before-1"].init), "claude.ai"))

	beforeTotal := (workerProbeInputTotal(results["before-1"].usage) + workerProbeInputTotal(results["before-2"].usage)) / 2
	afterTotal := (workerProbeInputTotal(results["after-1"].usage) + workerProbeInputTotal(results["after-2"].usage)) / 2
	t.Logf("first request input tokens (input+cache_creation+cache_read, mean of two): before %.0f, after %.0f, saved %.0f",
		beforeTotal, afterTotal, beforeTotal-afterTotal)
	if beforeTotal == 0 || afterTotal == 0 {
		t.Errorf("a token measurement is missing: before %.0f, after %.0f", beforeTotal, afterTotal)
	}
}

// workerProbeWorkdir 는 git 저장소 하나인 빈 작업 폴더다. 워커의 worktree 처럼
// 프로젝트 .mcp.json 이 없다.
func workerProbeWorkdir(t *testing.T) string {
	t.Helper()
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if out, err := aoprocess.CommandContext(ctx, "git", "init", "-q", work).CombinedOutput(); err != nil {
		t.Fatalf("git init %s: %v\n%s", work, err, out)
	}
	return work
}

// workerProbeLaunchFlags 는 Claude Code 어댑터가 덮는 워커에게 만드는 argv 에서
// 줄이기 플래그를 뗀다. 지금의 워커(표식 없음) argv 에는 그 플래그가 없어야
// 하므로, 지금의 워커는 플래그 없이 돌린다.
func workerProbeLaunchFlags(t *testing.T, mcpPath string) (worker []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	marked, err := claudecode.New().GetLaunchCommand(ctx, ports.LaunchConfig{
		Env: map[string]string{domain.LadoWorkerToolTrimEnv: "1", domain.LadoWorkerMCPConfigEnv: mcpPath},
	})
	if err != nil {
		t.Fatalf("GetLaunchCommand (covered worker): %v", err)
	}
	unmarked, err := claudecode.New().GetLaunchCommand(ctx, ports.LaunchConfig{})
	if err != nil {
		t.Fatalf("GetLaunchCommand (current worker): %v", err)
	}
	t.Logf("covered worker argv %q; current worker argv %q", marked, unmarked)
	for _, flag := range []string{"--disallowedTools", "--strict-mcp-config", "--mcp-config"} {
		if slices.Contains(unmarked, flag) {
			t.Fatalf("the current worker argv already has %s: %q", flag, unmarked)
		}
	}
	take := func(flag string, values int) {
		at := slices.Index(marked, flag)
		if at < 0 || at+values >= len(marked) {
			t.Fatalf("covered worker argv lacks %s: %q", flag, marked)
		}
		worker = append(worker, marked[at:at+values+1]...)
	}
	take("--disallowedTools", 1)
	take("--strict-mcp-config", 0)
	take("--mcp-config", 1)
	if got := worker[len(worker)-1]; got != mcpPath {
		t.Fatalf("--mcp-config value = %q, want %q", got, mcpPath)
	}
	return worker
}

// workerProbeEnv 는 이 시험 프로세스의 env 에서 부모 Claude 세션의 변수와
// 줄이기·커넥터·Chrome 변수를 뺀 것이다. 데몬이 띄우는 워커는 부모 Claude
// 세션의 변수를 물려받지 않는다.
func workerProbeEnv() []string {
	var env []string
	for _, entry := range cleanEnviron() {
		name, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(name) {
		case domain.ClaudeAIConnectorsEnv, domain.LadoWorkerToolTrimEnv, domain.LadoWorkerMCPConfigEnv:
			continue
		}
		env = append(env, entry)
	}
	return env
}

// runWorkerProbe 는 print 모드 한 번을 돌려 init 이벤트, 첫 assistant 메시지의
// usage, result 이벤트를 돌려준다.
func runWorkerProbe(t *testing.T, claude, work, model, promptFile string, run workerProbeRun) workerProbeResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	args := append(slices.Clone(run.flags), "-p", "--output-format", "stream-json", "--verbose",
		"--max-turns", "1", "--no-session-persistence", "--model", model)
	if promptFile != "" {
		args = append(args, "--append-system-prompt-file", promptFile)
	}
	args = append(args, "--", workerProbePrompt)
	cmd := aoprocess.CommandContext(ctx, claude, args...)
	aoprocess.ConfigureTreeCancellation(cmd)
	cmd.Dir = work
	cmd.Env = run.env
	cmd.WaitDelay = 5 * time.Second
	stderr := &tailBuffer{limit: 16 << 10}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("%s: start claude: %v", run.name, err)
	}
	var res workerProbeResult
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for scanner.Scan() {
		event := map[string]any{}
		if json.Unmarshal(scanner.Bytes(), &event) != nil {
			continue
		}
		switch {
		case event["type"] == "system" && event["subtype"] == "init" && res.init == nil:
			res.init = event
		case event["type"] == "assistant" && res.usage == nil:
			res.usage = workerProbeUsage(event)
		case event["type"] == "result":
			res.result = event
		}
		if run.untilInit && res.init != nil {
			cancel()
			break
		}
	}
	waitErr := cmd.Wait()
	if res.init == nil {
		t.Fatalf("%s: no system/init event (wait %v)\nstderr: %s", run.name, waitErr, stderr.String())
	}
	if !run.untilInit {
		if waitErr != nil || res.result == nil {
			t.Fatalf("%s: claude -p failed: %v (result %v)\nstderr: %s", run.name, waitErr, res.result != nil, stderr.String())
		}
		t.Logf("%s: result subtype=%v is_error=%v text=%q", run.name, res.result["subtype"], res.result["is_error"], fmt.Sprint(res.result["result"]))
	}
	return res
}

func workerProbeUsage(event map[string]any) map[string]float64 {
	message, _ := event["message"].(map[string]any)
	raw, _ := message["usage"].(map[string]any)
	usage := map[string]float64{}
	for _, key := range []string{"input_tokens", "cache_creation_input_tokens", "cache_read_input_tokens", "output_tokens"} {
		if value, ok := raw[key].(float64); ok {
			usage[key] = value
		}
	}
	return usage
}

func workerProbeInputTotal(usage map[string]float64) float64 {
	return usage["input_tokens"] + usage["cache_creation_input_tokens"] + usage["cache_read_input_tokens"]
}

// assertWorkerProbeTrimmed 는 줄인 워커의 init 이 허용 서버만 갖고 플러그인·
// claude.ai 서버와 여섯 도구가 없음을 확인한다.
func assertWorkerProbeTrimmed(t *testing.T, run string, init map[string]any, written []string) {
	t.Helper()
	servers := workerProbeServers(init)
	for _, server := range servers {
		if !slices.Contains(written, server) {
			t.Errorf("%s: MCP server %q is attached but not in the allow-list file %v", run, server, written)
		}
	}
	for _, name := range written {
		if !slices.Contains(servers, name) {
			t.Errorf("%s: allowed MCP server %q from the user's config is not attached (servers %v)", run, name, servers)
		}
	}
	for _, entry := range workerProbeList(init["mcp_servers"]) {
		t.Logf("%s: mcp_servers entry %v", run, entry)
	}
	tools := workerProbeStrings(init["tools"])
	if present := workerProbeIntersect(tools, domain.LadoWorkerDisallowedTools); len(present) > 0 {
		t.Errorf("%s: disallowed tools are still offered: %v", run, present)
	}
	for _, tool := range tools {
		if strings.HasPrefix(tool, "mcp__plugin_") || strings.HasPrefix(tool, "mcp__claude_ai_") {
			t.Errorf("%s: a plugin or claude.ai MCP tool is offered: %s", run, tool)
		}
	}
}

func workerProbeList(value any) []any {
	items, _ := value.([]any)
	return items
}

func workerProbeServers(init map[string]any) []string {
	var names []string
	for _, item := range workerProbeList(init["mcp_servers"]) {
		if name := itemName(item); name != "" {
			names = append(names, name)
		}
	}
	return names
}

func workerProbeStrings(value any) []string {
	var out []string
	for _, item := range workerProbeList(value) {
		if name := itemName(item); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func workerProbePrefixed(values []string, prefix string) []string {
	var out []string
	for _, value := range values {
		if strings.HasPrefix(strings.ToLower(value), strings.ToLower(prefix)) {
			out = append(out, value)
		}
	}
	return out
}

// workerProbeBuiltinOnly 는 before 에만 있는 도구 중 MCP 도구가 아닌 것이다.
func workerProbeBuiltinOnly(before, after []string) []string {
	var out []string
	for _, tool := range before {
		if !strings.HasPrefix(tool, "mcp__") && !slices.Contains(after, tool) {
			out = append(out, tool)
		}
	}
	return out
}

func workerProbeIntersect(values, wanted []string) []string {
	var out []string
	for _, value := range values {
		if slices.Contains(wanted, value) {
			out = append(out, value)
		}
	}
	return out
}
