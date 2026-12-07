package ladoqueue

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// fakeRunKnowledge answers NotesCreatedByRun as the knowledge store does:
// the notes still in the folder whose first revision a session of the entry
// wrote. createdBy is each note's first writer's client request id; a note
// the run's workers only updated keeps an earlier writer.
type fakeRunKnowledge struct {
	notes     []domain.LadoKnowledgeEntry
	createdBy map[string]string
	err       error
	asked     []domain.LadoQueueEntryID
	projects  []domain.ProjectID
}

func (f *fakeRunKnowledge) NotesCreatedByRun(_ context.Context, projectID domain.ProjectID, entry domain.LadoQueueEntryID) ([]domain.LadoKnowledgeEntry, error) {
	f.asked = append(f.asked, entry)
	f.projects = append(f.projects, projectID)
	if f.err != nil {
		return nil, f.err
	}
	var out []domain.LadoKnowledgeEntry
	for _, note := range f.notes {
		if req, ok := domain.ParseLadoRunClientRequestID(f.createdBy[note.Slug]); ok && req.Entry == entry {
			out = append(out, note)
		}
	}
	return out, nil
}

// The paragraph lists the run's new notes by slug, asks for merging or
// archiving them before the pull request, and is left out when there are
// none.
func TestIntegrationPromptListsTheRunsNewNotes(t *testing.T) {
	task := domain.LadoTask{ID: "task-1", IssueRef: "github:acme/app#12", Repo: domain.TrackerRepo{Provider: domain.TrackerProviderGitHub, Native: "acme/app"}}
	run := domain.LadoPartRun{Branch: "lado/run", BaseBranch: "main", HeadSHA: "def"}
	part := domain.LadoTaskPart{PartID: "a", Title: "A", Steps: []int{1}}
	notes := []domain.LadoKnowledgeEntry{
		{Slug: "part-b-map", Title: "Where part b\nlives", Revision: 1},
		{Slug: "part-a-map", Title: "Where part a lives", Revision: 2},
	}
	prompt := integrationPrompt(task, mrRunInput(mrPlanText), nil, run, []domain.LadoTaskPart{part}, nil, notes)
	wantAll(t, "integration", prompt, []string{
		runKnowledgeHeading + "\n\nThe workers of this run wrote these new project knowledge notes:\n\n" +
			"- [[part-a-map]] — Where part a lives (rev 2)\n- [[part-b-map]] — Where part b lives (rev 1)\n",
		"Before you open the pull request",
		"`ao lado knowledge merge --into <area note> --base <its rev> --from <new note>@<rev>`",
		"`ao lado knowledge archive --superseded-by <area note>`",
		"Only the notes listed here are yours to merge or archive",
	}, nil)
	// It comes after the steps and the pull request guidance, before the plan.
	if k, plan := strings.Index(prompt, runKnowledgeHeading), strings.Index(prompt, "## 2. Finish the plan"); k < plan {
		t.Fatalf("the knowledge paragraph comes before the plan's steps:\n%s", prompt)
	}
	if k, plan := strings.Index(prompt, runKnowledgeHeading), strings.Index(prompt, planSection(mrRunInput(mrPlanText))); plan < k {
		t.Fatalf("the knowledge paragraph comes after the plan:\n%s", prompt)
	}

	for _, empty := range [][]domain.LadoKnowledgeEntry{nil, {}} {
		if prompt := integrationPrompt(task, mrRunInput(mrPlanText), nil, run, []domain.LadoTaskPart{part}, nil, empty); strings.Contains(prompt, runKnowledgeHeading) ||
			strings.Contains(prompt, "ao lado knowledge") {
			t.Fatalf("a run without new notes got the paragraph:\n%s", prompt)
		}
	}

	// A long list is capped.
	var many []domain.LadoKnowledgeEntry
	for i := range runKnowledgeMax + 3 {
		many = append(many, domain.LadoKnowledgeEntry{Slug: "n-" + strings.Repeat("x", 3) + string(rune('a'+i%26)) + string(rune('a'+i/26)), Title: "T", Revision: 1})
	}
	long := runKnowledgeParagraph(many)
	if got := strings.Count(long, "\n- [["); got != runKnowledgeMax || !strings.Contains(long, "- and 3 more, which the folder's index.md lists") {
		t.Fatalf("a long list shows %d notes:\n%s", got, long)
	}
}

