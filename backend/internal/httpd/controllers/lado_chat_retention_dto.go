package controllers

// LADO fork: DTOs of the chat retention (issue #110). Times are RFC 3339 and
// sizes bytes.

import (
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoretention"
)

// LadoChatRetentionResponse is the state of the chat retention.
type LadoChatRetentionResponse struct {
	Enabled     bool                               `json:"enabled" description:"The automatic clean runs; off by default. The developer can start a clean by hand either way."`
	EventDays   int                                `json:"eventDays" description:"How many days raw provider events are kept."`
	OutputDays  int                                `json:"outputDays" description:"How many days the output of finished activities is kept."`
	MinDays     int                                `json:"minDays" description:"The shortest period."`
	MaxDays     int                                `json:"maxDays" description:"The longest period."`
	UpdatedAt   *time.Time                         `json:"updatedAt,omitempty" description:"When the settings were last changed; omitted while they are the defaults."`
	Database    LadoChatRetentionDatabaseResponse  `json:"database"`
	Compact     LadoChatRetentionCompactResponse   `json:"compact"`
	Job         *LadoChatRetentionJobResponse      `json:"job,omitempty" description:"The running job; omitted while none runs. Read again until it is gone."`
	Estimate    *LadoChatRetentionEstimateResponse `json:"estimate,omitempty" description:"What a clean could free: what the running count found so far, else the last count's since the daemon's start."`
	LastClean   *LadoChatRetentionRunResponse      `json:"lastClean,omitempty" description:"The last clean's result; omitted without one, and while a clean that replaced it runs."`
	LastCompact *LadoChatRetentionRunResponse      `json:"lastCompact,omitempty" description:"The result of the last time the database file was made smaller; omitted without one."`
}

// LadoChatRetentionDatabaseResponse is the size of the database file.
type LadoChatRetentionDatabaseResponse struct {
	TotalBytes int64 `json:"totalBytes" description:"The size of the database file."`
	LiveBytes  int64 `json:"liveBytes" description:"The part that holds data."`
	FreeBytes  int64 `json:"freeBytes" description:"The free part, which new data uses again."`
	// ShrinksItself is whether auto_vacuum is incremental. In this fork it is
	// from the start: upstream's migration 20261028124744441 makes every
	// database so (agent-orchestrator-fork#93). A file made before it becomes so
	// once it was made smaller.
	ShrinksItself bool `json:"shrinksItself" description:"A clean gives what it frees back to the disk: auto_vacuum is incremental. False for a file from before that until it was made smaller once."`
}

// LadoChatRetentionCompactResponse says whether the database file can be made
// smaller, and whether that is asked for.
type LadoChatRetentionCompactResponse struct {
	RequestedAt   *time.Time `json:"requestedAt,omitempty" description:"When the developer asked for the file to be made smaller at the next start; omitted while nothing is asked."`
	Available     bool       `json:"available" description:"It can be asked for now."`
	Reason        string     `json:"reason,omitempty" enum:"too_large,disk_low,disk_unknown" description:"Why not: too_large: more than maxLiveBytes are left, so clean first; disk_low: the disk has less than needDiskBytes free; disk_unknown: the free space could not be read. Omitted when available."`
	MaxLiveBytes  int64      `json:"maxLiveBytes"`
	FreeDiskBytes uint64     `json:"freeDiskBytes" description:"The free space of the data folder's disk; 0 when it could not be read."`
	NeedDiskBytes uint64     `json:"needDiskBytes" description:"The free space it needs: twice the data and 1 GiB."`
	// TimeoutSeconds bounds it.
	TimeoutSeconds int `json:"timeoutSeconds" description:"How long it may hold up the start; then it stops and the daemon starts with the file as it was."`
}

// LadoChatRetentionJobResponse is the progress of the running job.
type LadoChatRetentionJobResponse struct {
	Kind              string    `json:"kind" enum:"clean,count"`
	StartedBy         string    `json:"startedBy" enum:"auto,manual" description:"auto: the automatic clean, which gives way to the developer's job."`
	StartedAt         time.Time `json:"startedAt"`
	Stopping          bool      `json:"stopping" description:"It was told to stop and ends soon."`
	Conversations     int       `json:"conversations" description:"How many conversations it goes through; 0 until it knows."`
	ConversationsDone int       `json:"conversationsDone"`
	EventsDeleted     int64     `json:"eventsDeleted" description:"What a clean changed so far; 0 for a count."`
	EventsCleared     int64     `json:"eventsCleared"`
	OutputsCleared    int64     `json:"outputsCleared"`
	FreedBytes        int64     `json:"freedBytes"`
}

// LadoChatRetentionEstimateResponse is what a clean could free.
type LadoChatRetentionEstimateResponse struct {
	EventRows   int64 `json:"eventRows"`
	EventBytes  int64 `json:"eventBytes"`
	OutputRows  int64 `json:"outputRows"`
	OutputBytes int64 `json:"outputBytes"`
	TotalBytes  int64 `json:"totalBytes" description:"eventBytes and outputBytes."`
	// DetailBytes is not part of TotalBytes.
	DetailBytes int64      `json:"detailBytes" description:"The details of the old activities, which a clean keeps; not part of totalBytes."`
	Outcome     string     `json:"outcome" enum:"running,completed,limited,stopped,failed" description:"Anything but completed found only a part. limited: the count reached its 10 minutes."`
	StartedAt   time.Time  `json:"startedAt"`
	FinishedAt  *time.Time `json:"finishedAt,omitempty" description:"When the count ended; omitted while it runs."`
	Stale       bool       `json:"stale" description:"The periods changed or a clean ran since."`
}

