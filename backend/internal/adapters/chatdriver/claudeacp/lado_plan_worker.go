package claudeacp

// LADO fork: a LADO plan worker's Claude Code session runs with the read-only
// tool lists of an AO reviewer (docs/LJY-PRD/TDD.md §5.1). The session
// manager marks its environment (domain.LadoPlanWorkerEnv), and the lists go
// to claude-agent-acp in the session's _meta.claudeCode.options, which it
// passes to the Claude Agent SDK. AO's hook command decides each tool call
// as well, so a prompt never waits for a person.

import (
	acpdriver "github.com/aoagents/agent-orchestrator/backend/internal/adapters/chatdriver/acp"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// addLadoPlanWorkerTools adds a plan worker's tool lists to the session's
// claudeCode options; any other session's options stay as they are. #63 moved
// it from the whole claudeCode object into the options, which upstream's
// claudeSessionMeta now builds next to its emitRawSDKMessages.
func addLadoPlanWorkerTools(cfg acpdriver.LaunchConfig, options map[string]any) {
	if cfg.Env[domain.LadoPlanWorkerEnv] != "1" {
		return
	}
	options["allowedTools"] = append([]string(nil), domain.LadoPlanWorkerAllowedTools...)
	options["disallowedTools"] = append([]string(nil), domain.LadoPlanWorkerDisallowedTools...)
}
