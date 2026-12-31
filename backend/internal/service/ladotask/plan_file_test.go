package ladotask

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// approvedRun approves the fixture's plan and returns the task and its
// revision.
func approvedRun(t *testing.T, pf *planFixture) (domain.LadoTask, domain.LadoPlanRevision) {
	t.Helper()
	rev := pf.planned(t)
	if _, err := pf.svc.ApprovePlan(context.Background(), rev.ID, rev.SHA256, policyA, pf.proof(rev.ID)); err != nil {
		t.Fatalf("ApprovePlan: %v", err)
	}
	return pf.latest(t), rev
}

func TestRunInputKeepsThePinnedPlanAsAReadOnlyFile(t *testing.T) {
	pf := newPlanFixture(t)
	ctx := context.Background()
	task, rev := approvedRun(t, pf)

	in, err := pf.svc.RunInput(ctx, task)
	if err != nil {
		t.Fatalf("RunInput: %v", err)
	}
	want := filepath.Join(pf.dataDir, "lado", "runs", string(rev.ID), PlanFileName)
	if in.PlanFile != want {
		t.Fatalf("plan file = %q, want %q", in.PlanFile, want)
	}
	data, err := os.ReadFile(in.PlanFile)
	if err != nil || string(data) != in.PlanText {
		t.Fatalf("plan file holds %q (%v), want the pinned plan byte for byte", data, err)
	}
	pinned, _ := pf.blobs.Get(rev.SHA256, domain.LadoPlanMaxBytes)
	if string(data) != string(pinned) {
		t.Fatal("plan file differs from the pinned blob")
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(in.PlanFile); err != nil || info.Mode().Perm()&0o222 != 0 {
			t.Fatalf("plan file mode = %v (%v), want read-only", info.Mode(), err)
		}
	}

	// Each part, merge and integration worker reads the input again: the
	// read-only file is compared, not written again.
	again, err := pf.svc.RunInput(ctx, task)
	if err != nil || again.PlanFile != in.PlanFile {
		t.Fatalf("second RunInput = %q, %v; want the same file", again.PlanFile, err)
	}

	// A file that no longer holds the pinned plan, as a worker that
	// replaced it leaves it, is written again.
	if err := os.Chmod(in.PlanFile, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(in.PlanFile, []byte("not the plan"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixed, err := pf.svc.RunInput(ctx, task)
	if err != nil || fixed.PlanFile != in.PlanFile {
		t.Fatalf("RunInput over a changed plan file = %q, %v; want the same file", fixed.PlanFile, err)
	}
	if data, err := os.ReadFile(in.PlanFile); err != nil || string(data) != in.PlanText {
		t.Fatalf("plan file after RunInput holds %q (%v), want the pinned plan again", data, err)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(in.PlanFile); err != nil || info.Mode().Perm()&0o222 != 0 {
			t.Fatalf("rewritten plan file mode = %v (%v), want read-only", info.Mode(), err)
		}
	}
}

// The plan file is a copy of the plan the prompt carries: a file LADO cannot
// write leaves the input without its path and never fails the run.
func TestRunInputGoesOnWithoutAPlanFileItCannotWrite(t *testing.T) {
	pf := newPlanFixture(t)
	ctx := context.Background()
	task, rev := approvedRun(t, pf)
	// A file where the revision's runs folder would be: nothing can go in it.
	runs := filepath.Join(pf.dataDir, "lado", "runs")
	if err := os.MkdirAll(runs, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runs, string(rev.ID)), []byte("in the way"), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := pf.svc.RunInput(ctx, task)
	if err != nil {
		t.Fatalf("RunInput with a runs folder it cannot make = %v, want nil", err)
	}
	if in.PlanFile != "" || in.PlanText == "" {
		t.Fatalf("input = plan file %q, plan %d bytes; want no file and the plan", in.PlanFile, len(in.PlanText))
	}
}

func TestRunsDirRefusesIDsThatAreNotOneSegment(t *testing.T) {
	for _, id := range []domain.LadoPlanRevisionID{"", ".", "..", "a/b", `a\b`, "c:x"} {
		if got := RunsDir("/data", id); got != "" {
			t.Fatalf("RunsDir(%q) = %q, want none", id, got)
		}
	}
	if got := RunsDir("", "rev-1"); got != "" {
		t.Fatalf("RunsDir without a data dir = %q", got)
	}
	if _, err := writePlanFile(t.TempDir(), "..", []byte("x")); err == nil {
		t.Fatal("writePlanFile wrote outside the runs folder")
	}
}

func TestPlanDirResolverFindsTheRunsFolderBeforeTheExecutionIsLinked(t *testing.T) {
	pf := newPlanFixture(t)
	ctx := context.Background()
	task, rev := approvedRun(t, pf)
	if task.Queue.ID == "" {
		t.Fatal("approval queued no entry")
	}
	resolver := NewPlanDirResolver(pf.store, pf.dataDir)
	worker := domain.SessionRecord{ID: "demo-9", ProjectID: task.ProjectID, ClientRequestID: domain.LadoClientRequestID(task.Queue.ID, 1)}

	// No plan file yet: nothing to read.
	if dirs, err := resolver.AdditionalDirectories(ctx, worker); err != nil || dirs != nil {
		t.Fatalf("before RunInput: %q, %v; want none", dirs, err)
	}
	if _, err := pf.svc.RunInput(ctx, task); err != nil {
		t.Fatalf("RunInput: %v", err)
	}
	want := []string{filepath.Join(pf.dataDir, "lado", "runs", string(rev.ID))}
	for _, id := range []string{
		domain.LadoClientRequestID(task.Queue.ID, 1),
		domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: task.Queue.ID, Role: domain.LadoRolePart, Part: "store", Attempt: 2}),
		domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: task.Queue.ID, Role: domain.LadoRoleMerge, Part: "store", Attempt: 1}),
		domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: task.Queue.ID, Role: domain.LadoRoleIntegration, Attempt: 1}),
	} {
		worker.ClientRequestID = id
		if dirs, err := resolver.AdditionalDirectories(ctx, worker); err != nil || !reflect.DeepEqual(dirs, want) {
			t.Fatalf("%s: %q, %v; want %q", id, dirs, err, want)
		}
	}

	// Sessions that are not a LADO run's worker read nothing more.
	for _, id := range []string{
		"",
		"ui-request-1",
		domain.LadoPlanWorkerClientRequestID("req-1", domain.LadoPlanRoleDesigner, 1),
		domain.LadoClientRequestID("other-entry", 1),
	} {
		worker.ClientRequestID = id
		if dirs, err := resolver.AdditionalDirectories(ctx, worker); err != nil || dirs != nil {
			t.Fatalf("%q: %q, %v; want none", id, dirs, err)
		}
	}
}

