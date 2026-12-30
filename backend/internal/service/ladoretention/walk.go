package ladoretention

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// JobKind is what a running job does.
type JobKind string

// The kinds of job.
const (
	JobClean JobKind = "clean"
	JobCount JobKind = "count"
)

// vacuumPages is how many free pages go back to the file system at a time.
const vacuumPages = 2000

// busyFor is how long one answer to whether a turn runs is used.
const busyFor = time.Second

// errLimited ends a walk at its size or time limit.
var errLimited = errors.New("reached the limit of one run")

// pace is how fast a job goes: the share of its own time it rests after a
// batch, at least minRest, and how much an automatic clean does at once.
type pace struct {
	restFactor int
	minRest    time.Duration
	maxBytes   int64
	maxTime    time.Duration
}

var (
	idlePace = pace{restFactor: 1, minRest: 100 * time.Millisecond, maxBytes: 1 << 30, maxTime: time.Minute}
	busyPace = pace{restFactor: 9, minRest: 500 * time.Millisecond, maxBytes: 128 << 20, maxTime: 30 * time.Second}
)

// job is the running job. Its progress is guarded by Service.mu.
type job struct {
	kind      JobKind
	startedBy domain.LadoRetentionRunStarter
	startedAt time.Time
	cancel    context.CancelFunc
	done      chan struct{}

	stopping          bool
	conversations     int
	conversationsDone int
	// written is what a clean changed, and estimate what a count found.
	written  domain.LadoRetentionWrite
	estimate *Estimate

	// began is set once a clean stored the result a crash would leave; only
	// the job itself uses it and vacuumed.
	began    bool
	vacuumed bool
	run      domain.LadoRetentionRun
}

// cursor is how far the cleans got in one conversation: the last event id and
// activity sequence. A boundary only moves forward, so what is before it is
// not read again until the daemon restarts; see firstAfter.
type cursor struct {
	events, outputs int64
}

// walkState is what the jobs keep between them, in memory only.
type walkState struct {
	cursors map[string]cursor
	// resume is the conversation the last automatic clean stopped in, where
	// the next one starts, so that the same ones do not always come last.
	resume string

	busy   bool
	busyAt time.Time
	// owed is the rest the job still has to take.
	owed time.Duration
}

// pass is one of the two things a job walks in a conversation.
type pass int

const (
	passEvents pass = iota
	passOutputs
)

// walk goes through every conversation and returns nil at the end, errLimited
// at the job's limit, or why it stopped.
func (s *Service) walk(ctx context.Context, j *job) error {
	s.owed, s.busyAt = 0, time.Time{}
	ids, err := s.deps.Store.LadoRetentionConversations(ctx)
	if err != nil {
		return err
	}
	for id := range s.cursors {
		if _, ok := slices.BinarySearch(ids, id); !ok {
			delete(s.cursors, id)
		}
	}
	if j.startedBy == domain.LadoRetentionStartedAuto {
		at, _ := slices.BinarySearch(ids, s.resume)
		ids = slices.Concat(ids[at:], ids[:at])
	}
	s.progress(func() { j.conversations = len(ids) })
	for _, id := range ids {
		if j.startedBy == domain.LadoRetentionStartedAuto {
			s.resume = id
		}
		for _, p := range []pass{passEvents, passOutputs} {
			if err := s.walkPass(ctx, j, id, p); err != nil {
				return err
			}
		}
		s.progress(func() { j.conversationsDone++ })
	}
	if j.startedBy == domain.LadoRetentionStartedAuto {
		s.resume = ""
	}
	return nil
}

// walkPass does one pass of a conversation to its boundary.
func (s *Service) walkPass(ctx context.Context, j *job, id string, p pass) error {
	after := s.firstAfter(j, id, p)
	for {
		pc, err := s.checkLimits(ctx, j)
		if err != nil {
			return err
		}
		started := s.now()
		batch, err := s.readBatch(ctx, j, id, p, after)
		if err != nil {
			return err
		}
		if !batch.Done && batch.Through <= after {
			return fmt.Errorf("the clean of conversation %s does not go on from %d", id, after)
		}
		if err := s.takeBatch(ctx, j, p, batch); err != nil {
			return err
		}
		after = batch.Through
		s.rest(ctx, pc, s.now().Sub(started), batch.Rows > 0)
		if batch.Done {
			return nil
		}
	}
}

// firstAfter is where a pass starts. Whether an event goes depends on nothing
// that changes, so no job reads the ones before the cursor again. An activity
// can be passed over because it was open or just updated, so the developer's
// jobs look at all of them again, and a count adds up the details they keep.
func (s *Service) firstAfter(j *job, id string, p pass) int64 {
	at := s.cursors[id]
	switch {
	case p == passEvents:
		return at.events
	case j.startedBy == domain.LadoRetentionStartedAuto:
		return at.outputs
	default:
		return 0
	}
}

