package claudecode

// LADO fork: a LADO session started as a Chat keeps the two hooks its guards
// answer (docs/LJY-PRD/TDD.md §5.1, GitHub issue #44). Since upstream v0.16.3
// a Chat gets fewer hooks than a terminal session (claudeChatManagedHooks):
// PreToolUse only for the Artifact tool, and no PermissionRequest. A plan
// worker's and a knowledge gardener's read-only decisions and an execution
// worker's push guard (cli/lado_plan_worker.go, cli/lado_push_guard.go) run on
// exactly those two events, so without them the guards stop without a sign.

import (
	"slices"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/hooksjson"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// ladoGuardEvents are the events AO's hook command answers for a LADO session.
var ladoGuardEvents = []string{"PreToolUse", "PermissionRequest"}

// claudeLadoChatHooks is claudeChatHooks with the guard events as a terminal
// session has them: every tool, not only Artifact.
var claudeLadoChatHooks = func() hooksjson.Manager {
	hooks := claudeChatHooks
	hooks.Managed = ladoChatManagedHooks()
	return hooks
}()

func ladoChatManagedHooks() []hooksjson.HookSpec {
	specs := slices.Clone(claudeChatManagedHooks)
	for i, spec := range specs {
		if !slices.Contains(ladoGuardEvents, spec.Event) {
			continue
		}
		terminal := slices.IndexFunc(claudeManagedHooks, func(full hooksjson.HookSpec) bool { return full.Event == spec.Event })
		specs[i] = claudeManagedHooks[terminal]
	}
	return specs
}

// chatHooksFor returns the hooks of a Chat launch. The session manager marks
// a LADO session's launch environment before it installs hooks
// (session_manager/lado_setup_home.go): an execution worker with
// domain.LadoWorkerEnv, a plan worker and a gardener with
// domain.LadoPlanWorkerEnv.
func chatHooksFor(cfg ports.WorkspaceHookConfig) hooksjson.Manager {
	if cfg.Env[domain.LadoWorkerEnv] == "1" || cfg.Env[domain.LadoPlanWorkerEnv] == "1" {
		return claudeLadoChatHooks
	}
	return claudeChatHooks
}
