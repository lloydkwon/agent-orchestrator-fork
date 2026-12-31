package ladoqueue

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

// The queue view lists the open entries of a project, or of every project,
// with their task's issue; a dispatched entry leaves it.
func TestQueueListsTheOpenEntries(t *testing.T) {
	sf := newStoreFixture(t, nil)
	ctx := context.Background()
	project, other := domain.ProjectID("proj-1"), domain.ProjectID("proj-2")

	for _, c := range []struct {
		name    string
		project *domain.ProjectID
		want    int
	}{
		{"every project", nil, 1},
		{"its project", &project, 1},
		{"another project", &other, 0},
	} {
		items, err := sf.svc.Queue(ctx, c.project)
		if err != nil || len(items) != c.want {
			t.Fatalf("%s: Queue = %+v, %v; want %d entries", c.name, items, err, c.want)
		}
		if c.want == 1 {
			if got := items[0]; got.Entry.ID != storeEntry || got.IssueRef != testIssueRef || got.Title != testIssueTitle {
				t.Fatalf("%s: entry %+v, want %s of %s %q", c.name, got, storeEntry, testIssueRef, testIssueTitle)
			}
		}
	}

	sf.tick(t, t0)
	if items, err := sf.svc.Queue(ctx, nil); err != nil || len(items) != 0 {
		t.Fatalf("Queue after the dispatch = %+v, %v; want none", items, err)
	}
}

// The execution view carries the run and what it runs: its task, the plan
// revision and its approval, and the rule snapshot that approval fixed.
func TestExecutionShowsWhatTheWorkerRuns(t *testing.T) {
	sf := newStoreFixture(t, nil)
	ctx := context.Background()
	sf.tick(t, t0)
	worker := sf.session(t, 1)

	view, err := sf.svc.Execution(ctx, worker.ID)
	if err != nil {
		t.Fatalf("Execution = %v", err)
	}
	ahead := 2
	if got := view.Execution; got.SessionID != worker.ID || got.Attempt != 1 || !got.StartedAt.Equal(t0) || !got.DeadlineAt.Equal(t0.Add(8*time.Hour)) ||
		got.PlanBaseSHA != "c0ffee" || got.DispatchBaseSHA != testDispatchSHA || !reflect.DeepEqual(got.BaseCommitsAhead, &ahead) {
		t.Fatalf("execution %+v, want the run of attempt 1 from %s with its base move", got, t0)
	}
	if view.Task.ID != "task-1" || view.Task.Issue.Title != testIssueTitle || view.Task.IssueRef != testIssueRef {
		t.Fatalf("task %+v, want task-1", view.Task)
	}
	// The store numbers the task's revisions, and rev-2 is its first.
	if view.Revision.ID != "rev-2" || view.Revision.Number != 1 || view.Revision.SHA256 != testPlanSHA {
		t.Fatalf("revision %+v, want rev-2 as number 1", view.Revision)
	}
	if want := testApproval(); view.Approval.ID != want.ID || !view.Approval.ApprovedAt.Equal(want.ApprovedAt) {
		t.Fatalf("approval %+v, want %+v", view.Approval, want)
	}
	snapshot := view.Snapshot
	if view.SnapshotSHA256 != testSnapshotSHA || snapshot.Agent != claudeAgent() || snapshot.PermissionCeiling != domain.PermissionModeAuto ||
		snapshot.Prompt != "## LADO rules\n\nRun the tests before you push.\n" {
		t.Fatalf("snapshot %s %+v, want the approval's", view.SnapshotSHA256, snapshot)
	}

	// A session that is not an execution has no view.
	_, err = sf.svc.Execution(ctx, "proj-1-orchestrator-1")
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) || apiErr.Code != "LADO_EXECUTION_NOT_FOUND" || apiErr.Kind != apierr.KindNotFound {
		t.Fatalf("Execution of another session = %v, want LADO_EXECUTION_NOT_FOUND", err)
	}
}

