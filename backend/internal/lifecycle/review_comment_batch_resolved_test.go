package lifecycle

// LADO fork (#80): upstream's send-time review-thread re-read (upstream PR
// 7583, dropResolvedThreads) also covers the review comment batch (#89): a
// comment whose thread the provider reports resolved by send time is left out
// of the batch, and a batch with no comment left is not sent.

import (
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

func TestReviewCommentBatch_ThreadsResolvedSinceThePollAreLeftOut(t *testing.T) {
	stored := []domain.PullRequestComment{
		{ID: "1", ThreadID: "T1", Author: "alice", File: "a.go", Line: 1, Body: "resolved since", AutoInjectReview: true},
		{ID: "2", ThreadID: "T2", Author: "alice", File: "b.go", Line: 2, Body: "still open", AutoInjectReview: true},
	}
	for _, tc := range []struct {
		name     string
		resolved []string
		want     []string
		notWant  []string
	}{
		{"one resolved", []string{"T1"}, []string{"still open", "Thread ID: T2"}, []string{"resolved since", "Thread ID: T1"}},
		{"all resolved", []string{"T1", "T2"}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, st, msg := newManager()
			review := ports.SCMReviewObservation{Partial: true}
			for _, id := range tc.resolved {
				review.Threads = append(review.Threads, ports.SCMReviewThreadObservation{ID: id, Resolved: true})
			}
			threads := &fakeReviewThreads{review: review}
			m.SetReviewThreadReader(threads)
			st.sessions["mer-1"] = working("mer-1")
			st.comments["pr1"] = stored
			obs := ports.SCMObservation{Fetched: true, PR: ports.SCMPRObservation{URL: "pr1"}}

			if err := m.ApplySCMObservation(ctx, "mer-1", obs); err != nil {
				t.Fatal(err)
			}
			if threads.calls != 1 {
				t.Fatalf("re-read threads %d times, want once before the batch", threads.calls)
			}
			if tc.want == nil {
				if len(msg.msgs) != 0 {
					t.Fatalf("relayed %q, want no batch once every thread is resolved", msg.msgs)
				}
				return
			}
			if len(msg.msgs) != 1 {
				t.Fatalf("relayed %d messages, want one batch: %q", len(msg.msgs), msg.msgs)
			}
			assertContainsAll(t, msg.msgs[0], tc.want...)
			assertContainsNone(t, msg.msgs[0], tc.notWant...)
		})
	}
}

func TestWithoutResolvedBatchComments(t *testing.T) {
	nudge := func(id, thread string) reviewCommentNudge {
		return reviewCommentNudge{key: "comment:pr1:" + id, sig: "s-" + id, comment: ports.PRCommentObservation{ID: id, ThreadID: thread}}
	}
	batch := reviewCommentBatch{
		comments:    []reviewCommentNudge{nudge("1", "T1"), nudge("2", "T2"), nudge("3", "")},
		maxAttempts: reviewMaxNudge,
	}
	ids := func(b reviewCommentBatch) []string {
		out := []string{}
		for _, c := range b.comments {
			out = append(out, c.comment.ID)
		}
		return out
	}
	for _, tc := range []struct {
		name     string
		resolved map[string]bool
		want     []string
		left     bool
	}{
		{"none resolved", map[string]bool{}, []string{"1", "2", "3"}, true},
		{"one resolved", map[string]bool{"T1": true}, []string{"2", "3"}, true},
		{"a thread-less comment is never resolved", map[string]bool{"T1": true, "T2": true}, []string{"3"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, left := withoutResolvedBatchComments(batch, tc.resolved)
			if left != tc.left || strings.Join(ids(got), ",") != strings.Join(tc.want, ",") {
				t.Fatalf("got %v left=%v, want %v left=%v", ids(got), left, tc.want, tc.left)
			}
			if got.maxAttempts != batch.maxAttempts {
				t.Fatalf("maxAttempts = %d, want %d", got.maxAttempts, batch.maxAttempts)
			}
		})
	}
	t.Run("all resolved drops the batch", func(t *testing.T) {
		threaded := reviewCommentBatch{comments: batch.comments[:2], maxAttempts: reviewMaxNudge}
		got, left := withoutResolvedBatchComments(threaded, map[string]bool{"T1": true, "T2": true})
		if left || len(got.comments) != 0 {
			t.Fatalf("got %v left=%v, want nothing left", ids(got), left)
		}
	})
	if strings.Join(ids(batch), ",") != "1,2,3" {
		t.Fatalf("input batch changed to %v", ids(batch))
	}
}
