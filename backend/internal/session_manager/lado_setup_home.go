package sessionmanager

// LADO fork: the config home that carries LADO's managed setup into every
// Claude Code session AO launches (docs/LJY-PRD/HARNESS.md §9). A terminal
// launch gets it at the top of prepareWorkspace, before AO writes the
// workspace's trust into <CLAUDE_CONFIG_DIR>/.claude.json, so the trust lands
// in the home. A Chat controller gets it on the environment its
// PrepareControllerEnv returns, which the Chat drivers launch with in place
// of the base environment.

import (
	"context"
	"fmt"
	"reflect"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// SetLadoSetupHome installs LADO's Claude Code config homes. The daemon calls
// it before anything can spawn; nil keeps upstream behavior.
func (m *Manager) SetLadoSetupHome(home ports.LadoSetupHome) {
	m.ladoSetupHome = home
}

// applyLadoSetupHome points a Claude Code launch environment at the session's
// LADO config home. It runs after augmentAgentRuntimeEnv, whose setup-token
// injection skips a launch that names CLAUDE_CONFIG_DIR. An error fails the
// launch rather than start the session without its managed setup. A LADO
// plan worker's environment is marked too (domain.LadoPlanWorkerEnv): AO's
// hook command then decides each of its tool calls, and the Chat driver passes
// its tool lists (docs/LJY-PRD/TDD.md §5.1). A knowledge gardener is a
// read-only session too and is marked the same way (markLadoReadOnlyEnv). An
// execution worker's is marked with its base branches (applyLadoWorkerEnv),
// so the hook command refuses its pushes to them. LADO's other launch values
// (applyLadoLaunchEnv) go on first, for the agent being started: during a
// switch to Claude Code the stored harness still names the old agent. They do
// not wait for a config home: a project in LADO mode gets its compact window
// whether or not LADO manages its Claude setup. A Codex start gets its launch
// values here too, as it has no config home. Last, on the final environment,
// a LADO worker gets its MCP servers and tools trimmed (applyLadoWorkerTools,
// issue #67) and LADO's virtual X display (applyLadoWorkerDisplay, issue #72;
// a Codex start gets the display too). Before any of that, and before any
// return, every start of any agent loses an inherited AO_LADO_OWNER and an
// execution worker's gets its own (applyLadoOwnerMark, LADO fork #117). Every
// start likewise loses inherited turn marks (clearLadoHeavyEnv, LADO fork
// #118), and applyLadoWorkerEnv puts AO_LADO_HEAVY back on a worker.
func (m *Manager) applyLadoSetupHome(ctx context.Context, agent ports.Agent, id domain.SessionID, env map[string]string) error {
	if env == nil {
		return nil
	}
	m.applyLadoOwnerMark(ctx, id, env) // LADO fork #117: every agent, before any return
	clearLadoHeavyEnv(env)             // LADO fork #118: likewise
	if !m.isClaudeCodeAgent(agent) {
		if m.isAgentFor(agent, domain.HarnessCodex) {
			m.applyLadoCodexLaunchEnv(ctx, id, env)
			m.applyLadoWorkerDisplayFor(ctx, id, env)
		}
		return nil
	}
	if m.ladoSetupHome == nil && m.ladoClaudeChrome == nil && m.ladoLaunchValues == nil && m.ladoWorkerTools == nil && m.ladoWorkerDisplay == nil && m.ladoHeavy == nil {
		return nil
	}
	rec, err := m.getRecord(ctx, id)
	if err != nil {
		if m.ladoSetupHome == nil {
			// Launch values alone never fail a launch.
			if m.ladoWorkerDisplay != nil {
				m.logger.Warn("LADO could not read a session to give it the worker display; it starts with the environment it has",
					"sessionID", id, "err", err)
			}
			return nil
		}
		return fmt.Errorf("LADO setup home: %w", err)
	}
	m.applyLadoLaunchEnv(ctx, rec, domain.HarnessClaudeCode, env)
	m.applyLadoWorkerEnv(ctx, rec, env) // issue #44: base branch push guard; #118: the plan's test commands
	if m.ladoSetupHome == nil {
		m.applyLadoWorkerTools(ctx, agent, rec, env)
		m.applyLadoWorkerDisplay(ctx, rec, env)
		return nil
	}
	markLadoReadOnlyEnv(rec, env)
	vars, err := m.ladoSetupHome.PrepareClaudeHome(ctx, ports.LadoSetupHomeInput{
		SessionID:       id,
		ProjectID:       rec.ProjectID,
		ClientRequestID: rec.ClientRequestID,
		Env:             env,
	})
	if err != nil {
		return err
	}
	for key, value := range vars {
		setProtectedEnv(env, key, value, envKeysCaseInsensitive)
	}
	// After the home: the allowed servers come from the config it points at.
	m.applyLadoWorkerTools(ctx, agent, rec, env)
	m.applyLadoWorkerDisplay(ctx, rec, env)
	return nil
}

// isClaudeCodeAgent reports whether agent is the adapter AO resolves for
// Claude Code.
func (m *Manager) isClaudeCodeAgent(agent ports.Agent) bool {
	return m.isAgentFor(agent, domain.HarnessClaudeCode)
}

// sameAgent reports whether two adapters are the same one. == on interfaces
// panics for an adapter type that is not comparable.
func sameAgent(a, b ports.Agent) bool {
	t := reflect.TypeOf(a)
	return t == reflect.TypeOf(b) && t.Comparable() && a == b
}

// markLadoReadOnlyEnv marks the launch environment of a read-only LADO
// session (domain.IsLadoReadOnlyClientRequestID): a plan worker and a
// knowledge gardener both get domain.LadoPlanWorkerEnv, so the Chat driver
// passes the read-only tool lists and AO's hook command decides each tool
// call, and a gardener gets domain.LadoKnowledgeGardenerEnv too, so the hook
// allows its knowledge commands (#113). A plan worker loses a gardener mark
// it inherited, which would allow it more knowledge commands; other sessions
// are left as they are, as before.
func markLadoReadOnlyEnv(rec domain.SessionRecord, env map[string]string) {
	if env == nil || !domain.IsLadoReadOnlyClientRequestID(rec.ClientRequestID) {
		return
	}
	setProtectedEnv(env, domain.LadoPlanWorkerEnv, "1", envKeysCaseInsensitive)
	if domain.IsLadoGardenerClientRequestID(rec.ClientRequestID) {
		setProtectedEnv(env, domain.LadoKnowledgeGardenerEnv, "1", envKeysCaseInsensitive)
	} else {
		deleteProtectedEnv(env, domain.LadoKnowledgeGardenerEnv, envKeysCaseInsensitive)
	}
}
