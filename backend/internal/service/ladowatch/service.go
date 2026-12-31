// Package ladowatch watches LADO's running workers (issue #42, plan steps
// 12–15): it finds a worker that stopped at its account's usage limit and
// resumes it once the limit resets, finds a worker that went quiet without a
// report and nudges it once, and tells the dispatcher and the plan workers
// which accounts are at their limit, so no new worker starts on one.
//
// LADO sends a worker only its three fixed messages
// (domain.LadoWakeLimitResumeText, domain.LadoWakeStallNudgeText and, to a
// worker the daemon started again after a reboot, domain.LadoWakeRestartResumeText,
// restart.go), only while the worker rests between turns, never in answer to a question it
// asked the owner, at most LadoWakeMaxResumes and LadoWakeMaxNudges times a
// session, and only in a project that lets it. Every message is audited and
// raises an alert.
//
// The daemon's one-minute watch loop runs Tick: the compaction counter first
// (plan decision 10), then the limits, then the restarts, then the stalls.
package ladowatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// Store reads LADO's running executions and their tasks, and keeps what LADO
// watches of each session, the accounts at their limit, the alerts and the
// audit log.
type Store interface {
	LiveLadoExecutions(ctx context.Context) ([]domain.LadoExecution, error)
	LadoExecution(ctx context.Context, sessionID domain.SessionID) (domain.LadoExecution, bool, error)
	LadoTask(ctx context.Context, id domain.LadoTaskID) (domain.LadoTask, bool, error)
	LatestSessionReportAt(ctx context.Context, sessionID domain.SessionID) (domain.ReportState, time.Time, bool, error)
	LadoEffectiveWatchSettings(ctx context.Context, project domain.ProjectID) (domain.LadoWatchSettings, error)
	// LadoSessionBackground is what AO last heard of a session's live
	// background tasks; ok is false when it does not know (LADO fork).
	LadoSessionBackground(ctx context.Context, id domain.SessionID) (domain.SessionBackgroundTasks, bool, error)

	EnsureLadoSessionWatch(ctx context.Context, session domain.SessionID, task domain.LadoTaskID, at time.Time) (bool, error)
	LadoSessionWatch(ctx context.Context, session domain.SessionID) (domain.LadoSessionWatch, bool, error)
	SetLadoSessionWatchLimit(ctx context.Context, session domain.SessionID, l domain.LadoWatchLimit, at time.Time) (bool, error)
	SetLadoSessionWatchStall(ctx context.Context, session domain.SessionID, st domain.LadoWatchStall, at time.Time) (bool, error)

	RecordLadoAccountLimit(ctx context.Context, l domain.LadoAccountLimit) error
	// MarkLadoAccountLimitReleased releases a limit not yet released; of
	// callers racing to release it only one gets true.
	MarkLadoAccountLimitReleased(ctx context.Context, key string, reason domain.LadoLimitReleaseReason, at time.Time) (bool, error)
	SetLadoAccountLimitReleasedWaiting(ctx context.Context, key string, waiting int) error
	// CountLadoAccountLimitedWaits counts what waits now on an account's
	// limit, of every project and provider.
	CountLadoAccountLimitedWaits(ctx context.Context) (int, error)
	LadoAccountLimit(ctx context.Context, key string) (domain.LadoAccountLimit, bool, error)
	ListLadoAccountLimits(ctx context.Context) ([]domain.LadoAccountLimit, error)
	// GetAgentAccountDefault is the account a provider's new sessions start
	// on; ok is false when they start on the computer's own login.
	GetAgentAccountDefault(ctx context.Context, p domain.AgentAccountProvider) (string, bool, error)

	AddLadoAlert(ctx context.Context, a domain.LadoAlert) (domain.LadoAlertID, bool, error)
	// ListLadoAlertsByTask reads a task's alerts, newest first; the
	// delivery alert reads which runs it told (delivery.go).
	ListLadoAlertsByTask(ctx context.Context, task domain.LadoTaskID) ([]domain.LadoAlert, error)
	AppendLadoAuditEvent(ctx context.Context, ev domain.LadoAuditEvent) (domain.LadoAuditEvent, error)

	// ListLadoModeProjectIDs and AddLadoOrchestratorNotice tell every LADO
	// mode project's orchestrator when an account's limit holds and lifts.
	ListLadoModeProjectIDs(ctx context.Context) ([]domain.ProjectID, error)
	AddLadoOrchestratorNotice(ctx context.Context, n domain.LadoOrchestratorNotice) (bool, error)
}