type fakePlanDirStore struct {
	exec    domain.LadoExecution
	found   bool
	err     error
	listed  int
	listErr error
}

func (f *fakePlanDirStore) LadoExecution(context.Context, domain.SessionID) (domain.LadoExecution, bool, error) {
	return f.exec, f.found, f.err
}

func (f *fakePlanDirStore) ListLadoTasks(context.Context, domain.ProjectID, bool) ([]domain.LadoTask, error) {
	f.listed++
	return nil, f.listErr
}

func TestPlanDirResolverReadsTheLinkedExecutionsRevision(t *testing.T) {
	dataDir := t.TempDir()
	path, err := writePlanFile(dataDir, "rev-7", []byte("plan"))
	if err != nil {
		t.Fatal(err)
	}
	store := &fakePlanDirStore{exec: domain.LadoExecution{SessionID: "s-1", PlanRevisionID: "rev-7"}, found: true}
	resolver := NewPlanDirResolver(store, dataDir)
	rec := domain.SessionRecord{ID: "s-1", ProjectID: "demo", ClientRequestID: domain.LadoClientRequestID("entry-1", 1)}
	dirs, err := resolver.AdditionalDirectories(context.Background(), rec)
	if err != nil || !reflect.DeepEqual(dirs, []string{filepath.Dir(path)}) || store.listed != 0 {
		t.Fatalf("dirs = %q, %v, listed %d; want the execution's runs folder without a task scan", dirs, err, store.listed)
	}

	store.err = errors.New("db closed")
	if _, err := resolver.AdditionalDirectories(context.Background(), rec); err == nil {
		t.Fatal("a failed execution read was not reported")
	}
}

