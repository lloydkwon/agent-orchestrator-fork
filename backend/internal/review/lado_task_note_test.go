package review

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// ladoTaskFile launches a reviewer for spec, by spawning it or by notifying
// its running pane, with source installed, and returns the task.md the
// reviewer was pointed at.
func ladoTaskFile(t *testing.T, spec LaunchSpec, notify bool, source LadoTaskNote) string {
	t.Helper()
	SetLadoTaskNote(source)
	reviewer := &fakeReviewer{}
	l := NewLauncher(fakeReviewerResolver{reviewer: reviewer, ok: true}, &fakeRuntime{}, t.TempDir())
	var err error
	if notify {
		err = l.Notify(context.Background(), "review-mer-1", spec)
	} else {
		_, err = l.Spawn(context.Background(), spec)
	}
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	if reviewer.gotInv.TaskPromptFile == "" {
		t.Fatal("the reviewer got no task file")
	}
	data, err := os.ReadFile(reviewer.gotInv.TaskPromptFile)
	if err != nil {
		t.Fatalf("read the task: %v", err)
	}
	return string(data)
}

// TestLadoTaskNoteEndsTheReviewTask is the review hook of #62: with a
// source that has a note for the PR, LADO's note ends the reviewer's task.md,
// on a launch and on a notice to a running reviewer; without a source, with
// a source error or a blank note, task.md is AO's text as before.
func TestLadoTaskNoteEndsTheReviewTask(t *testing.T) {
	t.Cleanup(func() { SetLadoTaskNote(nil) })
	const note = "## LADO: upstream sync\n\nReview the commits of ours."
	var asked []string
	withNote := func(_ context.Context, worker domain.SessionID, prURL, head string) (string, error) {
		asked = append(asked, string(worker)+" "+prURL+" "+head)
		return "\n" + note + "\n\n", nil
	}
	failing := func(context.Context, domain.SessionID, string, string) (string, error) {
		return "", errors.New("LADO could not read the release tags")
	}
	blank := func(context.Context, domain.SessionID, string, string) (string, error) { return " \n", nil }

	for _, notify := range []bool{false, true} {
		name := map[bool]string{false: "launch", true: "notify"}[notify]
		t.Run(name, func(t *testing.T) {
			ao := ladoTaskFile(t, launchSpec(), notify, nil)
			if !strings.Contains(ao, "https://github.com/o/r/pull/1") || strings.Contains(ao, "LADO") || !strings.HasSuffix(ao, "\n") {
				t.Fatalf("task without a source = %q, want AO's task", ao)
			}
			asked = nil
			want := strings.TrimRight(ao, "\n") + "\n\n" + note + "\n"
			if got := ladoTaskFile(t, launchSpec(), notify, withNote); got != want {
				t.Fatalf("task with a note =\n%q\nwant AO's task and the note\n%q", got, want)
			}
			if !slices.Equal(asked, []string{"mer-1 https://github.com/o/r/pull/1 sha1"}) {
				t.Fatalf("the source was asked %q, want once for worker mer-1's PR at its head", asked)
			}
			if got := ladoTaskFile(t, launchSpec(), notify, failing); got != ao {
				t.Fatalf("task when the source fails = %q, want AO's task %q", got, ao)
			}
			if got := ladoTaskFile(t, launchSpec(), notify, blank); got != ao {
				t.Fatalf("task with a blank note = %q, want AO's task %q", got, ao)
			}
		})
	}
}

// TestLadoTaskNoteAsksForEveryQueuedPR: a queue of PRs asks the source for
// each PR at its head, and the notes of the PRs that have one end the task
// in queue order; a PR whose note fails adds nothing.
func TestLadoTaskNoteAsksForEveryQueuedPR(t *testing.T) {
	t.Cleanup(func() { SetLadoTaskNote(nil) })
	spec := launchSpec()
	spec.ReviewQueue = []ports.ReviewTask{
		{RunID: "run-1", PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1"},
		{RunID: "run-2", PRURL: "https://github.com/o/r/pull/2", TargetSHA: "sha2"},
		{RunID: "run-3", PRURL: "https://github.com/o/r/pull/3", TargetSHA: "sha3"},
	}
	ao := ladoTaskFile(t, spec, false, nil)
	var asked []string
	source := func(_ context.Context, _ domain.SessionID, prURL, head string) (string, error) {
		asked = append(asked, prURL+" "+head)
		switch head {
		case "sha1":
			return "", nil
		case "sha2":
			return "", errors.New("LADO could not tell")
		}
		return "Note for " + prURL, nil
	}
	got := ladoTaskFile(t, spec, false, source)
	if want := strings.TrimRight(ao, "\n") + "\n\nNote for https://github.com/o/r/pull/3\n"; got != want {
		t.Fatalf("task =\n%q\nwant AO's task and the third PR's note\n%q", got, want)
	}
	want := []string{"https://github.com/o/r/pull/1 sha1", "https://github.com/o/r/pull/2 sha2", "https://github.com/o/r/pull/3 sha3"}
	if !slices.Equal(asked, want) {
		t.Fatalf("the source was asked %q, want %q", asked, want)
	}
}