// A settings change is stored with an audit event the API made; the current
// settings and settings out of range write nothing.
func TestSetSettingsAuditsTheChangeAsTheAPI(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	want := domain.LadoDispatchSettings{MaxConcurrent: 3, MaxRunMinutes: 120, HoldOnMemoryTight: false, MaxHeavyRuns: domain.LadoHeavyAuto}

	stored, err := f.svc.SetSettings(ctx, want)
	// The plan request settings the change leaves out keep their values.
	want.MaxPlanWorkers, want.PlanReview = domain.LadoDefaultMaxPlanWorkers, domain.DefaultLadoPlanReviewSettings()
	want.MaxWorkers, want.HoldOnDiskLow, want.MinFreeDiskGB = domain.LadoDefaultMaxWorkers, true, domain.LadoDefaultMinFreeDiskGB
	want.RestoreOnStart = domain.LadoRestoreOnStartOn
	want.UpdatedAt = t0
	if err != nil || !reflect.DeepEqual(stored, want) {
		t.Fatalf("SetSettings = %+v, %v; want %+v", stored, err, want)
	}
	if len(f.store.settingsEvents) != 1 {
		t.Fatalf("audit events %+v, want one", f.store.settingsEvents)
	}
	event := f.store.settingsEvents[0]
	var payload map[string]map[string]any
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		t.Fatalf("payload %s: %v", event.Payload, err)
	}
	wantPayload := map[string]map[string]any{
		"from": {"maxConcurrent": 2.0, "maxRunMinutes": 480.0, "holdOnMemoryTight": true, "maxPlanWorkers": 2.0, "planReviewSkip": true, "planReviewSkipMaxPaths": 3.0,
			"maxWorkers": 6.0, "holdOnDiskLow": true, "minFreeDiskGb": 10.0, "restoreOnStart": true, "maxHeavyRuns": -1.0},
		"to": {"maxConcurrent": 3.0, "maxRunMinutes": 120.0, "holdOnMemoryTight": false, "maxPlanWorkers": 2.0, "planReviewSkip": true, "planReviewSkipMaxPaths": 3.0,
			"maxWorkers": 6.0, "holdOnDiskLow": true, "minFreeDiskGb": 10.0, "restoreOnStart": true, "maxHeavyRuns": -1.0},
	}
	for side := range payload {
		delete(payload[side], "planReviewPatterns")
	}
	if event.Actor != "api" || event.Action != "dispatch.settings_changed" || event.SubjectKind != "dispatch_settings" ||
		!event.At.Equal(t0) || !reflect.DeepEqual(payload, wantPayload) {
		t.Fatalf("audit event %+v with payload %v, want the API's change from the defaults", event, payload)
	}

	f.setClock(t0.Add(time.Minute))
	if again, err := f.svc.SetSettings(ctx, want); err != nil || !reflect.DeepEqual(again, want) || len(f.store.settingsEvents) != 1 {
		t.Fatalf("SetSettings with the current settings = %+v, %v after %d events; want them unchanged", again, err, len(f.store.settingsEvents))
	}

	for _, bad := range []domain.LadoDispatchSettings{
		{MaxConcurrent: 0, MaxRunMinutes: 480},
		{MaxConcurrent: 9, MaxRunMinutes: 480},
		{MaxConcurrent: 2, MaxRunMinutes: 30},
		{MaxConcurrent: 2, MaxRunMinutes: -60},
	} {
		_, err := f.svc.SetSettings(ctx, bad)
		var apiErr *apierr.Error
		if !errors.As(err, &apiErr) || apiErr.Code != "LADO_DISPATCH_SETTINGS_INVALID" || apiErr.Kind != apierr.KindInvalid {
			t.Fatalf("SetSettings(%+v) = %v, want LADO_DISPATCH_SETTINGS_INVALID", bad, err)
		}
	}
	if current, err := f.svc.Settings(ctx); err != nil || !reflect.DeepEqual(current, want) || len(f.store.settingsEvents) != 1 {
		t.Fatalf("settings after refused changes = %+v, %v; want %+v", current, err, want)
	}
}

