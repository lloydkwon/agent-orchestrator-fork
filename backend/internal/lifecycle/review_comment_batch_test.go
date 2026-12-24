package lifecycle

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// LADO's limits on the review comments one PR check relays (#89) and the
// thread-closing procedure (#85), on top of upstream's feedback batch: each
// comment is an item with its own dedup key, signature and budget, and all of
// them go to the worker in one paste.

func batchComment(n int) domain.PullRequestComment {
	return domain.PullRequestComment{
		ID: fmt.Sprintf("c%02d", n), ThreadID: fmt.Sprintf("THREAD-%02d", n),
		Author: "alice", File: "foo.go", Line: n,
		Body:             fmt.Sprintf("finding-%02d body", n),
		URL:              fmt.Sprintf("https://github.com/o/r/pull/1#discussion_r%02d", n),
		AutoInjectReview: true,
	}
}

func prCommentObservation(c domain.PullRequestComment) ports.PRCommentObservation {
	return prCommentObservations([]domain.PullRequestComment{c})[0]
}

func batchComments(from, to int) []domain.PullRequestComment {
	out := make([]domain.PullRequestComment, 0, to-from+1)
	for n := from; n <= to; n++ {
		out = append(out, batchComment(n))
	}
	return out
}

// fixedLifecycleInputLease admits or refuses every pane write. Upstream moved
// the input lease from lifecycle onto the session guard, so the batch tests
// bind it there.
type fixedLifecycleInputLease bool

func (l fixedLifecycleInputLease) AcquireSessionInput(domain.SessionID) (func(), bool) {
	if !l {
		return nil, false
	}
	return func() {}, true
}

func newBatchManager(t *testing.T) (*Manager, *fakeStore, *fakeMessenger) {
	t.Helper()
	m, st, msg := newManager()
	st.sessions["mer-1"] = working("mer-1")
	return m, st, msg
}

func observeBatch(t *testing.T, m *Manager, o ports.PRObservation) {
	t.Helper()
	if err := m.ApplyPRObservation(ctx, "mer-1", o); err != nil {
		t.Fatal(err)
	}
}

func batchObservation() ports.PRObservation {
	return ports.PRObservation{Fetched: true, URL: "pr1", Number: 1}
}

func assertContainsAll(t *testing.T, msg string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(msg, w) {
			t.Fatalf("message missing %q:\n%s", w, msg)
		}
	}
}

func assertContainsNone(t *testing.T, msg string, notWant ...string) {
	t.Helper()
	for _, w := range notWant {
		if strings.Contains(msg, w) {
			t.Fatalf("message includes %q:\n%s", w, msg)
		}
	}
}

// assertOnePaste checks that the n-th send is the last one and carries
// wantItems feedback items.
func assertOnePaste(t *testing.T, msgs []string, n, wantItems int) string {
	t.Helper()
	if len(msgs) != n {
		t.Fatalf("sent %d messages, want %d: %q", len(msgs), n, msgs)
	}
	if got := len(batchItems(msgs[n-1:])); got != wantItems {
		t.Fatalf("message %d carries %d items, want %d:\n%s", n, got, wantItems, msgs[n-1])
	}
	return msgs[n-1]
}

func bodiesOf(comments []domain.PullRequestComment) []string {
	out := make([]string, 0, len(comments))
	for _, c := range comments {
		out = append(out, c.Body)
	}
	return out
}

