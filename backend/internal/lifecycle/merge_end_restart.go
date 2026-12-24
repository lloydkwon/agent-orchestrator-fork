package lifecycle

// LADO fork (#60): the deferred end of merge_end_deferred.go lives in memory,
// and the SCM observer delivers a merge once. A daemon restart in between left
// the session live for good. At startup the daemon looks once more: a session
// set to end on merge whose PR set is complete, and whose current agent launch
// already ran when its last PR closed, is owed that end (MergeEndOwed). The
// look hands each one to deferMergeEnd, which ends it now if its agent rests
// and otherwise once it does, in the same launch only.
//
// What tells an automatic restart from a person keeping the session is the
// launch's first signal. Adopting a live terminal and reconnecting a live Chat
// keep FirstSignalAt; a person's Restore or Resume, an agent switch and a new
// Chat controller clear it, and the new launch's first signal lands after the
// merge. The startup restore after a reboot clears it too, so the daemon
// refuses that restore to a session owed its end (daemon's
// lado_startup_restore_wiring.go): the session stays exited and the look ends
// it. A launch begun after the merge is therefore someone's choice to keep the
// session.

import (
	"context"
	"log/slog"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// AllSessionsLister lists every session the store keeps. It stays optional on
// the broad lifecycle store so focused reducer fakes do not need it; the
// production SQLite store implements it, and the daemon asserts so.
type AllSessionsLister interface {
	ListAllSessions(ctx context.Context) ([]domain.SessionRecord, error)
}

// EndMergedSessionsAfterRestart finds the sessions owed their end on merge
// after a daemon restart and ends each once its agent rests. The daemon calls
// it once at startup, after the startup reconcile adopted runtimes, reconnected
// Chats and recorded refused restores. A session that cannot be judged is
// logged and left; only a store that cannot list sessions fails the look.
func (m *Manager) EndMergedSessionsAfterRestart(ctx context.Context) error {
	lister, ok := m.store.(AllSessionsLister)
	if !ok {
		return errors.New("lifecycle: the session store cannot list sessions")
	}
	sessions, err := lister.ListAllSessions(ctx)
	if err != nil {
		return errors.Errorf("lifecycle: list sessions to end merged ones: %w", err)
	}
	owedCount := 0
	for _, rec := range sessions {
		if rec.IsTerminated || rec.IsTaskPreparation {
			continue
		}
		owed, err := m.mergeEndOwedRecord(ctx, rec)
		if err != nil {
			slog.Default().Warn("lifecycle: could not tell whether a merged session ends after a restart", "session", rec.ID, "err", err)
			continue
		}
		if !owed {
			continue
		}
		// deferMergeEnd reads the session again and ends it only in the launch
		// rec names, so a relaunch since this list was read keeps it.
		m.deferMergeEnd(ctx, rec)
		owedCount++
	}
	slog.Default().Info("lifecycle: merged sessions owed their end after a restart", "sessions", owedCount)
	return nil
}

// MergeEndOwed reports whether a session is owed its end on merge: LADO started
// it, it is set to end on merge and live, at least one PR merged and none is open, and its
// current launch had its first signal before its last PR closed.
func (m *Manager) MergeEndOwed(ctx context.Context, id domain.SessionID) (bool, error) {
	rec, ok, err := m.store.GetSession(ctx, id)
	if err != nil {
		return false, errors.Errorf("lifecycle: read session %s: %w", id, err)
	}
	if !ok {
		return false, nil
	}
	return m.mergeEndOwedRecord(ctx, rec)
}

// mergeEndOwedRecord is MergeEndOwed for a session already read. A closing
// time it does not know never makes a session owed.
func (m *Manager) mergeEndOwedRecord(ctx context.Context, rec domain.SessionRecord) (bool, error) {
	if !domain.IsLadoWorkerClientRequestID(rec.ClientRequestID) {
		return false, nil // upstream's ArchiveMergedWorkers looks after the others
	}
	if !rec.TerminateOnPRMerge || rec.IsTerminated || rec.FirstSignalAt.IsZero() {
		return false, nil
	}
	prs, err := m.store.ListPRsBySession(ctx, rec.ID)
	if err != nil {
		return false, errors.Errorf("lifecycle: list PRs of session %s: %w", rec.ID, err)
	}
	closedAt, complete := completedPRSetClosedAt(prs)
	if !complete || closedAt.IsZero() {
		return false, nil
	}
	return rec.FirstSignalAt.Before(closedAt), nil
}

// completedPRSetClosedAt reports whether a PR set is complete by the rule of
// sessionComplete (at least one merged, none open) and the latest known time
// one of its PRs merged or closed. A PR whose time is unknown leaves that
// latest time where the others put it, zero when none is known.
func completedPRSetClosedAt(prs []domain.PullRequest) (time.Time, bool) {
	var latest time.Time
	merged := false
	for _, pr := range prs {
		if !pr.Merged && !pr.Closed {
			return time.Time{}, false
		}
		if pr.Merged {
			merged = true
		}
		if at := prClosedAt(pr); at.After(latest) {
			latest = at
		}
	}
	return latest, merged
}

// prClosedAt is when a merged or closed PR reached that state: the time AO
// recorded for the transition, else the provider's merge or close time.
func prClosedAt(pr domain.PullRequest) time.Time {
	if !pr.StateChangedAt.IsZero() {
		return pr.StateChangedAt
	}
	if pr.Merged {
		return pr.MergedAtProvider
	}
	return pr.ClosedAtProvider
}
