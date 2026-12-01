package lifecycle

// LADO fork (#48): a session whose PR merged while its agent was still
// working (#2879) ends once the agent stops. The SCM observer acknowledges a
// merge it delivered and does not deliver it again, so the deferred end is
// remembered here, for the launch it was deferred in, and checked when the
// agent's activity comes to rest. The memory does not survive a daemon
// restart: at startup merge_end_restart.go finds the same sessions again from
// stored facts (LADO fork, #60).

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// deferredMergeEndLimit bounds one try to end a session after its agent
// stopped; it runs apart from the signal that triggered it.
const deferredMergeEndLimit = 2 * time.Minute

// agentLaunchGeneration names the agent launch a session runs: the
// controller generation of a Chat, the runtime launch of a terminal.
func agentLaunchGeneration(rec domain.SessionRecord) string {
	if domain.NormalizeSessionMode(rec.Mode) == domain.SessionModeChat {
		return strings.TrimSpace(rec.Metadata.ControllerGeneration)
	}
	return strings.TrimSpace(rec.Metadata.RuntimeLaunchID)
}

// restingActivity reports the states an agent is in once its work stopped:
// idle at the prompt, waiting for the person, or exited. A permission prompt
// (blocked) is part of the turn.
func restingActivity(state domain.ActivityState) bool {
	switch state {
	case domain.ActivityIdle, domain.ActivityWaitingInput, domain.ActivityExited:
		return true
	default:
		return false
	}
}

// deferMergeEnd remembers that rec's session ends once its agent stops
// working in its current launch. The agent may have stopped since rec was
// read: then the end is tried now.
func (m *Manager) deferMergeEnd(ctx context.Context, rec domain.SessionRecord) {
	m.mu.Lock()
	if m.deferredMergeEnds == nil {
		m.deferredMergeEnds = map[domain.SessionID]string{}
	}
	m.deferredMergeEnds[rec.ID] = agentLaunchGeneration(rec)
	m.mu.Unlock()

	// An activity signal reads and writes the session under m.mu, so one that
	// came to rest before the end was remembered is seen here.
	cur, ok, err := m.store.GetSession(ctx, rec.ID)
	if err != nil || !ok || !restingActivity(cur.Activity.State) {
		return
	}
	m.mu.Lock()
	due := m.takeDeferredMergeEndLocked(cur)
	m.mu.Unlock()
	if due {
		m.endSessionDeferredAtMerge(ctx, rec.ID)
	}
}

// takeDeferredMergeEndLocked forgets the deferred end of next's session and
// reports whether it is due: it was deferred in the launch next runs. A
// relaunch since (a restore, a resume) is someone keeping the session.
// Caller holds m.mu.
func (m *Manager) takeDeferredMergeEndLocked(next domain.SessionRecord) bool {
	generation, ok := m.deferredMergeEnds[next.ID]
	if !ok {
		return false
	}
	delete(m.deferredMergeEnds, next.ID)
	return generation == agentLaunchGeneration(next)
}

// endSessionDeferredAtMerge tries the end the merge deferred, apart from the
// caller: the caller may be a hook request or a Chat controller that the
// teardown stops. The try checks the session again as the merge did: still
// set to end on merge, not working, and no PR left open.
func (m *Manager) endSessionDeferredAtMerge(ctx context.Context, id domain.SessionID) {
	ctx = context.WithoutCancel(ctx)
	go func() {
		ctx, cancel := context.WithTimeout(ctx, deferredMergeEndLimit)
		defer cancel()
		if err := m.endSessionAfterMerge(ctx, id); err != nil {
			slog.Default().Warn("lifecycle: end a merged session once its agent stopped", "session", id, "err", err)
			return
		}
		slog.Default().Debug("lifecycle: checked a merged session once its agent stopped", "session", id)
	}()
}
