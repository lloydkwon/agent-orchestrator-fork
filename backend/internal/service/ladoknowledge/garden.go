package ladoknowledge

// The knowledge gardener's state (issue #113,
// docs/LJY-PRD/adr/0017-knowledge-archive-and-gardener.md). The gardener is a
// read-only session LADO starts when a project's knowledge needs tidying; the
// loop that starts it lives in ladotask. This file keeps what LADO knows
// about it, in the knowledge folder, under the project's lock:
//
//	.lado/garden.json        the settings (defaults until the owner sets
//	                         them), the active run and the last
//	                         gardenMaxRuns finished runs
//	.lado/garden/<run>.json  what a run changed and why, for the last
//	                         gardenMaxRuns runs that have one
//
// Every knowledge change a gardener session makes is counted on its run under
// the same lock as the change: past the run's cap it is
// LADO_KNOWLEDGE_GARDEN_LIMIT, once the run has ended
// LADO_KNOWLEDGE_GARDEN_CLOSED.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

// What starts a gardener run.
const (
	GardenTriggerNoteCount     = "note_count"
	GardenTriggerStaleCount    = "stale_count"
	GardenTriggerIndexOverflow = "index_overflow"
	GardenTriggerManual        = "manual"
)

// GardenTriggers are the triggers in the order GardenDue checks them, the
// owner's last.
var GardenTriggers = []string{GardenTriggerNoteCount, GardenTriggerStaleCount, GardenTriggerIndexOverflow, GardenTriggerManual}

// States of a gardener run.
const (
	// GardenStateRequested: the run waits for its session.
	GardenStateRequested = "requested"
	// GardenStateRunning: its session works.
	GardenStateRunning = "running"
	// GardenStateDone: the session reported.
	GardenStateDone = "done"
	// GardenStateFailed: the run ended without a report (FailGardenRun).
	GardenStateFailed = "failed"
	// GardenStateNothingToDo: the work list was empty, so no session started.
	GardenStateNothingToDo = "nothing_to_do"
)

const (
	// gardenMaxRuns caps the finished runs garden.json keeps, and the report
	// files.
	gardenMaxRuns = 20
	// gardenReportMaxReadBytes caps a report file: domain.LadoGardenReportMaxChanges
	// changes LADO records and as many entries the report keeps, each with
	// a reason of domain.LadoGardenReportReasonMaxRunes characters, stay
	// well under it.
	gardenReportMaxReadBytes = 1 << 20
	// gardenDetailMaxRunes caps a failure's detail and a waiting reason.
	gardenDetailMaxRunes = 300
)

// GardenChange is one change a gardener session made, as LADO recorded it.
// A merge records the merged note as update and each note it archived as
// merge, with Into.
type GardenChange struct {
	Slug   string                           `json:"slug"`
	Action domain.LadoKnowledgeGardenAction `json:"action"`
	Into   string                           `json:"into,omitempty"`
	At     time.Time                        `json:"at"`
}

// GardenRun is one gardener run of a project.
type GardenRun struct {
	ID      string `json:"id"`
	Trigger string `json:"trigger"`
	// State is one of the GardenState values.
	State       string    `json:"state"`
	RequestedAt time.Time `json:"requestedAt"`
	// MaxChanges is the cap of the run, the project's setting when it was
	// requested.
	MaxChanges int `json:"maxChanges,omitempty"`
	// Attempts counts the session starts LADO tried (BeginGardenAttempt).
	Attempts int `json:"attempts,omitempty"`
	// WaitingReason says why the loop has not started the session yet.
	WaitingReason string    `json:"waitingReason,omitempty"`
	SessionID     string    `json:"sessionId,omitempty"`
	StartedAt     time.Time `json:"startedAt,omitzero"`
	EndedAt       time.Time `json:"endedAt,omitzero"`
	FailureCode   string    `json:"failureCode,omitempty"`
	FailureDetail string    `json:"failureDetail,omitempty"`
	// Changes are what the session changed so far; an active run only. A
	// finished run keeps Counts, and its report file the changes.
	Changes []GardenChange `json:"changes,omitempty"`
	// Counts are the changes by action.
	Counts map[domain.LadoKnowledgeGardenAction]int `json:"counts,omitempty"`
	// HasReport says .lado/garden/<id>.json holds what the run changed.
	HasReport bool `json:"hasReport,omitempty"`
}

// active reports whether the run has not ended.
func (r GardenRun) active() bool {
	return r.State == GardenStateRequested || r.State == GardenStateRunning
}

