package lifecycle

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/attachmentstore"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// LADO's rules for review comments hold together on upstream's PR feedback
// batch (#214): the worker's own replies stay out (#48), the comments past the
// limit are named (#89), and the thread-closing procedure is given once (#85),
// whether the batch is pasted, moved to a file or relayed to a Chat.

// ladoBatchComments is one worker reply in the reviewed thread, then two
// comments more than one PR check relays.
func ladoBatchComments() []domain.PullRequestComment {
	first := batchComment(1)
	first.Author, first.ReviewID = "W", "R1"
	reply := batchComment(90)
	reply.Author, reply.ReviewID, reply.ThreadID, reply.Body = "W", "R2", first.ThreadID, "fixed in abc123"
	return append([]domain.PullRequestComment{first, reply}, batchComments(2, reviewCommentBatchMaxComments+2)...)
}

func assertLadoBatchRules(t *testing.T, text string) {
	t.Helper()
	relayed, omitted := batchComments(1, reviewCommentBatchMaxComments), batchComments(reviewCommentBatchMaxComments+1, reviewCommentBatchMaxComments+2)
	assertContainsAll(t, text, bodiesOf(relayed)...)
	assertContainsAll(t, text, "2 more unresolved review comment(s) did not fit in this message.")
	for _, c := range omitted {
		assertContainsAll(t, text, "Thread ID: "+c.ThreadID+" "+c.URL)
	}
	assertContainsNone(t, text, append(bodiesOf(omitted), "fixed in abc123")...)
	if n := strings.Count(text, "ao pr resolve-comments 1 <thread id...>"); n != 1 {
		t.Fatalf("the thread-closing procedure is given %d times, want 1:\n%s", n, text)
	}
}

func TestLadoRulesHoldInOnePaste(t *testing.T) {
	m, st, msg := newReviewRunManager(completeRun("pr1", "R1"))
	st.comments["pr1"] = ladoBatchComments()
	observeBatch(t, m, batchObservation())
	assertLadoBatchRules(t, assertOnePaste(t, msg.sent(), 1, reviewCommentBatchMaxComments))
}

func TestLadoRulesHoldInTheOverflowFile(t *testing.T) {
	m, st, msg := newReviewRunManager(completeRun("pr1", "R1"))
	m.dataDir = t.TempDir()
	workspace := t.TempDir()
	rec := st.sessions["mer-1"]
	rec.Metadata.WorkspacePath = workspace
	st.sessions["mer-1"] = rec
	st.comments["pr1"] = ladoBatchComments()
	observeBatch(t, m, batchObservation())

	got := msg.sent()
	if len(got) != 1 || len(got[0]) > attachmentstore.AgentTextLimit || !strings.Contains(got[0], "Read .ao/attachments/attachment-pr-updates-") {
		t.Fatalf("want one short paste pointing at the file, got %q", got)
	}
	files, err := filepath.Glob(filepath.Join(workspace, ".ao", "attachments", "attachment-pr-updates-*.md"))
	if err != nil || len(files) != 1 {
		t.Fatalf("overflow files = %v, %v, want one", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	assertLadoBatchRules(t, string(data))
}

// textRelay keeps what the Chat relay was asked to send.
type textRelay struct {
	*chatRelay
	texts []string
}

func (r *textRelay) Send(ctx context.Context, id domain.SessionID, message string) error {
	r.texts = append(r.texts, message)
	return r.chatRelay.Send(ctx, id, message)
}

// A Chat gets every item as its own message, and the last one carries the
// omitted comments and the procedure.
func TestLadoRulesHoldInChatRelays(t *testing.T) {
	_, st, relay, _ := newChatNoticeManager(t, domain.TurnStateQueued)
	st.runs = nil
	runs := &chatReviewRunStore{chatNoticeStore: st, runs: []domain.ReviewRun{completeRun(donePR, "R1")}}
	texts := &textRelay{chatRelay: relay}
	m := New(runs, texts)
	m.SetChatQueue(&fakeChatQueue{})
	st.comments[donePR] = ladoBatchComments()
	if err := m.ApplyPRObservation(ctx, "w-1", ports.PRObservation{Fetched: true, URL: donePR, Number: 1}); err != nil {
		t.Fatal(err)
	}
	if len(texts.texts) != reviewCommentBatchMaxComments {
		t.Fatalf("relayed %d messages, want %d", len(texts.texts), reviewCommentBatchMaxComments)
	}
	assertLadoBatchRules(t, strings.Join(texts.texts, "\n"))
	last := texts.texts[len(texts.texts)-1]
	assertContainsAll(t, last, "did not fit in this message", "ao pr resolve-comments 1 ")
	// The Chat's event row reads the PR link from the last line.
	if !strings.HasSuffix(strings.TrimSpace(last), "\nPR: "+donePR) {
		t.Fatalf("the last relay does not end with the PR line:\n%s", last)
	}
}

type chatReviewRunStore struct {
	*chatNoticeStore
	runs []domain.ReviewRun
}

func (s *chatReviewRunStore) ListReviewRunsBySession(context.Context, domain.SessionID) ([]domain.ReviewRun, error) {
	return s.runs, nil
}