// BackgroundReader reads a worker's live background work from its
// conversation file and the process table, and records the reading
// (*ladobackground.Reader); ok is false without a readable file.
type BackgroundReader interface {
	Read(ctx context.Context, id domain.SessionID, now time.Time) (domain.SessionBackgroundTasks, bool, error)
}

// Sessions reads AO's sessions: their agent, activity and whether they ended.
type Sessions interface {
	Session(ctx context.Context, id domain.SessionID) (domain.SessionRecord, bool, error)
}

// Conversations reads a Chat session's conversation: AO's conversation
// store implements it.
type Conversations interface {
	ConversationForSession(ctx context.Context, session domain.SessionID) (domain.ConversationRecord, error)
	// LatestConversationTurn is the conversation's newest turn, queued ones
	// included; domain.ErrNoConversationTurn when it has none.
	LatestConversationTurn(ctx context.Context, conversationID string) (domain.ConversationTurn, error)
	// LatestPromptedConversationTurn is LatestConversationTurn without the
	// turns the provider opened on its own, those whose provider turn id
	// starts with providerInitiatedPrefix (issue #6);
	// domain.ErrNoConversationTurn when it has none.
	LatestPromptedConversationTurn(ctx context.Context, conversationID, providerInitiatedPrefix string) (domain.ConversationTurn, error)
}

// Accounts tells which agent account a session runs on
// (*agentaccounts.Service).
type Accounts interface {
	SessionAccountID(ctx context.Context, id domain.SessionID, harness domain.AgentHarness) (string, error)
}

// Identities reads the fingerprint of the login an account runs on
// (*agentaccounts.Service): "sha256:<hex>", or "" when LADO cannot tell the
// login from another.
type Identities interface {
	AccountFingerprint(ctx context.Context, accountID string) (string, error)
}

// Messenger delivers a message from the daemon to a worker session.
type Messenger interface {
	Send(ctx context.Context, id domain.SessionID, message string) error
}

// CompactCounter counts the compactions of the sessions of LADO's open
// tasks (ladousage.Service.CountCompactions).
type CompactCounter interface {
	CountCompactions(ctx context.Context) error
}

// Deps wires a Service.
type Deps struct {
	Store         Store
	Sessions      Sessions
	Conversations Conversations
	// Accounts tells a session's account; nil takes every session to run on
	// the computer's own login.
	Accounts Accounts
	// Identities reads which login an account key runs on, so a limit
	// recorded on one login lifts once the key runs on another; nil records
	// and checks no login.
	Identities Identities
	// Messenger sends the wake messages; nil sends none, and the watch only
	// records and alerts.
	Messenger Messenger
	// CompactCounter runs first on every tick; nil counts nothing.
	CompactCounter CompactCounter
	// Notifier tells the owner a worker waits on them; nil tells nothing.
	Notifier Notifier
	// Background reads a worker's background work from its conversation
	// file when its bridge cannot report it; nil reads nothing.
	Background BackgroundReader
	// HeavyRuns tells how long a worker waited for its heavy run turns
	// (#118, ladoheavy.Board): the stall and the background limit leave the
	// wait out. Nil leaves nothing out.
	HeavyRuns HeavyRuns
	// Clock stamps changes; nil uses time.Now.
	Clock func() time.Time
	// Local is the time zone a Codex reset time is read in; nil uses
	// time.Local.
	Local *time.Location
	Log   *slog.Logger
}

// HeavyRuns reads how long a session waited, after since, for its turns to
// run heavy builds and tests across the computer (#118), overlapping waits
// counted once and one going on now up to now. The time it holds a turn is
// not a wait.
type HeavyRuns interface {
	WaitedSince(session domain.SessionID, since time.Time) time.Duration
}

// Service watches the running workers.
type Service struct {
	deps Deps

	mu sync.Mutex
	// checks is the last read of each limited key's login.
	checks map[string]*identityCheck
	// awaiting is the turn of each worker the owner was told waits on them,
	// and visited the workers this process watched once.
	awaiting map[domain.SessionID]string
	visited  map[domain.SessionID]bool
	// restarts are the workers the daemon started again at its start with
	// their turn cut off, and when it did (restart.go).
	restarts map[domain.SessionID]time.Time
}

// New returns a Service.
func New(deps Deps) *Service {
	if deps.Clock == nil {
		deps.Clock = time.Now
	}
	if deps.Local == nil {
		deps.Local = time.Local
	}
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	return &Service{
		deps: deps, checks: map[string]*identityCheck{}, awaiting: map[domain.SessionID]string{}, visited: map[domain.SessionID]bool{},
		restarts: map[domain.SessionID]time.Time{},
	}
}