// GardenReportNote is one note of a run's report: what LADO recorded the
// session did with it and, from the session's report, why. A note the
// session kept has action keep.
type GardenReportNote struct {
	Note   string                           `json:"note"`
	Action domain.LadoKnowledgeGardenAction `json:"action"`
	Into   string                           `json:"into,omitempty"`
	Reason string                           `json:"reason,omitempty"`
	At     time.Time                        `json:"at,omitzero"`
}

// GardenReport is .lado/garden/<run>.json: what one run changed and why.
type GardenReport struct {
	RunID     string    `json:"runId"`
	State     string    `json:"state"`
	SessionID string    `json:"sessionId,omitempty"`
	At        time.Time `json:"at"`
	// Summary is the session's, empty for a failed run.
	Summary string             `json:"summary,omitempty"`
	Notes   []GardenReportNote `json:"notes"`
}

// GardenView is a project's gardener as the app shows it.
type GardenView struct {
	Settings domain.LadoKnowledgeGardenSettings `json:"settings"`
	Active   *GardenRun                         `json:"active,omitempty"`
	// Runs are the finished runs, latest first.
	Runs []GardenRun `json:"runs"`
	// LastReport is the latest run's report that has one.
	LastReport *GardenReport `json:"lastReport,omitempty"`
}

// ActiveGardenRun is a project's run that has not ended.
type ActiveGardenRun struct {
	ProjectID domain.ProjectID
	Run       GardenRun
}

// GardenAgent is the agent a gardener session runs, for the audit log.
type GardenAgent struct {
	Harness string
	Model   string
	Effort  string
}

// gardenFile is .lado/garden.json.
type gardenFile struct {
	// Settings is nil until the owner sets them.
	Settings *domain.LadoKnowledgeGardenSettings `json:"settings,omitempty"`
	Active   *GardenRun                          `json:"active,omitempty"`
	// Runs are the finished runs, latest first.
	Runs []GardenRun `json:"runs,omitempty"`
}

func (g *gardenFile) settings() domain.LadoKnowledgeGardenSettings {
	if g.Settings == nil {
		return domain.DefaultLadoKnowledgeGardenSettings()
	}
	return *g.Settings
}

// lastRequested is when the latest run was requested, zero for none.
func (g *gardenFile) lastRequested() time.Time {
	var last time.Time
	if g.Active != nil {
		last = g.Active.RequestedAt
	}
	for _, r := range g.Runs {
		if r.RequestedAt.After(last) {
			last = r.RequestedAt
		}
	}
	return last
}

// push adds a finished run first and keeps gardenMaxRuns.
func (g *gardenFile) push(r GardenRun) {
	r.Changes = nil
	g.Runs = append([]GardenRun{r}, g.Runs...)
	if len(g.Runs) > gardenMaxRuns {
		g.Runs = g.Runs[:gardenMaxRuns]
	}
}

func (f folder) gardenPath() string      { return filepath.Join(f.metaDir(), "garden.json") }
func (f folder) gardenReportDir() string { return filepath.Join(f.metaDir(), "garden") }
func (f folder) gardenReportPath(run string) string {
	return filepath.Join(f.gardenReportDir(), run+".json")
}

// readGarden reads garden.json. A missing file is the defaults; one LADO
// cannot read is too, with a warning: it holds no one's notes, only run
// history, and the next change writes it anew.
func (s *Service) readGarden(f folder) *gardenFile {
	g := &gardenFile{}
	if _, err := readJSON(f.gardenPath(), g); err != nil {
		s.log.Warn("LADO could not read the knowledge gardener's state; it starts from the defaults", "dir", string(f), "err", err)
		return &gardenFile{}
	}
	return g
}

// saveGarden writes garden.json, creating .lado first.
func saveGarden(f folder, g *gardenFile) error {
	if err := os.MkdirAll(f.metaDir(), 0o700); err != nil {
		return err
	}
	return writeJSON(f.gardenPath(), g)
}

// countChanges counts changes by action.
func countChanges(changes []GardenChange) map[domain.LadoKnowledgeGardenAction]int {
	if len(changes) == 0 {
		return nil
	}
	out := map[domain.LadoKnowledgeGardenAction]int{}
	for _, c := range changes {
		out[c.Action]++
	}
	return out
}

// newGardenRunID is a run id domain.LadoGardenerClientRequestID takes: the
// time and a random suffix.
func (s *Service) newGardenRunID() string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return s.now().UTC().Format("20060102T150405") + "-" + hex.EncodeToString(b[:])
}

func cutRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func gardenClosedError(msg string) error {
	return apierr.Conflict(CodeGardenClosed, msg, nil)
}

// gardenInvalid is a settings, trigger or report refusal.
func gardenInvalid(err error) error {
	var ne *domain.LadoKnowledgeNoteError
	details := map[string]any{}
	if errors.As(err, &ne) && ne.Field != "" {
		details["field"] = ne.Field
	}
	return apierr.Invalid(CodeInvalidGarden, err.Error(), details)
}

// GardenSettings returns a project's gardener settings, the defaults until
// the owner sets them.
func (s *Service) GardenSettings(ctx context.Context, projectID domain.ProjectID) (domain.LadoKnowledgeGardenSettings, error) {
	if _, err := s.project(ctx, projectID); err != nil {
		return domain.LadoKnowledgeGardenSettings{}, err
	}
	f := s.folder(projectID)
	unlock := s.lock(projectID)
	g := s.readGarden(f)
	unlock()
	return g.settings(), nil
}

// SetGardenSettings stores a project's gardener settings for the owner
// (actor api). Bounds are domain.LadoKnowledgeGardenSettings.Validate's
// (LADO_KNOWLEDGE_INVALID_GARDEN). A run already requested keeps its cap.
func (s *Service) SetGardenSettings(ctx context.Context, projectID domain.ProjectID, settings domain.LadoKnowledgeGardenSettings) (domain.LadoKnowledgeGardenSettings, error) {
	if err := settings.Validate(); err != nil {
		return domain.LadoKnowledgeGardenSettings{}, gardenInvalid(err)
	}
	p, err := s.project(ctx, projectID)
	if err != nil {
		return domain.LadoKnowledgeGardenSettings{}, err
	}
	cur := s.identity(ctx, p)
	f := s.folder(projectID)
	unlock := s.lock(projectID)
	from, err := s.setGardenSettingsLocked(f, cur, settings)
	unlock()
	if err != nil {
		return domain.LadoKnowledgeGardenSettings{}, err
	}
	s.audit(ctx, s.event(projectID, "api", AuditGardenSettings, map[string]any{"settings": settings, "from": from}))
	return settings, nil
}

func (s *Service) setGardenSettingsLocked(f folder, cur Owner, settings domain.LadoKnowledgeGardenSettings) (domain.LadoKnowledgeGardenSettings, error) {
	if err := f.ensure(); err != nil {
		return domain.LadoKnowledgeGardenSettings{}, apierr.Internal(CodeFailed, "LADO could not create the knowledge folder")
	}
	if err := s.ownLocked(f, cur); err != nil {
		return domain.LadoKnowledgeGardenSettings{}, err
	}
	g := s.readGarden(f)
	from := g.settings()
	g.Settings = &settings
	if err := saveGarden(f, g); err != nil {
		return domain.LadoKnowledgeGardenSettings{}, apierr.Internal(CodeFailed, "LADO could not save the gardener settings")
	}
	return from, nil
}

// Garden returns a project's gardener: settings, the active run, the
// finished runs and the latest report.
func (s *Service) Garden(ctx context.Context, projectID domain.ProjectID) (GardenView, error) {
	if _, err := s.project(ctx, projectID); err != nil {
		return GardenView{}, err
	}
	f := s.folder(projectID)
	unlock := s.lock(projectID)
	defer unlock()
	g := s.readGarden(f)
	view := GardenView{Settings: g.settings(), Active: g.Active, Runs: g.Runs}
	if view.Runs == nil {
		view.Runs = []GardenRun{}
	}
	for _, r := range g.Runs {
		if !r.HasReport {
			continue
		}
		var rep GardenReport
		ok, err := readJSONLimit(f.gardenReportPath(r.ID), &rep, gardenReportMaxReadBytes)
		if err != nil {
			s.log.Warn("LADO could not read a knowledge gardener report", "project", projectID, "run", r.ID, "err", err)
		}
		if ok && err == nil {
			view.LastReport = &rep
		}
		break
	}
	return view, nil
}

