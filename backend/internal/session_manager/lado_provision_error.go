package sessionmanager

import "github.com/aoagents/agent-orchestrator/backend/internal/ports"

// LADO #22: a failed session workspace setup records a readable reason. #63
// kept it here when the workspace asset copy around it was retired (upstream
// #8701 stopped copying non-repository folders).

// ladoProvisionError is the reason a failed asynchronous start records: the
// short setup summary when the workspace adapter gave one, otherwise the
// full error text.
func ladoProvisionError(cause error) string {
	if summary, ok := ports.WorkspaceSetupSummary(cause); ok {
		return summary
	}
	return cause.Error()
}
