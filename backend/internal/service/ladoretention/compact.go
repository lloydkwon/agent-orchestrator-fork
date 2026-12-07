package ladoretention

import (
	"context"
	"errors"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

// RequestCompact asks for the database file to be made smaller at the next
// start of the daemon, after the developer confirmed it, and returns the state.
func (s *Service) RequestCompact(ctx context.Context, confirm bool) (View, error) {
	if !confirm {
		return View{}, confirmRequired("Making the database file smaller holds up the next start; confirm it.")
	}
	size, err := s.deps.Store.LadoDBSize(ctx)
	if err != nil {
		return View{}, s.loadFailed(ctx, err)
	}
	free, err := s.checkCompact(size)
	if err != nil {
		return View{}, s.compactRefused(size, free, err)
	}
	audit, err := s.audit(actorAPI, AuditCompactRequested, map[string]any{
		"liveBytes": size.LiveBytes(), "totalBytes": size.TotalBytes(), "freeDiskBytes": free,
	})
	if err != nil {
		return View{}, s.saveFailed(ctx, err)
	}
	if err := s.deps.Store.RequestLadoCompact(ctx, audit); err != nil {
		return View{}, s.saveFailed(ctx, err)
	}
	return s.View(ctx)
}

func (s *Service) compactRefused(size domain.LadoDBSize, free uint64, err error) error {
	details := map[string]any{"liveBytes": size.LiveBytes(), "freeDiskBytes": free}
	switch {
	case errors.Is(err, domain.ErrLadoCompactTooLarge):
		details["maxLiveBytes"] = int64(domain.LadoCompactMaxLiveBytes)
		return apierr.Conflict(CodeCompactTooLarge, "The database holds too much data to make its file smaller; clean first.", details)
	case errors.Is(err, domain.ErrLadoCompactDiskLow):
		return apierr.Conflict(CodeCompactDiskLow, "The disk has too little free space to make the database file smaller.", details)
	default:
		s.deps.Log.Warn("LADO could not read the free disk space", "err", err)
		return apierr.Internal(CodeLoadFailed, "Failed to read the free disk space")
	}
}

// CancelCompact takes the request of RequestCompact back and returns the
// state; it does nothing without one.
func (s *Service) CancelCompact(ctx context.Context) (View, error) {
	audit, err := s.audit(actorAPI, AuditCompactCancelled, map[string]any{})
	if err != nil {
		return View{}, s.saveFailed(ctx, err)
	}
	if _, err := s.deps.Store.TakeLadoCompactRequest(ctx, audit); err != nil {
		return View{}, s.saveFailed(ctx, err)
	}
	return s.View(ctx)
}

// CompactAtStartup makes the database file smaller when the developer asked
// for it, and removes what one that died left behind. The daemon calls it
// right after it opened the database, before anything else uses it. It stops
// when ctx ends and at domain.LadoCompactTimeout, and never keeps the daemon
// from starting: what went wrong is logged and kept as the last result.
func (s *Service) CompactAtStartup(ctx context.Context) {
	if err := s.deps.Store.RemoveLadoCompactFiles(s.deps.DataDir); err != nil {
		s.deps.Log.Warn("LADO could not remove the files of an earlier database compaction", "err", err)
	}
	settings, err := s.deps.Store.LadoChatRetention(ctx)
	if err != nil {
		s.deps.Log.Warn("LADO could not read whether to make the database file smaller", "err", err)
		return
	}
	if settings.CompactRequestedAt == nil {
		return
	}
	// The request goes first, so a daemon that dies below does not try again
	// at every start.
	audit, err := s.audit(actorDaemon, AuditCompactTaken, map[string]any{"requestedAt": settings.CompactRequestedAt})
	if err == nil {
		var taken bool
		if taken, err = s.deps.Store.TakeLadoCompactRequest(ctx, audit); err == nil && !taken {
			return
		}
	}
	if err != nil {
		s.deps.Log.Warn("LADO could not take the request to make the database file smaller", "err", err)
		return
	}
	run := domain.LadoRetentionRun{
		Kind: domain.LadoRetentionRunCompact, StartedBy: domain.LadoRetentionStartedStartup, StartedAt: s.now(),
	}
	s.compact(ctx, &run)
	run.FinishedAt = s.now()
	if err := s.saveRun(ctx, run, actorDaemon, AuditCompactFinished); err != nil {
		s.deps.Log.Warn("LADO could not store a database compaction's result", "err", err)
	}
	s.deps.Log.Info("LADO finished making the database file smaller", "outcome", run.Outcome, "reason", run.Reason,
		"before", run.DBBytesBefore, "after", run.DBBytesAfter, "took", run.FinishedAt.Sub(run.StartedAt))
}

// compact does the compaction and fills the run's result.
func (s *Service) compact(ctx context.Context, run *domain.LadoRetentionRun) {
	fail := func(err error) {
		run.Outcome, run.Reason = domain.LadoRetentionFailed, reasonOf(err)
		if ctx.Err() != nil {
			run.Outcome, run.Reason = domain.LadoRetentionStopped, ""
		}
	}
	size, err := s.deps.Store.LadoDBSize(ctx)
	if err != nil {
		fail(err)
		return
	}
	run.DBBytesBefore, run.DBBytesAfter = size.TotalBytes(), size.TotalBytes()
	if _, err := s.checkCompact(size); err != nil {
		if run.Reason = domain.LadoCompactReason(err); run.Reason == "" {
			fail(err)
			return
		}
		run.Outcome = domain.LadoRetentionRefused
		return
	}
	interrupted := *run
	interrupted.Outcome, interrupted.FinishedAt = domain.LadoRetentionInterrupted, run.StartedAt
	if err := s.saveRun(ctx, interrupted, actorDaemon, ""); err != nil {
		fail(err)
		return
	}
	s.deps.Log.Info("LADO makes the database file smaller before the daemon starts", "bytes", size.TotalBytes(), "live", size.LiveBytes())
	limited, cancel := context.WithTimeout(ctx, s.compactTimeout)
	defer cancel()
	result, err := s.deps.Store.CompactLadoDB(limited, s.deps.DataDir)
	if result.Vacuumed {
		run.DBBytesAfter = result.After.TotalBytes()
	}
	switch {
	case err == nil:
		run.Outcome = domain.LadoRetentionCompleted
	case result.Vacuumed:
		// The file is smaller; something after it went wrong.
		run.Outcome, run.Reason = domain.LadoRetentionFailed, reasonOf(err)
	case ctx.Err() == nil && limited.Err() != nil:
		run.Outcome = domain.LadoRetentionTimedOut
	default:
		fail(err)
	}
}
