package ladoattention

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

var now = time.Date(2026, 12, 1, 5, 0, 0, 0, time.UTC)

type fakeProjects struct{ archived bool }

func (f fakeProjects) GetProject(_ context.Context, id string) (domain.ProjectRecord, bool, error) {
	if id != "demo" {
		return domain.ProjectRecord{}, false, nil
	}
	rec := domain.ProjectRecord{ID: id}
	if f.archived {
		rec.ArchivedAt = now.Add(-time.Hour)
	}
	return rec, true, nil
}

type fakeTasks struct {
	tasks []domain.LadoTask
	lists int
}

func (f *fakeTasks) List(context.Context, domain.ProjectID, bool) ([]domain.LadoTask, error) {
	f.lists++
	return f.tasks, nil
}

type fakeStore struct {
	settingsErr error
	relays      []domain.LadoRelay
}

func (f fakeStore) LadoProjectSettings(_ context.Context, id domain.ProjectID) (domain.LadoProjectSettings, error) {
	return domain.LadoProjectSettings{ProjectID: id, LadoMode: true}, f.settingsErr
}

func (fakeStore) ListLadoWorkersAwaitingInput(context.Context, domain.ProjectID) ([]domain.LadoAwaitingWorker, error) {
	return nil, nil
}

func (f fakeStore) LadoRelaysAwaiting(context.Context) ([]domain.LadoRelay, error) {
	return f.relays, nil
}

func (fakeStore) LadoTaskTimingFacts(context.Context, domain.LadoTaskID) (domain.LadoTaskTimingFacts, bool, error) {
	return domain.LadoTaskTimingFacts{}, false, nil
}

func newService(projects fakeProjects, tasks *fakeTasks, store fakeStore) *Service {
	return New(Deps{
		Projects: projects, Tasks: tasks, Store: store, Clock: func() time.Time { return now },
		Location: time.FixedZone("KST", 9*3600), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

func apiCode(err error) string {
	var e *apierr.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// A plan waiting for its approval is the developer's, and the status line
// says so in the configured time zone.
func TestStatusLineNamesWhatWaits(t *testing.T) {
	task := domain.LadoTask{
		ID: "lado-task-7", ProjectID: "demo", IssueRef: "github:acme/demo#7",
		Issue: domain.LadoObservedIssue{Title: "로그인 추가", State: domain.IssueOpen},
		Plan:  domain.LadoTaskPlan{Latest: domain.LadoPlanRevision{ID: "lado-plan-1", Number: 1, CreatedAt: now.Add(-time.Hour)}},
	}
	svc := newService(fakeProjects{}, &fakeTasks{tasks: []domain.LadoTask{task}}, fakeStore{})
	line, err := svc.StatusLine(context.Background(), "demo")
	if err != nil {
		t.Fatal(err)
	}
	if want := "LADO 현황(14:00): 계획 승인 대기 1 — 이슈 #7 로그인 추가 / 진행 중 없음"; line != want {
		t.Fatalf("StatusLine = %q, want %q", line, want)
	}
}

// An archived project says so without reading its tasks; an unknown one and
// a failed read are errors the route maps.
func TestProjectRefusals(t *testing.T) {
	tasks := &fakeTasks{}
	att, err := newService(fakeProjects{archived: true}, tasks, fakeStore{}).Project(context.Background(), "demo")
	if err != nil || !att.Archived || tasks.lists != 0 || len(att.Human)+len(att.InProgress)+len(att.Recent) != 0 {
		t.Fatalf("archived = %+v, %v (lists %d)", att, err, tasks.lists)
	}
	if _, err := newService(fakeProjects{}, tasks, fakeStore{}).Project(context.Background(), "nobody"); apiCode(err) != "PROJECT_NOT_FOUND" {
		t.Fatalf("unknown project err = %v", err)
	}
	_, err = newService(fakeProjects{}, tasks, fakeStore{settingsErr: errors.New("database is locked")}).Project(context.Background(), "demo")
	if apiCode(err) != "LADO_ATTENTION_LOAD_FAILED" || strings.Contains(err.Error(), "locked") {
		t.Fatalf("failed read err = %v, want LADO_ATTENTION_LOAD_FAILED without the cause", err)
	}
}

// A relay that waits for the developer's Send is the developer's until it
// expires; one of another project or one already sent is not.
func TestRelaysWaitUntilTheyExpire(t *testing.T) {
	task := domain.LadoTask{ID: "lado-task-7", ProjectID: "demo", IssueRef: "github:acme/demo#7", Issue: domain.LadoObservedIssue{State: domain.IssueOpen}}
	relay := domain.LadoRelay{ID: "lado-relay-1", TaskID: task.ID, ProjectID: "demo", WorkerSessionID: "demo-7",
		State: domain.LadoRelayAwaitingConfirmation, CreatedAt: now.Add(-time.Minute), ConfirmBy: now.Add(time.Hour)}
	expired, other, sent := relay, relay, relay
	expired.ID, expired.ConfirmBy = "lado-relay-2", now
	other.ID, other.ProjectID = "lado-relay-3", "other"
	sent.ID, sent.State = "lado-relay-4", domain.LadoRelayDelivered
	svc := newService(fakeProjects{}, &fakeTasks{tasks: []domain.LadoTask{task}}, fakeStore{relays: []domain.LadoRelay{relay, expired, other, sent}})
	att, err := svc.Project(context.Background(), "demo")
	if err != nil {
		t.Fatal(err)
	}
	if len(att.Human) != 1 || att.Human[0].RelayID != "lado-relay-1" || att.Human[0].Kind != domain.LadoAttentionRelayConfirmation ||
		att.Human[0].SessionID != "demo-7" || !att.Human[0].Since.Equal(relay.CreatedAt) || !att.Human[0].ConfirmBy.Equal(relay.ConfirmBy) {
		t.Fatalf("human = %+v, want the one relay that waits", att.Human)
	}
}
