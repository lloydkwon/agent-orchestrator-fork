package sessionmanager

// LADO fork (issue #249): the session side of ending what a finished LADO
// execution worker left running. The daemon's reaper (service/ladoreap)
// finds a worker's processes by their owner mark (domain.LadoOwnerEnv) and
// signals them only inside WithEndedLadoRunSession, which holds the session's
// operation guard for that short moment. Restore, restart, Kill and workspace
// cleanup take the same guard, so a signal never lands while one of them
// brings the session back or still tears it down.

import (
	"context"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// agentOperationLadoReap is the guard the reaper holds while it rechecks and
// signals one ended worker's processes.
const agentOperationLadoReap agentOperationKind = "lado_reap"

// LadoReapGuard is what WithEndedLadoRunSession found.
type LadoReapGuard int

const (
	// LadoReapBusy means another operation holds the session's guard (Kill still
	// cleaning up, a restore, a restart) or the row could not be read. Try
	// again later.
	LadoReapBusy LadoReapGuard = iota
	// LadoReapNotTarget means the row is gone, the session is not terminated, or
	// it is no LADO execution worker. Its processes are left alone.
	LadoReapNotTarget
	// LadoReapRan means the session is an ended LADO execution worker and fn ran
	// under its guard.
	LadoReapRan
)

func (g LadoReapGuard) String() string {
	switch g {
	case LadoReapBusy:
		return "busy"
	case LadoReapNotTarget:
		return "not_target"
	case LadoReapRan:
		return "ran"
	}
	return "unknown"
}

// WithEndedLadoRunSession takes id's operation guard without waiting, reads
// its row and runs fn only when the row exists, is terminated and names a
// LADO execution worker (domain.IsLadoRunClientRequestID). It returns
// LadoReapBusy at once when another operation or an admitted input holds the
// session, so the reaper never makes a restore or a Kill wait. fn's error is
// returned with LadoReapRan. fn must be short: the guard blocks a restore of
// the session for as long as it runs.
func (m *Manager) WithEndedLadoRunSession(ctx context.Context, id domain.SessionID, fn func(context.Context) error) (LadoReapGuard, error) {
	id = domain.SessionID(strings.TrimSpace(string(id)))
	if id == "" {
		return LadoReapNotTarget, nil
	}
	if err := ctx.Err(); err != nil {
		return LadoReapBusy, err
	}
	if !m.tryBeginLadoReap(id) {
		return LadoReapBusy, nil
	}
	defer m.endAgentOperation(id, agentOperationLadoReap)
	rec, ok, err := m.store.GetSession(ctx, id)
	if err != nil {
		return LadoReapBusy, errors.Errorf("LADO reap %s: %w", id, err)
	}
	if !ok || !rec.IsTerminated || !domain.IsLadoRunClientRequestID(rec.ClientRequestID) {
		return LadoReapNotTarget, nil
	}
	return LadoReapRan, fn(ctx)
}

// tryBeginLadoReap claims id's guard when nothing holds it and no input is
// admitted. Unlike beginAgentOperation it never waits: not for a background
// hibernate and not for input to drain.
func (m *Manager) tryBeginLadoReap(id domain.SessionID) bool {
	m.agentOpMu.Lock()
	defer m.agentOpMu.Unlock()
	if m.agentOperationActiveLocked(id) || m.inputLeases[id] != 0 {
		return false
	}
	if m.agentOperations == nil {
		m.agentOperations = make(map[domain.SessionID]agentOperationKind)
	}
	m.agentOperations[id] = agentOperationLadoReap
	return true
}
