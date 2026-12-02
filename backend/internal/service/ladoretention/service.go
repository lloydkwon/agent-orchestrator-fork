// Package ladoretention cleans the parts of chats that only pile up: raw
// provider events and the output of finished activities (issue #110). The
// rules are domain's and the rows the store's; this package walks the
// conversations batch by batch, rests between the batches, and owns the
// settings, the developer's clean, count and stop, and making the database
// file smaller at the next start.
//
// One job runs at a time. The automatic clean gives way to the developer's.
package ladoretention

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

// Error codes the app shows in the developer's language. The reasons a
// compaction is refused for are named on domain.ErrLadoCompactTooLarge and
// domain.ErrLadoCompactDiskLow.
const (
	// CodeInvalid is a retention period out of range.
	CodeInvalid = "LADO_CHAT_RETENTION_INVALID"
	// CodeConfirmRequired is a request that deletes, or a compaction, without
	// confirm.
	CodeConfirmRequired = "LADO_CHAT_RETENTION_CONFIRM_REQUIRED"
	// CodeBusy means the developer's clean or count already runs.
	CodeBusy = "LADO_CHAT_RETENTION_BUSY"
	// CodeStopping means the daemon is not running jobs: it starts or ends.
	CodeStopping = "LADO_CHAT_RETENTION_STOPPING"
	// CodeCompactTooLarge and CodeCompactDiskLow refuse a compaction.
	CodeCompactTooLarge = "LADO_CHAT_RETENTION_COMPACT_TOO_LARGE"
	CodeCompactDiskLow  = "LADO_CHAT_RETENTION_COMPACT_DISK_LOW"
	// CodeLoadFailed and CodeSaveFailed are failures of the database.
	CodeLoadFailed = "LADO_CHAT_RETENTION_LOAD_FAILED"
	CodeSaveFailed = "LADO_CHAT_RETENTION_SAVE_FAILED"
)

// Audit actions. An automatic clean has none.
const (
	AuditChanged          = "chat_retention.changed"
	AuditCleanStarted     = "chat_retention.clean_started"
	AuditCleanFinished    = "chat_retention.clean_finished"
	AuditCompactRequested = "chat_retention.compact_requested"
	AuditCompactCancelled = "chat_retention.compact_cancelled"
	AuditCompactTaken     = "chat_retention.compact_taken"
	AuditCompactFinished  = "chat_retention.compact_finished"
)

const (
	auditSubjectKind = "chat_retention"
	auditSubjectID   = "database"
	actorAPI         = "api"
	actorDaemon      = "daemon"

	// saveTimeout bounds writing a result after its run's context ended.
	saveTimeout = 5 * time.Second
	// maxReasonBytes bounds the error text a result keeps.
	maxReasonBytes = 500
)

// Store is what the service needs from the database. *sqlite.Store implements
// it.
type Store interface {
	LadoChatRetention(ctx context.Context) (domain.LadoChatRetention, error)
	SetLadoChatRetention(ctx context.Context, settings domain.LadoChatRetention, audit domain.LadoAuditEvent) (domain.LadoChatRetention, error)
	RequestLadoCompact(ctx context.Context, audit domain.LadoAuditEvent) error
	TakeLadoCompactRequest(ctx context.Context, audit domain.LadoAuditEvent) (bool, error)
	LadoRetentionRuns(ctx context.Context) (map[domain.LadoRetentionRunKind]domain.LadoRetentionRun, error)
	SaveLadoRetentionRun(ctx context.Context, run domain.LadoRetentionRun, audit *domain.LadoAuditEvent) error

	LadoRetentionConversations(ctx context.Context) ([]string, error)
	LadoRetentionBusy(ctx context.Context) (bool, error)
	LadoRetentionProtection(ctx context.Context, conversationID string) (domain.LadoChatRetentionProtection, error)
	LadoRetentionEventBatch(ctx context.Context, conversationID string, after int64, boundary time.Time) (domain.LadoRetentionBatch, error)
	LadoRetentionOutputBatch(ctx context.Context, conversationID string, after int64, boundary time.Time) (domain.LadoRetentionBatch, error)
	WriteLadoRetentionBatch(ctx context.Context, batch domain.LadoRetentionBatch) (domain.LadoRetentionWrite, error)

	LadoDBSize(ctx context.Context) (domain.LadoDBSize, error)
	IncrementalVacuumLadoDB(ctx context.Context, maxPages int) (int64, error)
	CheckpointLadoDB(ctx context.Context) (bool, error)
	CompactLadoDB(ctx context.Context, dataDir string) (domain.LadoDBCompaction, error)
	RemoveLadoCompactFiles(dataDir string) error
}

// Deps wires a Service.
type Deps struct {
	Store Store
	// DataDir is AO's data folder, which holds the database.
	DataDir string
	// FreeDisk returns the free bytes of the file system that holds a path
	// (ladoqueue.FreeDiskBytes). Without it no compaction is possible.
	FreeDisk func(path string) (uint64, error)
	// Clock stamps changes and measures the work; nil uses time.Now.
	Clock func() time.Time
	Log   *slog.Logger
}

