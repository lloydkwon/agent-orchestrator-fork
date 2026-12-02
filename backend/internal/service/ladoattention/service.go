// Package ladoattention sums up what a LADO project's work needs from the
// developer now, what runs and what completed lately
// (agent-orchestrator-fork#46): the developer's items, such as a plan or an
// integration to approve, a merge, a worker that waits for an answer or a
// relay to confirm, with the run's state as the desktop app's board shows
// it. `GET /api/v1/lado/projects/{projectId}/attention` and `ao lado todo`
// serve it, and the status line after each delivery of LADO's notices sums it
// up, so the orchestrator and its workers tell the developer the state from
// one computation, not from `gh` and a part of LADO's API.
//
// The tasks come from the task service, as the board reads them, with the
// rules' current hash; a worker waits for the developer while its session has
// an open needs_input notification (AO's for a session it shows waiting, or
// the LADO watch's past the project's await time); a relay waits while it
// awaits the developer's confirmation. Everything is read at call time and
// nothing is stored.
package ladoattention

import (
	"context"
	"log/slog"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

// Projects reads a project's record.
type Projects interface {
	GetProject(ctx context.Context, id string) (domain.ProjectRecord, bool, error)
}

// Tasks lists a project's tasks as the board reads them (*ladotask.Service).
type Tasks interface {
	List(ctx context.Context, projectID domain.ProjectID, includeCancelled bool) ([]domain.LadoTask, error)
}

// Store reads the facts task reads do not carry (*store.Store).
type Store interface {
	LadoProjectSettings(ctx context.Context, projectID domain.ProjectID) (domain.LadoProjectSettings, error)
	ListLadoWorkersAwaitingInput(ctx context.Context, projectID domain.ProjectID) ([]domain.LadoAwaitingWorker, error)
	LadoRelaysAwaiting(ctx context.Context) ([]domain.LadoRelay, error)
	LadoTaskTimingFacts(ctx context.Context, id domain.LadoTaskID) (domain.LadoTaskTimingFacts, bool, error)
}

// Deps wires a Service.
type Deps struct {
	Projects Projects
	Tasks    Tasks
	Store    Store
	// Clock stamps the computation; nil uses time.Now.
	Clock func() time.Time
	// Location is the time zone of the status line's time; nil uses the
	// machine's.
	Location *time.Location
	Log      *slog.Logger
}

// Service computes a project's attention lists.
type Service struct {
	deps Deps
}

// New returns a Service.
func New(deps Deps) *Service {
	if deps.Clock == nil {
		deps.Clock = time.Now
	}
	if deps.Location == nil {
		deps.Location = time.Local
	}
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	return &Service{deps: deps}
}

// Project computes the project's attention lists now. An unknown project is
// PROJECT_NOT_FOUND; an archived one says so and has no lists.
func (s *Service) Project(ctx context.Context, projectID domain.ProjectID) (domain.LadoAttention, error) {
	now := s.deps.Clock().UTC()
	project, ok, err := s.deps.Projects.GetProject(ctx, string(projectID))
	if err != nil {
		return domain.LadoAttention{}, apierr.Internal("PROJECT_LOAD_FAILED", "Failed to load project")
	}
	if !ok {
		return domain.LadoAttention{}, apierr.NotFound("PROJECT_NOT_FOUND", "Unknown project")
	}
	settings, err := s.deps.Store.LadoProjectSettings(ctx, projectID)
	if err != nil {
		s.deps.Log.Warn("LADO could not read a project's settings for its attention", "project", projectID, "err", err)
		return domain.LadoAttention{}, apierr.Internal("LADO_ATTENTION_LOAD_FAILED", "Failed to load the project's LADO work")
	}
	att := domain.LadoAttention{
		ProjectID: projectID, ComputedAt: now, Archived: !project.ArchivedAt.IsZero(), LadoMode: settings.LadoMode,
		Lanes: map[domain.LadoLane]int{},
	}
	if att.Archived {
		return att, nil
	}
	tasks, err := s.deps.Tasks.List(ctx, projectID, false)
	if err != nil {
		return domain.LadoAttention{}, err
	}
	awaiting, err := s.deps.Store.ListLadoWorkersAwaitingInput(ctx, projectID)
	if err != nil {
		s.deps.Log.Warn("LADO could not read the workers that wait for the developer", "project", projectID, "err", err)
		return domain.LadoAttention{}, apierr.Internal("LADO_ATTENTION_LOAD_FAILED", "Failed to load the project's LADO work")
	}
	relays, err := s.deps.Store.LadoRelaysAwaiting(ctx)
	if err != nil {
		s.deps.Log.Warn("LADO could not read the relays that await confirmation", "project", projectID, "err", err)
		return domain.LadoAttention{}, apierr.Internal("LADO_ATTENTION_LOAD_FAILED", "Failed to load the project's LADO work")
	}
	byID := make(map[domain.LadoTaskID]domain.LadoTask, len(tasks))
	for _, task := range tasks {
		byID[task.ID] = task
		if lane := domain.LadoTaskLaneAt(task, now); lane != "" {
			att.Lanes[lane]++
		}
		if item, ok := domain.LadoTaskAttentionAt(task, s.timeline(ctx, task, now), now); ok {
			att.Add(item)
		}
	}
	for _, w := range awaiting {
		task, ok := byID[w.TaskID]
		if !ok {
			continue
		}
		item := domain.NewLadoAttentionItem(task, domain.LadoAttentionWorkerInput, now)
		item.SessionID, item.Since = w.SessionID, w.Since
		att.Add(item)
	}
	for _, r := range relays {
		task, ok := byID[r.TaskID]
		if !ok || r.ProjectID != projectID || r.State != domain.LadoRelayAwaitingConfirmation || !r.ConfirmBy.After(now) {
			continue
		}
		item := domain.NewLadoAttentionItem(task, domain.LadoAttentionRelayConfirmation, now)
		item.SessionID, item.RelayID, item.Since, item.ConfirmBy = r.WorkerSessionID, r.ID, r.CreatedAt, r.ConfirmBy
		att.Add(item)
	}
	att.Sort()
	return att, nil
}

// StatusLine is the project's status line now, its time in the machine's
// time zone (domain.LadoAttention.StatusLine).
func (s *Service) StatusLine(ctx context.Context, projectID domain.ProjectID) (string, error) {
	att, err := s.Project(ctx, projectID)
	if err != nil {
		return "", err
	}
	return att.StatusLine(s.deps.Location), nil
}

// timeline reads the stage times of a task whose pull request decides its
// state, so its item tells since when it waits; other items need none. A
// read that fails leaves the time out.
func (s *Service) timeline(ctx context.Context, task domain.LadoTask, now time.Time) domain.LadoTaskTimeline {
	switch task.StateAt(now) {
	case domain.LadoTaskValidating, domain.LadoTaskIntegrationPending, domain.LadoTaskIntegrating:
	default:
		return domain.LadoTaskTimeline{}
	}
	facts, ok, err := s.deps.Store.LadoTaskTimingFacts(ctx, task.ID)
	if err != nil || !ok {
		if err != nil {
			s.deps.Log.Debug("LADO could not read a task's stage times for its attention", "task", task.ID, "err", err)
		}
		return domain.LadoTaskTimeline{}
	}
	return domain.LadoTaskTimelineOf(facts)
}
