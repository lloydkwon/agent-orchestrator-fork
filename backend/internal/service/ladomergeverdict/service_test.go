package ladomergeverdict_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladodbchange"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladomergeverdict"
)

const (
	head    = "1111111111111111111111111111111111111111"
	project = domain.ProjectID("demo")
	session = domain.SessionID("demo-1")
	sqlFile = "db/migrations/001_add.sql"
)

type fakeStore struct {
	executions []domain.LadoProjectExecution
	records    []domain.LadoVerification
	headReads  int
}

func (f *fakeStore) LadoExecutionsForSessions(context.Context, []domain.SessionID) ([]domain.LadoProjectExecution, error) {
	return f.executions, nil
}

func (f *fakeStore) LadoVerificationsForHeads(context.Context, []domain.SessionID, []string) ([]domain.LadoVerification, error) {
	f.headReads++
	return f.records, nil
}

type dbStore struct {
	ladodbchange.Store
	enabled    bool
	applied    map[string]domain.LadoDBChangeApplication
	appliedErr error
	asked      int
}

func (d *dbStore) LadoDBChangeSetting(_ context.Context, p domain.ProjectID, repo string) (domain.LadoDBChangeSettings, bool, error) {
	return domain.LadoDBChangeSettings{ProjectID: p, Repo: repo, Enabled: d.enabled, Paths: []string{"db/migrations"}}, true, nil
}

func (d *dbStore) LadoDBChangeAppliedPaths(context.Context, domain.ProjectID, string, []string) (map[string]domain.LadoDBChangeApplication, error) {
	d.asked++
	return d.applied, d.appliedErr
}

type orderCall struct {
	project  domain.ProjectID
	sessions []domain.SessionID
}

// fakeOrder answers EarlierOverlaps with held and unread, or with the error
// of a failing project, and keeps what each call asked.
type fakeOrder struct {
	held    map[domain.SessionID]domain.LadoMergeReason
	unread  map[domain.SessionID]error
	failing map[domain.ProjectID]error
	calls   []orderCall
}

func (f *fakeOrder) EarlierOverlaps(_ context.Context, p domain.ProjectID, execs []domain.LadoExecution) (map[domain.SessionID]domain.LadoMergeReason, map[domain.SessionID]error, error) {
	call := orderCall{project: p}
	for _, exec := range execs {
		call.sessions = append(call.sessions, exec.SessionID)
	}
	f.calls = append(f.calls, call)
	if err := f.failing[p]; err != nil {
		return nil, nil, err
	}
	return f.held, f.unread, nil
}

// callsByProject are the calls in project order: Verdicts asks the projects
// in no order.
func (f *fakeOrder) callsByProject() []orderCall {
	return slices.SortedFunc(slices.Values(f.calls), func(a, b orderCall) int { return cmp.Compare(a.project, b.project) })
}

// verified is the execution of session id in project p whose open PR #number
// passed at its head: it waits for the integration approval.
func verified(p domain.ProjectID, id domain.SessionID, number int) domain.LadoProjectExecution {
	return domain.LadoProjectExecution{ProjectID: p, Execution: domain.LadoExecution{
		SessionID:    id,
		PR:           domain.LadoExecutionPR{URL: fmt.Sprintf("https://github.com/acme/demo/pull/%d", number), Number: number, HeadSHA: head, TargetBranch: "main", Mergeability: domain.MergeMergeable},
		Verification: domain.LadoExecutionVerification{HeadSHA: head, Outcome: domain.LadoVerifyPass},
	}}
}

// approved is item with its head approved and LADO's merge of it in state
// merge, "" for an approval from before merges were recorded (#31).
func approved(item domain.LadoProjectExecution, merge domain.LadoMergeState) domain.LadoProjectExecution {
	item.Execution.Integration = domain.LadoExecutionIntegration{HeadApproved: true, StatusState: domain.LadoIntegrationStatusPosted, MergeState: merge}
	return item
}

// inRole is item as the execution of a worker in role (domain.LadoRole*).
func inRole(item domain.LadoProjectExecution, role string) domain.LadoProjectExecution {
	item.Execution.Role = role
	return item
}