// readBatch reads the next batch. The settings and the protected turns are
// read again for each one: both can change while the job rests.
func (s *Service) readBatch(ctx context.Context, j *job, id string, p pass, after int64) (domain.LadoRetentionBatch, error) {
	settings, err := s.deps.Store.LadoChatRetention(ctx)
	if err != nil {
		return domain.LadoRetentionBatch{}, err
	}
	if j.startedBy == domain.LadoRetentionStartedAuto && !settings.Enabled {
		j.cancel()
		return domain.LadoRetentionBatch{}, context.Canceled
	}
	protection, err := s.deps.Store.LadoRetentionProtection(ctx, id)
	if err != nil {
		return domain.LadoRetentionBatch{}, err
	}
	if p == passEvents {
		return s.deps.Store.LadoRetentionEventBatch(ctx, id, after, protection.Boundary(s.now(), settings.EventDays))
	}
	return s.deps.Store.LadoRetentionOutputBatch(ctx, id, after, protection.Boundary(s.now(), settings.OutputDays))
}

// takeBatch counts a batch, or writes it and gives its pages back.
func (s *Service) takeBatch(ctx context.Context, j *job, p pass, batch domain.LadoRetentionBatch) error {
	if j.kind == JobCount {
		s.progress(func() { j.estimate.add(p, batch) })
		return nil
	}
	if batch.Rows > 0 {
		if err := s.begin(ctx, j); err != nil {
			return err
		}
		written, err := s.deps.Store.WriteLadoRetentionBatch(ctx, batch)
		if err != nil {
			return err
		}
		s.progress(func() {
			j.written.EventsDeleted += written.EventsDeleted
			j.written.EventsCleared += written.EventsCleared
			j.written.OutputsCleared += written.OutputsCleared
			j.written.FreedBytes += written.FreedBytes
		})
	}
	at := s.cursors[batch.ConversationID]
	if p == passEvents {
		at.events = max(at.events, batch.Through)
	} else {
		at.outputs = max(at.outputs, batch.Through)
	}
	s.cursors[batch.ConversationID] = at
	if batch.Rows == 0 {
		return nil
	}
	_, err := s.vacuum(ctx, j)
	return err
}

// vacuum gives a few free pages back to the file system and reports whether it
// could. It does nothing on a file that was never made smaller.
func (s *Service) vacuum(ctx context.Context, j *job) (bool, error) {
	pages, err := s.deps.Store.IncrementalVacuumLadoDB(ctx, vacuumPages)
	if err != nil {
		return false, err
	}
	j.vacuumed = j.vacuumed || pages > 0
	return pages > 0, nil
}

// vacuumRest gives every free page back, as limited and rested as the walk.
func (s *Service) vacuumRest(ctx context.Context, j *job) error {
	for {
		pc, err := s.checkLimits(ctx, j)
		if err != nil {
			return err
		}
		started := s.now()
		more, err := s.vacuum(ctx, j)
		if err != nil {
			return err
		}
		if !more {
			return nil
		}
		s.rest(ctx, pc, s.now().Sub(started), true)
	}
}

// checkLimits ends a job that was stopped or reached its limit, and returns
// how fast it goes now.
func (s *Service) checkLimits(ctx context.Context, j *job) (pace, error) {
	if err := ctx.Err(); err != nil {
		return pace{}, err
	}
	now := s.now()
	if s.busyAt.IsZero() || now.Sub(s.busyAt) >= busyFor {
		busy, err := s.deps.Store.LadoRetentionBusy(ctx)
		if err != nil {
			return pace{}, err
		}
		s.busy, s.busyAt = busy, now
	}
	pc := idlePace
	if s.busy {
		pc = busyPace
	}
	elapsed := now.Sub(j.startedAt)
	switch {
	case j.kind == JobCount:
		if elapsed >= s.countLimit {
			return pace{}, errLimited
		}
	case j.startedBy == domain.LadoRetentionStartedAuto:
		if elapsed >= pc.maxTime || s.writtenBytes(j) >= pc.maxBytes {
			return pace{}, errLimited
		}
	}
	return pc, nil
}

func (s *Service) writtenBytes(j *job) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return j.written.FreedBytes
}

// rest lets others use the database in proportion to what the job did. A batch
// with rows always rests; the reads that find nothing, one or two for each
// conversation, rest together.
func (s *Service) rest(ctx context.Context, pc pace, worked time.Duration, rows bool) {
	s.owed += max(worked, 0) * time.Duration(pc.restFactor)
	if rows {
		s.owed = max(s.owed, pc.minRest)
	}
	if s.owed >= pc.minRest {
		s.sleep(ctx, s.owed)
		s.owed = 0
	}
}