// Service runs the chat retention.
type Service struct {
	deps Deps
	// The times a test makes short.
	firstRun       time.Duration
	every          time.Duration
	countLimit     time.Duration
	compactTimeout time.Duration
	// sleep rests for d, or until ctx ends.
	sleep func(ctx context.Context, d time.Duration)

	start sync.Once
	wg    sync.WaitGroup

	// settingsMu serializes changes of the settings, so a change that needs a
	// confirmation is told from the values it replaces.
	settingsMu sync.Mutex

	mu sync.Mutex
	// ctx is the daemon's, nil until Start; closed is set by Wait.
	ctx    context.Context
	closed bool
	job    *job
	// estimate is the last count's, without a running one's.
	estimate *Estimate

	// walkState belongs to the running job: only one runs at a time, and the
	// end of one happens before the start of the next.
	walkState
}

// New returns a Service. CompactAtStartup works without Start; the jobs need
// it.
func New(deps Deps) *Service {
	if deps.Clock == nil {
		deps.Clock = time.Now
	}
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	return &Service{
		deps:           deps,
		firstRun:       5 * time.Minute,
		every:          10 * time.Minute,
		countLimit:     10 * time.Minute,
		compactTimeout: domain.LadoCompactTimeout,
		sleep:          sleepContext,
		walkState:      walkState{cursors: map[string]cursor{}},
	}
}

func sleepContext(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

// Start runs the automatic clean until ctx ends, and lets the developer's jobs
// start.
func (s *Service) Start(ctx context.Context) {
	s.start.Do(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed {
			return
		}
		s.ctx = ctx
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.loop(ctx)
		}()
	})
}

// Wait returns when the automatic clean and every job ended, after the context
// of Start ended. No job starts afterwards.
func (s *Service) Wait() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *Service) loop(ctx context.Context) {
	for wait := s.firstRun; ; wait = s.every {
		s.sleep(ctx, wait)
		if ctx.Err() != nil {
			return
		}
		s.autoClean(ctx)
	}
}

// autoClean runs one automatic clean to its end, when the settings ask for one
// and no job runs.
func (s *Service) autoClean(ctx context.Context) {
	settings, err := s.deps.Store.LadoChatRetention(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.deps.Log.Warn("LADO could not read the chat retention settings", "err", err)
		}
		return
	}
	if !settings.Enabled {
		return
	}
	j, ok := s.startJob(JobClean, domain.LadoRetentionStartedAuto)
	if !ok {
		return
	}
	<-j.done
}

// Settings returns the settings.
func (s *Service) Settings(ctx context.Context) (domain.LadoChatRetention, error) {
	settings, err := s.deps.Store.LadoChatRetention(ctx)
	if err != nil {
		return domain.LadoChatRetention{}, s.loadFailed(ctx, err)
	}
	return settings, nil
}

// SettingsChange is a change of the settings; a nil field stays as it is.
type SettingsChange struct {
	Enabled    *bool
	EventDays  *int
	OutputDays *int
	// Confirm says the developer confirmed that chat history will be deleted.
	// Turning the automatic clean on needs it, and so does a shorter period
	// while it is on.
	Confirm bool
}

// SetSettings changes the settings and returns the state after it.
func (s *Service) SetSettings(ctx context.Context, change SettingsChange) (View, error) {
	if err := s.setSettings(ctx, change); err != nil {
		return View{}, err
	}
	return s.View(ctx)
}

func (s *Service) setSettings(ctx context.Context, change SettingsChange) error {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	current, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	next := current
	if change.Enabled != nil {
		next.Enabled = *change.Enabled
	}
	if change.EventDays != nil {
		next.EventDays = *change.EventDays
	}
	if change.OutputDays != nil {
		next.OutputDays = *change.OutputDays
	}
	if err := next.Validate(); err != nil {
		return apierr.Invalid(CodeInvalid, err.Error(), map[string]any{
			"minDays": domain.LadoRetentionMinDays, "maxDays": domain.LadoRetentionMaxDays,
		})
	}
	periodsChanged := next.EventDays != current.EventDays || next.OutputDays != current.OutputDays
	if next.Enabled == current.Enabled && !periodsChanged {
		return nil
	}
	deletesMore := next.Enabled &&
		(!current.Enabled || next.EventDays < current.EventDays || next.OutputDays < current.OutputDays)
	if deletesMore && !change.Confirm {
		return confirmRequired("The automatic clean deletes chat history for good; confirm it.")
	}
	audit, err := s.audit(actorAPI, AuditChanged, map[string]any{
		"from": settingsPayload(current), "to": settingsPayload(next),
	})
	if err != nil {
		return s.saveFailed(ctx, err)
	}
	if _, err := s.deps.Store.SetLadoChatRetention(ctx, next, audit); err != nil {
		return s.saveFailed(ctx, err)
	}
	if periodsChanged {
		s.markEstimateStale()
	}
	return nil
}

func settingsPayload(settings domain.LadoChatRetention) map[string]any {
	return map[string]any{"enabled": settings.Enabled, "eventDays": settings.EventDays, "outputDays": settings.OutputDays}
}