func integrating(status domain.LadoIntegrationStatusState, merge domain.LadoMergeState) domain.LadoProjectExecution {
	item := approved(verified(project, session, 1), merge)
	item.Execution.Integration.StatusState = status
	return item
}

func record(t *testing.T, id domain.SessionID, files ...domain.LadoDBChangeFileRef) domain.LadoVerification {
	t.Helper()
	details, err := json.Marshal(domain.LadoDBChangesDetails{Files: files})
	if err != nil {
		t.Fatal(err)
	}
	return domain.LadoVerification{ExecutionSessionID: id, HeadSHA: head, Items: []domain.LadoVerifyItem{
		{Kind: domain.LadoVerifyDBChanges, Outcome: domain.LadoVerifyPass, Details: details},
	}}
}

func preMerge() domain.LadoDBChangeFileRef {
	return domain.LadoDBChangeFileRef{Path: sqlFile, BlobSHA: head, Phase: domain.LadoDBChangePreMerge}
}

func verdictsOf(t *testing.T, store *fakeStore, db *dbStore, order ladomergeverdict.MergeOrder) map[domain.SessionID]domain.LadoMergeVerdict {
	t.Helper()
	svc := ladomergeverdict.New(store, ladodbchange.New(ladodbchange.Deps{Store: db}), order)
	verdicts, err := svc.Verdicts(context.Background(), []domain.SessionID{session})
	if err != nil {
		t.Fatalf("Verdicts: %v", err)
	}
	return verdicts
}

func verdictOf(t *testing.T, store *fakeStore, db *dbStore) domain.LadoMergeVerdict {
	t.Helper()
	verdicts := verdictsOf(t, store, db, nil)
	verdict, ok := verdicts[session]
	if !ok {
		t.Fatalf("no verdict for %s: %+v", session, verdicts)
	}
	return verdict
}

var (
	readyPending = domain.LadoMergeVerdict{Ready: true, State: domain.LadoTaskIntegrationPending}
	readyWaiting = domain.LadoMergeVerdict{Ready: true, State: domain.LadoTaskIntegrating, Reason: domain.LadoIntegratingMergeWaiting}
	readyLegacy  = domain.LadoMergeVerdict{Ready: true, State: domain.LadoTaskIntegrating}
	heldMerging  = domain.LadoMergeVerdict{State: domain.LadoTaskIntegrating, Reason: domain.LadoIntegratingMerging}
	heldSQL      = domain.LadoMergeVerdict{State: domain.LadoTaskIntegrating, Reason: domain.LadoMergeDBChangePending}
)

