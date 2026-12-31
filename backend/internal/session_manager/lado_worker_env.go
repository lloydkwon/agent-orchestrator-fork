package sessionmanager

// LADO fork: the marks on a LADO execution worker's Claude Code launch
// (issue #44, domain.LadoWorkerEnv). With them AO's hook command refuses the
// worker's pushes to a base branch and its merges before they run. The launch
// also carries its plan's test commands (issue #118, domain.LadoHeavyEnv,
// docs/LJY-PRD/TDD.md §5.13), which tell the hook command that the worker's
// heavy builds and tests wait for a machine-wide turn (`ao lado heavy`).

import (
	"context"
	"encoding/json"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// SetLadoOwnerKey installs this installation's key (LADO fork #117), which an
// execution worker's AO_LADO_OWNER mark carries with its session id
// (domain.LadoOwnerMark). The daemon calls it before anything can spawn; an
// empty key leaves every launch unmarked, so nothing a worker starts is ever
// ended for it.
func (m *Manager) SetLadoOwnerKey(key string) {
	m.ladoOwnerKey = key
}

// LadoHeavyCommands returns the test_commands of the approved plan the
// execution worker rec runs (issue #118), and false when no plan is known for
// it.
type LadoHeavyCommands func(ctx context.Context, rec domain.SessionRecord) ([]string, bool, error)

// SetLadoHeavy installs the source of an execution worker's plan test
// commands. The daemon calls it before anything can spawn; nil leaves
// AO_LADO_HEAVY off every launch, so no worker's command waits for a turn.
func (m *Manager) SetLadoHeavy(commands LadoHeavyCommands) {
	m.ladoHeavy = commands
}

// clearLadoHeavyEnv removes both turn marks from env. applyLadoSetupHome calls
// it before every return, for every agent: AO_LADO_HEAVY is LADO's to set, and
// AO_LADO_HEAVY_TURN belongs only to a command `ao lado heavy` starts.
func clearLadoHeavyEnv(env map[string]string) {
	deleteProtectedEnv(env, domain.LadoHeavyEnv, envKeysCaseInsensitive)
	deleteProtectedEnv(env, domain.LadoHeavyTurnEnv, envKeysCaseInsensitive)
}

// ladoHeavyValue encodes the test commands of rec's plan for
// domain.LadoHeavyEnv. A plan LADO cannot read, or one whose array is above
// domain.LadoHeavyEnvMaxBytes, marks the worker with no commands: the rule
// table still finds its heavy builds.
func (m *Manager) ladoHeavyValue(ctx context.Context, rec domain.SessionRecord) string {
	const none = "[]"
	commands, ok, err := m.ladoHeavy(ctx, rec)
	if err != nil || !ok {
		m.logger.Warn("LADO could not read a worker's plan test commands; only the rule table decides which of its commands wait for a turn",
			"sessionID", rec.ID, "projectID", rec.ProjectID, "planFound", ok, "err", err)
		return none
	}
	if len(commands) == 0 {
		return none
	}
	value, err := json.Marshal(commands)
	if err != nil || len(value) > domain.LadoHeavyEnvMaxBytes {
		m.logger.Warn("LADO left a worker's plan test commands out of its launch; only the rule table decides which of its commands wait for a turn",
			"sessionID", rec.ID, "projectID", rec.ProjectID, "bytes", len(value), "maxBytes", domain.LadoHeavyEnvMaxBytes, "err", err)
		return none
	}
	return string(value)
}

// applyLadoOwnerMark puts the owner mark (LADO fork #117, domain.LadoOwnerEnv)
// on the launch of a LADO execution worker, of any agent, and takes an
// inherited one off every launch. It reads the session itself rather than
// ride on applyLadoWorkerEnv: a Codex start never reaches that, and a Claude
// Code start skips it when the daemon installed no other LADO source. A
// session it cannot read starts unmarked, so what it leaves running is never
// ended for it.
func (m *Manager) applyLadoOwnerMark(ctx context.Context, id domain.SessionID, env map[string]string) {
	deleteProtectedEnv(env, domain.LadoOwnerEnv, envKeysCaseInsensitive)
	if m.ladoOwnerKey == "" {
		return
	}
	rec, err := m.getRecord(ctx, id)
	if err != nil {
		m.logger.Warn("LADO could not read a session to give it the owner mark; it starts unmarked and what it leaves running is not cleaned up",
			"sessionID", id, "err", err)
		return
	}
	if !domain.IsLadoRunClientRequestID(rec.ClientRequestID) {
		return
	}
	if mark := domain.LadoOwnerMark(m.ladoOwnerKey, rec.ID); mark != "" {
		setProtectedEnv(env, domain.LadoOwnerEnv, mark, envKeysCaseInsensitive)
	}
}

// applyLadoWorkerEnv marks env when rec is a LADO execution worker (single,
// part, merge or integration) and lists its project's base branches.
// Another session's environment loses both marks, so a project's own
// environment cannot set them. A failed project lookup still marks the
// worker: the hook then guards main, master and the remote's default branch.
// With a source installed (SetLadoHeavy) the worker gets its plan's test
// commands too.
func (m *Manager) applyLadoWorkerEnv(ctx context.Context, rec domain.SessionRecord, env map[string]string) {
	if env == nil {
		return
	}
	if !domain.IsLadoRunClientRequestID(rec.ClientRequestID) {
		deleteProtectedEnv(env, domain.LadoWorkerEnv, envKeysCaseInsensitive)
		deleteProtectedEnv(env, domain.LadoBaseBranchesEnv, envKeysCaseInsensitive)
		return
	}
	setProtectedEnv(env, domain.LadoWorkerEnv, "1", envKeysCaseInsensitive)
	deleteProtectedEnv(env, domain.LadoBaseBranchesEnv, envKeysCaseInsensitive)
	if branches := domain.JoinLadoBaseBranches(m.ladoBaseBranches(ctx, rec)); branches != "" {
		setProtectedEnv(env, domain.LadoBaseBranchesEnv, branches, envKeysCaseInsensitive)
	}
	if m.ladoHeavy != nil {
		setProtectedEnv(env, domain.LadoHeavyEnv, m.ladoHeavyValue(ctx, rec), envKeysCaseInsensitive)
	}
}

// ladoBaseBranches returns the branches LADO's dispatcher starts a worker of
// rec's project from (ladoqueue workerBase): the project's default branch
// setting unless it is auto, and for a workspace project each registered
// child repository's default branch.
func (m *Manager) ladoBaseBranches(ctx context.Context, rec domain.SessionRecord) []string {
	if m.store == nil || rec.ProjectID == "" {
		return nil
	}
	project, ok, err := m.store.GetProject(ctx, string(rec.ProjectID))
	if err != nil || !ok {
		if err != nil {
			m.logger.Warn("LADO could not read a worker's project; its push guard keeps only main, master and the remote's default branch",
				"sessionID", rec.ID, "projectID", rec.ProjectID, "err", err)
		}
		return nil
	}
	branches := []string{project.Config.WorktreeBaseBranch()}
	if project.Kind.WithDefault() != domain.ProjectKindWorkspace {
		return branches
	}
	repos, err := m.store.ListWorkspaceRepos(ctx, project.ID)
	if err != nil {
		m.logger.Warn("LADO could not list a workspace's repositories; its push guard keeps the project's branch only",
			"sessionID", rec.ID, "projectID", rec.ProjectID, "err", err)
		return branches
	}
	for _, repo := range repos {
		branches = append(branches, repo.DefaultBranch)
	}
	return branches
}