// Tick counts the compactions, releases the account limits whose reset
// passed or whose key now runs on another login, then watches each running worker: its usage limit first and its
// stall after (plan decision 6: a worker at its limit is not stalled). A
// session that cannot be read is logged and left for the next tick; the
// error is the context's or the reads every session needs.
func (s *Service) Tick(ctx context.Context) error {
	if s.deps.CompactCounter != nil {
		if err := s.deps.CompactCounter.CountCompactions(ctx); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.deps.Log.Warn("LADO could not count compactions", "err", err)
		}
	}
	now := s.deps.Clock().UTC()
	var problems []error
	if err := s.releaseLimits(ctx, now); err != nil {
		problems = append(problems, err)
	}
	execs, err := s.deps.Store.LiveLadoExecutions(ctx)
	if err != nil {
		return errors.Join(append(problems, fmt.Errorf("list the running LADO workers: %w", err))...)
	}
	pass := &tickPass{settings: map[domain.ProjectID]domain.LadoWatchSettings{}, tasks: map[domain.LadoTaskID]domain.LadoTask{}}
	for _, exec := range execs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.watch(ctx, pass, exec, now); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.deps.Log.Warn("LADO could not watch a worker", "task", exec.TaskID, "session", exec.SessionID, "err", err)
		}
	}
	s.expireRestarts(now)
	return errors.Join(problems...)
}

// tickPass caches what one tick reads of each task and project.
type tickPass struct {
	settings map[domain.ProjectID]domain.LadoWatchSettings
	tasks    map[domain.LadoTaskID]domain.LadoTask
}

// LaunchAccountLimit returns the usage limit of the account a new session of
// harness would start on, when one holds at now: the provider's default
// account, or the computer's own login without one. ok is false for a
// harness without accounts and for an account without a limit. A limit
// whose key now runs on another login than the one it was recorded with is
// released here (accountChanged). The dispatcher and the plan workers hold new
// workers while it holds (plan step 15).
func (s *Service) LaunchAccountLimit(ctx context.Context, harness domain.AgentHarness, now time.Time) (domain.LadoAccountLimit, bool, error) {
	p, ok := domain.AgentAccountProviderFor(harness)
	if !ok {
		return domain.LadoAccountLimit{}, false, nil
	}
	id, found, err := s.deps.Store.GetAgentAccountDefault(ctx, p)
	if err != nil {
		return domain.LadoAccountLimit{}, false, fmt.Errorf("read the default %s account: %w", p, err)
	}
	if !found {
		id = ""
	}
	key, ok := domain.LadoAccountKey(harness, id)
	if !ok {
		return domain.LadoAccountLimit{}, false, nil
	}
	l, ok, err := s.deps.Store.LadoAccountLimit(ctx, key)
	if err != nil || !ok || !l.Active(now) {
		return domain.LadoAccountLimit{}, false, err
	}
	if s.accountChanged(ctx, l, now) {
		return domain.LadoAccountLimit{}, false, nil
	}
	return l, true, nil
}

// worker is what one tick knows of a running worker.
type worker struct {
	exec     domain.LadoExecution
	task     domain.LadoTask
	settings domain.LadoWatchSettings
	session  domain.SessionRecord
	// turn is the session's newest prompted turn, the turns the provider
	// opened on its own left out: LADO tells the usage limit and the owner's
	// Stop by it. hasTurn is false when it has none or its conversation could
	// not be read.
	turn    domain.ConversationTurn
	hasTurn bool
	// lastTurn is the session's newest turn, the provider's own included
	// (issue #6: a Claude Code task-notification cycle opens one): LADO tells
	// whether the worker rests and since when it is quiet by it. hasLastTurn
	// is false when it has none or its conversation could not be read.
	lastTurn    domain.ConversationTurn
	hasLastTurn bool
	watch       domain.LadoSessionWatch
	// report is the session's last report state, "" without one, and
	// reportAt when it was made.
	report   domain.ReportState
	reportAt time.Time
	// background is the session's live background tasks, when AO knows them.
	background domain.SessionBackgroundTasks
}

// resting reports whether the worker finished its turn and waits: AO shows it
// idle or at its prompt, and its newest turn, queued ones and the provider's
// own included, is over, and so is its newest prompted turn. A conversation
// LADO could not read is not resting.
func (w worker) resting() bool {
	state := w.session.Activity.State
	if state != domain.ActivityIdle && state != domain.ActivityWaitingInput {
		return false
	}
	// A prompted turn that is not over yet, though asked for before a later
	// provider turn, still waits to run.
	return w.hasLastTurn && w.lastTurn.State.Terminal() && (!w.hasTurn || w.turn.State.Terminal())
}