// progress changes the job's progress.
func (s *Service) progress(change func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change()
}

// begin stores that a clean started, once: the result that is left when the
// daemon dies in the middle of it.
func (s *Service) begin(ctx context.Context, j *job) error {
	if j.began {
		return nil
	}
	run := j.run
	run.Outcome = domain.LadoRetentionInterrupted
	run.FinishedAt = run.StartedAt
	if err := s.saveRun(ctx, run, actorAPI, manualAction(j, AuditCleanStarted)); err != nil {
		return fmt.Errorf("store the clean's start: %w", err)
	}
	j.began = true
	return nil
}

// manualAction is the audit action of the developer's job; an automatic one
// has none.
func manualAction(j *job, action string) string {
	if j.startedBy != domain.LadoRetentionStartedManual {
		return ""
	}
	return action
}

// runClean does a clean and stores its result.
func (s *Service) runClean(ctx context.Context, j *job) {
	j.run = domain.LadoRetentionRun{Kind: domain.LadoRetentionRunClean, StartedBy: j.startedBy, StartedAt: j.startedAt}
	err := s.clean(ctx, j)
	outcome := outcomeOf(ctx, err)
	if outcome == domain.LadoRetentionFailed {
		s.deps.Log.Warn("LADO could not clean the chat history", "err", err)
	}
	s.finishClean(ctx, j, outcome, err)
}

func (s *Service) clean(ctx context.Context, j *job) error {
	size, err := s.deps.Store.LadoDBSize(ctx)
	if err != nil {
		return err
	}
	j.run.DBBytesBefore = size.TotalBytes()
	if j.startedBy == domain.LadoRetentionStartedManual {
		if err := s.begin(ctx, j); err != nil {
			return err
		}
	}
	if err := s.walk(ctx, j); err != nil {
		return err
	}
	return s.vacuumRest(ctx, j)
}

// finishClean brings the freed pages into the file, unless a turn runs, and
// stores the result. A later checkpoint of SQLite's does the same.
func (s *Service) finishClean(ctx context.Context, j *job, outcome domain.LadoRetentionRunOutcome, cause error) {
	if j.vacuumed && !s.busy && ctx.Err() == nil {
		if _, err := s.deps.Store.CheckpointLadoDB(ctx); err != nil && ctx.Err() == nil {
			s.deps.Log.Warn("LADO could not bring the cleaned pages into the database file", "err", err)
		}
	}
	run := j.run
	run.Outcome = outcome
	if outcome == domain.LadoRetentionFailed {
		run.Reason = reasonOf(cause)
	}
	s.mu.Lock()
	written := j.written
	s.mu.Unlock()
	run.EventsDeleted, run.EventsCleared = written.EventsDeleted, written.EventsCleared
	run.OutputsCleared, run.FreedBytes = written.OutputsCleared, written.FreedBytes
	run.FinishedAt = s.now()

	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer cancel()
	run.DBBytesAfter = run.DBBytesBefore
	if size, err := s.deps.Store.LadoDBSize(saveCtx); err == nil {
		run.DBBytesAfter = size.TotalBytes()
	}
	if j.began {
		s.markEstimateStale()
	}
	if s.dropResult(saveCtx, j, outcome) {
		return
	}
	if err := s.saveRun(ctx, run, actorAPI, manualAction(j, AuditCleanFinished)); err != nil {
		s.deps.Log.Warn("LADO could not store a chat history clean's result", "err", err)
	}
}

// dropResult reports whether a result says nothing: an automatic clean that
// changed nothing and was stopped, or that found nothing while the last result
// says everything was done. It would only hide that one.
func (s *Service) dropResult(ctx context.Context, j *job, outcome domain.LadoRetentionRunOutcome) bool {
	if j.startedBy != domain.LadoRetentionStartedAuto || j.began || j.vacuumed {
		return false
	}
	switch outcome {
	case domain.LadoRetentionStopped, domain.LadoRetentionLimited:
		return true
	case domain.LadoRetentionCompleted:
		runs, err := s.deps.Store.LadoRetentionRuns(ctx)
		return err == nil && runs[domain.LadoRetentionRunClean].Outcome == domain.LadoRetentionCompleted
	default:
		return false
	}
}

// runCount does a count and keeps what it found.
func (s *Service) runCount(ctx context.Context, j *job) {
	s.progress(func() { j.estimate = &Estimate{StartedAt: j.startedAt} })
	err := s.walk(ctx, j)
	outcome := outcomeOf(ctx, err)
	if outcome == domain.LadoRetentionFailed {
		s.deps.Log.Warn("LADO could not count the chat history to clean", "err", err)
	}
	s.progress(func() {
		estimate := *j.estimate
		estimate.Outcome, estimate.FinishedAt = outcome, s.now()
		s.estimate = &estimate
	})
}
