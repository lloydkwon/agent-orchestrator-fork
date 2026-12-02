package domain

// LADO fork: how long AO keeps the parts of a chat that only pile up: the raw
// provider events and the output of finished activities (issue #110). The
// messages, the activities' summaries and details, and the turns stay. The
// rules live here once, for the store that cleans and for the service that
// counts; docs/LJY-PRD/adr/0014-chat-retention.md says why they are safe.

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// The retention periods in days: the defaults and the range of both.
const (
	LadoDefaultRetentionEventDays  = 14
	LadoDefaultRetentionOutputDays = 30
	LadoRetentionMinDays           = 7
	LadoRetentionMaxDays           = 365
)

// One write transaction of a clean takes at most this many rows and bytes; a
// single row larger than the byte limit is taken alone.
const (
	LadoRetentionBatchRows  = 500
	LadoRetentionBatchBytes = 8 << 20
)

// The limits of making the database file smaller when the daemon starts: how
// much data may be left in it, how long it may take, and the disk space it
// needs on top of twice that data (VACUUM writes a copy, then the log).
const (
	LadoCompactMaxLiveBytes   = 6 << 30
	LadoCompactTimeout        = 10 * time.Minute
	LadoCompactFreeDiskFactor = 2
	LadoCompactFreeDiskExtra  = 1 << 30
)

// LadoAutoVacuumIncremental is the PRAGMA auto_vacuum value under which an
// incremental vacuum gives free pages back to the file system.
const LadoAutoVacuumIncremental = 2

// Errors of the chat retention. The services report them under the codes
// named on each, which the app shows in the developer's language.
var (
	// ErrLadoChatRetentionInvalid means a retention period outside
	// LadoRetentionMinDays to LadoRetentionMaxDays.
	// LADO_CHAT_RETENTION_INVALID.
	ErrLadoChatRetentionInvalid = errors.New("invalid chat retention settings")
	// ErrLadoCompactTooLarge means more than LadoCompactMaxLiveBytes are left
	// in the database: clean first. LADO_CHAT_RETENTION_COMPACT_TOO_LARGE.
	ErrLadoCompactTooLarge = errors.New("the database holds too much data to make its file smaller")
	// ErrLadoCompactDiskLow means the data folder's disk has too little free
	// space. LADO_CHAT_RETENTION_COMPACT_DISK_LOW.
	ErrLadoCompactDiskLow = errors.New("the disk has too little free space to make the database file smaller")
)

// LadoChatRetention are the chat retention settings. Enabled only governs the
// automatic clean; the developer can start one by hand either way.
type LadoChatRetention struct {
	Enabled    bool `json:"enabled"`
	EventDays  int  `json:"eventDays"`
	OutputDays int  `json:"outputDays"`
	// CompactRequestedAt is when the developer asked for the database file to
	// be made smaller at the next start; nil while nothing is asked.
	CompactRequestedAt *time.Time `json:"compactRequestedAt,omitempty"`
	// UpdatedAt is zero until the settings are stored.
	UpdatedAt time.Time `json:"updatedAt"`
}

// DefaultLadoChatRetention are the settings without a stored row: no automatic
// clean, because an update alone must not start deleting.
func DefaultLadoChatRetention() LadoChatRetention {
	return LadoChatRetention{EventDays: LadoDefaultRetentionEventDays, OutputDays: LadoDefaultRetentionOutputDays}
}

// Validate refuses a retention period out of range.
func (r LadoChatRetention) Validate() error {
	for _, period := range []struct {
		name string
		days int
	}{{"eventDays", r.EventDays}, {"outputDays", r.OutputDays}} {
		if period.days < LadoRetentionMinDays || period.days > LadoRetentionMaxDays {
			return fmt.Errorf("%w: %s must be %d to %d, got %d", ErrLadoChatRetentionInvalid,
				period.name, LadoRetentionMinDays, LadoRetentionMaxDays, period.days)
		}
	}
	return nil
}

// LadoChatRetentionProtection are the turns of one conversation a clean must
// not reach into. A zero time means there is no such turn.
type LadoChatRetentionProtection struct {
	// OpenSince is when the earliest queued or running turn was requested.
	OpenSince time.Time
	// LastSentAt is when the turn last sent to the provider was requested. A
	// live reconnect can replay that turn's events.
	LastSentAt time.Time
}

// Boundary is the time a clean of the conversation stops at: rows older than
// it may go, rows at it or newer stay.
func (p LadoChatRetentionProtection) Boundary(now time.Time, days int) time.Time {
	boundary := now.Add(-time.Duration(days) * 24 * time.Hour)
	for _, protected := range []time.Time{p.OpenSince, p.LastSentAt} {
		if !protected.IsZero() && protected.Before(boundary) {
			boundary = protected
		}
	}
	return boundary
}

// LadoRetentionEventAction is what a clean does to one old provider event.
type LadoRetentionEventAction int