func TestVerdictsHoldsApprovedHeadWithPreMergeSQLLeft(t *testing.T) {
	appliedSQL := map[string]domain.LadoDBChangeApplication{sqlFile: {Path: sqlFile}}
	afterDeploy := domain.LadoDBChangeFileRef{Path: sqlFile, BlobSHA: head, Phase: domain.LadoDBChangeAfterDeploy}
	for _, tc := range []struct {
		name   string
		merge  domain.LadoMergeState
		record domain.LadoVerification
		db     dbStore
		want   domain.LadoMergeVerdict
	}{
		{"SQL left on a head LADO merges after it", domain.LadoMergeDBChange, record(t, session, preMerge()), dbStore{enabled: true}, heldSQL},
		{"SQL applied, LADO merges next", domain.LadoMergeDBChange, record(t, session, preMerge()), dbStore{enabled: true, applied: appliedSQL}, heldMerging},
		{"SQL left on an approval before merges were recorded", "", record(t, session, preMerge()), dbStore{enabled: true}, heldSQL},
		{"SQL applied", "", record(t, session, preMerge()), dbStore{enabled: true, applied: appliedSQL}, readyLegacy},
		{"settings off", "", record(t, session, preMerge()), dbStore{}, readyLegacy},
		{"after deploy SQL only", "", record(t, session, afterDeploy), dbStore{enabled: true}, readyLegacy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{executions: []domain.LadoProjectExecution{integrating(domain.LadoIntegrationStatusPosted, tc.merge)}, records: []domain.LadoVerification{tc.record}}
			if got := verdictOf(t, store, &tc.db); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("verdict = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestVerdictsReadyWithoutSQLWhileStatusPending(t *testing.T) {
	store := &fakeStore{executions: []domain.LadoProjectExecution{integrating(domain.LadoIntegrationStatusPending, "")}}
	db := &dbStore{enabled: true}
	if got := verdictOf(t, store, db); !reflect.DeepEqual(got, readyLegacy) {
		t.Fatalf("verdict = %+v, want %+v", got, readyLegacy)
	}
	if db.asked != 0 {
		t.Fatalf("applied paths read %d times for a head without SQL", db.asked)
	}
}

func TestVerdictsAsksPendingPreMergeAndFailsClosed(t *testing.T) {
	store := &fakeStore{executions: []domain.LadoProjectExecution{integrating(domain.LadoIntegrationStatusPosted, domain.LadoMergeDBChange)}, records: []domain.LadoVerification{record(t, session, preMerge())}}
	db := &dbStore{enabled: true, appliedErr: errors.New("database is locked")}
	got := verdictOf(t, store, db)
	if db.asked != 1 {
		t.Fatalf("PendingPreMerge read the applied paths %d times, want 1", db.asked)
	}
	if want := domain.LadoMergeUnreadable(); !reflect.DeepEqual(got, want) {
		t.Fatalf("verdict = %+v, want %+v", got, want)
	}
}

func TestVerdictsSkipsExecutionsWithoutOpenPR(t *testing.T) {
	merged := integrating(domain.LadoIntegrationStatusPosted, "")
	merged.Execution.PR.Merged = true
	store := &fakeStore{executions: []domain.LadoProjectExecution{merged}}
	order := &fakeOrder{}
	verdicts, err := ladomergeverdict.New(store, nil, order).Verdicts(context.Background(), []domain.SessionID{session})
	if err != nil {
		t.Fatal(err)
	}
	if len(verdicts) != 0 || store.headReads != 0 || len(order.calls) != 0 {
		t.Fatalf("verdicts = %+v, head reads = %d, merge order calls = %+v; want none", verdicts, store.headReads, order.calls)
	}
}

// #115: the merge order is read only for an execution a person acts on next
// that stands for its task.
func TestVerdictsAskNoMergeOrderUnlessAPersonActsNext(t *testing.T) {
	unverified := verified(project, "validating", 1)
	unverified.Execution.Verification = domain.LadoExecutionVerification{}
	store := &fakeStore{
		executions: []domain.LadoProjectExecution{
			unverified,
			approved(verified(project, "merging", 2), domain.LadoMergeQueued),
			approved(verified(project, "blocked", 3), domain.LadoMergeBlocked),
			approved(verified(project, "sql", 4), domain.LadoMergeDBChange),
			inRole(verified(project, "part", 5), domain.LadoRolePart),
			inRole(approved(verified(project, "merge-worker", 6), domain.LadoMergeWaiting), domain.LadoRoleMerge),
		},
		records: []domain.LadoVerification{record(t, "sql", preMerge())},
	}
	order := &fakeOrder{held: map[domain.SessionID]domain.LadoMergeReason{
		"part": {Code: domain.LadoMergeReasonEarlierOverlap, Issue: 41}, "merge-worker": {Code: domain.LadoMergeReasonEarlierOverlap, Issue: 41},
	}}
	want := map[domain.SessionID]domain.LadoMergeVerdict{
		"validating":   {State: domain.LadoTaskValidating, Reason: domain.LadoValidatingVerifying},
		"merging":      heldMerging,
		"blocked":      {State: domain.LadoTaskIntegrating, Reason: domain.LadoIntegratingMergeBlocked},
		"sql":          heldSQL,
		"part":         readyPending,
		"merge-worker": readyWaiting,
	}
	if got := verdictsOf(t, store, &dbStore{enabled: true}, order); !reflect.DeepEqual(got, want) {
		t.Fatalf("verdicts = %+v\nwant %+v", got, want)
	}
	if len(order.calls) != 0 {
		t.Fatalf("merge order calls = %+v, want none", order.calls)
	}
}

// #115: each project is asked once for all of its waiting executions.
func TestVerdictsAskMergeOrderOncePerProject(t *testing.T) {
	const other = domain.ProjectID("other")
	for _, tc := range []struct {
		name       string
		executions []domain.LadoProjectExecution
		want       []orderCall
	}{
		{"one waiting execution", []domain.LadoProjectExecution{verified(project, "a", 1)},
			[]orderCall{{project, []domain.SessionID{"a"}}}},
		{"several of one project", []domain.LadoProjectExecution{
			verified(project, "a", 1),
			approved(verified(project, "b", 2), domain.LadoMergeWaiting),
			approved(verified(project, "merging", 3), domain.LadoMergeQueued),
			inRole(verified(project, "c", 4), domain.LadoRoleIntegration),
			approved(verified(project, "d", 5), ""),
		}, []orderCall{{project, []domain.SessionID{"a", "b", "c", "d"}}}},
		{"two projects", []domain.LadoProjectExecution{
			verified(project, "a", 1),
			verified(other, "e", 2),
			approved(verified(other, "f", 3), domain.LadoMergeWaiting),
		}, []orderCall{{project, []domain.SessionID{"a"}}, {other, []domain.SessionID{"e", "f"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			order := &fakeOrder{}
			verdicts := verdictsOf(t, &fakeStore{executions: tc.executions}, &dbStore{}, order)
			if got := order.callsByProject(); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("merge order calls = %+v\nwant %+v", got, tc.want)
			}
			for _, call := range tc.want {
				for _, id := range call.sessions {
					if !verdicts[id].Ready {
						t.Fatalf("verdict of %s = %+v, want ready: no earlier task holds it", id, verdicts[id])
					}
				}
			}
		})
	}
}

// #115: an execution behind an earlier task is held and names it, and what
// could not be read is never ready: one execution, or a project's waiting
// ones.
func TestVerdictsHoldBehindEarlierTaskAndFailClosed(t *testing.T) {
	const other = domain.ProjectID("other")
	earlier := domain.LadoMergeReason{
		Code: domain.LadoMergeReasonEarlierOverlap, TaskID: "lado-task-41", Issue: 41,
		PRURL: "https://github.com/acme/demo/pull/42", PRNumber: 42, Paths: []string{"src/a.go"},
	}
	unreadable := domain.LadoMergeUnreadable()
	for _, tc := range []struct {
		name  string
		order ladomergeverdict.MergeOrder
		want  map[domain.SessionID]domain.LadoMergeVerdict
	}{
		{"no merge order", nil,
			map[domain.SessionID]domain.LadoMergeVerdict{"pending": readyPending, "waiting": readyWaiting, "merging": heldMerging, "elsewhere": readyPending}},
		{"no earlier task", &fakeOrder{},
			map[domain.SessionID]domain.LadoMergeVerdict{"pending": readyPending, "waiting": readyWaiting, "merging": heldMerging, "elsewhere": readyPending}},
		{"held behind an earlier task", &fakeOrder{held: map[domain.SessionID]domain.LadoMergeReason{"waiting": earlier}},
			map[domain.SessionID]domain.LadoMergeVerdict{"pending": readyPending, "merging": heldMerging, "elsewhere": readyPending, "waiting": {
				State: domain.LadoTaskIntegrating, Reason: domain.LadoMergeReasonEarlierOverlap,
				Earlier: &domain.LadoMergeEarlier{Issue: 41, PRNumber: 42, PRURL: "https://github.com/acme/demo/pull/42"},
			}}},
		{"one execution unread", &fakeOrder{unread: map[domain.SessionID]error{"pending": errors.New("no such ref")}},
			map[domain.SessionID]domain.LadoMergeVerdict{"pending": unreadable, "waiting": readyWaiting, "merging": heldMerging, "elsewhere": readyPending}},
		{"a project unread", &fakeOrder{failing: map[domain.ProjectID]error{project: errors.New("database is locked")}},
			map[domain.SessionID]domain.LadoMergeVerdict{"pending": unreadable, "waiting": unreadable, "merging": heldMerging, "elsewhere": readyPending}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{executions: []domain.LadoProjectExecution{
				verified(project, "pending", 1),
				approved(verified(project, "waiting", 2), domain.LadoMergeWaiting),
				approved(verified(project, "merging", 3), domain.LadoMergeQueued),
				verified(other, "elsewhere", 4),
			}}
			if got := verdictsOf(t, store, &dbStore{}, tc.order); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("verdicts = %+v\nwant %+v", got, tc.want)
			}
		})
	}
}
