package ladoverify

// LADO fork (#62): the merge method with real git (upstreamSetup). An
// approved upstream sync merges with a merge commit, every other PR with a
// squash, and a head that may be a sync whose record does not say is
// refused.

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// mergeMethodPR is the PR AO's merge asks about: exec's PR at head into
// main.
func mergeMethodPR(exec domain.LadoExecution, head string) domain.PullRequest {
	return domain.PullRequest{URL: exec.PR.URL, SessionID: exec.SessionID, Number: exec.PR.Number, HeadSHA: head, TargetBranch: "main", Provider: "github"}
}

// mergeMethodApprove records the integration approval of exec's PR at head
// into target.
func mergeMethodApprove(f *verifyFixture, exec domain.LadoExecution, head, target string) {
	f.store.addApproval(domain.LadoIntegrationApproval{
		ID: "approval-" + string(exec.SessionID) + "-" + target + "-" + head, ExecutionSessionID: exec.SessionID,
		PRURL: exec.PR.URL, HeadSHA: head, TargetBranch: target,
	})
}

// mergeMethodWant asks MergeMethod about exec's PR at head into main and
// fails unless it names want.
func mergeMethodWant(t *testing.T, f *verifyFixture, exec domain.LadoExecution, head string, want ports.SCMMergeMethod) {
	t.Helper()
	got, err := f.svc.MergeMethod(f.ctx, mergeMethodPR(exec, head), head)
	if err != nil || got != want {
		t.Fatalf("MergeMethod(%s) = %q, %v; want %q", shortCommit(head), got, err, want)
	}
}

// mergeMethodRefused asks MergeMethod about exec's PR at head into main and
// fails unless it refuses with LADO_MERGE_GATE_FAILED.
func mergeMethodRefused(t *testing.T, f *verifyFixture, exec domain.LadoExecution, head string) {
	t.Helper()
	got, err := f.svc.MergeMethod(f.ctx, mergeMethodPR(exec, head), head)
	if got != "" {
		t.Errorf("a refused MergeMethod named %q", got)
	}
	requireAPIError(t, err, apierr.KindInternal, "LADO_MERGE_GATE_FAILED")
}

// mergeMethodWaiting stores record with its commit_messages item waiting, as
// after a pass that could not read the release tags.
func mergeMethodWaiting(t *testing.T, f *verifyFixture, record domain.LadoVerification) {
	t.Helper()
	for i, item := range record.Items {
		if item.Kind == domain.LadoVerifyCommitMessages {
			record.Items[i] = verifyingItem(domain.LadoVerifyCommitMessages)
		}
	}
	if _, err := f.store.UpsertLadoVerification(f.ctx, record); err != nil {
		t.Fatal(err)
	}
}

// An approved head whose stored record holds an upstream sync merges with a
// merge commit. The method comes from the record: LADO reads no tags, so it
// holds when inc cannot be read any more.
func TestMergeMethodOfAnApprovedSync(t *testing.T) {
	r := upstreamSetup(t)
	work := r.worktree(t0, "sync/upstream-v1.2.3")
	r.upstreamOurs(work, "before.md", "feat: 동기화 전에 설정을 고친다")
	r.upstreamMerge(work, "refs/remotes/inc/tags/v1.2.3", "merge: 원본 정식판 v1.2.3 을 받는다")
	head := r.upstreamOurs(work, "after.md", "fix: 동기화 뒤 빌드를 고친다")
	exec := r.f.addExecution("1", head)
	upstreamSyncOf(t, r.upstreamVerify(exec, verifyOptions{loopFetch: true}))

	// No approval into main: the merge gate decides such a merge, and the
	// method stays a squash.
	mergeMethodWant(t, r.f, exec, head, ports.SCMMergeSquash)
	mergeMethodApprove(r.f, exec, head, "release")
	mergeMethodWant(t, r.f, exec, head, ports.SCMMergeSquash)

	mergeMethodApprove(r.f, exec, head, "main")
	if err := os.Rename(r.inc, r.inc+".moved"); err != nil {
		t.Fatal(err)
	}
	mergeMethodWant(t, r.f, exec, head, ports.SCMMergeMerge)
	got, err := r.f.svc.MergeMethod(r.f.ctx, mergeMethodPR(exec, head), strings.ToUpper(head))
	if err != nil || got != ports.SCMMergeMerge {
		t.Errorf("MergeMethod of the upper-case head = %q, %v; want merge", got, err)
	}
	if strings.Contains(r.logs.String(), upstreamWarning) {
		t.Errorf("MergeMethod read the release tags:\n%s", r.logs.String())
	}

	// The PR with the target branch it has on the host: an approval into
	// main holds for no other branch.
	release := mergeMethodPR(exec, head)
	release.TargetBranch = "release"
	mergeMethodApprove(r.f, exec, head, "")
	if got, err := r.f.svc.MergeMethod(r.f.ctx, release, head); err != nil || got != ports.SCMMergeMerge {
		t.Errorf("MergeMethod with an approval into any branch = %q, %v; want merge", got, err)
	}
}

// A PR LADO approved whose record holds no sync, and a PR that is not
// LADO's, merge with a squash.
func TestMergeMethodSquashesOtherPRs(t *testing.T) {
	r := upstreamSetup(t)
	work := r.worktree(t0, "feat/login")
	head := r.upstreamOurs(work, "login.md", "fix: 로그인 오류를 고친다")
	exec := r.f.addExecution("1", head)
	record := r.upstreamVerify(exec, verifyOptions{loopFetch: true})
	if _, ok, err := record.UpstreamSync(); ok || err != nil {
		t.Fatalf("UpstreamSync = %v, %v; want none", ok, err)
	}
	mergeMethodApprove(r.f, exec, head, "main")
	mergeMethodWant(t, r.f, exec, head, ports.SCMMergeSquash)

	other := domain.PullRequest{URL: "https://github.com/acme/demo/pull/9", SessionID: "outside-1", Number: 9, HeadSHA: head, TargetBranch: "main"}
	// #63: a PR LADO has no say in merges with the method the person picked.
	if got, err := r.f.svc.MergeMethod(r.f.ctx, other, head); err != nil || got != "" {
		t.Errorf("MergeMethod of a PR that is not LADO's = %q, %v; want no answer", got, err)
	}
}