// (a)–(c): seven comments → one message; a new comment → a message with only
// that one; nothing new → no message.
func TestReviewCommentBatch_OneMessageThenOnlyNewComments(t *testing.T) {
	m, st, msg := newBatchManager(t)
	st.comments["pr1"] = batchComments(1, 7)
	observeBatch(t, m, batchObservation())

	got := assertOnePaste(t, msg.msgs, 1, 7)
	for n := 1; n <= 7; n++ {
		c := batchComment(n)
		assertContainsAll(t, got, c.Body, "Thread ID: "+c.ThreadID, fmt.Sprintf("foo.go:%d (@alice):", n))
	}
	if count := strings.Count(got, "ao pr resolve-comments"); count != 1 {
		t.Fatalf("resolve instructions appear %d times, want 1:\n%s", count, got)
	}
	assertContainsNone(t, got, "did not fit")
	if !strings.HasSuffix(got, "\nPR: pr1") {
		t.Fatalf("the PR link must stay the last line:\n%s", got)
	}

	st.comments["pr1"] = batchComments(1, 8)
	observeBatch(t, m, batchObservation())
	second := assertOnePaste(t, msg.msgs, 2, 1)
	assertContainsAll(t, second, batchComment(8).Body, "Thread ID: THREAD-08", "ao pr resolve-comments")
	assertContainsNone(t, second, bodiesOf(batchComments(1, 7))...)

	observeBatch(t, m, batchObservation())
	if len(msg.msgs) != 2 {
		t.Fatalf("unchanged third pass sent %d messages: %q", len(msg.msgs)-2, msg.msgs[2:])
	}
}

// (d): a comment whose attempts reached reviewMaxNudge stays out.
func TestReviewCommentBatch_SpentBudgetCommentLeftOut(t *testing.T) {
	m, st, msg := newBatchManager(t)
	spent := batchComment(1)
	key := commentNudgeKey("pr1", prCommentObservation(spent))
	raw, err := json.Marshal(reactionPayload{
		Seen:     map[string]string{key: "an older signature"},
		Attempts: map[string]int{key: reviewMaxNudge},
	})
	if err != nil {
		t.Fatal(err)
	}
	st.signatures["pr1"] = string(raw)
	st.comments["pr1"] = batchComments(1, 3)
	observeBatch(t, m, batchObservation())

	assertContainsAll(t, assertOnePaste(t, msg.msgs, 1, 2), batchComment(2).Body, batchComment(3).Body)
	assertContainsNone(t, msg.msgs[0], spent.Body)
}

// (e): a payload persisted before #89 (per-comment seen keys) still dedups.
func TestReviewCommentBatch_PayloadFromBeforeBatchingStillDedups(t *testing.T) {
	m, st, msg := newBatchManager(t)
	// Written as the pre-#89 code persisted it: one "comment:<url>:<id>" key per
	// comment, the signature being "<thread id>\x00<comment id>".
	st.signatures["pr1"] = `{"seen":{"comment:pr1:c01":"THREAD-01\u0000c01","comment:pr1:c02":"THREAD-02\u0000c02"},` +
		`"attempts":{"comment:pr1:c01":1,"comment:pr1:c02":1}}`
	st.comments["pr1"] = batchComments(1, 3)
	observeBatch(t, m, batchObservation())

	assertContainsAll(t, assertOnePaste(t, msg.msgs, 1, 1), batchComment(3).Body)
	assertContainsNone(t, msg.msgs[0], batchComment(1).Body, batchComment(2).Body)

	var p reactionPayload
	if err := json.Unmarshal([]byte(st.signatures["pr1"]), &p); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"c01", "c02", "c03"} {
		if p.Attempts["comment:pr1:"+id] != 1 {
			t.Fatalf("persisted attempts for %s = %d, want 1: %+v", id, p.Attempts["comment:pr1:"+id], p)
		}
	}
}

// (f): past the comment-count limit, the rest are named without bodies, the
// worker is told not to wait, and their bodies go on the next PR change.
func TestReviewCommentBatch_CountLimitNamesTheRestAndSendsThemLater(t *testing.T) {
	m, st, msg := newBatchManager(t)
	total := reviewCommentBatchMaxComments + 3
	st.comments["pr1"] = batchComments(1, total)
	observeBatch(t, m, batchObservation())

	got := assertOnePaste(t, msg.msgs, 1, reviewCommentBatchMaxComments)
	assertContainsAll(t, got,
		"3 more unresolved review comment(s) did not fit in this message.",
		"address them too",
		"Do not wait for AO",
	)
	assertContainsAll(t, got, bodiesOf(batchComments(1, reviewCommentBatchMaxComments))...)
	omitted := batchComments(reviewCommentBatchMaxComments+1, total)
	for _, c := range omitted {
		assertContainsAll(t, got, fmt.Sprintf("- foo.go:%d (@alice) Thread ID: %s %s", c.Line, c.ThreadID, c.URL))
	}
	assertContainsNone(t, got, bodiesOf(omitted)...)
	assertContainsNone(t, got, "AO sends them in a later message", "wait for the next message")
	if strings.Index(got, "did not fit") > strings.Index(got, "ao pr resolve-comments") {
		t.Fatalf("omitted list must come before the resolve instructions:\n%s", got)
	}

	// In production lifecycle runs again only after the PR changes (a push, CI
	// or review change); this second call stands for that next observation.
	observeBatch(t, m, batchObservation())
	second := assertOnePaste(t, msg.msgs, 2, 3)
	assertContainsAll(t, second, bodiesOf(omitted)...)
	assertContainsNone(t, second, bodiesOf(batchComments(1, reviewCommentBatchMaxComments))...)
	assertContainsNone(t, second, "did not fit")
}

