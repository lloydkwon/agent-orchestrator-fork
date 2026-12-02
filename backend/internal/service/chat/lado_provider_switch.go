package chat

// LADO fork (#63): a Chat provider switch's target gets the parts of its
// launch LADO builds for its agent. Upstream's switch starts the target with
// the source's registered launch, its system prompt and tool servers
// included. LADO's standing section depends on the agent (the Codex
// instructions, the skill references), and a Codex Chat session gets the MCP
// servers LADO manages next to AO's own. The fork's SwitchAgent built both
// for the target; upstream replaced it with this switch, so the session
// manager builds them again here (docs/LJY-PRD/TDD.md §6.3).

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// LadoSwitchTarget gives a switch target's launch LADO's parts for harness.
// The rest of cfg stays as upstream's switch copied it.
type LadoSwitchTarget func(ctx context.Context, id domain.SessionID, harness domain.AgentHarness, cfg StartConfig) (StartConfig, error)

// LadoSwitchTargetBuilder is the session manager, which builds LADO's parts
// of a launch.
type LadoSwitchTargetBuilder interface {
	LadoChatSwitchTarget(ctx context.Context, id domain.SessionID, harness domain.AgentHarness, cfg StartConfig) (StartConfig, error)
}

// SetLadoSwitchTarget installs the builder. The daemon calls it before serving
// requests; nil keeps upstream behavior.
func (s *Service) SetLadoSwitchTarget(target LadoSwitchTarget) {
	s.ladoSwitchTarget = target
}

// ladoSwitchTargetLaunch is cfg with LADO's parts built for cfg's agent. An
// error refuses the switch rather than start the target without them.
func (s *Service) ladoSwitchTargetLaunch(ctx context.Context, id domain.SessionID, cfg StartConfig) (StartConfig, error) {
	if s.ladoSwitchTarget == nil {
		return cfg, nil
	}
	return s.ladoSwitchTarget(ctx, id, cfg.Harness, cfg)
}