// GardenDue reports whether a project's gardener should run now, and why:
// it is on, no run is active, the last run was requested at least
// MinIntervalHours ago, and the notes reach NoteThreshold
// (note_count), the notes needing checking reach StaleCount (stale_count,
// only where LADO compares with the base branch) or the session index is
// cut (index_overflow, when IndexOverflow is on). A folder of another
// repository is never due.
func (s *Service) GardenDue(ctx context.Context, projectID domain.ProjectID) (string, bool, error) {
	p, err := s.project(ctx, projectID)
	if err != nil {
		return "", false, err
	}
	f := s.folder(projectID)
	unlock := s.lock(projectID)
	g := s.readGarden(f)
	unlock()
	set := g.settings()
	if !set.Enabled || g.Active != nil {
		return "", false, nil
	}
	if last := g.lastRequested(); !last.IsZero() && s.now().Before(last.Add(set.MinInterval())) {
		return "", false, nil
	}
	sv, err := s.survey(ctx, p)
	if err != nil {
		return "", false, err
	}
	if sv.foreign {
		return "", false, nil
	}
	switch {
	case sv.count >= set.NoteThreshold():
		return GardenTriggerNoteCount, true, nil
	case sv.compared && sv.stale() >= set.StaleCount:
		return GardenTriggerStaleCount, true, nil
	case set.IndexOverflow && sv.truncated:
		return GardenTriggerIndexOverflow, true, nil
	}
	return "", false, nil
}

// RequestGardenRun requests a gardener run of a project for trigger (one of
// GardenTriggers; manual is the owner's, from the app). An active run is
// returned as it is. When the work list (GardenWorklist) is empty no
// session is needed: the run ends at once as nothing_to_do, which only moves
// the last run's time. A folder of another repository is
// LADO_KNOWLEDGE_FOREIGN, a project not in LADO mode
// LADO_KNOWLEDGE_NOT_LADO_PROJECT.
func (s *Service) RequestGardenRun(ctx context.Context, projectID domain.ProjectID, trigger string) (GardenRun, error) {
	if !slices.Contains(GardenTriggers, trigger) {
		return GardenRun{}, apierr.Invalid(CodeInvalidGarden, "trigger is one of "+strings.Join(GardenTriggers, ", ")+".", map[string]any{"field": "trigger"})
	}
	p, err := s.project(ctx, projectID)
	if err != nil {
		return GardenRun{}, err
	}
	// A gardener of a project not in LADO mode could write nothing (writer),
	// and its run would wait for its session until the mode came back,
	// holding every other project's runs: refuse it up front.
	settings, err := s.store.LadoProjectSettings(ctx, projectID)
	if err != nil {
		return GardenRun{}, apierr.Internal(CodeFailed, "LADO could not read the project's settings")
	}
	if !settings.LadoMode {
		return GardenRun{}, apierr.Conflict(CodeNotLadoProject, "Only a LADO mode project's knowledge is tidied. Turn LADO mode on first.", nil)
	}
	sv, err := s.survey(ctx, p)
	if err != nil {
		return GardenRun{}, err
	}
	if sv.foreign {
		return GardenRun{}, foreignError(sv.owner)
	}
	worklist := renderGardenWorklist(sv)
	cur := s.identity(ctx, p)
	f := s.folder(projectID)

	unlock := s.lock(projectID)
	run, created, err := s.requestGardenRunLocked(f, cur, trigger, worklist == "")
	unlock()
	if err != nil || !created {
		return run, err
	}
	actor := actorLADO
	if trigger == GardenTriggerManual {
		actor = "api"
	}
	s.audit(ctx, s.event(projectID, actor, AuditGardenRequested, map[string]any{
		"runId": run.ID, "trigger": trigger, "state": run.State, "maxChanges": run.MaxChanges,
	}))
	return run, nil
}

func (s *Service) requestGardenRunLocked(f folder, cur Owner, trigger string, nothingToDo bool) (GardenRun, bool, error) {
	if err := f.ensure(); err != nil {
		return GardenRun{}, false, apierr.Internal(CodeFailed, "LADO could not create the knowledge folder")
	}
	if err := s.ownLocked(f, cur); err != nil {
		return GardenRun{}, false, err
	}
	g := s.readGarden(f)
	if g.Active != nil {
		return *g.Active, false, nil
	}
	now := s.now().UTC()
	run := GardenRun{ID: s.newGardenRunID(), Trigger: trigger, State: GardenStateRequested, RequestedAt: now, MaxChanges: g.settings().MaxChanges}
	if nothingToDo {
		run.State, run.EndedAt = GardenStateNothingToDo, now
		g.push(run)
	} else {
		g.Active = &run
	}
	if err := saveGarden(f, g); err != nil {
		return GardenRun{}, false, apierr.Internal(CodeFailed, "LADO could not save the gardener's state")
	}
	return run, true, nil
}