// onBackground reports whether the worker rests on background work it
// started (a background shell, Monitor or subagent still runs): it waits on
// that work, not on its owner, and is not stalled.
func (w worker) onBackground() bool {
	return w.resting() && w.background.Running()
}

// ownerStopped reports whether the owner stopped the worker: its newest
// prompted turn was stopped or withdrawn (the owner pressed Stop in Chat,
// interrupted, or took back a queued turn, cancelled), or its newest turn is
// a provider turn the owner stopped. A provider turn after a stopped prompted
// turn does not undo the stop. LADO does not start such a worker again; it
// only alerts.
func (w worker) ownerStopped() bool {
	if w.hasTurn && (w.turn.State == domain.TurnStateInterrupted || w.turn.State == domain.TurnStateCancelled) {
		return true
	}
	return w.hasLastTurn && w.lastTurn.State == domain.TurnStateInterrupted && ports.IsProviderInitiatedTurn(w.lastTurn.ProviderTurnID)
}

// answering reports whether the worker's last report waits for the owner or
// says it is done; LADO never speaks for the owner.
func (w worker) answering() bool {
	return w.report == domain.ReportNeedsInput || w.report == domain.ReportDone
}

func (s *Service) watch(ctx context.Context, pass *tickPass, exec domain.LadoExecution, now time.Time) error {
	rec, found, err := s.deps.Sessions.Session(ctx, exec.SessionID)
	if err != nil {
		return fmt.Errorf("read the session: %w", err)
	}
	if !found || rec.IsTerminated || rec.Activity.State == domain.ActivityExited {
		s.forgetAwaiting(ctx, exec.SessionID, now)
		return nil
	}
	w := worker{exec: exec, session: rec}
	if w.task, err = s.task(ctx, pass, exec.TaskID); err != nil {
		return err
	}
	if w.settings, err = s.settings(ctx, pass, w.task.ProjectID); err != nil {
		return err
	}
	s.readTurns(ctx, &w)
	state, reportAt, reported, err := s.deps.Store.LatestSessionReportAt(ctx, exec.SessionID)
	if err != nil {
		return fmt.Errorf("read the last report: %w", err)
	}
	if reported {
		w.report, w.reportAt = state, reportAt
	}
	if err := s.readBackground(ctx, &w, now); err != nil {
		return err
	}
	watch, ok, err := s.deps.Store.LadoSessionWatch(ctx, exec.SessionID)
	if err != nil {
		return err
	}
	if !ok {
		// The row is made once; the compaction counter may have made it.
		if _, err := s.deps.Store.EnsureLadoSessionWatch(ctx, exec.SessionID, exec.TaskID, now); err != nil {
			return err
		}
		if watch, ok, err = s.deps.Store.LadoSessionWatch(ctx, exec.SessionID); err != nil {
			return err
		}
		if !ok {
			return errors.New("the session's watch row is gone")
		}
	}
	w.watch = watch
	if err := s.watchLimit(ctx, &w, now); err != nil {
		return fmt.Errorf("watch the usage limit: %w", err)
	}
	if err := s.watchRestart(ctx, &w, now); err != nil {
		return fmt.Errorf("watch the restart: %w", err)
	}
	if err := s.watchStall(ctx, &w, now); err != nil {
		return fmt.Errorf("watch the stall: %w", err)
	}
	s.watchAwaiting(ctx, &w, now)
	return nil
}

// readBackground reads the worker's live background work: the bridge's
// report, or, when the bridge cannot report, the conversation file's.
func (s *Service) readBackground(ctx context.Context, w *worker, now time.Time) error {
	bg, known, err := s.deps.Store.LadoSessionBackground(ctx, w.session.ID)
	if err != nil {
		return fmt.Errorf("read the background tasks: %w", err)
	}
	if (!known || bg.Source == domain.BackgroundSourceTranscript) && s.deps.Background != nil {
		read, ok, err := s.deps.Background.Read(ctx, w.session.ID, now)
		if err != nil {
			s.deps.Log.Debug("LADO could not read a worker's background work", "session", w.session.ID, "err", err)
		} else if ok {
			bg = read
		}
	}
	w.background = bg
	return nil
}

func (s *Service) task(ctx context.Context, pass *tickPass, id domain.LadoTaskID) (domain.LadoTask, error) {
	if task, ok := pass.tasks[id]; ok {
		return task, nil
	}
	task, ok, err := s.deps.Store.LadoTask(ctx, id)
	if err != nil {
		return domain.LadoTask{}, fmt.Errorf("read task %s: %w", id, err)
	}
	if !ok {
		return domain.LadoTask{}, fmt.Errorf("task %s not found", id)
	}
	pass.tasks[id] = task
	return task, nil
}

