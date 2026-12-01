package ladowatch

// LADO fork (issue #27): the delivery alert. AO's SCM observer tells a worker
// of its PR's CI and review changes; when that keeps failing (a Chat worker
// that does not wake, an agent that does not answer), the worker goes on
// without its CI failures and review comments. The observer counts the
// failures in a row and, once a run of them passes its threshold, calls
// LifecycleDeliveryFailing (observe/scm/delivery.go). LADO raises the alert
// of a LADO worker, and ladonotify tells the project's orchestrator of it as
// it does of every alert.

import (
	"context"
	"fmt"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// LifecycleDeliveryFailing raises the delivery alert of a session that runs a
// LADO execution, once for a run of failures that began at firstFailedAt. A
// run already told (an alert of the session raised since the run began) adds
// nothing. Each run is a new level, so the alert's unique key lets a later
// run be told too. A session of no LADO execution is left to the observer's
// log.
//
// The observer keeps its runs in memory: after a daemon restart, a worker
// still unreachable starts a new run and is told once more.
func (s *Service) LifecycleDeliveryFailing(ctx context.Context, id domain.SessionID, failures int, firstFailedAt, at time.Time) error {
	exec, ok, err := s.deps.Store.LadoExecution(ctx, id)
	if err != nil {
		return fmt.Errorf("read the LADO execution of %s: %w", id, err)
	}
	if !ok {
		return nil
	}
	alerts, err := s.deps.Store.ListLadoAlertsByTask(ctx, exec.TaskID)
	if err != nil {
		return fmt.Errorf("read the alerts of LADO task %s: %w", exec.TaskID, err)
	}
	level := 1
	for _, a := range alerts {
		if a.SessionID != id || a.Kind != domain.LadoAlertDeliveryFailed {
			continue
		}
		if !a.CreatedAt.Before(firstFailedAt) {
			return nil
		}
		level = max(level, a.Level+1)
	}
	if _, _, err := s.deps.Store.AddLadoAlert(ctx, domain.LadoAlert{
		TaskID: exec.TaskID, SessionID: id, Kind: domain.LadoAlertDeliveryFailed,
		Level: level, Value: int64(failures), CreatedAt: at,
	}); err != nil {
		return fmt.Errorf("raise the delivery alert of %s: %w", id, err)
	}
	s.deps.Log.Warn("LADO raised the delivery alert: a worker gets no CI and review changes", "task", exec.TaskID, "session", id,
		"failures", failures, "first_failed_at", firstFailedAt, "level", level)
	return nil
}
