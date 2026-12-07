package domain

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// 처음 값은 줄이기를 켜고 이슈 #67 이 정한 세 서버를 허용한다. 부를 때마다
// 새 슬라이스라 한 호출이 바꾼 값이 다음 호출에 새지 않는다.
func TestDefaultLadoWorkerToolsSettings(t *testing.T) {
	got := DefaultLadoWorkerToolsSettings()
	if !got.Trim || !slices.Equal(got.MCPServers, []string{"atuin", "claude-in-chrome", "cua-driver"}) {
		t.Fatalf("default = %+v", got)
	}
	got.MCPServers[0] = "changed"
	if again := DefaultLadoWorkerToolsSettings(); again.MCPServers[0] != "atuin" {
		t.Fatalf("default shares its slice: %+v", again)
	}
	if err := DefaultLadoWorkerToolsSettings().Validate(); err != nil {
		t.Fatalf("default does not validate: %v", err)
	}
}

func TestLadoWorkerToolsSettingsValidate(t *testing.T) {
	many := make([]string, 33)
	for i := range many {
		many[i] = "server-" + strings.Repeat("x", i+1)
	}
	for _, tc := range []struct {
		name    string
		servers []string
		ok      bool
	}{
		{"empty", nil, true},
		{"empty slice", []string{}, true},
		{"usual names", []string{"atuin", "claude-in-chrome", "cua_driver", "A1"}, true},
		{"64 characters", []string{"a" + strings.Repeat("b", 63)}, true},
		{"32 names", many[:32], true},
		{"33 names", many, false},
		{"65 characters", []string{"a" + strings.Repeat("b", 64)}, false},
		{"blank", []string{""}, false},
		{"leading dash", []string{"-atuin"}, false},
		{"leading underscore", []string{"_atuin"}, false},
		{"space", []string{"cua driver"}, false},
		{"dot", []string{"plugin.slack"}, false},
		{"colon", []string{"plugin:slack"}, false},
		{"non-ascii", []string{"아투인"}, false},
		{"duplicate", []string{"atuin", "atuin"}, false},
		{"duplicate ignoring case", []string{"atuin", "Atuin"}, false},
		{"ao", []string{"ao"}, false},
		{"ao in capitals", []string{"AO"}, false},
		{"ao inside a name is fine", []string{"aoi", "my-ao"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := LadoWorkerToolsSettings{Trim: true, MCPServers: tc.servers}.Validate()
			if (err == nil) != tc.ok {
				t.Fatalf("Validate(%q) = %v, want ok %v", tc.servers, err, tc.ok)
			}
			if err != nil && !errors.Is(err, ErrLadoWorkerToolsInvalid) {
				t.Fatalf("Validate error %v does not wrap ErrLadoWorkerToolsInvalid", err)
			}
		})
	}
}

// 넓히기는 줄이기를 끄거나 지금 목록에 없는 이름을 더하는 것이다. 빼기·켜기·
// 순서 바꾸기는 넓히지 않는다. 이름은 정확히 같아야 같은 서버다.
func TestLadoWorkerToolsSettingsWidening(t *testing.T) {
	current := LadoWorkerToolsSettings{Trim: true, MCPServers: []string{"atuin", "cua-driver"}}
	for _, tc := range []struct {
		name    string
		current LadoWorkerToolsSettings
		next    LadoWorkerToolsSettings
		added   []string
		trimOff bool
	}{
		{"same", current, current, nil, false},
		{"remove", current, LadoWorkerToolsSettings{Trim: true, MCPServers: []string{"atuin"}}, nil, false},
		{"remove all", current, LadoWorkerToolsSettings{Trim: true}, nil, false},
		{"reorder", current, LadoWorkerToolsSettings{Trim: true, MCPServers: []string{"cua-driver", "atuin"}}, nil, false},
		{"add", current, LadoWorkerToolsSettings{Trim: true, MCPServers: []string{"atuin", "cua-driver", "rea", "agent-desktop"}}, []string{"rea", "agent-desktop"}, false},
		{"add another case", current, LadoWorkerToolsSettings{Trim: true, MCPServers: []string{"Atuin"}}, []string{"Atuin"}, false},
		{"turn off", current, LadoWorkerToolsSettings{Trim: false, MCPServers: current.MCPServers}, nil, true},
		{"turn off and add", current, LadoWorkerToolsSettings{Trim: false, MCPServers: []string{"rea"}}, []string{"rea"}, true},
		{"turn on", LadoWorkerToolsSettings{Trim: false, MCPServers: []string{"atuin"}}, LadoWorkerToolsSettings{Trim: true, MCPServers: []string{"atuin"}}, nil, false},
		{"stay off", LadoWorkerToolsSettings{}, LadoWorkerToolsSettings{}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			added, trimOff := tc.current.Widening(tc.next)
			if !slices.Equal(added, tc.added) || trimOff != tc.trimOff {
				t.Fatalf("Widening = %q, %v; want %q, %v", added, trimOff, tc.added, tc.trimOff)
			}
			want := len(tc.added) > 0 || tc.trimOff
			if got := tc.current.Widens(tc.next); got != want {
				t.Fatalf("Widens = %v, want %v", got, want)
			}
		})
	}
}

