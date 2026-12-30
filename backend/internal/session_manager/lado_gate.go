package sessionmanager

// LADO fork: the worker gate's hook points in the session manager
// (docs/LJY-PRD/TDD.md §6), the LADO section of a session's standing
// instructions (§5.1, §6.4), and the branch a worker starts from, which LADO's
// dispatcher checks and records (§5.3).

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// SetWorkGate installs LADO's worker gate. The daemon calls it before anything
// can spawn or send; a nil gate keeps upstream behavior.
func (m *Manager) SetWorkGate(gate ports.WorkGate) {
	m.workGate = gate
}

// LadoPromptSection returns LADO's section of a session's standing
// instructions, with empty Text when LADO adds none: an orchestrator's in a
// project in LADO mode, the rules text of a worker LADO dispatched, and the
// instructions LADO manages for a Codex session. ReplacesOrchestratorRole
// says the section defines a LADO project's orchestrator role, so AO's
// default orchestrator role and delegation rules are left out
// (lado_prompt.go). harness is the agent the instructions are for, "" when
// the session's row names it. An error fails the spawn or restore rather
// than starting the session without its section.
type LadoPromptSection func(ctx context.Context, kind domain.SessionKind, projectID domain.ProjectID, sessionID domain.SessionID, harness domain.AgentHarness) (domain.LadoStandingSection, error)

// SetLadoPrompt installs LADO's section. The daemon calls it before any
// session starts or restores; nil keeps upstream behavior.
func (m *Manager) SetLadoPrompt(section LadoPromptSection) {
	m.ladoPrompt = section
}

// ladoPromptSection is the LADO section for a session; the source decides by
// project, kind and harness. Spawn, restore, resume and agent
// switches all build the system prompt through here, so a rebuilt worker
// keeps its section. harness is the agent a spawn or an agent switch builds
// for, or "" where the session's row names it, which the source reads only
// when its section depends on it.
func (m *Manager) ladoPromptSection(ctx context.Context, kind domain.SessionKind, projectID domain.ProjectID, sessionID domain.SessionID) (domain.LadoStandingSection, error) {
	if m.ladoPrompt == nil {
		return domain.LadoStandingSection{}, nil
	}
	harness, _ := ctx.Value(ladoPromptHarnessKey{}).(domain.AgentHarness)
	return m.ladoPrompt(ctx, kind, projectID, sessionID, harness)
}

// ladoPromptHarnessKey carries the agent a system prompt is built for where
// the session's row does not name it yet: a spawn, whose row from a task
// preparation gets its harness only after the prompt is built, and an agent
// switch's target. A context value keeps each of those upstream calls to one
// changed line.
type ladoPromptHarnessKey struct{}

func withLadoPromptHarness(ctx context.Context, harness domain.AgentHarness) context.Context {
	return context.WithValue(ctx, ladoPromptHarnessKey{}, harness)
}

// ResolveDefaultBranch resolves the branch a repository's worktrees start
// from, given the branch its project configures ("" for the repository's own
// default), the way a spawn resolves it. A workspace that cannot resolve
// branches reports ports.ErrWorkspaceDefaultBranchUnresolved.
func (m *Manager) ResolveDefaultBranch(ctx context.Context, repoPath, configuredBranch string) (ports.WorkspaceDefaultBranch, error) {
	refresher, ok := m.workspace.(ports.WorkspaceDefaultBranchRefresher)
	if !ok {
		return ports.WorkspaceDefaultBranch{}, ports.ErrWorkspaceDefaultBranchUnresolved
	}
	return refresher.ResolveDefaultBranch(ctx, repoPath, configuredBranch)
}

func (m *Manager) authorizeLadoSpawn(ctx context.Context, cfg ports.SpawnConfig) error {
	if m.workGate == nil {
		return nil
	}
	return m.workGate.AuthorizeSpawn(ctx, cfg)
}