// Revision names the plan a LADO run's worker works on from its queue entry
// before the execution is linked and from the execution after, whether or not
// the plan file is there, and false for any other session.
func TestPlanDirResolverRevisionBeforeAndAfterTheExecutionIsLinked(t *testing.T) {
	pf := newPlanFixture(t)
	ctx := context.Background()
	task, rev := approvedRun(t, pf)
	resolver := NewPlanDirResolver(pf.store, "")
	worker := domain.SessionRecord{ID: "demo-9", ProjectID: task.ProjectID}
	for _, id := range []string{
		domain.LadoClientRequestID(task.Queue.ID, 1),
		domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: task.Queue.ID, Role: domain.LadoRolePart, Part: "store", Attempt: 2}),
		domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: task.Queue.ID, Role: domain.LadoRoleMerge, Part: "store", Attempt: 1}),
		domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: task.Queue.ID, Role: domain.LadoRoleIntegration, Attempt: 1}),
	} {
		worker.ClientRequestID = id
		if got, ok, err := resolver.Revision(ctx, worker); err != nil || !ok || got != rev.ID {
			t.Fatalf("%s before the link = %q, %v, %v; want %s", id, got, ok, err, rev.ID)
		}
	}
	for _, id := range []string{
		"",
		"ui-request-1",
		domain.LadoPlanWorkerClientRequestID("req-1", domain.LadoPlanRoleDesigner, 1),
		domain.LadoClientRequestID("other-entry", 1),
	} {
		worker.ClientRequestID = id
		if got, ok, err := resolver.Revision(ctx, worker); err != nil || ok || got != "" {
			t.Fatalf("%q = %q, %v, %v; want no revision", id, got, ok, err)
		}
	}

	linked, ok, err := pf.store.GetSession(ctx, pf.run(t, pf.claim(t)))
	if err != nil || !ok {
		t.Fatalf("GetSession = %v, %v", ok, err)
	}
	// Only the execution can answer once the request id names no entry.
	linked.ClientRequestID = domain.LadoClientRequestID("other-entry", 1)
	if got, ok, err := resolver.Revision(ctx, linked); err != nil || !ok || got != rev.ID {
		t.Fatalf("after the link = %q, %v, %v; want %s", got, ok, err, rev.ID)
	}

	failing := NewPlanDirResolver(&fakePlanDirStore{err: errors.New("db closed")}, "")
	if _, ok, err := failing.Revision(ctx, linked); err == nil || ok {
		t.Fatalf("a failed execution read = %v, %v; want an error", ok, err)
	}
}

// The test commands come from the pinned plan: the copy a worker can write in
// its runs folder changes nothing.
func TestRevisionTestCommandsReadThePinnedPlanNotTheCopy(t *testing.T) {
	pf := newPlanFixture(t)
	ctx := context.Background()
	task, rev := approvedRun(t, pf)
	in, err := pf.svc.RunInput(ctx, task)
	if err != nil || in.PlanFile == "" {
		t.Fatalf("RunInput = plan file %q, %v; want the copy", in.PlanFile, err)
	}
	want := []string{"go test ./..."}
	check := func(when string) {
		t.Helper()
		if got, err := pf.svc.RevisionTestCommands(ctx, rev.ID); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: test commands = %q, %v; want %q", when, got, err, want)
		}
	}
	check("with the copy")
	changed := strings.Replace(in.PlanText, "go test ./...", "true", 1)
	if changed == in.PlanText {
		t.Fatal("the fixture's plan lists no go test ./...")
	}
	if err := os.Chmod(in.PlanFile, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(in.PlanFile, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	check("with a changed copy")
	if err := os.Remove(in.PlanFile); err != nil {
		t.Fatal(err)
	}
	check("without the copy")

	if got, err := pf.svc.RevisionTestCommands(ctx, "no-such-revision"); err == nil {
		t.Fatalf("an unknown revision = %q, want an error", got)
	}
}