// (g): the byte limit counts the sanitized comment messages; the first comment goes
// in even when it alone is over the limit.
func TestReviewCommentBatch_ByteLimit(t *testing.T) {
	big := func(n, size int) domain.PullRequestComment {
		c := batchComment(n)
		c.Body = fmt.Sprintf("BODY-%02d ", n) + strings.Repeat("x", size)
		return c
	}
	entrySize := func(c domain.PullRequestComment) int {
		return len(formatReviewCommentsMessage([]ports.PRCommentObservation{prCommentObservation(c)})+"\nPR: pr1") + len("PR #1") - len("your PR")
	}

	t.Run("stops before the entry that would cross the limit", func(t *testing.T) {
		m, st, msg := newBatchManager(t)
		size := reviewCommentBatchMaxBytes / 3
		comments := []domain.PullRequestComment{big(1, size), big(2, size), big(3, size), big(4, 10)}
		st.comments["pr1"] = comments
		observeBatch(t, m, batchObservation())

		sum := entrySize(comments[0]) + entrySize(comments[1])
		if sum > reviewCommentBatchMaxBytes || sum+entrySize(comments[2]) <= reviewCommentBatchMaxBytes {
			t.Fatalf("fixture does not straddle the limit: two entries %d bytes, three %d", sum, sum+entrySize(comments[2]))
		}
		got := assertOnePaste(t, msg.msgs, 1, 2)
		assertContainsAll(t, got, "BODY-01", "BODY-02",
			"2 more unresolved review comment(s) did not fit", "Thread ID: THREAD-03", "Thread ID: THREAD-04")
		// The fourth is small but comes after one that did not fit: the batch
		// is a prefix of the due comments, in the order the store lists them.
		assertContainsNone(t, got, "BODY-03", "BODY-04")
	})

	t.Run("first comment over the limit still goes in whole", func(t *testing.T) {
		m, st, msg := newBatchManager(t)
		comments := []domain.PullRequestComment{big(1, reviewCommentBatchMaxBytes+100), big(2, 10)}
		st.comments["pr1"] = comments
		observeBatch(t, m, batchObservation())

		got := assertOnePaste(t, msg.msgs, 1, 1)
		assertContainsAll(t, got, comments[0].Body,
			"1 more unresolved review comment(s) did not fit", "Thread ID: THREAD-02")
		assertContainsNone(t, got, "BODY-02")
	})
}

// The body-less list of comments that did not fit stops at
// reviewCommentOmittedMaxLines lines.
func TestReviewCommentBatch_OmittedListCapped(t *testing.T) {
	omitted := make([]ports.PRCommentObservation, 0, reviewCommentOmittedMaxLines+3)
	for n := 1; n <= reviewCommentOmittedMaxLines+3; n++ {
		omitted = append(omitted, prCommentObservation(batchComment(n)))
	}
	got := formatOmittedReviewComments(omitted)
	if lines := strings.Count(got, "\n- foo.go:"); lines != reviewCommentOmittedMaxLines {
		t.Fatalf("listed %d omitted comments, want %d:\n%s", lines, reviewCommentOmittedMaxLines, got)
	}
	assertContainsAll(t, got, fmt.Sprintf("%d more unresolved review comment(s) did not fit", len(omitted)), "and 3 more on the PR")
}