// activeRunLocked reads garden.json and returns it with its active run when
// that is runID.
func (s *Service) activeRunLocked(f folder, runID string) (*gardenFile, *GardenRun) {
	g := s.readGarden(f)
	if g.Active == nil || g.Active.ID != runID {
		return g, nil
	}
	return g, g.Active
}

// BeginGardenAttempt counts one more attempt to start the run's session and
// returns its number, which the session's client request id carries. Only
// a run without a session yet takes one.
func (s *Service) BeginGardenAttempt(ctx context.Context, projectID domain.ProjectID, runID string) (int, error) {
	if _, err := s.project(ctx, projectID); err != nil {
		return 0, err
	}
	f := s.folder(projectID)
	unlock := s.lock(projectID)
	defer unlock()
	g, run := s.activeRunLocked(f, runID)
	switch {
	case run == nil:
		return 0, gardenClosedError("The gardener run " + runID + " is not active.")
	case run.SessionID != "":
		return 0, apierr.Conflict(CodeGardenClosed, "The gardener run "+runID+" has its session already.", map[string]any{"sessionId": run.SessionID})
	}
	run.Attempts++
	if err := saveGarden(f, g); err != nil {
		return 0, apierr.Internal(CodeFailed, "LADO could not save the gardener's state")
	}
	return run.Attempts, nil
}

// SetGardenWaiting records why the loop does not start the run's session
// now (a full memory, an account limit, no agent); empty clears it.
func (s *Service) SetGardenWaiting(ctx context.Context, projectID domain.ProjectID, runID, reason string) error {
	if _, err := s.project(ctx, projectID); err != nil {
		return err
	}
	reason = cutRunes(reason, gardenDetailMaxRunes)
	f := s.folder(projectID)
	unlock := s.lock(projectID)
	defer unlock()
	g, run := s.activeRunLocked(f, runID)
	if run == nil {
		return gardenClosedError("The gardener run " + runID + " is not active.")
	}
	if run.WaitingReason == reason {
		return nil
	}
	run.WaitingReason = reason
	if err := saveGarden(f, g); err != nil {
		return apierr.Internal(CodeFailed, "LADO could not save the gardener's state")
	}
	return nil
}

// GardenSpawnGranted reports whether the project's active run is starting
// its session at that attempt: the worker gate grants a gardener's spawn
// only then.
func (s *Service) GardenSpawnGranted(ctx context.Context, projectID, runID string, attempt int) (bool, error) {
	if !validProjectID(projectID) {
		return false, nil
	}
	f := s.folder(domain.ProjectID(projectID))
	unlock := s.lock(domain.ProjectID(projectID))
	defer unlock()
	_, run := s.activeRunLocked(f, runID)
	return run != nil && run.SessionID == "" && run.Attempts == attempt && attempt > 0, nil
}

// StartGardenRun records the session the run started, by the agent it runs.
// It is idempotent for the same session.
func (s *Service) StartGardenRun(ctx context.Context, projectID domain.ProjectID, runID string, sessionID domain.SessionID, agent GardenAgent) error {
	if _, err := s.project(ctx, projectID); err != nil {
		return err
	}
	if sessionID == "" {
		return apierr.Invalid(CodeInvalidGarden, "sessionId is required.", map[string]any{"field": "sessionId"})
	}
	f := s.folder(projectID)
	unlock := s.lock(projectID)
	run, started, err := s.startGardenRunLocked(f, runID, sessionID)
	unlock()
	if err != nil || !started {
		return err
	}
	s.audit(ctx, s.event(projectID, actorLADO, AuditGardenStarted, map[string]any{
		"runId": run.ID, "trigger": run.Trigger, "sessionId": string(sessionID), "attempt": run.Attempts, "maxChanges": run.MaxChanges,
		"harness": agent.Harness, "model": agent.Model, "effort": agent.Effort,
	}))
	return nil
}

