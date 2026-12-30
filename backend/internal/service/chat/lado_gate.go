package chat

// LADO fork: the worker gate's hook points for messages that reach a session's
// conversation without passing through the session manager
// (docs/LJY-PRD/TDD.md §6.3), and for the approval of a LADO execution's turns
// (§6.4). Review conversations stay AO's, and side questions only come from
// people.

import (
	"context"
	"maps"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// SetWorkGate installs LADO's worker gate. The daemon calls it before serving
// requests; a nil gate keeps upstream behavior.
func (s *Service) SetWorkGate(gate ports.WorkGate) {
	s.workGate = gate
}

// ladoReadOnly reports whether LADO keeps a session read-only: a plan worker
// (docs/LJY-PRD/TDD.md §5.1), whose Chat provider then runs in its read-only
// sandbox as a reviewer's does. The gate answers through an optional method,
// so the worker gate's port stays as it is.
func (s *Service) ladoReadOnly(ctx context.Context, id domain.SessionID) bool {
	gate, ok := s.workGate.(interface {
		ReadOnlySession(context.Context, domain.SessionID) bool
	})
	return ok && id != "" && gate.ReadOnlySession(ctx, id)
}

// refuseLadoAutoResume refuses AO's usage-limit auto-resume for a LADO
// execution, which LADO's watch resumes once the limit lifts (v0.15.10 sync): two
// resumers could resume the same stop twice. The refusal wraps
// ErrUsageLimitAutoResumeInvalid, so the API answers 4xx and the resume loop
// turns the consent off. A failed read of the gate is returned unwrapped: the
// loop keeps the consent and tries again, and the API answers 5xx. The gate
// answers through an optional method, as for ladoReadOnly.
func (s *Service) refuseLadoAutoResume(ctx context.Context, id domain.SessionID) error {
	gate, ok := s.workGate.(interface {
		ResumesUsageLimit(context.Context, domain.SessionID) (bool, error)
	})
	if !ok || id == "" {
		return nil
	}
	lado, err := gate.ResumesUsageLimit(ctx, id)
	if err != nil {
		return err
	}
	if lado {
		return errors.Errorf("%w: LADO resumes this session after the limit lifts", ErrUsageLimitAutoResumeInvalid)
	}
	return nil
}

func (s *Service) authorizeLadoMessage(ctx context.Context, id domain.SessionID, msg ports.ChatUserMessage) error {
	if s.workGate == nil {
		return nil
	}
	return s.workGate.AuthorizeSend(ctx, id, ladoMessageOrigin(msg))
}

// authorizeLadoExecutionChange asks the gate before a provider switch: a LADO
// execution keeps the agent and the settings it was approved with. #63 moved it
// here from the session manager's SwitchAgent, which upstream replaced with
// this switch. Switch-and-continue asks it too (#114): it sets a running
// turn's agent, model and approval without SetTurnSettings' checks.
func (s *Service) authorizeLadoExecutionChange(ctx context.Context, id domain.SessionID) error {
	if s.workGate == nil {
		return nil
	}
	return s.workGate.AuthorizeExecutionChange(ctx, id)
}

// ladoMessageOrigin reads who sent a message. A named sender session wins, as
// in the session manager: the conversation routes mark every request human and
// carry the CLI's sender separately, as a session of this computer or of
// another one (--host, #114).
func ladoMessageOrigin(msg ports.ChatUserMessage) ports.SendOrigin {
	if msg.SenderSessionID != "" || msg.SenderHost.SessionID != "" {
		return ports.SendOriginSession
	}
	switch msg.Origin {
	case domain.MessageOriginHuman:
		return ports.SendOriginHuman
	case domain.MessageOriginDaemon:
		return ports.SendOriginDaemon
	default:
		return ports.SendOriginAutomation
	}
}

// clampLadoTurnSettings lets the gate cap the approval of a session's next
// turns before the controller records them.
func (s *Service) clampLadoTurnSettings(ctx context.Context, id domain.SessionID, settings domain.ConversationSettings) (domain.ConversationSettings, error) {
	if s.workGate == nil {
		return settings, nil
	}
	turn, err := s.workGate.ClampTurnSettings(ctx, id, ports.ChatTurnSettings{
		Model: settings.Model, Effort: settings.ReasoningEffort, Approval: settings.ApprovalMode,
	})
	if err != nil {
		return domain.ConversationSettings{}, err
	}
	settings.Model, settings.ReasoningEffort, settings.ApprovalMode = turn.Model, turn.Effort, turn.Approval
	return settings, nil
}

// authorizeLadoModelChange asks the gate before a session moves to another
// model (#111). An empty model, the provider's default, is another model.
func (s *Service) authorizeLadoModelChange(ctx context.Context, id domain.SessionID, current, requested string) error {
	if s.workGate == nil || current == requested {
		return nil
	}
	return ladoModelRefusal(s.workGate.AuthorizeExecutionChange(ctx, id))
}

// authorizeLadoConfigModel asks the gate about a config option that picks a
// model, before the provider applies it. It compares with the option's own
// current value, since the controller's model can still be empty.
func (s *Service) authorizeLadoConfigModel(ctx context.Context, id domain.SessionID, configurer ports.ChatConfigOptionController, configID string, value ports.ChatConfigOptionValue) error {
	if s.workGate == nil {
		return nil
	}
	options, err := configurer.ListConfigOptions(ctx)
	if err != nil {
		if configID != "model" {
			return nil
		}
		return ladoModelRefusal(s.workGate.AuthorizeExecutionChange(ctx, id))
	}
	for _, option := range options {
		if option.ID == configID && (option.ID == "model" || option.Category == "model") {
			return s.authorizeLadoModelChange(ctx, id, option.Current.Select, value.Select)
		}
	}
	return nil
}

// authorizeLadoGoal asks the gate before a goal starts or resumes (#114): with
// one the agent keeps working on its own, past the turns LADO approved and
// watches. Pausing, clearing and reading a goal start no work and stay open.
func (s *Service) authorizeLadoGoal(ctx context.Context, id domain.SessionID) error {
	return ladoNamedRefusal(s.authorizeLadoExecutionChange(ctx, id), "goal",
		"This session runs an approved LADO task: it takes no goal of its own.")
}

// ladoModelRefusal names the model in the gate's LADO_EXECUTION_FIXED, whose
// own words are about the agent and interface. Other errors pass as they are.
func ladoModelRefusal(err error) error {
	return ladoNamedRefusal(err, "model", "This session runs an approved LADO task: its model stays as LADO started it.")
}

// ladoNamedRefusal says which change the gate's LADO_EXECUTION_FIXED refused.
func ladoNamedRefusal(err error, change, message string) error {
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code != "LADO_EXECUTION_FIXED" {
		return err
	}
	details := maps.Clone(refusal.Details)
	if details == nil {
		details = map[string]any{}
	}
	details["change"] = change
	named := apierr.Conflict(refusal.Code, message, details)
	named.Cause = err
	return named
}

// authorizeLadoConfigOption asks the gate about a config option that selects
// an approval mode, before the provider applies it.
func (s *Service) authorizeLadoConfigOption(ctx context.Context, id domain.SessionID, harness domain.AgentHarness, configID string, value ports.ChatConfigOptionValue) error {
	if s.workGate == nil {
		return nil
	}
	mode := ladoConfigMode(harness, configID, value)
	if mode == "" {
		return nil
	}
	return s.workGate.AuthorizeConfigMode(ctx, id, mode)
}

// ladoConfigMode is the approval mode a config option value selects, or ""
// when the option is no approval control. It reads the same mapping
// settingsFromConfigOptions applies to the provider's answer.
func ladoConfigMode(harness domain.AgentHarness, configID string, value ports.ChatConfigOptionValue) domain.PermissionMode {
	probe := []ports.ChatConfigOption{{ID: configID, Current: value, Choices: []ports.ChatConfigOptionChoice{{Value: value.Select}}}}
	for _, option := range permissionConfigOptions(harness, probe) {
		for _, choice := range option.Choices {
			if choice.PermissionMode != "" {
				return choice.PermissionMode
			}
		}
	}
	return ""
}
