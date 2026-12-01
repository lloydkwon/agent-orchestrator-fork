package lifecycle

// LADO fork (#48): MarkSpawned clears FirstSignalAt so each launch proves its
// hooks again, and a metadata-only hook is no activity receipt: a fresh
// launch's SessionStart comes before the prompt it is about to run. A
// terminal resumed in its own conversation is different. The resume bound the
// stored conversation to the new launch, nothing is submitted, and the agent
// waits at its prompt, idle as MarkSpawned left it, until the person's next
// turn. Without this its display read «no signal» for that whole wait.

import (
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// resumeConfirmedFirstSignal reports the SessionStart hook of a terminal
// launch confirming the very conversation the launch was bound to resume,
// while no hook has signalled this launch yet. It is the launch's first
// signal: the hooks work and the agent is idle at its prompt.
func resumeConfirmedFirstSignal(rec domain.SessionRecord, mode domain.SessionMode, s ports.ActivitySignal) bool {
	return !s.Valid && s.Event == "session-start" && s.SubagentID == "" &&
		mode == domain.SessionModeTUI &&
		rec.FirstSignalAt.IsZero() && rec.Activity.State == domain.ActivityIdle &&
		s.LaunchID != "" && s.LaunchID == rec.Metadata.RuntimeLaunchID &&
		rec.Metadata.AgentSessionIDLaunchID == s.LaunchID &&
		s.AgentSessionID != "" && s.AgentSessionID == rec.Metadata.AgentSessionID
}