func (s *Service) startGardenRunLocked(f folder, runID string, sessionID domain.SessionID) (GardenRun, bool, error) {
	g, run := s.activeRunLocked(f, runID)
	switch {
	case run == nil:
		return GardenRun{}, false, gardenClosedError("The gardener run " + runID + " is not active.")
	case run.SessionID != "" && run.SessionID != string(sessionID):
		return GardenRun{}, false, apierr.Conflict(CodeGardenClosed, "The gardener run "+runID+" has another session.", map[string]any{"sessionId": run.SessionID})
	case run.SessionID == string(sessionID) && !run.StartedAt.IsZero():
		return *run, false, nil
	}
	run.SessionID, run.StartedAt, run.State, run.WaitingReason = string(sessionID), s.now().UTC(), GardenStateRunning, ""
	if err := saveGarden(f, g); err != nil {
		return GardenRun{}, false, apierr.Internal(CodeFailed, "LADO could not save the gardener's state")
	}
	return *run, true, nil
}

// FailGardenRun ends the run without a report: code says why (such as
// spawn_failed, timed_out, ended_without_report, no_report), detail more.
// The changes its session made stay, and the run's report file lists them.
// A run that already ended is left as it is.
func (s *Service) FailGardenRun(ctx context.Context, projectID domain.ProjectID, runID, code, detail string) error {
	if _, err := s.project(ctx, projectID); err != nil {
		return err
	}
	code, detail = cutRunes(code, 64), cutRunes(detail, gardenDetailMaxRunes)
	f := s.folder(projectID)
	unlock := s.lock(projectID)
	run, ended, err := s.failGardenRunLocked(f, runID, code, detail)
	unlock()
	if err != nil || !ended {
		return err
	}
	s.audit(ctx, s.event(projectID, actorLADO, AuditGardenFailed, map[string]any{
		"runId": run.ID, "trigger": run.Trigger, "sessionId": run.SessionID, "attempts": run.Attempts,
		"failureCode": code, "failureDetail": detail, "counts": run.Counts,
	}))
	return nil
}

func (s *Service) failGardenRunLocked(f folder, runID, code, detail string) (GardenRun, bool, error) {
	g, run := s.activeRunLocked(f, runID)
	if run == nil {
		return GardenRun{}, false, nil
	}
	ended := *run
	ended.State, ended.EndedAt, ended.FailureCode, ended.FailureDetail = GardenStateFailed, s.now().UTC(), code, detail
	ended.Counts, ended.Changes = countChanges(run.Changes), nil
	if len(run.Changes) > 0 {
		rep := GardenReport{RunID: run.ID, State: GardenStateFailed, SessionID: run.SessionID, At: ended.EndedAt, Notes: reportNotes(run.Changes, nil)}
		if err := s.saveGardenReport(f, rep); err != nil {
			s.log.Warn("LADO could not save what a failed gardener run changed", "dir", string(f), "run", runID, "err", err)
		} else {
			ended.HasReport = true
		}
	}
	g.Active = nil
	g.push(ended)
	if err := saveGarden(f, g); err != nil {
		return GardenRun{}, false, apierr.Internal(CodeFailed, "LADO could not save the gardener's state")
	}
	s.pruneGardenReports(f, g)
	return ended, true, nil
}

// FinishGardenRun takes the report a gardener session submits
// (domain.ParseLadoKnowledgeGardenReport) and ends its run as done. The
// counts are the changes LADO recorded; each note's reason comes from the
// report. Only the session of the project's active run reports
// (LADO_KNOWLEDGE_GARDEN_CLOSED otherwise).
func (s *Service) FinishGardenRun(ctx context.Context, sessionID domain.SessionID, content []byte) (GardenRun, error) {
	rec, p, err := s.writer(ctx, sessionID)
	if err != nil {
		return GardenRun{}, err
	}
	g := gardenerOf(rec)
	if g == nil || string(g.project) != p.ID {
		return GardenRun{}, gardenClosedError("Only the knowledge gardener of an active run submits a garden report.")
	}
	report, err := domain.ParseLadoKnowledgeGardenReport(content)
	if err != nil {
		return GardenRun{}, gardenInvalid(err)
	}
	projectID := domain.ProjectID(p.ID)
	f := s.folder(projectID)
	unlock := s.lock(projectID)
	run, rep, err := s.finishGardenRunLocked(f, g, report)
	unlock()
	if err != nil {
		return GardenRun{}, err
	}
	notes := make([]map[string]any, 0, len(rep.Notes))
	for _, n := range rep.Notes {
		if n.Action == domain.LadoGardenKeep {
			continue
		}
		notes = append(notes, map[string]any{"note": n.Note, "action": string(n.Action), "into": n.Into, "reason": n.Reason})
	}
	s.audit(ctx, s.event(projectID, "session:"+string(sessionID), AuditGardenFinished, map[string]any{
		"runId": run.ID, "trigger": run.Trigger, "sessionId": string(sessionID), "summary": report.Summary,
		"counts": run.Counts, "notes": notes,
	}))
	return run, nil
}

