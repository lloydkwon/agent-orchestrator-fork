package store_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
)

// mustLadoNotification opens notification id of type typ for session at at,
// with sourceKey telling it apart from AO's own.
func mustLadoNotification(t *testing.T, s *sqlite.Store, id string, session domain.SessionID, typ domain.NotificationType, sourceKey string, at time.Time) {
	t.Helper()
	if _, inserted, err := s.CreateNotification(context.Background(), domain.NotificationRecord{
		ID: id, SessionID: session, ProjectID: "mer", Type: typ, Title: id, Status: domain.NotificationUnread,
		CreatedAt: at, SourceKey: sourceKey,
	}); err != nil || !inserted {
		t.Fatalf("CreateNotification %s = (%v, %v)", id, inserted, err)
	}
}

// LADO fork (agent-orchestrator-fork#46): a project's LADO workers that wait
// for the developer are those whose live session has an open needs_input
// notification, once each with the oldest, the oldest first. A resolved one,
// another type, an ended worker, a session that runs no LADO task and
// another project's worker are not.
func TestListLadoWorkersAwaitingInput(t *testing.T) {
	s, _ := openLadoMultiRepoStore(t)
	ctx := context.Background()
	at := ladoVerifyAt
	asking := mustLadoExecution(t, s, "1", at, false)
	quiet := mustLadoExecution(t, s, "2", at, false)
	answered := mustLadoExecution(t, s, "3", at, false)
	merged := mustLadoExecution(t, s, "4", at, false)
	ended := mustLadoExecution(t, s, "5", at, true)
	plain := mustLadoSession(t, s, "mer", false)

	mustLadoNotification(t, s, "ntf-asking", asking.SessionID, domain.NotificationNeedsInput, "", at.Add(3*time.Minute))
	// The LADO watch's notification of the same worker, raised earlier.
	mustLadoNotification(t, s, "ntf-asking-watch", asking.SessionID, domain.NotificationNeedsInput, "lado-await:"+string(asking.SessionID), at.Add(2*time.Minute))
	mustLadoNotification(t, s, "ntf-quiet", quiet.SessionID, domain.NotificationNeedsInput, "lado-await:"+string(quiet.SessionID), at.Add(time.Minute))
	mustLadoNotification(t, s, "ntf-answered", answered.SessionID, domain.NotificationNeedsInput, "", at.Add(time.Minute))
	if _, err := s.ResolveSessionNotifications(ctx, answered.SessionID, domain.NotificationNeedsInput, at.Add(4*time.Minute)); err != nil {
		t.Fatalf("ResolveSessionNotifications: %v", err)
	}
	mustLadoNotification(t, s, "ntf-merged", merged.SessionID, domain.NotificationPRMerged, "", at.Add(time.Minute))
	mustLadoNotification(t, s, "ntf-ended", ended.SessionID, domain.NotificationNeedsInput, "", at.Add(time.Minute))
	mustLadoNotification(t, s, "ntf-plain", plain.ID, domain.NotificationNeedsInput, "", at.Add(time.Minute))

	got, err := s.ListLadoWorkersAwaitingInput(ctx, "mer")
	if err != nil {
		t.Fatalf("ListLadoWorkersAwaitingInput: %v", err)
	}
	want := []domain.LadoAwaitingWorker{
		{TaskID: quiet.TaskID, SessionID: quiet.SessionID, Role: domain.LadoRoleSingle, Since: at.Add(time.Minute)},
		{TaskID: asking.TaskID, SessionID: asking.SessionID, Role: domain.LadoRoleSingle, Since: at.Add(2 * time.Minute)},
	}
	if !slices.EqualFunc(got, want, func(a, b domain.LadoAwaitingWorker) bool {
		return a.TaskID == b.TaskID && a.SessionID == b.SessionID && a.Role == b.Role && a.Since.Equal(b.Since)
	}) {
		t.Fatalf("awaiting = %+v, want %+v", got, want)
	}
	if other, err := s.ListLadoWorkersAwaitingInput(ctx, "other"); err != nil || len(other) != 0 {
		t.Fatalf("another project = (%+v, %v), want none", other, err)
	}
}