// Restoring the sessions a reboot stopped is a dispatch setting: a change
// that names it stores it with its audit event, and one that leaves it out
// keeps it.
func TestSetSettingsKeepsRestoreOnStartUnlessTheChangeNamesIt(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if got, err := f.svc.Settings(ctx); err != nil || got.RestoreOnStart != domain.LadoRestoreOnStartOn {
		t.Fatalf("default = %q, %v; want restore on", got.RestoreOnStart, err)
	}

	off, err := f.svc.SetSettings(ctx, domain.LadoDispatchSettings{MaxConcurrent: 2, MaxRunMinutes: 480, HoldOnMemoryTight: true, RestoreOnStart: domain.LadoRestoreOnStartOff})
	if err != nil || off.RestoreOnStart != domain.LadoRestoreOnStartOff || len(f.store.settingsEvents) != 1 {
		t.Fatalf("turning it off = %q, %v after %d events; want it off with one event", off.RestoreOnStart, err, len(f.store.settingsEvents))
	}
	var payload map[string]map[string]any
	if err := json.Unmarshal(f.store.settingsEvents[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["from"]["restoreOnStart"] != true || payload["to"]["restoreOnStart"] != false {
		t.Fatalf("audit payload = %v, want restoreOnStart from true to false", payload)
	}

	kept, err := f.svc.SetSettings(ctx, domain.LadoDispatchSettings{MaxConcurrent: 3, MaxRunMinutes: 480, HoldOnMemoryTight: true})
	if err != nil || kept.RestoreOnStart != domain.LadoRestoreOnStartOff || kept.MaxConcurrent != 3 {
		t.Fatalf("a change that leaves it out = %+v, %v; want it still off", kept, err)
	}

	_, err = f.svc.SetSettings(ctx, domain.LadoDispatchSettings{MaxConcurrent: 3, MaxRunMinutes: 480, HoldOnMemoryTight: true, RestoreOnStart: "sometimes"})
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) || apiErr.Code != "LADO_DISPATCH_SETTINGS_INVALID" {
		t.Fatalf("an unknown value = %v, want LADO_DISPATCH_SETTINGS_INVALID", err)
	}
}

// Issue #118: changing the heavy runs alone is a change, its audit event
// shows both values, sending it again changes nothing, and a value out of
// range is refused.
func TestSetSettingsRecordsTheHeavyRuns(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	from := domain.LadoHeavyAuto
	for i, runs := range []int{3, 0, domain.LadoHeavyAuto} {
		change := domain.DefaultLadoDispatchSettings()
		change.MaxHeavyRuns = runs
		stored, err := f.svc.SetSettings(ctx, change)
		if err != nil || stored.MaxHeavyRuns != runs || len(f.store.settingsEvents) != i+1 {
			t.Fatalf("SetSettings with %d heavy runs = %+v, %v after %d events; want it stored with event %d", runs, stored, err, len(f.store.settingsEvents), i+1)
		}
		var payload map[string]map[string]any
		if err := json.Unmarshal(f.store.settingsEvents[i].Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload["from"]["maxHeavyRuns"] != float64(from) || payload["to"]["maxHeavyRuns"] != float64(runs) {
			t.Fatalf("audit payload = %v, want maxHeavyRuns from %d to %d", payload, from, runs)
		}
		if again, err := f.svc.SetSettings(ctx, change); err != nil || again.MaxHeavyRuns != runs || len(f.store.settingsEvents) != i+1 {
			t.Fatalf("SetSettings with %d heavy runs again = %+v, %v after %d events; want no new event", runs, again, err, len(f.store.settingsEvents))
		}
		from = runs
	}

	for _, runs := range []int{domain.LadoHeavyAuto - 1, domain.LadoMaxHeavyRuns + 1} {
		bad := domain.DefaultLadoDispatchSettings()
		bad.MaxHeavyRuns = runs
		_, err := f.svc.SetSettings(ctx, bad)
		var apiErr *apierr.Error
		if !errors.As(err, &apiErr) || apiErr.Code != "LADO_DISPATCH_SETTINGS_INVALID" || len(f.store.settingsEvents) != 3 {
			t.Fatalf("SetSettings with %d heavy runs = %v after %d events, want LADO_DISPATCH_SETTINGS_INVALID and no new event", runs, err, len(f.store.settingsEvents))
		}
	}
}