// (h): a session that does not take review feedback has every comment marked
// seen, also those past the limit, so turning it on later replays nothing.
func TestReviewCommentBatch_AutoInjectOffSettlesAll(t *testing.T) {
	m, st, msg := newBatchManager(t)
	rec := st.sessions["mer-1"]
	rec.AutoInjectReview = false
	st.sessions["mer-1"] = rec
	st.comments["pr1"] = batchComments(1, reviewCommentBatchMaxComments+3)
	observeBatch(t, m, batchObservation())
	rec.AutoInjectReview = true
	st.sessions["mer-1"] = rec
	observeBatch(t, m, batchObservation())
	if len(msg.msgs) != 0 {
		t.Fatalf("replayed old comments: %q", msg.msgs)
	}
}

// (i): a suppressed send records nothing, so the whole batch goes later.
func TestReviewCommentBatch_SuppressedRecordsNothing(t *testing.T) {
	m, st, msg := newBatchManager(t)
	m.guard.SetInputLease(fixedLifecycleInputLease(false))
	st.comments["pr1"] = batchComments(1, 4)
	observeBatch(t, m, batchObservation())

	if len(msg.msgs) != 0 {
		t.Fatalf("suppressed pass sent %q", msg.msgs)
	}
	if st.signatureWrites != 0 || st.signatures["pr1"] != "" {
		t.Fatalf("suppressed pass persisted %d times: %q", st.signatureWrites, st.signatures["pr1"])
	}
	for _, c := range batchComments(1, 4) {
		if key := commentNudgeKey("pr1", prCommentObservation(c)); m.react.attempts[key] != 0 || m.react.seen[key] != "" {
			t.Fatalf("suppressed pass recorded %s", key)
		}
	}

	m.guard.SetInputLease(fixedLifecycleInputLease(true))
	observeBatch(t, m, batchObservation())
	assertContainsAll(t, assertOnePaste(t, msg.msgs, 1, 4), bodiesOf(batchComments(1, 4))...)
}

// (j): CI failure, review comments and a changes-requested review go in one
// paste, in that order, with the thread-closing procedure once.
func TestReviewCommentBatch_AlongsideCIAndChangesRequested(t *testing.T) {
	m, st, msg := newBatchManager(t)
	st.comments["pr1"] = batchComments(1, 5)
	st.reviews["pr1"] = []domain.PullRequestReview{
		{ID: "R1", State: domain.ReviewChangesRequest, Author: "bob", Body: "please change", AutoInjectReview: true},
	}
	o := batchObservation()
	o.CI = domain.CIFailing
	o.Checks = []ports.PRCheckObservation{{Name: "build", CommitHash: "h1", Status: domain.PRCheckFailed, LogTail: "boom"}}
	o.Review = domain.ReviewChangesRequest
	observeBatch(t, m, o)

	items := batchItems([]string{assertOnePaste(t, msg.msgs, 1, 7)})
	assertContainsAll(t, items[0], "CI is failing")
	for n := 1; n <= 5; n++ {
		assertContainsAll(t, items[n], batchComment(n).Body)
	}
	assertContainsAll(t, items[5], "ao pr resolve-comments 1 <thread id...>")
	assertContainsAll(t, items[6], "A changes-requested review from @bob", "please change")
	if count := strings.Count(msg.msgs[0], "ao pr resolve-comments"); count != 1 {
		t.Fatalf("resolve instructions appear %d times, want 1:\n%s", count, msg.msgs[0])
	}

	observeBatch(t, m, o)
	if len(msg.msgs) != 1 {
		t.Fatalf("unchanged pass sent %d more messages: %q", len(msg.msgs)-1, msg.msgs[1:])
	}
}

