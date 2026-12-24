package project_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/service/project"
)

// AddRepo moves the project's root, which LADO's repositories hang on, so a
// project in LADO mode refuses it and stays as it was (#108).
func TestAddRepoIsRefusedInLadoMode(t *testing.T) {
	ctx := context.Background()
	f := newRepoFixture(t)
	ao, landing := f.repo(t, "ao"), f.repo(t, "landing")
	if _, err := f.mgr.Add(ctx, project.AddInput{Path: ao, ProjectID: ptr("ao")}); err != nil {
		t.Fatalf("add project: %v", err)
	}
	if _, err := f.store.SetLadoMode(ctx, "ao", true, time.Now()); err != nil {
		t.Fatalf("turn LADO on: %v", err)
	}
	before, _, err := f.store.GetProject(ctx, "ao")
	if err != nil {
		t.Fatal(err)
	}

	_, err = f.mgr.AddRepo(ctx, "ao", project.AddRepoInput{Path: landing})
	wantCode(t, err, "LADO_PROJECT_ADD_REPO_BLOCKED")
	after, _, err := f.store.GetProject(ctx, "ao")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(after, before) || after.Path != ao || after.RootManaged {
		t.Fatalf("a refused repository changed the project: %+v, was %+v", after, before)
	}
	if repos, err := f.store.ListWorkspaceRepos(ctx, "ao"); err != nil || len(repos) != 0 {
		t.Fatalf("repositories = %+v, %v, want none", repos, err)
	}

	if _, err := f.store.SetLadoMode(ctx, "ao", false, time.Now()); err != nil {
		t.Fatalf("turn LADO off: %v", err)
	}
	if p, err := f.mgr.AddRepo(ctx, "ao", project.AddRepoInput{Path: landing}); err != nil || !p.RootManaged {
		t.Fatalf("AddRepo outside LADO mode = %+v, %v, want upstream's conversion", p, err)
	}
}