func (s *Service) finishGardenRunLocked(f folder, g *gardenerRef, report domain.LadoKnowledgeGardenReport) (GardenRun, GardenReport, error) {
	gf, run, err := s.gardenerRunLocked(f, g)
	if err != nil {
		return GardenRun{}, GardenReport{}, err
	}
	now := s.now().UTC()
	rep := GardenReport{RunID: run.ID, State: GardenStateDone, SessionID: g.session, At: now, Summary: report.Summary, Notes: reportNotes(run.Changes, report.Changes)}
	ended := *run
	ended.State, ended.EndedAt, ended.SessionID = GardenStateDone, now, g.session
	if ended.StartedAt.IsZero() {
		ended.StartedAt = now
	}
	ended.Counts, ended.Changes = countChanges(run.Changes), nil
	if err := s.saveGardenReport(f, rep); err != nil {
		s.log.Warn("LADO could not save a knowledge gardener report", "dir", string(f), "run", run.ID, "err", err)
		return GardenRun{}, GardenReport{}, apierr.Internal(CodeFailed, "LADO could not save the report")
	}
	ended.HasReport = true
	gf.Active = nil
	gf.push(ended)
	if err := saveGarden(f, gf); err != nil {
		return GardenRun{}, GardenReport{}, apierr.Internal(CodeFailed, "LADO could not save the gardener's state")
	}
	s.pruneGardenReports(f, gf)
	return ended, rep, nil
}

// reportNotes pairs each change LADO recorded with the report's reason for
// that note (the same action first), then adds the notes the report kept.
func reportNotes(changes []GardenChange, reported []domain.LadoKnowledgeGardenReportChange) []GardenReportNote {
	reason := func(slug string, action domain.LadoKnowledgeGardenAction) string {
		fallback := ""
		for _, r := range reported {
			if r.Note != slug {
				continue
			}
			if r.Action == action {
				return r.Reason
			}
			if fallback == "" {
				fallback = r.Reason
			}
		}
		return fallback
	}
	out := make([]GardenReportNote, 0, len(changes))
	changed := map[string]bool{}
	for _, c := range changes {
		out = append(out, GardenReportNote{Note: c.Slug, Action: c.Action, Into: c.Into, Reason: reason(c.Slug, c.Action), At: c.At})
		changed[c.Slug] = true
	}
	for _, r := range reported {
		if r.Action == domain.LadoGardenKeep && !changed[r.Note] {
			out = append(out, GardenReportNote{Note: r.Note, Action: domain.LadoGardenKeep, Reason: r.Reason})
			changed[r.Note] = true
		}
	}
	return out
}

func (s *Service) saveGardenReport(f folder, rep GardenReport) error {
	if err := os.MkdirAll(f.gardenReportDir(), 0o700); err != nil {
		return err
	}
	return writeJSON(f.gardenReportPath(rep.RunID), rep)
}

// pruneGardenReports deletes the report files of runs garden.json no longer
// keeps, so at most gardenMaxRuns stay.
func (s *Service) pruneGardenReports(f folder, g *gardenFile) {
	entries, err := os.ReadDir(f.gardenReportDir())
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.log.Warn("LADO could not list the knowledge gardener reports", "dir", string(f), "err", err)
		}
		return
	}
	keep := map[string]bool{}
	for _, r := range g.Runs {
		if r.HasReport {
			keep[r.ID+".json"] = true
		}
	}
	for _, e := range entries {
		if keep[e.Name()] || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if err := os.Remove(filepath.Join(f.gardenReportDir(), e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.log.Warn("LADO could not delete an old knowledge gardener report", "dir", string(f), "file", e.Name(), "err", err)
		}
	}
}

// ActiveGardenRuns lists the runs not ended of every active project, for
// the loop to go on with after a restart.
func (s *Service) ActiveGardenRuns(ctx context.Context) ([]ActiveGardenRun, error) {
	projects, err := s.store.ListProjects(ctx)
	if err != nil {
		return nil, apierr.Internal(CodeFailed, "LADO could not list the projects")
	}
	var out []ActiveGardenRun
	for _, p := range projects {
		id := domain.ProjectID(p.ID)
		if !validProjectID(p.ID) {
			continue
		}
		f := s.folder(id)
		if _, err := os.Lstat(f.gardenPath()); err != nil {
			continue
		}
		unlock := s.lock(id)
		g := s.readGarden(f)
		unlock()
		if g.Active != nil && g.Active.active() {
			out = append(out, ActiveGardenRun{ProjectID: id, Run: *g.Active})
		}
	}
	slices.SortFunc(out, func(a, b ActiveGardenRun) int { return strings.Compare(string(a.ProjectID), string(b.ProjectID)) })
	return out, nil
}