// (k): the send-time thread re-read reaches into the batch. A comment whose
// thread was resolved since the poll is left out of the one message and keeps
// no attempt; once every thread in the batch is resolved nothing is sent and
// the provider is not asked again for comments that are no longer due.
func TestReviewCommentBatch_DropsThreadsResolvedSinceThePoll(t *testing.T) {
	m, st, msg := newBatchManager(t)
	threads := &fakeReviewThreads{review: ports.SCMReviewObservation{Partial: true, Threads: []ports.SCMReviewThreadObservation{{ID: "T1", Resolved: true}}}}
	m.SetReviewThreadReader(threads)
	st.comments["pr1"] = []domain.PullRequestComment{
		{ID: "1", ThreadID: "T1", Author: "alice", File: "a.go", Line: 1, Body: "resolved since", AutoInjectReview: true},
		{ID: "2", ThreadID: "T2", Author: "alice", File: "b.go", Line: 2, Body: "still open", AutoInjectReview: true},
		{ID: "3", ThreadID: "T3", Author: "alice", File: "c.go", Line: 3, Body: "also open", AutoInjectReview: true},
	}
	obs := ports.SCMObservation{Fetched: true, PR: ports.SCMPRObservation{URL: "pr1"}}
	if err := m.ApplySCMObservation(ctx, "mer-1", obs); err != nil {
		t.Fatal(err)
	}
	assertContainsAll(t, assertOnePaste(t, msg.msgs, 1, 2), "still open", "also open", "ao pr resolve-comments")
	assertContainsNone(t, msg.msgs[0], "resolved since")
	resolvedKey := commentNudgeKey("pr1", prCommentObservation(st.comments["pr1"][0]))
	if m.react.attempts[resolvedKey] != 0 {
		t.Fatalf("resolved comment recorded %d attempts, want 0", m.react.attempts[resolvedKey])
	}

	// New comments land on T2 and T3, which the provider now reports
	// resolved while the stored rows still say unresolved: no batch goes out.
	threads.review = ports.SCMReviewObservation{Threads: []ports.SCMReviewThreadObservation{
		{ID: "T1", Resolved: true}, {ID: "T2", Resolved: true}, {ID: "T3", Resolved: true},
	}}
	st.comments["pr1"] = []domain.PullRequestComment{
		{ID: "4", ThreadID: "T2", Author: "alice", File: "b.go", Line: 2, Body: "late reply on T2", AutoInjectReview: true},
		{ID: "5", ThreadID: "T3", Author: "alice", File: "c.go", Line: 3, Body: "late reply on T3", AutoInjectReview: true},
	}
	msg.msgs = nil
	if err := m.ApplySCMObservation(ctx, "mer-1", obs); err != nil {
		t.Fatal(err)
	}
	if len(msg.msgs) != 0 {
		t.Fatalf("relayed %q, want nothing once every thread is resolved", msg.msgs)
	}
	if threads.calls != 2 {
		t.Fatalf("re-read threads %d times, want once per pass with a due comment", threads.calls)
	}
}

// (l): in a Chat session each comment is relayed as its own queued message, as
// upstream does, and the limit holds: the ones past it go with the next check.
func TestReviewCommentBatch_ChatRelaysOnlyWhatFits(t *testing.T) {
	m, st, relay, _ := newChatNoticeManager(t, domain.TurnStateQueued)
	st.runs = nil
	m.SetChatQueue(&fakeChatQueue{})
	st.comments[donePR] = batchComments(1, reviewCommentBatchMaxComments+2)
	check := func(name string, want int) {
		t.Helper()
		if err := m.ApplyPRObservation(ctx, "w-1", ports.PRObservation{Fetched: true, URL: donePR, Number: 1}); err != nil {
			t.Fatal(err)
		}
		if len(relay.ids) != want {
			t.Fatalf("%s: relayed %d messages in all, want %d", name, len(relay.ids), want)
		}
	}
	check("first", reviewCommentBatchMaxComments)
	check("while the first are queued", reviewCommentBatchMaxComments)
	for id := range st.turns {
		st.turns[id] = domain.TurnStateCompleted
	}
	check("settles the delivered ones", reviewCommentBatchMaxComments)
	check("sends the rest", reviewCommentBatchMaxComments+2)
	for id := range st.turns {
		st.turns[id] = domain.TurnStateCompleted
	}
	check("nothing left", reviewCommentBatchMaxComments+2)
}
