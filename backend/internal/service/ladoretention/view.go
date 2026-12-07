package ladoretention

import (
	"context"
	"errors"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// View is the state of the chat retention.
type View struct {
	Settings domain.LadoChatRetention
	DB       domain.LadoDBSize
	Compact  CompactCheck
	// Job is the running job, nil while none runs.
	Job *JobView
	// Estimate is what the running count found so far, else what the last one
	// since the daemon's start found; nil without one.
	Estimate *Estimate
	// LastClean and LastCompact are the last results, nil without one. While a
	// clean runs that already replaced the last one, LastClean is nil.
	LastClean   *domain.LadoRetentionRun
	LastCompact *domain.LadoRetentionRun
}

// JobView is the progress of the running job.
type JobView struct {
	Kind              JobKind
	StartedBy         domain.LadoRetentionRunStarter
	StartedAt         time.Time
	Stopping          bool
	Conversations     int
	ConversationsDone int
	// Written is what a clean changed so far.
	Written domain.LadoRetentionWrite
}

// Estimate is what a clean could free.
type Estimate struct {
	EventRows   int64
	EventBytes  int64
	OutputRows  int64
	OutputBytes int64
	// DetailBytes are the details of the old activities, which a clean keeps.
	DetailBytes int64
	StartedAt   time.Time
	// FinishedAt is zero and Outcome empty while the count runs. A count that
	// did not complete found only a part.
	FinishedAt time.Time
	Outcome    domain.LadoRetentionRunOutcome
	// Stale means the settings changed or a clean ran since.
	Stale bool
}

func (e *Estimate) add(p pass, batch domain.LadoRetentionBatch) {
	if p == passEvents {
		e.EventRows += int64(batch.Rows)
		e.EventBytes += batch.Bytes
	} else {
		e.OutputRows += int64(batch.Rows)
		e.OutputBytes += batch.Bytes
	}
	e.DetailBytes += batch.DetailBytes
}

// markEstimateStale marks the last and the running count's estimate.
func (s *Service) markEstimateStale() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.estimate != nil {
		s.estimate.Stale = true
	}
	if s.job != nil && s.job.estimate != nil {
		s.job.estimate.Stale = true
	}
}

// CompactCheck says whether the database file can be made smaller now.
type CompactCheck struct {
	// Reason is empty when it can, and else domain.LadoCompactReasonTooLarge,
	// domain.LadoCompactReasonDiskLow or CompactReasonDiskUnknown.
	Reason        string
	FreeDiskBytes uint64
	NeedDiskBytes uint64
}

// CompactReasonDiskUnknown means the free disk space could not be read.
const CompactReasonDiskUnknown = "disk_unknown"

// View returns the state.
func (s *Service) View(ctx context.Context) (View, error) {
	settings, err := s.Settings(ctx)
	if err != nil {
		return View{}, err
	}
	size, err := s.deps.Store.LadoDBSize(ctx)
	if err != nil {
		return View{}, s.loadFailed(ctx, err)
	}
	runs, err := s.deps.Store.LadoRetentionRuns(ctx)
	if err != nil {
		return View{}, s.loadFailed(ctx, err)
	}
	view := View{Settings: settings, DB: size, Compact: s.compactCheck(size)}
	if run, ok := runs[domain.LadoRetentionRunClean]; ok {
		view.LastClean = &run
	}
	if run, ok := runs[domain.LadoRetentionRunCompact]; ok {
		view.LastCompact = &run
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	estimate := s.estimate
	if j := s.job; j != nil {
		view.Job = &JobView{
			Kind: j.kind, StartedBy: j.startedBy, StartedAt: j.startedAt, Stopping: j.stopping,
			Conversations: j.conversations, ConversationsDone: j.conversationsDone, Written: j.written,
		}
		if j.estimate != nil {
			estimate = j.estimate
		}
		if view.LastClean != nil && view.LastClean.StartedAt.Equal(j.startedAt) {
			view.LastClean = nil
		}
	}
	if estimate != nil {
		found := *estimate
		view.Estimate = &found
	}
	return view, nil
}

// compactCheck reports domain.CheckLadoCompact's answer.
func (s *Service) compactCheck(size domain.LadoDBSize) CompactCheck {
	check := CompactCheck{NeedDiskBytes: uint64(max(size.LiveBytes(), 0))*domain.LadoCompactFreeDiskFactor + domain.LadoCompactFreeDiskExtra}
	free, err := s.checkCompact(size)
	check.FreeDiskBytes = free
	if err != nil {
		if check.Reason = domain.LadoCompactReason(err); check.Reason == "" {
			check.Reason = CompactReasonDiskUnknown
		}
	}
	return check
}

var errNoFreeDisk = errors.New("the free disk space is not read")

// checkCompact refuses a compaction (domain.CheckLadoCompact), also when the
// free disk space is not known, and returns that space.
func (s *Service) checkCompact(size domain.LadoDBSize) (uint64, error) {
	if s.deps.FreeDisk == nil {
		return 0, errNoFreeDisk
	}
	free, err := s.deps.FreeDisk(s.deps.DataDir)
	if err != nil {
		return 0, err
	}
	return free, domain.CheckLadoCompact(size, free)
}
