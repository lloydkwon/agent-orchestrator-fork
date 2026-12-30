package claudeacp

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/claudecode"
	acpdriver "github.com/aoagents/agent-orchestrator/backend/internal/adapters/chatdriver/acp"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// writeLadoWorkerMCPFixture 는 세션 관리자가 컨트롤러 시작 때 쓰는 허용 서버
// 파일의 예를 쓴다. ao 항목은 읽을 때 빠져야 한다.
func writeLadoWorkerMCPFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), domain.LadoWorkerMCPFileName)
	content := `{"mcpServers":{
	  "atuin":{"command":"atuin","args":["mcp"]},
	  "cua-driver":{"type":"stdio","command":"/opt/cua/driver","env":{"K":"v"}},
	  "ao":{"command":"fake-ao"}
	}}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func ladoWorkerMetaOptions(t *testing.T, cfg acpdriver.LaunchConfig) map[string]any {
	t.Helper()
	meta := claudeSessionMeta(cfg)
	claudeCode, _ := meta["claudeCode"].(map[string]any)
	if _, ok := claudeCode["emitRawSDKMessages"]; !ok {
		t.Fatalf("claudeCode lost the SDK state report: %v", claudeCode)
	}
	options, _ := claudeCode["options"].(map[string]any)
	return options
}

func withLadoWorkerTools(base []string) []string {
	out := slices.Clone(base)
	for _, tool := range domain.LadoWorkerDisallowedTools {
		if !slices.Contains(out, tool) {
			out = append(out, tool)
		}
	}
	return out
}

// 실행·파트·통합 워커(ReadOnly 아님): 엄격 모드, 여섯 도구를 빼고, 파일의
// 허용 서버를(ao 는 빼고) 옵션 mcpServers 로 받는다.
func TestLadoWorkerToolTrimGivesRunWorkersTheirServers(t *testing.T) {
	path := writeLadoWorkerMCPFixture(t)
	options := ladoWorkerMetaOptions(t, acpdriver.LaunchConfig{
		SystemPrompt: "Work.",
		Env:          map[string]string{domain.LadoWorkerToolTrimEnv: "1", domain.LadoWorkerMCPConfigEnv: path},
	})
	if options["strictMcpConfig"] != true {
		t.Fatalf("strictMcpConfig = %v, want true", options["strictMcpConfig"])
	}
	if got, _ := options["disallowedTools"].([]string); !reflect.DeepEqual(got, domain.LadoWorkerDisallowedTools) {
		t.Fatalf("disallowedTools = %v, want %v", got, domain.LadoWorkerDisallowedTools)
	}
	want := map[string]any{
		"atuin":      map[string]any{"command": "atuin", "args": []any{"mcp"}},
		"cua-driver": map[string]any{"type": "stdio", "command": "/opt/cua/driver", "env": map[string]any{"K": "v"}},
	}
	if got, _ := options["mcpServers"].(map[string]any); !reflect.DeepEqual(got, want) {
		t.Fatalf("mcpServers = %#v\nwant %#v", got, want)
	}
	if _, ok := options["allowedTools"]; ok {
		t.Fatalf("a run worker got an allow list: %v", options["allowedTools"])
	}

	// 파일을 읽지 못하면 서버 없이(ao 만) 엄격 모드로 간다.
	missing := ladoWorkerMetaOptions(t, acpdriver.LaunchConfig{
		Env: map[string]string{domain.LadoWorkerToolTrimEnv: "1", domain.LadoWorkerMCPConfigEnv: filepath.Join(t.TempDir(), "gone.json")},
	})
	if missing["strictMcpConfig"] != true || missing["mcpServers"] != nil {
		t.Fatalf("unreadable file: options = %v", missing)
	}
	noFile := ladoWorkerMetaOptions(t, acpdriver.LaunchConfig{Env: map[string]string{domain.LadoWorkerToolTrimEnv: "1"}})
	if noFile["strictMcpConfig"] != true || noFile["mcpServers"] != nil {
		t.Fatalf("no file marker: options = %v", noFile)
	}
}

// Chat 의 계획 워커(설계·검수)는 ReadOnly 로 시작한다. 리뷰어 목록은 그대로
// 남고 여섯 도구가 더해지며, 허용 서버는 붙지 않는다. 패키지 변수는 그대로다.
func TestLadoWorkerToolTrimCoversReadOnlyPlanWorkers(t *testing.T) {
	reviewerAllowed := slices.Clone(claudecode.ReviewerAllowedTools)
	reviewerDisallowed := slices.Clone(claudecode.ReviewerDisallowedTools)
	path := writeLadoWorkerMCPFixture(t)
	options := ladoWorkerMetaOptions(t, acpdriver.LaunchConfig{
		ReadOnly: true,
		Env: map[string]string{
			domain.LadoPlanWorkerEnv: "1", domain.LadoWorkerToolTrimEnv: "1", domain.LadoWorkerMCPConfigEnv: path,
		},
	})
	if options["strictMcpConfig"] != true {
		t.Fatalf("strictMcpConfig = %v, want true", options["strictMcpConfig"])
	}
	if got, _ := options["disallowedTools"].([]string); !reflect.DeepEqual(got, withLadoWorkerTools(reviewerDisallowed)) {
		t.Fatalf("disallowedTools = %v", got)
	}
	if got, _ := options["allowedTools"].([]string); !reflect.DeepEqual(got, reviewerAllowed) {
		t.Fatalf("allowedTools = %v, want the reviewer list", got)
	}
	if _, ok := options["mcpServers"]; ok {
		t.Fatalf("a read-only plan worker got MCP servers: %v", options["mcpServers"])
	}
	if !reflect.DeepEqual(claudecode.ReviewerDisallowedTools, reviewerDisallowed) {
		t.Fatalf("claudecode.ReviewerDisallowedTools changed: %v", claudecode.ReviewerDisallowedTools)
	}
	if !reflect.DeepEqual(claudecode.ReviewerAllowedTools, reviewerAllowed) {
		t.Fatalf("claudecode.ReviewerAllowedTools changed: %v", claudecode.ReviewerAllowedTools)
	}
}

// 터미널이 아닌 갈래에서 계획 워커 목록을 받는 세션도 그 목록이 남고 여섯
// 도구가 겹치지 않게 더해진다.
func TestLadoWorkerToolTrimKeepsPlanWorkerLists(t *testing.T) {
	planDisallowed := slices.Clone(domain.LadoPlanWorkerDisallowedTools)
	options := ladoWorkerMetaOptions(t, acpdriver.LaunchConfig{
		Env: map[string]string{domain.LadoPlanWorkerEnv: "1", domain.LadoWorkerToolTrimEnv: "1"},
	})
	if got, _ := options["disallowedTools"].([]string); !reflect.DeepEqual(got, withLadoWorkerTools(planDisallowed)) {
		t.Fatalf("disallowedTools = %v", got)
	}
	if got, _ := options["allowedTools"].([]string); !reflect.DeepEqual(got, domain.LadoPlanWorkerAllowedTools) {
		t.Fatalf("allowedTools = %v, want the plan worker list", got)
	}
	if !reflect.DeepEqual(domain.LadoPlanWorkerDisallowedTools, planDisallowed) {
		t.Fatalf("domain.LadoPlanWorkerDisallowedTools changed: %v", domain.LadoPlanWorkerDisallowedTools)
	}
}

// 원본 v0.16.3 이 모든 세션에 넣는 설정(원본 PR 11684, Remote Control 끔).
var upstreamClaudeSettings = map[string]any{"remoteControlAtStartup": false}

// 표식이 없는 세션(오케스트레이터·사람 세션·Codex 에서 바꾼 세션·trim 꺼짐)과
// 도구를 모두 끈 세션은 options 가 지금과 같다.
func TestLadoWorkerToolTrimLeavesOtherSessionsAlone(t *testing.T) {
	path := writeLadoWorkerMCPFixture(t)
	fileOnly := map[string]string{domain.LadoWorkerMCPConfigEnv: path}
	trimOff := map[string]string{domain.LadoWorkerToolTrimEnv: "0", domain.LadoWorkerMCPConfigEnv: path}
	for name, env := range map[string]map[string]string{"no env": nil, "file only": fileOnly, "trim not 1": trimOff} {
		t.Run(name, func(t *testing.T) {
			upstream := map[string]any{"settings": upstreamClaudeSettings, "allowedTools": []string{"mcp__ao__subagent_start"}}
			if options := ladoWorkerMetaOptions(t, acpdriver.LaunchConfig{SystemPrompt: "Work.", Env: env}); !reflect.DeepEqual(options, upstream) {
				t.Fatalf("options = %v, want upstream's %v", options, upstream)
			}
			readOnly := ladoWorkerMetaOptions(t, acpdriver.LaunchConfig{ReadOnly: true, Env: env})
			want := map[string]any{
				"settings":     upstreamClaudeSettings,
				"allowedTools": claudecode.ReviewerAllowedTools, "disallowedTools": claudecode.ReviewerDisallowedTools,
			}
			if !reflect.DeepEqual(readOnly, want) {
				t.Fatalf("read-only options = %v, want %v", readOnly, want)
			}
		})
	}

	disabled := ladoWorkerMetaOptions(t, acpdriver.LaunchConfig{
		DisableTools: true,
		Env:          map[string]string{domain.LadoWorkerToolTrimEnv: "1", domain.LadoWorkerMCPConfigEnv: path},
	})
	want := map[string]any{
		"settings": upstreamClaudeSettings,
		"title":    "Background task", "tools": []string{}, "strictMcpConfig": true, "disallowedTools": []string{"mcp__*"},
		"env": map[string]string{"CLAUDE_CODE_DISABLE_CLAUDE_MDS": "1", "DISABLE_PROMPT_CACHING": "1"},
	}
	if !reflect.DeepEqual(disabled, want) {
		t.Fatalf("DisableTools options = %v, want %v", disabled, want)
	}
}