// LadoChatRetentionRunResponse is the last result of a clean or of making the
// database file smaller.
type LadoChatRetentionRunResponse struct {
	StartedBy      string    `json:"startedBy" enum:"auto,manual,startup"`
	Outcome        string    `json:"outcome" enum:"completed,limited,stopped,timed_out,refused,failed,interrupted" description:"limited: an automatic clean reached its size or time limit and the next one goes on; refused: reason says why; failed: reason holds the error; interrupted: the daemon ended in the middle."`
	Reason         string    `json:"reason,omitempty" description:"too_large or disk_low when refused, and an error text when failed."`
	StartedAt      time.Time `json:"startedAt"`
	FinishedAt     time.Time `json:"finishedAt"`
	EventsDeleted  int64     `json:"eventsDeleted"`
	EventsCleared  int64     `json:"eventsCleared"`
	OutputsCleared int64     `json:"outputsCleared"`
	FreedBytes     int64     `json:"freedBytes"`
	DBBytesBefore  int64     `json:"dbBytesBefore"`
	DBBytesAfter   int64     `json:"dbBytesAfter"`
}

// UpdateLadoChatRetentionRequest changes the settings; a field left out stays
// as it is.
type UpdateLadoChatRetentionRequest struct {
	Enabled    *bool `json:"enabled,omitempty" nullable:"false"`
	EventDays  *int  `json:"eventDays,omitempty" nullable:"false" minimum:"7" maximum:"365"`
	OutputDays *int  `json:"outputDays,omitempty" nullable:"false" minimum:"7" maximum:"365"`
	Confirm    bool  `json:"confirm,omitempty" description:"The developer confirmed that chat history will be deleted for good. Turning the automatic clean on needs it, and so does a shorter period while it is on."`
}

// ConfirmLadoChatRetentionRequest starts a clean or asks for a smaller file.
type ConfirmLadoChatRetentionRequest struct {
	Confirm bool `json:"confirm" description:"The developer confirmed it; anything but true is refused."`
}

func ladoChatRetentionResponse(v ladoretention.View) LadoChatRetentionResponse {
	resp := LadoChatRetentionResponse{
		Enabled:    v.Settings.Enabled,
		EventDays:  v.Settings.EventDays,
		OutputDays: v.Settings.OutputDays,
		MinDays:    domain.LadoRetentionMinDays,
		MaxDays:    domain.LadoRetentionMaxDays,
		UpdatedAt:  ladoOptionalUTC(v.Settings.UpdatedAt),
		Database: LadoChatRetentionDatabaseResponse{
			TotalBytes: v.DB.TotalBytes(), LiveBytes: v.DB.LiveBytes(), FreeBytes: v.DB.FreeBytes(),
			ShrinksItself: v.DB.AutoVacuum == domain.LadoAutoVacuumIncremental,
		},
		Compact: LadoChatRetentionCompactResponse{
			RequestedAt: v.Settings.CompactRequestedAt,
			Available:   v.Compact.Reason == "", Reason: v.Compact.Reason,
			MaxLiveBytes:  domain.LadoCompactMaxLiveBytes,
			FreeDiskBytes: v.Compact.FreeDiskBytes, NeedDiskBytes: v.Compact.NeedDiskBytes,
			TimeoutSeconds: int(domain.LadoCompactTimeout / time.Second),
		},
		LastClean:   ladoChatRetentionRunResponse(v.LastClean),
		LastCompact: ladoChatRetentionRunResponse(v.LastCompact),
	}
	if j := v.Job; j != nil {
		resp.Job = &LadoChatRetentionJobResponse{
			Kind: string(j.Kind), StartedBy: string(j.StartedBy), StartedAt: j.StartedAt.UTC(), Stopping: j.Stopping,
			Conversations: j.Conversations, ConversationsDone: j.ConversationsDone,
			EventsDeleted: j.Written.EventsDeleted, EventsCleared: j.Written.EventsCleared,
			OutputsCleared: j.Written.OutputsCleared, FreedBytes: j.Written.FreedBytes,
		}
	}
	if e := v.Estimate; e != nil {
		outcome := string(e.Outcome)
		if outcome == "" {
			outcome = "running"
		}
		resp.Estimate = &LadoChatRetentionEstimateResponse{
			EventRows: e.EventRows, EventBytes: e.EventBytes, OutputRows: e.OutputRows, OutputBytes: e.OutputBytes,
			TotalBytes: e.EventBytes + e.OutputBytes, DetailBytes: e.DetailBytes, Outcome: outcome,
			StartedAt: e.StartedAt.UTC(), FinishedAt: ladoOptionalUTC(e.FinishedAt), Stale: e.Stale,
		}
	}
	return resp
}

func ladoChatRetentionRunResponse(run *domain.LadoRetentionRun) *LadoChatRetentionRunResponse {
	if run == nil {
		return nil
	}
	return &LadoChatRetentionRunResponse{
		StartedBy: string(run.StartedBy), Outcome: string(run.Outcome), Reason: run.Reason,
		StartedAt: run.StartedAt.UTC(), FinishedAt: run.FinishedAt.UTC(),
		EventsDeleted: run.EventsDeleted, EventsCleared: run.EventsCleared, OutputsCleared: run.OutputsCleared,
		FreedBytes: run.FreedBytes, DBBytesBefore: run.DBBytesBefore, DBBytesAfter: run.DBBytesAfter,
	}
}
