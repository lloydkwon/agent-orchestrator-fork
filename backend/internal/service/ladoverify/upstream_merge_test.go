package ladoverify

// LADO fork (#62): the parts of an upstream sync joined, with real git
// (upstreamSetup): the loop records the head, the developer approves the
// integration through the dry run and the approval, AO's merge asks how to
// merge it, and AO's reviewer gets LADO's note. The note judges the head on
// its own, so it must name the same sync merges and release the record
// holds.

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// upstreamMergeFixture is upstreamSetup with the host's heads the
// integration approval reads.
func upstreamMergeFixture(t *testing.T) (*upstreamRepo, *approveFixture) {
	t.Helper()
	r := upstreamSetup(t)
	approve := &approveFixture{verifyFixture: r.f, heads: &approveHeads{}}
	r.f.svc.SetLiveHeads(approve.heads)
	return r, approve
}

// upstreamMergeApprove approves the integration of exec's head as the
// developer does after the dry run, and returns the stored record the
// approval signed.
func upstreamMergeApprove(t *testing.T, f *approveFixture, exec domain.LadoExecution, nonce string) domain.LadoVerification {
	t.Helper()
	f.heads.set(exec.PR.URL, exec.PR.HeadSHA)
	preview := f.preview(exec)
	result, err := f.approve(exec, preview.SHA256, preview.Confirm, nonce)
	if err != nil {
		item, _ := upstreamCommitMessages(t, preview.Verification)
		t.Fatalf("approve %s at %s = %v; commit_messages %s %q", exec.SessionID, shortCommit(exec.PR.HeadSHA), err, item.Outcome, item.Code)
	}
	if result.Approval == nil || result.Approval.VerificationSHA256 != preview.SHA256 {
		t.Fatalf("approval of %s = %+v, want one signing %s", exec.SessionID, result.Approval, preview.SHA256)
	}
	record := f.record(exec.SessionID, exec.PR.HeadSHA)
	if sum, err := record.SHA256(); err != nil || sum != preview.SHA256 {
		t.Fatalf("stored record hash = %s, %v; want the signed %s", sum, err, preview.SHA256)
	}
	return record
}

// A sync head the loop recorded and the developer approved merges with a
// merge commit, and the note of its review names the sync merge and the
// release the approved record holds. An ordinary head of the same
// repository, approved the same way, merges with a squash and gets no note.
func TestUpstreamMergeOfAnApprovedSyncHead(t *testing.T) {
	r, f := upstreamMergeFixture(t)

	work := r.worktree(t0, "sync/upstream-v1.2.3")
	before := r.upstreamOurs(work, "before.md", "feat: 동기화 전에 설정을 고친다")
	merge := r.upstreamMerge(work, "refs/remotes/inc/tags/v1.2.3", "merge: 원본 정식판 v1.2.3 을 받는다")
	head := r.upstreamOurs(work, "after.md", "fix: 동기화 뒤 빌드를 고친다")
	sync := r.f.addExecution("1", head)
	r.f.tick()

	record := upstreamMergeApprove(t, f, sync, "nonce-sync")
	want := domain.LadoUpstreamSync{
		Remote: domain.LadoUpstreamRemote, URL: r.inc, Base: r.main,
		Merges:    []domain.LadoUpstreamMerge{{Commit: merge, Tag: "v1.2.3", TagCommit: r.v123}},
		OwnMerges: []string{merge},
		Commits:   3,
	}
	if got := upstreamSyncOf(t, record); !reflect.DeepEqual(got, want) {
		t.Fatalf("approved record's upstream = %+v, want %+v", got, want)
	}
	if _, details := upstreamCommitMessages(t, record); len(details.Commits) != 2 || details.Commits[0].SHA != before || details.Commits[1].SHA != head {
		t.Errorf("approved record judged %q, want the two commits of ours", upstreamSubjects(details))
	}
	mergeMethodWant(t, r.f, sync, head, ports.SCMMergeMerge)

	// The note judges the head again on its own: the same sync merge,
	// release and commits as the approved record.
	note := reviewNoteOf(r, sync.SessionID, sync.PR.URL, head)
	for _, line := range []string{
		fmt.Sprintf("* %s takes in %s (%s)", merge, want.Merges[0].Tag, want.Merges[0].TagCommit),
		fmt.Sprintf("git log -p --no-merges %s --not %s %s", head, want.Base, want.Merges[0].TagCommit),
		"git show --remerge-diff " + merge,
		fmt.Sprintf("git diff %s %s", merge, head),
		fmt.Sprintf("%s from the remote %s (`%s`)", want.Merges[0].Tag, want.Remote, want.URL),
	} {
		if !strings.Contains(note, line) {
			t.Errorf("the note lacks %q:\n%s", line, note)
		}
	}

	ordinaryWork := r.worktree(t0, "feat/login")
	ordinary := r.upstreamOurs(ordinaryWork, "login.md", "fix: 로그인 오류를 고친다")
	other := r.f.addExecution("2", ordinary)
	r.f.tick()
	if _, ok, err := upstreamMergeApprove(t, f, other, "nonce-ordinary").UpstreamSync(); ok || err != nil {
		t.Fatalf("ordinary record's UpstreamSync = %v, %v; want none", ok, err)
	}
	mergeMethodWant(t, r.f, other, ordinary, ports.SCMMergeSquash)
	if note := reviewNoteOf(r, other.SessionID, other.PR.URL, ordinary); note != "" {
		t.Errorf("the note of an ordinary head = %q, want none", note)
	}
}
