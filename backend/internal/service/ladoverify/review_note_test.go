package ladoverify

// LADO fork (#62): LADO's note for AO's reviewer of an upstream sync head,
// with real git (upstreamSetup builds the fork and the remote inc).

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// reviewNoteSync makes the sync head of upstream-sync.ko.md on a worker's
// branch: a commit of ours, the release v1.2.3 merged with --no-ff, and
// another commit of ours. It returns the commits.
func reviewNoteSync(r *upstreamRepo) (before, merge, after string) {
	r.t.Helper()
	work := r.worktree(t0, "sync/upstream-v1.2.3")
	before = r.upstreamOurs(work, "before.md", "feat: 동기화 전에 설정을 고친다")
	merge = r.upstreamMerge(work, "refs/remotes/inc/tags/v1.2.3", "merge: 원본 정식판 v1.2.3 을 받는다")
	after = r.upstreamOurs(work, "after.md", "fix: 동기화 뒤 빌드를 고친다")
	return before, merge, after
}

// reviewNoteOf asks LADO for the note of worker's review of the PR at head.
func reviewNoteOf(r *upstreamRepo, worker domain.SessionID, prURL, head string) string {
	r.t.Helper()
	note, err := r.f.svc.ReviewTaskNote(r.f.ctx, worker, prURL, head)
	if err != nil {
		r.t.Fatalf("ReviewTaskNote(%s, %s, %s) = %v", worker, prURL, shortCommit(head), err)
	}
	return note
}

// reviewNoteCommand returns the command of the note's line that starts with
// prefix, split into its arguments.
func reviewNoteCommand(t *testing.T, note, prefix string) []string {
	t.Helper()
	for line := range strings.SplitSeq(note, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, prefix) {
			return strings.Fields(line)
		}
	}
	t.Fatalf("the note has no command starting %q:\n%s", prefix, note)
	return nil
}

// TestReviewNoteSyncHeadWithoutARecord: a worker triggers its review as soon
// as it opens the PR, before LADO stored the head's record. The note names
// the release and the remote, and gives the three commands with full
// commits: the log of every commit of ours, the remerge-diff of the merge
// of ours, and the diff after the sync merge. The log, run as the note
// writes it, shows the commit of ours before the sync merge and no upstream
// commit.
func TestReviewNoteSyncHeadWithoutARecord(t *testing.T) {
	r := upstreamSetup(t)
	before, merge, after := reviewNoteSync(r)
	exec := r.f.addExecution("1", after)

	note := reviewNoteOf(r, exec.SessionID, exec.PR.URL, after)
	t.Logf("the note:\n%s", note)
	if _, stored := r.f.store.recordOf(exec.SessionID, after); stored {
		t.Fatal("the note stored a record of the head")
	}
	for _, want := range []string{
		exec.PR.URL, after, "v1.2.3", domain.LadoUpstreamRemote, r.inc,
		"git log -p --no-merges " + after + " --not " + r.main + " " + r.v123 + "\n",
		"git show --remerge-diff " + merge + "\n",
		"git diff " + merge + " " + after + "\n",
	} {
		if !strings.Contains(note, want) {
			t.Errorf("the note lacks %q:\n%s", want, note)
		}
	}

	log := reviewNoteCommand(t, note, "git log ")
	out := r.git(t0, r.dir, log[1:]...)
	for _, want := range []string{before, "feat: 동기화 전에 설정을 고친다", after, "fix: 동기화 뒤 빌드를 고친다", "src/before.md"} {
		if !strings.Contains(out, want) {
			t.Errorf("%s shows no %q:\n%s", strings.Join(log, " "), want, out)
		}
	}
	for _, upstream := range []string{"Bump the version for the release", "Write the release notes", "upstream/version.txt"} {
		if strings.Contains(out, upstream) {
			t.Errorf("%s shows the upstream %q:\n%s", strings.Join(log, " "), upstream, out)
		}
	}
	remerge := reviewNoteCommand(t, note, "git show --remerge-diff ")
	if got := r.git(t0, r.dir, remerge[1:]...); !strings.Contains(got, merge) {
		t.Errorf("%s does not show the merge:\n%s", strings.Join(remerge, " "), got)
	}
	diff := reviewNoteCommand(t, note, "git diff ")
	if got := r.git(t0, r.dir, diff[1:]...); !strings.Contains(got, "src/after.md") || strings.Contains(got, "upstream/") {
		t.Errorf("%s = %q, want only the change of ours after the merge", strings.Join(diff, " "), got)
	}
}