// The actions on an old provider event.
const (
	// LadoRetentionEventKeep leaves the event as it is.
	LadoRetentionEventKeep LadoRetentionEventAction = iota
	// LadoRetentionEventClear keeps the row and empties its payload, so a
	// provider history that is read again still meets the row's id.
	LadoRetentionEventClear
	// LadoRetentionEventDelete deletes the row.
	LadoRetentionEventDelete
)

// LadoRetentionEventActionFor is the rule for one old provider event. The turn
// boundaries stay whole: they are small, and they prove a working sign-in. An
// event without an id, or with the id of a persistent host's journal, cannot
// come back once its turn is over. Every other id can: a cold reconnect reads
// the provider's whole history and gives the same ids again.
func LadoRetentionEventActionFor(method, providerEventID string) LadoRetentionEventAction {
	switch {
	case method == "turn.started" || method == "turn.completed":
		return LadoRetentionEventKeep
	case providerEventID == "" || strings.HasPrefix(providerEventID, "acp-host:"):
		return LadoRetentionEventDelete
	default:
		return LadoRetentionEventClear
	}
}

// LadoRetentionDetail says what a clean needs to know of an activity's detail.
type LadoRetentionDetail int

// The kinds of activity detail.
const (
	// LadoRetentionDetailInvalid is a detail that is not valid JSON.
	LadoRetentionDetailInvalid LadoRetentionDetail = iota
	// LadoRetentionDetailPlain is a detail without a nestedAgent field.
	LadoRetentionDetailPlain
	// LadoRetentionDetailNestedAgent is a detail with one.
	LadoRetentionDetailNestedAgent
)

// LadoRetentionActivityDone reports whether an activity of this status is over,
// so that a clean may look at it.
func LadoRetentionActivityDone(status ActivityStatus) bool {
	return status != ActivityStatusRunning && status != ActivityStatusPending
}

// LadoRetentionClearsStreamedText is the rule for the streamed text of one old,
// finished activity. The column means something else for each kind: a
// command's keystrokes, a file change's patch output and a tool's progress may
// go. A reasoning text, or a nested agent's answer, is part of the
// conversation and exists nowhere else.
func LadoRetentionClearsStreamedText(kind ActivityKind, detail LadoRetentionDetail) bool {
	switch kind {
	case ActivityKindCommand, ActivityKindFileChange, ActivityKindMCPTool:
		return detail == LadoRetentionDetailPlain
	default:
		return false
	}
}

// LadoRetentionBatch is one step of a pass over one conversation: what a clean
// would change next, read without writing. A batch may have nothing to write;
// the pass then just goes on from Through.
type LadoRetentionBatch struct {
	ConversationID string
	// Through is where the next batch starts after: an event id, or an
	// activity sequence.
	Through int64
	// Done means the pass reached the boundary or the conversation's end.
	Done bool
	// Rows is how many rows the batch would change and Bytes the text that
	// would go.
	Rows  int
	Bytes int64
	// Weight is the size of what its write transaction touches, at least Bytes.
	Weight int64
	// DetailBytes is the size of the activity details the batch passed, which
	// a clean keeps.
	DetailBytes int64

	DeleteEvents []int64
	ClearEvents  []int64
	Outputs      []LadoRetentionOutput
}

// LadoRetentionOutput is one activity whose output a batch empties. Revision
// is the one it was read with; an activity that changed since is left.
type LadoRetentionOutput struct {
	ID          string
	Revision    int64
	ClearOutput bool
	ClearText   bool
	Bytes       int64
}

// Takes reports whether a row of this weight still fits the batch's write
// transaction. The first row always does.
func (b *LadoRetentionBatch) Takes(weight int64) bool {
	return b.Rows == 0 || (b.Rows < LadoRetentionBatchRows && b.Weight+weight <= LadoRetentionBatchBytes)
}

// Add counts a row of this weight that frees this many bytes.
func (b *LadoRetentionBatch) Add(weight, freed int64) {
	b.Rows++
	b.Weight += weight
	b.Bytes += freed
}

// LadoRetentionWrite is what a batch changed. FreedBytes is the batch's Bytes,
// less the activities that changed since the batch was read.
type LadoRetentionWrite struct {
	EventsDeleted  int64
	EventsCleared  int64
	OutputsCleared int64
	FreedBytes     int64
}

// LadoRetentionRunKind names what a retention run did.
type LadoRetentionRunKind string

// The kinds of run. The last result of each is kept.
const (
	// LadoRetentionRunClean cleaned events and outputs.
	LadoRetentionRunClean LadoRetentionRunKind = "run"
	// LadoRetentionRunCompact made the database file smaller.
	LadoRetentionRunCompact LadoRetentionRunKind = "compact"
)

// LadoRetentionRunStarter names what started a run.
type LadoRetentionRunStarter string