func TestLadoWorkerToolsSettingsAllowsClaudeInChrome(t *testing.T) {
	for _, tc := range []struct {
		name     string
		settings LadoWorkerToolsSettings
		want     bool
	}{
		{"default", DefaultLadoWorkerToolsSettings(), true},
		{"listed", LadoWorkerToolsSettings{Trim: true, MCPServers: []string{"claude-in-chrome"}}, true},
		{"not listed", LadoWorkerToolsSettings{Trim: true, MCPServers: []string{"atuin", "cua-driver"}}, false},
		{"empty list", LadoWorkerToolsSettings{Trim: true}, false},
		{"another case is another name", LadoWorkerToolsSettings{Trim: true, MCPServers: []string{"Claude-In-Chrome"}}, false},
		{"trim off", LadoWorkerToolsSettings{Trim: false}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.settings.AllowsClaudeInChrome(); got != tc.want {
				t.Fatalf("AllowsClaudeInChrome = %v, want %v", got, tc.want)
			}
		})
	}
}

// 덮는 세션은 LADO 가 시작한 Claude Code 워커뿐이다: 계획 설계·검수, 실행,
// 파트, 병합, 해결, 통합 워커. 오케스트레이터·사람 세션·Codex 는 덮지 않는다.
func TestLadoWorkerToolsCovered(t *testing.T) {
	entry := LadoQueueEntryID("entry-1")
	for _, tc := range []struct {
		name    string
		harness AgentHarness
		id      string
		want    bool
	}{
		{"plan designer", HarnessClaudeCode, LadoPlanWorkerClientRequestID("req-1", LadoPlanRoleDesigner, 1), true},
		{"plan critic", HarnessClaudeCode, LadoPlanWorkerClientRequestID("req-1", LadoPlanRoleCritic, 2), true},
		{"knowledge gardener", HarnessClaudeCode, LadoGardenerClientRequestID("demo", "run-1", 1), true},
		{"single execution", HarnessClaudeCode, LadoClientRequestID(entry, 1), true},
		{"part", HarnessClaudeCode, LadoRunClientRequestID(LadoRunRequest{Entry: entry, Role: LadoRolePart, Part: "core", Attempt: 1}), true},
		{"merge", HarnessClaudeCode, LadoRunClientRequestID(LadoRunRequest{Entry: entry, Role: LadoRoleMerge, Part: "core", Attempt: 1}), true},
		{"resolve", HarnessClaudeCode, LadoResolveClientRequestID(entry, 1), true},
		{"integration", HarnessClaudeCode, LadoRunClientRequestID(LadoRunRequest{Entry: entry, Role: LadoRoleIntegration, Attempt: 1}), true},
		{"empty id", HarnessClaudeCode, "", false},
		{"orchestrator or a person's request", HarnessClaudeCode, "ui-request-1", false},
		{"prefix without the colon", HarnessClaudeCode, "lado-entry-1/1", false},
		{"codex plan worker", HarnessCodex, LadoPlanWorkerClientRequestID("req-1", LadoPlanRoleDesigner, 1), false},
		{"codex knowledge gardener", HarnessCodex, LadoGardenerClientRequestID("demo", "run-1", 1), false},
		{"codex execution", HarnessCodex, LadoClientRequestID(entry, 1), false},
		{"no harness", "", LadoClientRequestID(entry, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := LadoWorkerToolsCovered(tc.harness, tc.id); got != tc.want {
				t.Fatalf("LadoWorkerToolsCovered(%q, %q) = %v, want %v", tc.harness, tc.id, got, tc.want)
			}
		})
	}
}

// 빼는 도구는 9일 실측에서 0회였던 여섯 개다. 쓰인 적 있는 도구는 들어 있지 않다.
func TestLadoWorkerDisallowedTools(t *testing.T) {
	want := []string{"Workflow", "ScheduleWakeup", "ReportFindings", "ListAgents", "CronCreate", "RemoteTrigger"}
	if !slices.Equal(LadoWorkerDisallowedTools, want) {
		t.Fatalf("LadoWorkerDisallowedTools = %q, want %q", LadoWorkerDisallowedTools, want)
	}
	for _, used := range []string{"AskUserQuestion", "Agent", "Monitor", "SendMessage"} {
		if slices.Contains(LadoWorkerDisallowedTools, used) {
			t.Fatalf("LadoWorkerDisallowedTools blocks %s, which workers use", used)
		}
	}
}

// 파트들이 맞춰 쓰는 이름은 계획에 못 박은 값 그대로다.
func TestLadoWorkerToolsNames(t *testing.T) {
	for got, want := range map[string]string{
		LadoClaudeInChromeServer:     "claude-in-chrome",
		LadoWorkerToolTrimEnv:        "AO_LADO_TOOL_TRIM",
		LadoWorkerMCPConfigEnv:       "AO_LADO_WORKER_MCP_CONFIG",
		ClaudeAIConnectorsEnv:        "ENABLE_CLAUDEAI_MCP_SERVERS",
		LadoWorkerMCPFileName:        "lado-mcp.json",
		LadoPresenceWorkerToolsWiden: "worker_tools.widen",
	} {
		if got != want {
			t.Errorf("name = %q, want %q", got, want)
		}
	}
}