// TestReviewNoteNoneForHeadsThatAreNoSync: a head with only commits of ours,
// one that merged origin's main again, and a PR that is no LADO PR get no
// note. None of them reads the remote: inc is gone, and no error comes back.
func TestReviewNoteNoneForHeadsThatAreNoSync(t *testing.T) {
	r := upstreamSetup(t)
	work := r.worktree(t0, "feat/login")
	ours := r.upstreamOurs(work, "login.md", "feat: 로그인 화면을 더한다")
	r.write(r.upstream, "src/main.md", "main moved\n")
	r.commit(t0, r.upstream, "feat: main 을 옮긴다")
	r.publish(t0)
	r.git(t0, r.dir, "fetch", "-q", "origin")
	withMain := r.upstreamMerge(work, "refs/remotes/origin/main", "merge: main 을 다시 받는다")
	if err := os.Rename(r.inc, r.inc+".moved"); err != nil {
		t.Fatal(err)
	}

	exec := r.f.addExecution("1", withMain)
	for _, head := range []string{ours, withMain} {
		if note := reviewNoteOf(r, exec.SessionID, exec.PR.URL, head); note != "" {
			t.Errorf("note of %s = %q, want none", shortCommit(head), note)
		}
	}
	if note := reviewNoteOf(r, "ao-7", "https://github.com/acme/demo/pull/99", withMain); note != "" {
		t.Errorf("note of a PR that is no LADO PR = %q, want none", note)
	}
	if strings.Contains(r.logs.String(), upstreamWarning) {
		t.Errorf("a head that is no sync read the remote:\n%s", r.logs.String())
	}
}

// TestReviewNoteForAReviewAnotherSessionTriggered: a resolve worker, no
// execution, triggers the review of the execution's PR. LADO finds the
// execution by the record that names the PR and gives the same note. A
// session that is no execution gets none for a PR no LADO record names.
func TestReviewNoteForAReviewAnotherSessionTriggered(t *testing.T) {
	r := upstreamSetup(t)
	before, _, after := reviewNoteSync(r)
	exec := r.f.addExecution("1", after)
	want := reviewNoteOf(r, exec.SessionID, exec.PR.URL, after)
	if want == "" {
		t.Fatal("the execution's own review got no note")
	}

	if note := reviewNoteOf(r, "resolve-1", exec.PR.URL, after); note != "" {
		t.Fatalf("note before a LADO record names the PR = %q, want none", note)
	}
	// LADO recorded an earlier head of the PR.
	if _, err := r.f.store.UpsertLadoVerification(r.f.ctx, domain.LadoVerification{
		ExecutionSessionID: exec.SessionID, HeadSHA: before, PRURL: exec.PR.URL, Notified: []string{}, ComputedAt: t0,
	}); err != nil {
		t.Fatal(err)
	}
	if got := reviewNoteOf(r, "resolve-1", exec.PR.URL, after); got != want {
		t.Fatalf("note of the resolve worker's review =\n%s\nwant the execution's\n%s", got, want)
	}
}