// The integration worker's prompt carries the notes the run's sessions made
// and not a note an earlier task made that a part worker only updated; a
// list LADO cannot read leaves the paragraph out and the start goes on.
func TestTheIntegrationWorkerGetsTheRunsNewNotes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		wants bool
	}{
		{"listed", nil, true},
		{"unreadable", errors.New("disk on fire"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pf := newPartsFixture(t)
			knowledge := &fakeRunKnowledge{
				notes: []domain.LadoKnowledgeEntry{
					{Slug: "part-a-map", Title: "Part a", Revision: 1},
					{Slug: "merge-notes", Title: "Merge", Revision: 3},
					{Slug: "area-map", Title: "The area", Revision: 7},
					{Slug: "other-task-map", Title: "Another task", Revision: 1},
				},
				createdBy: map[string]string{
					"part-a-map":  domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: storeEntry, Role: domain.LadoRolePart, Part: "a", Attempt: 2}),
					"merge-notes": domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: storeEntry, Role: domain.LadoRoleMerge, Part: "b", Attempt: 1}),
					// An area note an earlier task made, which part c updated.
					"area-map":       domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: "lado-queue-old", Role: domain.LadoRolePart, Part: "c", Attempt: 1}),
					"other-task-map": domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: "lado-queue-9", Role: domain.LadoRoleIntegration, Attempt: 1}),
				},
				err: tc.err,
			}
			pf.svc.deps.Knowledge = knowledge
			pf.tick(t, t0)
			parts := pf.parts(t, storeEntry)
			pf.commitParts(t, "a", "b")
			pf.reportDone(t, parts["a"].SessionID, "nothing")
			pf.reportDone(t, parts["b"].SessionID, "nothing")
			pf.tick(t, t0.Add(time.Minute))
			pf.commitParts(t, "c")
			pf.reportDone(t, pf.parts(t, storeEntry)["c"].SessionID, "nothing")
			pf.tick(t, t0.Add(2*time.Minute))

			spawns := pf.sessions.spawned()
			last := spawns[len(spawns)-1]
			if last.ClientRequestID != "lado:lado-queue-1/integration/1" {
				t.Fatalf("spawned %v, want the integration worker", spawnIDs(spawns))
			}
			if !slices.Equal(knowledge.asked, []domain.LadoQueueEntryID{storeEntry}) || knowledge.projects[0] != "proj-1" {
				t.Fatalf("asked %v of %v, want the run's entry once, of its project", knowledge.asked, knowledge.projects)
			}
			for _, cfg := range spawns[:len(spawns)-1] {
				if strings.Contains(cfg.Prompt, runKnowledgeHeading) {
					t.Fatalf("%s got the integration worker's knowledge paragraph", cfg.ClientRequestID)
				}
			}
			if got := strings.Contains(last.Prompt, runKnowledgeHeading); got != tc.wants {
				t.Fatalf("knowledge paragraph present = %v, want %v:\n%s", got, tc.wants, last.Prompt)
			}
			if !tc.wants {
				if !strings.Contains(pf.logs.String(), "disk on fire") {
					t.Fatalf("the failure was not logged: %s", pf.logs.String())
				}
				return
			}
			for _, want := range []string{"- [[merge-notes]] — Merge (rev 3)", "- [[part-a-map]] — Part a (rev 1)"} {
				if !strings.Contains(last.Prompt, want) {
					t.Fatalf("the integration prompt lacks %q:\n%s", want, last.Prompt)
				}
			}
			for _, slug := range []string{"area-map", "other-task-map"} {
				if strings.Contains(last.Prompt, "[["+slug+"]]") {
					t.Fatalf("the integration prompt lists %s, which the run did not make:\n%s", slug, last.Prompt)
				}
			}
		})
	}
}