// gardenerRef is a gardener session as its client request id names it.
type gardenerRef struct {
	project domain.ProjectID
	run     string
	attempt int
	session string
}

// gardenerOf is the gardener a session is, nil for any other session.
func gardenerOf(rec domain.SessionRecord) *gardenerRef {
	project, run, attempt, ok := domain.ParseLadoGardenerClientRequestID(rec.ClientRequestID)
	if !ok {
		return nil
	}
	return &gardenerRef{project: project, run: run, attempt: attempt, session: string(rec.ID)}
}

// gardenerRunLocked returns garden.json and the active run the gardener
// session works for. A session of another run, of an ended run, or of
// another attempt is LADO_KNOWLEDGE_GARDEN_CLOSED. A session LADO has not
// recorded yet (StartGardenRun comes after the spawn) is the run's when its
// attempt is the run's latest.
func (s *Service) gardenerRunLocked(f folder, g *gardenerRef) (*gardenFile, *GardenRun, error) {
	gf, run := s.activeRunLocked(f, g.run)
	switch {
	case run == nil, string(g.project) != filepath.Base(string(f)):
		return nil, nil, gardenClosedError("This gardener run has ended; LADO takes no more changes from it. Stop.")
	case run.SessionID != "" && run.SessionID != g.session,
		run.SessionID == "" && run.Attempts != g.attempt:
		return nil, nil, gardenClosedError("This session is not the gardener of the active run; LADO takes no changes from it. Stop.")
	}
	return gf, run, nil
}

// gardenCheckLocked checks a gardener session may make n more changes: its
// run is active (LADO_KNOWLEDGE_GARDEN_CLOSED) and stays within its cap
// (LADO_KNOWLEDGE_GARDEN_LIMIT). It returns what gardenRecordLocked needs.
func (s *Service) gardenCheckLocked(f folder, g *gardenerRef, n int) (*gardenFile, error) {
	gf, run, err := s.gardenerRunLocked(f, g)
	if err != nil {
		return nil, err
	}
	if len(run.Changes)+n > run.MaxChanges {
		return nil, apierr.Conflict(CodeGardenLimit,
			fmt.Sprintf("This run may change %d notes and has changed %d; this change needs %d more. Change nothing more and submit your garden report.",
				run.MaxChanges, len(run.Changes), n),
			map[string]any{"maxChanges": run.MaxChanges, "changes": len(run.Changes), "needed": n})
	}
	return gf, nil
}

// gardenRecordLocked adds the changes to the gardener's run. The change is
// on disk already, so a failure to save is logged.
func (s *Service) gardenRecordLocked(f folder, g *gardenerRef, gf *gardenFile, changes []GardenChange) {
	run := gf.Active
	if run.SessionID == "" {
		run.SessionID = g.session
	}
	now := s.now().UTC()
	for i := range changes {
		changes[i].At = now
	}
	run.Changes = append(run.Changes, changes...)
	run.Counts = countChanges(run.Changes)
	if err := saveGarden(f, gf); err != nil {
		s.log.Warn("LADO could not record a knowledge gardener's change", "dir", string(f), "run", run.ID, "err", err)
	}
}

// gardenGuarded runs change, which makes n changes, for session g under the
// project's lock the caller holds: for a gardener it checks the run first
// and records the changes after. Any other session runs change as it is.
func gardenGuarded[T any](s *Service, f folder, g *gardenerRef, n int, change func() (T, []domain.LadoAuditEvent, error), changes func(T) []GardenChange) (T, []domain.LadoAuditEvent, error) {
	if g == nil {
		return change()
	}
	gf, err := s.gardenCheckLocked(f, g, n)
	if err != nil {
		var zero T
		return zero, nil, err
	}
	out, events, err := change()
	if err != nil {
		return out, events, err
	}
	s.gardenRecordLocked(f, g, gf, changes(out))
	return out, events, nil
}

// one is the change list of one note.
func one(slug string, action domain.LadoKnowledgeGardenAction) []GardenChange {
	return []GardenChange{{Slug: slug, Action: action}}
}