// Without a stored record whose commit_messages item was computed, git
// alone looks at the head: a head without a first-parent merge of commits
// the target lacks merges with a squash, one with such a merge is refused,
// as it may be a sync that a squash would flatten.
func TestMergeMethodWithoutAComputedRecord(t *testing.T) {
	for _, tc := range []struct {
		name string
		// head makes the head in the worktree at work and returns it.
		head func(r *upstreamRepo, work string) string
		// waiting stores the head's record with commit_messages waiting;
		// otherwise the head has no record.
		waiting bool
		// refused says the merge is refused, else it is a squash.
		refused bool
	}{
		{
			name: "ordinary head, commit_messages waiting",
			head: func(r *upstreamRepo, work string) string {
				return r.upstreamOurs(work, "login.md", "fix: 로그인 오류를 고친다")
			},
			waiting: true,
		},
		{
			name: "ordinary head, no record",
			head: func(r *upstreamRepo, work string) string {
				return r.upstreamOurs(work, "login.md", "fix: 로그인 오류를 고친다")
			},
		},
		{
			// origin's main merged into the branch: its second parent is the
			// target's.
			name: "origin main merged, commit_messages waiting",
			head: func(r *upstreamRepo, work string) string {
				r.upstreamOurs(work, "mine.md", "feat: 내 기능을 더한다")
				r.write(r.upstream, "src/other.md", "other\n")
				r.commit(t0, r.upstream, "feat: 다른 기능을 더한다")
				r.publish(t0)
				r.git(t0, r.dir, "fetch", "-q", "origin")
				return r.upstreamMerge(work, "refs/remotes/origin/main", "merge: 기준 브랜치를 받아들인다")
			},
			waiting: true,
		},
		{
			name: "sync head, commit_messages waiting",
			head: func(r *upstreamRepo, work string) string {
				return r.upstreamMerge(work, "refs/remotes/inc/tags/v1.2.3", "merge: 원본 정식판 v1.2.3 을 받는다")
			},
			waiting: true, refused: true,
		},
		{
			name: "sync head, no record",
			head: func(r *upstreamRepo, work string) string {
				r.upstreamMerge(work, "refs/remotes/inc/tags/v1.2.3", "merge: 원본 정식판 v1.2.3 을 받는다")
				return r.upstreamOurs(work, "after.md", "fix: 동기화 뒤 빌드를 고친다")
			},
			refused: true,
		},
		{
			// Git alone cannot tell a release from an rc: a merge of
			// commits the target lacks is refused whatever it took in.
			name: "release candidate, no record",
			head: func(r *upstreamRepo, work string) string {
				return r.upstreamMerge(work, "refs/remotes/inc/tags/v1.3.0-rc.1", "merge: 원본 후보판 v1.3.0-rc.1 을 받는다")
			},
			refused: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := upstreamSetup(t)
			work := r.worktree(t0, "feat/work")
			head := tc.head(r, work)
			exec := r.f.addExecution("1", head)
			if tc.waiting {
				mergeMethodWaiting(t, r.f, r.upstreamVerify(exec, verifyOptions{loopFetch: true}))
			}
			mergeMethodApprove(r.f, exec, head, "main")
			if tc.refused {
				mergeMethodRefused(t, r.f, exec, head)
				return
			}
			mergeMethodWant(t, r.f, exec, head, ports.SCMMergeSquash)
		})
	}
}

// mergeMethodFailingRecords fails the read of a stored record.
type mergeMethodFailingRecords struct {
	*verifyStore
}

func (mergeMethodFailingRecords) GetLadoVerification(context.Context, domain.SessionID, string) (domain.LadoVerification, bool, error) {
	return domain.LadoVerification{}, false, errGateRead
}

// A read that fails refuses the merge: the store's reads of the PR, its
// approvals and its record, and git's read of a head the repository lacks.
func TestMergeMethodRefusesWhenAReadFails(t *testing.T) {
	f := newVerifyFixture(t)
	exec := f.addExecution("1", verifyHead1)
	mergeMethodApprove(f, exec, verifyHead1, "main")
	pr := mergeMethodPR(exec, verifyHead1)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, fail := range []string{"execution", "naming", "approval", "record"} {
		var store Store = failingGateStore{verifyStore: f.store, fail: fail}
		if fail == "record" {
			store = mergeMethodFailingRecords{verifyStore: f.store}
		}
		svc := New(Deps{Store: store, Sessions: f.reads, Log: quiet})
		got, err := svc.MergeMethod(context.Background(), pr, verifyHead1)
		if got != "" {
			t.Errorf("%s: a failed read named %q", fail, got)
		}
		if e := requireAPIError(t, err, apierr.KindInternal, "LADO_MERGE_GATE_FAILED"); errors.Is(err, errGateRead) || strings.Contains(e.Message, "database") {
			t.Errorf("%s: the refusal tells the read error: %v", fail, err)
		}
	}

	// The repository lacks the head and no record says how to merge it.
	r := upstreamSetup(t)
	missing := r.f.addExecution("2", verifyHead2)
	mergeMethodApprove(r.f, missing, verifyHead2, "main")
	mergeMethodRefused(t, r.f, missing, verifyHead2)
}