// Clean starts the developer's clean, which has no limit on how much it
// deletes, and returns the state with it running.
func (s *Service) Clean(ctx context.Context, confirm bool) (View, error) {
	if !confirm {
		return View{}, confirmRequired("A clean deletes chat history for good; confirm it.")
	}
	return s.startManual(ctx, JobClean)
}

// Count starts counting what a clean would free and returns the state with it
// running. It writes nothing.
func (s *Service) Count(ctx context.Context) (View, error) {
	return s.startManual(ctx, JobCount)
}

// startManual starts the developer's job. A running automatic clean gives way
// to it; a later one goes on where that stopped.
func (s *Service) startManual(ctx context.Context, kind JobKind) (View, error) {
	for {
		if _, ok := s.startJob(kind, domain.LadoRetentionStartedManual); ok {
			return s.View(ctx)
		}
		s.mu.Lock()
		running, stopping := s.job, !s.runsJobs()
		s.mu.Unlock()
		switch {
		case stopping:
			return View{}, apierr.Unavailable(CodeStopping, "The daemon is starting or ending; try again later.")
		case running == nil:
			continue
		case running.startedBy != domain.LadoRetentionStartedAuto:
			return View{}, apierr.Conflict(CodeBusy, "A clean or a count already runs; wait for it or stop it.",
				map[string]any{"job": string(running.kind)})
		}
		s.stopJob(running)
		select {
		case <-running.done:
		case <-ctx.Done():
			return View{}, ctx.Err()
		}
	}
}

// Stop ends the running job, whoever started it, and returns the state; it
// does nothing when none runs. The job may take a moment to end.
func (s *Service) Stop(ctx context.Context) (View, error) {
	s.mu.Lock()
	running := s.job
	s.mu.Unlock()
	if running != nil {
		s.stopJob(running)
	}
	return s.View(ctx)
}

func (s *Service) stopJob(j *job) {
	s.mu.Lock()
	j.stopping = true
	s.mu.Unlock()
	j.cancel()
}

// runsJobs reports whether a job may start. The caller holds mu.
func (s *Service) runsJobs() bool {
	return s.ctx != nil && s.ctx.Err() == nil && !s.closed
}

// startJob starts a job unless one runs.
func (s *Service) startJob(kind JobKind, by domain.LadoRetentionRunStarter) (*job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job != nil || !s.runsJobs() {
		return nil, false
	}
	ctx, cancel := context.WithCancel(s.ctx)
	j := &job{kind: kind, startedBy: by, startedAt: s.now(), cancel: cancel, done: make(chan struct{})}
	s.job = j
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		if kind == JobCount {
			s.runCount(ctx, j)
		} else {
			s.runClean(ctx, j)
		}
		s.mu.Lock()
		s.job = nil
		s.mu.Unlock()
		close(j.done)
	}()
	return j, true
}

func (s *Service) now() time.Time { return s.deps.Clock().UTC() }

func (s *Service) audit(actor, action string, payload any) (domain.LadoAuditEvent, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return domain.LadoAuditEvent{}, fmt.Errorf("encode the audit event: %w", err)
	}
	return domain.LadoAuditEvent{
		At: s.now(), Actor: actor, Action: action,
		SubjectKind: auditSubjectKind, SubjectID: auditSubjectID, Payload: encoded,
	}, nil
}

// saveRun stores a result, with an audit event unless action is empty. A
// context that ended does not keep it from being stored.
func (s *Service) saveRun(ctx context.Context, run domain.LadoRetentionRun, actor, action string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer cancel()
	var event *domain.LadoAuditEvent
	if action != "" {
		audit, err := s.audit(actor, action, run)
		if err != nil {
			return err
		}
		event = &audit
	}
	return s.deps.Store.SaveLadoRetentionRun(ctx, run, event)
}

func confirmRequired(message string) error {
	return apierr.Invalid(CodeConfirmRequired, message, map[string]any{"field": "confirm"})
}

func (s *Service) loadFailed(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.deps.Log.Warn("LADO could not load the chat retention", "err", err)
	return apierr.Internal(CodeLoadFailed, "Failed to load the chat retention")
}

func (s *Service) saveFailed(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.deps.Log.Warn("LADO could not save the chat retention", "err", err)
	return apierr.Internal(CodeSaveFailed, "Failed to save the chat retention")
}

// reasonOf is the error text a result keeps.
func reasonOf(err error) string {
	text := err.Error()
	if len(text) > maxReasonBytes {
		text = text[:maxReasonBytes]
	}
	return strings.ToValidUTF8(text, "")
}

// outcomeOf is how a job ended by err while its context was ctx.
func outcomeOf(ctx context.Context, err error) domain.LadoRetentionRunOutcome {
	switch {
	case err == nil:
		return domain.LadoRetentionCompleted
	case errors.Is(err, errLimited):
		return domain.LadoRetentionLimited
	case ctx.Err() != nil:
		return domain.LadoRetentionStopped
	default:
		return domain.LadoRetentionFailed
	}
}