// ladoHoldsEarlyAgent reports whether a prepared task's agent waits for the
// send (#114): in a LADO project the gate answers at the spawn, and an agent
// started ahead of it would run there unasked. The gate answers through an
// optional method, so the worker gate's port stays as it is; a project it
// cannot read waits too.
func (m *Manager) ladoHoldsEarlyAgent(ctx context.Context, project domain.ProjectRecord) bool {
	gate, ok := m.workGate.(interface {
		LadoModeProject(context.Context, domain.ProjectID) (bool, error)
	})
	if !ok {
		return false
	}
	on, err := gate.LadoModeProject(ctx, domain.ProjectID(project.ID))
	return on || err != nil
}

// authorizeLadoExecutionChange asks the gate before an agent switch or an
// interface transition of a session.
func (m *Manager) authorizeLadoExecutionChange(ctx context.Context, id domain.SessionID) error {
	if m.workGate == nil {
		return nil
	}
	return m.workGate.AuthorizeExecutionChange(ctx, id)
}

// authorizeLadoRestore asks the gate before a person restores or resumes a
// session.
func (m *Manager) authorizeLadoRestore(ctx context.Context, id domain.SessionID) error {
	if m.workGate == nil {
		return nil
	}
	return m.workGate.AuthorizeRestore(ctx, id)
}

// AuthorizeMoveHere asks the gate, before a session that moves here has a
// branch placed in the project's repositories, what Spawn asks once it has
// (#114).
func (m *Manager) AuthorizeMoveHere(ctx context.Context, projectID domain.ProjectID, moveID string) error {
	return m.authorizeLadoSpawn(ctx, ports.SpawnConfig{ProjectID: projectID, Kind: domain.KindWorker, ClientRequestID: moveID, MovedHere: true})
}

// AuthorizeTransfer asks the gate before a session moves to another computer
// or to Orchestrator Cloud.
func (m *Manager) AuthorizeTransfer(ctx context.Context, id domain.SessionID) error {
	if m.workGate == nil {
		return nil
	}
	return m.workGate.AuthorizeTransfer(ctx, id)
}

// AuthorizeProjectTransfer asks the gate before a project's sessions move.
func (m *Manager) AuthorizeProjectTransfer(ctx context.Context, projectID domain.ProjectID) error {
	if m.workGate == nil {
		return nil
	}
	return m.workGate.AuthorizeProjectTransfer(ctx, projectID)
}

// AuthorizeAutomationSend asks the gate before an automation or a webhook sends
// its prompt to a session. The sends themselves do not ask: they also carry
// AO's own notices, which a LADO worker must get (daemon/lifecycle_wiring.go).
func (m *Manager) AuthorizeAutomationSend(ctx context.Context, id domain.SessionID) error {
	if m.workGate == nil {
		return nil
	}
	return m.workGate.AuthorizeSend(ctx, id, ports.SendOriginAutomation)
}

func (m *Manager) authorizeLadoSend(ctx context.Context, id domain.SessionID, message string, options ports.MessageDeliveryOptions) error {
	if m.workGate == nil {
		return nil
	}
	return m.workGate.AuthorizeSend(ctx, id, ladoSendOrigin(message, options))
}

// ladoSendOrigin reads who sent a message from its delivery facts. A named
// sender session wins over every other fact, so a message from another session
// cannot pass as a person's or as a report relay. `ao send` names its session
// whenever it runs inside one (cli/send.go): on this computer as the sender
// session, and from another computer (--host, #114) as the sender host's
// session, which arrives marked user-authored.
func ladoSendOrigin(message string, options ports.MessageDeliveryOptions) ports.SendOrigin {
	switch {
	case options.SenderSessionID != "", options.SenderHost.SessionID != "":
		return ports.SendOriginSession
	case options.AuthoredByUser:
		return ports.SendOriginHuman
	}
	if _, ok := domain.CoordinationDeliveryID(message); ok {
		return ports.SendOriginCoordination
	}
	return ports.SendOriginDaemon
}
