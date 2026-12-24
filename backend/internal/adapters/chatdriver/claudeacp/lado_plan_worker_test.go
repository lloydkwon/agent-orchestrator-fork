package claudeacp

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	acpdriver "github.com/aoagents/agent-orchestrator/backend/internal/adapters/chatdriver/acp"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// A plan worker's session gets the read-only tool lists next to AO's
// standing instructions; any other session's meta stays as it was.
func TestClaudeSessionMetaGivesPlanWorkersTheirToolLists(t *testing.T) {
	cfg := acpdriver.LaunchConfig{SystemPrompt: "Plan only.", Env: map[string]string{domain.LadoPlanWorkerEnv: "1"}}
	meta := claudeSessionMeta(cfg)
	options, _ := meta["claudeCode"].(map[string]any)["options"].(map[string]any)
	allowed, _ := options["allowedTools"].([]string)
	disallowed, _ := options["disallowedTools"].([]string)
	if !slices.Contains(allowed, "Read") || !slices.Contains(allowed, "Bash(git log:*)") || slices.Contains(allowed, "Edit") {
		t.Fatalf("allowed = %v", allowed)
	}
	for _, tool := range []string{"Edit", "Write", "NotebookEdit", "Bash(git commit:*)", "Bash(git push:*)", "Bash(gh pr create:*)", "Bash(gh pr merge:*)"} {
		if !slices.Contains(disallowed, tool) {
			t.Fatalf("disallowed = %v, want %s", disallowed, tool)
		}
	}
	if prompt, _ := meta["systemPrompt"].(map[string]any); !strings.HasPrefix(fmt.Sprint(prompt["append"]), "Plan only.") {
		t.Fatalf("system prompt = %v", meta["systemPrompt"])
	}
	// 원본(v0.15.8)이 claudeCode 에 emitRawSDKMessages 를 늘 넣으므로, 도구 목록은
	// claudeCode 를 덮지 않고 options 에만 더해야 한다(#63).
	if _, ok := meta["claudeCode"].(map[string]any)["emitRawSDKMessages"]; !ok {
		t.Fatalf("plan worker meta lost the upstream SDK state report: %v", meta["claudeCode"])
	}
	bare := claudeSessionMeta(acpdriver.LaunchConfig{Env: map[string]string{domain.LadoPlanWorkerEnv: "1"}})
	if bareOptions, _ := bare["claudeCode"].(map[string]any)["options"].(map[string]any); bareOptions["allowedTools"] == nil {
		t.Fatal("a plan worker without standing instructions got no tool lists")
	}
	other := claudeSessionMeta(acpdriver.LaunchConfig{SystemPrompt: "Work.", Env: map[string]string{}})
	otherOptions, _ := other["claudeCode"].(map[string]any)["options"].(map[string]any)
	if _, ok := otherOptions["disallowedTools"]; ok || !reflect.DeepEqual(otherOptions["allowedTools"], []string{"mcp__ao__subagent_start"}) || other["systemPrompt"] == nil {
		t.Fatalf("another session's meta = %v", other)
	}
}