// TestReviewNoteTakesNoVerifyLock: the loop triggers a review while it holds
// the lock of a record's computation, so the note must not take it.
func TestReviewNoteTakesNoVerifyLock(t *testing.T) {
	r := upstreamSetup(t)
	_, _, after := reviewNoteSync(r)
	exec := r.f.addExecution("1", after)
	r.f.svc.verifyMu.Lock()
	defer r.f.svc.verifyMu.Unlock()
	type result struct {
		note string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		note, err := r.f.svc.ReviewTaskNote(context.Background(), exec.SessionID, exec.PR.URL, after)
		done <- result{note, err}
	}()
	select {
	case got := <-done:
		if got.err != nil || got.note == "" {
			t.Fatalf("ReviewTaskNote = %q, %v; want the note", got.note, got.err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("ReviewTaskNote waits on the lock of a record's computation")
	}
}

// TestReviewNoteFailsWhenLADOCannotTell: a sync head whose remote cannot be
// read, with no list read before, gives an error: the launcher then starts
// the review without a note and logs why.
func TestReviewNoteFailsWhenLADOCannotTell(t *testing.T) {
	r := upstreamSetup(t)
	_, _, after := reviewNoteSync(r)
	exec := r.f.addExecution("1", after)
	if err := os.Rename(r.inc, r.inc+".moved"); err != nil {
		t.Fatal(err)
	}
	note, err := r.f.svc.ReviewTaskNote(r.f.ctx, exec.SessionID, exec.PR.URL, after)
	if err == nil || note != "" {
		t.Fatalf("ReviewTaskNote = %q, %v; want an error", note, err)
	}
}

// #62 review: the note asks AO's reviewer to leave the upstream changes out
// only when the remote is the official upstream repository; for any other
// URL it warns first and asks for the whole diff. The URL stands as code.
func TestReviewNoteWarnsWhenTheRemoteIsNotUpstream(t *testing.T) {
	for _, url := range []string{
		"https://github.com/OrchestratorInc/agent-orchestrator.git",
		"https://github.com/orchestratorinc/agent-orchestrator",
		"git@github.com:OrchestratorInc/agent-orchestrator.git",
		"ssh://git@github.com/OrchestratorInc/agent-orchestrator.git",
	} {
		if !reviewNoteOfficialURL(url) {
			t.Errorf("reviewNoteOfficialURL(%q) = false, want true", url)
		}
	}
	for _, url := range []string{
		"https://github.com/OrchestratorInc/agent-orchestrator-fork.git",
		"https://github.com/lloydkwon/agent-orchestrator.git",
		"https://github.com.evil.example/OrchestratorInc/agent-orchestrator.git",
		"/tmp/inc.git",
	} {
		if reviewNoteOfficialURL(url) {
			t.Errorf("reviewNoteOfficialURL(%q) = true, want false", url)
		}
	}

	head, merge, tag := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	sync := domain.LadoUpstreamSync{Remote: domain.LadoUpstreamRemote, Base: strings.Repeat("d", 40),
		Merges: []domain.LadoUpstreamMerge{{Commit: merge, Tag: "v0.15.8", TagCommit: tag}}, OwnMerges: []string{merge}}
	sync.URL = "https://github.com/OrchestratorInc/agent-orchestrator.git"
	official := reviewNoteText("https://github.com/acme/demo/pull/1", head, sync)
	if strings.Contains(official, "Warning") || !strings.Contains(official, "Do not review the upstream changes") ||
		!strings.Contains(official, "(`"+sync.URL+"`)") {
		t.Errorf("the note of the official remote:\n%s", official)
	}
	sync.URL = "/tmp/inc.git"
	other := reviewNoteText("https://github.com/acme/demo/pull/1", head, sync)
	if !strings.HasPrefix(strings.SplitN(other, "\n\n", 2)[1], "**Warning:**") || strings.Contains(other, "Do not review") ||
		!strings.Contains(other, "review the pull request's whole diff") || !strings.Contains(other, "git show --remerge-diff "+merge) {
		t.Errorf("the note of another remote:\n%s", other)
	}
}
