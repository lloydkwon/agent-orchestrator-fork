package store_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoattention"
)

// The session retention (session.Service.DeleteExpired) deletes an ended
// worker's session through DeleteTerminatedSession, and AO's PR rows go with
// it (pr.session_id ON DELETE CASCADE). A task whose PR merged or closed
// keeps its state, its PR and its attention item after that: LADO reads the
// PR's settled record instead (agent-orchestrator-fork#90). Whether the
// merged head had an integration approval stays what settling decided.
func TestLadoTaskStateOutlivesTheSessionRetention(t *testing.T) {
	for _, tc := range []struct {
		name string
		// approved is the head LADO approved, 0 for none; closed and merged
		// are the head the PR closed or merged at.
		approved, head byte
		state          domain.PRState
		wantState      domain.LadoTaskState
		wantReason     string
	}{
		{"merged at its approved head", 'a', 'a', domain.PRStateMerged, domain.LadoTaskCompleted, ""},
		{"merged without an approval", 0, 'a', domain.PRStateMerged, domain.LadoTaskCompleted, domain.LadoCompletedWithoutApproval},
		{"merged at a head pushed after the approval", 'a', 'b', domain.PRStateMerged, domain.LadoTaskCompleted, domain.LadoCompletedWithoutApproval},
		{"closed without merging", 0, 'a', domain.PRStateClosed, domain.LadoTaskClosedUnmerged, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := openLadoMultiRepoStore(t)
			ctx := context.Background()
			at := ladoVerifyAt
			exec := mustLadoExecution(t, s, "1", at, true)
			url := mustWriteLadoRepoPR(t, s, exec.SessionID, "demo", 7, domain.PRStateOpen, ladoHead('a'), domain.MergeMergeable, at)
			mustTrackLadoPR(t, s, exec.SessionID, url, "", 0, true)
			if tc.approved != 0 {
				v := ladoVerification(t, exec.SessionID, url, ladoHead(tc.approved), at)
				mustUpsertLadoVerification(t, s, v)
				mustApproveLadoIntegration(t, s, ladoIntegrationApproval(t, "approval-1", v, domain.LadoIntegrationStatusPosted, at.Add(time.Minute)))
			}
			mustWriteLadoRepoPR(t, s, exec.SessionID, "demo", 7, tc.state, ladoHead(tc.head), domain.MergeMergeable, at.Add(2*time.Minute))
			mustSettleLadoPRAsTheLoopDoes(t, s, exec.SessionID, url, at.Add(3*time.Minute))

			now := at.Add(time.Hour)
			attention := ladoattention.New(ladoattention.Deps{Projects: s, Tasks: ladoStoreTasks{s}, Store: s, Clock: func() time.Time { return now }})
			read := func(step string) (domain.LadoTask, domain.LadoAttention) {
				t.Helper()
				task, ok, err := s.LadoTask(ctx, exec.TaskID)
				if err != nil || !ok {
					t.Fatalf("%s: LadoTask = (%v, %v)", step, ok, err)
				}
				att, err := attention.Project(ctx, "mer")
				if err != nil {
					t.Fatalf("%s: attention: %v", step, err)
				}
				if state, reason := task.StateAt(now), task.StateReason(); state != tc.wantState || reason != tc.wantReason {
					t.Fatalf("%s: task state = %s (%q), want %s (%q)", step, state, reason, tc.wantState, tc.wantReason)
				}
				pr := task.Execution.PR
				if pr.URL != url || pr.Number != 7 || pr.Merged != (tc.state == domain.PRStateMerged) || pr.Closed != (tc.state == domain.PRStateClosed) {
					t.Fatalf("%s: execution PR = %+v, want #7 %s", step, pr, tc.state)
				}
				if tracked := task.Execution.PRs; len(tracked) != 1 || tracked[0].PR != pr || !tracked[0].Settled {
					t.Fatalf("%s: tracked PRs = %+v, want #7 settled", step, tracked)
				}
				return task, att
			}
			_, before := read("before the retention")

			deleted, err := s.DeleteTerminatedSession(ctx, exec.SessionID)
			if err != nil || !deleted {
				t.Fatalf("DeleteTerminatedSession = (%v, %v), want the session deleted", deleted, err)
			}
			if _, found, err := s.GetSession(ctx, exec.SessionID); err != nil || found {
				t.Fatalf("the session after the retention: found %v, %v", found, err)
			}
			if _, found, err := s.GetPR(ctx, url); err != nil || found {
				t.Fatalf("the PR row after the retention: found %v, %v", found, err)
			}

			task, after := read("after the retention")
			if pr := task.Execution.PR; pr.HeadSHA != "" || pr.Title != "" {
				t.Fatalf("the PR after the retention = %+v, want what AO observed gone", pr)
			}
			if !reflect.DeepEqual(after, before) {
				t.Fatalf("attention after the retention = %+v\nwant as before %+v", after, before)
			}
			if tc.state == domain.PRStateMerged && len(after.Recent) != 1 {
				t.Fatalf("recent work = %+v, want the completed task", after.Recent)
			}
		})
	}
}

// mustSettleLadoPRAsTheLoopDoes settles the execution's PR in the state AO
// observes it in, as the verification loop's settle does: a merge without an
// integration approval of the merged head is audited with the settling.
func mustSettleLadoPRAsTheLoopDoes(t *testing.T, s ladoSettler, session domain.SessionID, url string, at time.Time) {
	t.Helper()
	ctx := context.Background()
	exec, ok, err := s.LadoExecution(ctx, session)
	if err != nil || !ok {
		t.Fatalf("LadoExecution %s = (%v, %v)", session, ok, err)
	}
	if exec.PR.URL != url || (!exec.PR.Merged && !exec.PR.Closed) {
		t.Fatalf("the PR to settle = %+v, want %s merged or closed", exec.PR, url)
	}
	state := domain.PRStateClosed
	if exec.PR.Merged {
		state = domain.PRStateMerged
	}
	var audit *domain.LadoAuditEvent
	if exec.PR.Merged && exec.IntegrationGated && !exec.Integration.MergedHeadApproved {
		payload, err := json.Marshal(map[string]any{"task": exec.TaskID, "session": session, "pr": url, "head": exec.PR.HeadSHA})
		if err != nil {
			t.Fatal(err)
		}
		audit = &domain.LadoAuditEvent{
			At: at, Actor: "lado", Action: "execution.merged_without_approval", SubjectKind: "execution", SubjectID: string(session), Payload: payload,
		}
	}
	if err := s.SettleLadoExecutionPR(ctx, session, url, state, at, audit); err != nil {
		t.Fatalf("SettleLadoExecutionPR %s: %v", url, err)
	}
}

// ladoStoreTasks lists a project's tasks as ladotask.Service.List does,
// without the rules' hashes, which a task without rules does not need.
type ladoStoreTasks struct {
	s interface {
		ListLadoTasks(ctx context.Context, projectID domain.ProjectID, includeCancelled bool) ([]domain.LadoTask, error)
	}
}

func (l ladoStoreTasks) List(ctx context.Context, projectID domain.ProjectID, includeCancelled bool) ([]domain.LadoTask, error) {
	return l.s.ListLadoTasks(ctx, projectID, includeCancelled)
}

// ladoSettler reads and settles LADO executions (*store.Store).
type ladoSettler interface {
	LadoExecution(ctx context.Context, session domain.SessionID) (domain.LadoExecution, bool, error)
	SettleLadoExecutionPR(ctx context.Context, session domain.SessionID, prURL string, state domain.PRState, at time.Time, audit *domain.LadoAuditEvent) error
}