// The starters of a run.
const (
	LadoRetentionStartedAuto    LadoRetentionRunStarter = "auto"
	LadoRetentionStartedManual  LadoRetentionRunStarter = "manual"
	LadoRetentionStartedStartup LadoRetentionRunStarter = "startup"
)

// LadoRetentionRunOutcome is how a run ended.
type LadoRetentionRunOutcome string

// The outcomes of a run.
const (
	// LadoRetentionCompleted means everything there was to do is done.
	LadoRetentionCompleted LadoRetentionRunOutcome = "completed"
	// LadoRetentionLimited means the run reached its size or time limit; a
	// later run goes on.
	LadoRetentionLimited LadoRetentionRunOutcome = "limited"
	// LadoRetentionStopped means the developer or the daemon's end stopped it.
	LadoRetentionStopped LadoRetentionRunOutcome = "stopped"
	// LadoRetentionTimedOut means a compaction took longer than its limit.
	LadoRetentionTimedOut LadoRetentionRunOutcome = "timed_out"
	// LadoRetentionRefused means a check refused the run; Reason says which.
	LadoRetentionRefused LadoRetentionRunOutcome = "refused"
	// LadoRetentionFailed means an error ended it; Reason holds it.
	LadoRetentionFailed LadoRetentionRunOutcome = "failed"
	// LadoRetentionInterrupted is what a run stores before it starts, so that
	// it is what is left when the daemon dies in the middle.
	LadoRetentionInterrupted LadoRetentionRunOutcome = "interrupted"
)

// The reasons of a refused compaction.
const (
	LadoCompactReasonTooLarge = "too_large"
	LadoCompactReasonDiskLow  = "disk_low"
)

// LadoRetentionRun is the last result of one kind of run.
type LadoRetentionRun struct {
	Kind       LadoRetentionRunKind    `json:"kind"`
	StartedBy  LadoRetentionRunStarter `json:"startedBy"`
	Outcome    LadoRetentionRunOutcome `json:"outcome"`
	Reason     string                  `json:"reason,omitempty"`
	StartedAt  time.Time               `json:"startedAt"`
	FinishedAt time.Time               `json:"finishedAt"`
	// EventsDeleted and EventsCleared count provider events, OutputsCleared
	// activities, and FreedBytes the text that went.
	EventsDeleted  int64 `json:"eventsDeleted"`
	EventsCleared  int64 `json:"eventsCleared"`
	OutputsCleared int64 `json:"outputsCleared"`
	FreedBytes     int64 `json:"freedBytes"`
	// DBBytesBefore and DBBytesAfter are the database's size around the run.
	DBBytesBefore int64 `json:"dbBytesBefore"`
	DBBytesAfter  int64 `json:"dbBytesAfter"`
}

// LadoDBSize is the size of the database file in pages.
type LadoDBSize struct {
	PageSize      int64
	PageCount     int64
	FreelistCount int64
	// AutoVacuum is PRAGMA auto_vacuum: 0 none, 1 full,
	// LadoAutoVacuumIncremental.
	AutoVacuum int64
}

// TotalBytes is the size of the file, free pages included.
func (s LadoDBSize) TotalBytes() int64 { return s.PageSize * s.PageCount }

// FreeBytes is the size of the pages that hold nothing.
func (s LadoDBSize) FreeBytes() int64 { return s.PageSize * s.FreelistCount }

// LiveBytes is the size of the pages that hold data.
func (s LadoDBSize) LiveBytes() int64 { return s.TotalBytes() - s.FreeBytes() }

// LadoDBCompaction is the result of making the database file smaller.
type LadoDBCompaction struct {
	Before, After LadoDBSize
	// Vacuumed means the file was rewritten: its data is packed and its
	// auto_vacuum is LadoAutoVacuumIncremental.
	Vacuumed bool
}

// CheckLadoCompact refuses to make a database file smaller that holds too much
// data, or on a disk with too little free space: ErrLadoCompactTooLarge or
// ErrLadoCompactDiskLow.
func CheckLadoCompact(size LadoDBSize, freeDisk uint64) error {
	live := size.LiveBytes()
	if live > LadoCompactMaxLiveBytes {
		return fmt.Errorf("%w: %d bytes are left, the limit is %d", ErrLadoCompactTooLarge, live, int64(LadoCompactMaxLiveBytes))
	}
	if need := uint64(max(live, 0))*LadoCompactFreeDiskFactor + LadoCompactFreeDiskExtra; freeDisk < need {
		return fmt.Errorf("%w: %d bytes are free, %d are needed", ErrLadoCompactDiskLow, freeDisk, need)
	}
	return nil
}

// LadoCompactReason is the reason a run stores for an error of
// CheckLadoCompact, and empty for any other error.
func LadoCompactReason(err error) string {
	switch {
	case errors.Is(err, ErrLadoCompactTooLarge):
		return LadoCompactReasonTooLarge
	case errors.Is(err, ErrLadoCompactDiskLow):
		return LadoCompactReasonDiskLow
	default:
		return ""
	}
}