func (s *Service) settings(ctx context.Context, pass *tickPass, project domain.ProjectID) (domain.LadoWatchSettings, error) {
	if settings, ok := pass.settings[project]; ok {
		return settings, nil
	}
	settings, err := s.deps.Store.LadoEffectiveWatchSettings(ctx, project)
	if err != nil {
		return domain.LadoWatchSettings{}, fmt.Errorf("read the watch settings of %s: %w", project, err)
	}
	pass.settings[project] = settings
	return settings, nil
}

// readTurns reads the worker's newest turn (lastTurn) and its newest prompted
// turn (turn) from the session's conversation. A conversation that has no
// turn, or that could not be read whole, gives neither, which keeps LADO
// quiet; one with only the provider's own turns gives lastTurn alone.
func (s *Service) readTurns(ctx context.Context, w *worker) {
	if s.deps.Conversations == nil {
		return
	}
	session := w.exec.SessionID
	conv, err := s.deps.Conversations.ConversationForSession(ctx, session)
	if err != nil {
		s.deps.Log.Debug("LADO could not read a worker's conversation", "session", session, "err", err)
		return
	}
	last, err := s.deps.Conversations.LatestConversationTurn(ctx, conv.ID)
	if err != nil {
		if !errors.Is(err, domain.ErrNoConversationTurn) {
			s.deps.Log.Debug("LADO could not read a worker's newest turn", "session", session, "err", err)
		}
		return
	}
	prompted, err := s.deps.Conversations.LatestPromptedConversationTurn(ctx, conv.ID, ports.ProviderInitiatedTurnPrefix)
	switch {
	case err == nil:
		w.turn, w.hasTurn = prompted, true
	case errors.Is(err, domain.ErrNoConversationTurn):
		// Only the provider's own turns: no limit or Stop to tell by.
	default:
		s.deps.Log.Debug("LADO could not read a worker's newest prompted turn", "session", session, "err", err)
		return
	}
	w.lastTurn, w.hasLastTurn = last, true
}

// accountKey is the key of the account the worker's session runs on.
func (s *Service) accountKey(ctx context.Context, w worker) (string, bool) {
	accountID := ""
	if s.deps.Accounts != nil {
		id, err := s.deps.Accounts.SessionAccountID(ctx, w.session.ID, w.session.Harness)
		if err != nil {
			s.deps.Log.Warn("LADO could not tell a worker's account", "session", w.session.ID, "err", err)
			return "", false
		}
		accountID = id
	}
	return domain.LadoAccountKey(w.session.Harness, accountID)
}

// send delivers one of LADO's wake messages, and audits it.
func (s *Service) send(ctx context.Context, w worker, kind, text string, now time.Time, payload map[string]any) error {
	if err := s.deps.Messenger.Send(ctx, w.session.ID, text); err != nil {
		return fmt.Errorf("send the %s message: %w", kind, err)
	}
	if payload == nil {
		payload = map[string]any{}
	}
	payload["task"], payload["kind"], payload["text"] = w.task.ID, kind, text
	s.audit(ctx, "lado.nudge_sent", w.session.ID, now, payload)
	s.deps.Log.Info("LADO woke a worker", "task", w.task.ID, "session", w.session.ID, "kind", kind)
	return nil
}

func (s *Service) audit(ctx context.Context, action string, session domain.SessionID, at time.Time, payload map[string]any) {
	data, _ := json.Marshal(payload)
	if _, err := s.deps.Store.AppendLadoAuditEvent(context.WithoutCancel(ctx), domain.LadoAuditEvent{
		At: at, Actor: "lado", Action: action, SubjectKind: "session", SubjectID: string(session), Payload: data,
	}); err != nil {
		s.deps.Log.Warn("LADO could not audit a watch event", "action", action, "session", session, "err", err)
	}
}

// alert raises an alert of the worker's task and session once.
func (s *Service) alert(ctx context.Context, w worker, kind domain.LadoAlertKind, level int, value, threshold int64, now time.Time) {
	if _, _, err := s.deps.Store.AddLadoAlert(context.WithoutCancel(ctx), domain.LadoAlert{
		TaskID: w.task.ID, SessionID: w.session.ID, Kind: kind, Level: max(level, 1), Value: value, Threshold: threshold, CreatedAt: now,
	}); err != nil {
		s.deps.Log.Warn("LADO could not raise an alert", "task", w.task.ID, "session", w.session.ID, "kind", kind, "err", err)
	}
}
