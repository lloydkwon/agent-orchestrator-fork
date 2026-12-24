package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

func TestLatestConversationTurnUsesRowOrderAndSkipsRollback(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	if _, err := s.LatestConversationTurn(ctx, conversation.ID); !errors.Is(err, domain.ErrNoConversationTurn) {
		t.Fatalf("empty conversation: %v", err)
	}
	// Both prompts share RequestedAt; SQLite row order must decide the latest.
	appendBranchPrompt(t, s, session, conversation, "generation-root", "a", "A")
	appendBranchPrompt(t, s, session, conversation, "generation-root", "b", "B")
	turn, err := s.LatestConversationTurn(ctx, conversation.ID)
	if err != nil || turn.ID != "turn-b" || turn.State != domain.TurnStateQueued {
		t.Fatalf("latest same-time turn: %+v, %v", turn, err)
	}
	if _, err := s.RollbackTurns(ctx, conversation.ID, "turn-b", testNow); err != nil {
		t.Fatal(err)
	}
	turn, err = s.LatestConversationTurn(ctx, conversation.ID)
	if err != nil || turn.ID != "turn-a" {
		t.Fatalf("latest after rollback: %+v, %v", turn, err)
	}
}

func TestLatestConversationTurnFollowsActiveBranchAndNestedCutoffs(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	appendBranchPrompt(t, s, session, conversation, "generation-root", "a", "A")
	appendBranchPrompt(t, s, session, conversation, "generation-root", "b", "B")
	child := domain.ConversationBranch{
		ID: "latest-child", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-latest-child", ParentBranchID: conversation.ActiveBranchID,
		ForkAfterTurnID: "turn-a", ReplacedTurnID: "turn-b", ForkAfterSequence: 1,
	}
	if err := s.CreateConversationBranch(ctx, child, testNow); err != nil {
		t.Fatal(err)
	}
	activateTestBranch(t, s, session, conversation, child.ID, child.ProviderConversationID, "generation-child")
	turn, err := s.LatestConversationTurn(ctx, conversation.ID)
	if err != nil || turn.ID != "turn-a" {
		t.Fatalf("active lineage leaked replaced root turn: %+v, %v", turn, err)
	}
	appendBranchPrompt(t, s, session, conversation, "generation-child", "child", "Child prompt")
	turn, err = s.LatestConversationTurn(ctx, conversation.ID)
	if err != nil || turn.ID != "turn-child" {
		t.Fatalf("latest child turn: %+v, %v", turn, err)
	}
	// A narrower nested cutoff must hide every turn on both ancestor branches.
	nested := domain.ConversationBranch{
		ID: "latest-nested", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-latest-nested", ParentBranchID: child.ID,
		ReplacedTurnID: "turn-a", ForkAfterSequence: 0,
	}
	if err := s.CreateConversationBranch(ctx, nested, testNow); err != nil {
		t.Fatal(err)
	}
	activateTestBranch(t, s, session, conversation, nested.ID, nested.ProviderConversationID, "generation-nested")
	if _, err := s.LatestConversationTurn(ctx, conversation.ID); !errors.Is(err, domain.ErrNoConversationTurn) {
		t.Fatalf("nested cutoff leaked an ancestor turn: %v", err)
	}
}

// 이슈 #6: provider 가 스스로 연 자율 턴(ports.ProviderInitiatedTurnPrefix)이
// 사용자 턴보다 늦어도 LatestPromptedConversationTurn 은 사용자 턴을 고른다.
// LatestConversationTurn 은 그대로 자율 턴을 최신 턴으로 본다.
func TestLatestPromptedConversationTurnSkipsProviderInitiatedTurns(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	prefix := ports.ProviderInitiatedTurnPrefix
	appendBranchPrompt(t, s, session, conversation, "generation-root", "a", "A")
	if err := s.BindTurnToProvider(ctx, "turn-a", "provider-turn-a", testNow); err != nil {
		t.Fatal(err)
	}
	if err := s.SettleTurn(ctx, conversation.ID, "provider-turn-a", domain.TurnStateCompleted, "", testNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	autoID := prefix + "auto-1"
	autoAt := testNow.Add(10 * time.Minute)
	if err := s.AdoptProviderTurn(ctx, conversation.ID, session.ID, "generation-root", "turn-auto", autoID, autoAt); err != nil {
		t.Fatal(err)
	}
	if err := s.SettleTurn(ctx, conversation.ID, autoID, domain.TurnStateCompleted, "", autoAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	latest, err := s.LatestConversationTurn(ctx, conversation.ID)
	if err != nil || latest.ID != "turn-auto" {
		t.Fatalf("latest turn = %+v, %v, want the provider-initiated turn", latest, err)
	}
	prompted, err := s.LatestPromptedConversationTurn(ctx, conversation.ID, prefix)
	if err != nil || prompted.ID != "turn-a" || prompted.State != domain.TurnStateCompleted {
		t.Fatalf("latest prompted turn = %+v, %v, want turn-a", prompted, err)
	}

	// 아직 provider id 가 없는 queued 사용자 턴도 프롬프트 턴이다.
	appendBranchPrompt(t, s, session, conversation, "generation-root", "b", "B")
	if err := s.AdoptProviderTurn(ctx, conversation.ID, session.ID, "generation-root", "turn-auto-2", prefix+"auto-2", autoAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	prompted, err = s.LatestPromptedConversationTurn(ctx, conversation.ID, prefix)
	if err != nil || prompted.ID != "turn-b" || prompted.State != domain.TurnStateQueued {
		t.Fatalf("latest prompted turn = %+v, %v, want the queued turn-b", prompted, err)
	}

	// 접두사가 비면 모든 provider 턴을 거르게 되므로 오류로 막는다.
	if _, err := s.LatestPromptedConversationTurn(ctx, conversation.ID, ""); err == nil || errors.Is(err, domain.ErrNoConversationTurn) {
		t.Fatalf("empty prefix: %v, want an error", err)
	}
}

func TestLatestPromptedConversationTurnWithOnlyProviderInitiatedTurns(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	prefix := ports.ProviderInitiatedTurnPrefix
	if _, err := s.LatestPromptedConversationTurn(ctx, conversation.ID, prefix); !errors.Is(err, domain.ErrNoConversationTurn) {
		t.Fatalf("empty conversation: %v", err)
	}
	if err := s.AdoptProviderTurn(ctx, conversation.ID, session.ID, "generation-root", "turn-auto", prefix+"auto-1", testNow); err != nil {
		t.Fatal(err)
	}
	if latest, err := s.LatestConversationTurn(ctx, conversation.ID); err != nil || latest.ID != "turn-auto" {
		t.Fatalf("latest turn = %+v, %v", latest, err)
	}
	if turn, err := s.LatestPromptedConversationTurn(ctx, conversation.ID, prefix); !errors.Is(err, domain.ErrNoConversationTurn) {
		t.Fatalf("only provider-initiated turns: %+v, %v, want ErrNoConversationTurn", turn, err)
	}
	// 접두사가 없는 adopt 턴(예: compaction)은 자율 턴이 아니다.
	if err := s.AdoptProviderTurn(ctx, conversation.ID, session.ID, "generation-root", "turn-compact", "compact-1", testNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if turn, err := s.LatestPromptedConversationTurn(ctx, conversation.ID, prefix); err != nil || turn.ID != "turn-compact" {
		t.Fatalf("adopted turn without the prefix = %+v, %v", turn, err)
	}
}

func TestListInterruptedSessionsReadsLatestTurn(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	interrupted := func() bool {
		t.Helper()
		got, err := s.ListInterruptedSessions(ctx, []domain.SessionID{session.ID, "missing"})
		if err != nil {
			t.Fatal(err)
		}
		if got["missing"] {
			t.Fatal("a session without a conversation reported as interrupted")
		}
		return got[session.ID]
	}
	if interrupted() {
		t.Fatal("empty conversation reported as interrupted")
	}
	appendBranchPrompt(t, s, session, conversation, "generation-root", "a", "A")
	if err := s.SettleTurnByID(ctx, "turn-a", domain.TurnStateInterrupted, "", testNow); err != nil {
		t.Fatal(err)
	}
	if !interrupted() {
		t.Fatal("interrupted latest turn not reported")
	}
	// A prompt the user queued and then withdrew does not end the interruption.
	appendBranchPrompt(t, s, session, conversation, "generation-root", "b", "B")
	if err := s.CancelQueuedTurnByID(ctx, conversation.ID, "turn-b", testNow); err != nil {
		t.Fatal(err)
	}
	if !interrupted() {
		t.Fatal("withdrawn queued turn cleared the interruption")
	}
	// The next real turn supersedes it.
	appendBranchPrompt(t, s, session, conversation, "generation-root", "c", "C")
	if interrupted() {
		t.Fatal("a newer turn still reported as interrupted")
	}
}

// A worker whose agent rejected its first prompt (for example a model the
// account cannot use) reads idle; the failed latest turn and its error are
// what tell callers the request was never answered.
func TestListFailedLatestTurnsReadsLatestTurnError(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	failed := func() (string, bool) {
		t.Helper()
		got, err := s.ListFailedLatestTurns(ctx, []domain.SessionID{session.ID, "missing"})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := got["missing"]; ok {
			t.Fatal("a session without a conversation reported a failed turn")
		}
		message, ok := got[session.ID]
		return message, ok
	}
	if _, ok := failed(); ok {
		t.Fatal("empty conversation reported a failed turn")
	}
	appendBranchPrompt(t, s, session, conversation, "generation-root", "a", "A")
	if err := s.SettleTurnByID(ctx, "turn-a", domain.TurnStateFailed, "model_not_found: 'model-x' is not supported", testNow); err != nil {
		t.Fatal(err)
	}
	if message, ok := failed(); !ok || message != "model_not_found: 'model-x' is not supported" {
		t.Fatalf("failed latest turn = %q, %t", message, ok)
	}
	// A withdrawn queued prompt does not hide the failure.
	appendBranchPrompt(t, s, session, conversation, "generation-root", "b", "B")
	if err := s.CancelQueuedTurnByID(ctx, conversation.ID, "turn-b", testNow); err != nil {
		t.Fatal(err)
	}
	if _, ok := failed(); !ok {
		t.Fatal("withdrawn queued turn cleared the failure")
	}
	// The next real turn supersedes it.
	appendBranchPrompt(t, s, session, conversation, "generation-root", "c", "C")
	if _, ok := failed(); ok {
		t.Fatal("a newer turn still reported the old failure")
	}
	// Rolling the failed turn back removes it from history, so nothing is
	// reported once the newer turn is rolled back with it.
	if _, err := s.RollbackTurns(ctx, conversation.ID, "turn-a", testNow); err != nil {
		t.Fatal(err)
	}
	if message, ok := failed(); ok {
		t.Fatalf("rolled-back failed turn still reported: %q", message)
	}
}

// lastTurnError follows the active branch: a failed turn on a branch the
// person has switched away from is not the session's latest turn.
func TestListFailedLatestTurnsFollowsTheActiveBranch(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	rootBranch := conversation.ActiveBranchID
	appendBranchPrompt(t, s, session, conversation, "generation-root", "a", "A")
	if err := s.SettleTurnByID(ctx, "turn-a", domain.TurnStateCompleted, "", testNow); err != nil {
		t.Fatal(err)
	}
	child := domain.ConversationBranch{
		ID: "failed-child", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-failed-child", ParentBranchID: rootBranch,
		ForkAfterTurnID: "turn-a", ForkAfterSequence: 2,
	}
	if err := s.CreateConversationBranch(ctx, child, testNow); err != nil {
		t.Fatal(err)
	}
	activateTestBranch(t, s, session, conversation, child.ID, child.ProviderConversationID, "generation-child")
	appendBranchPrompt(t, s, session, conversation, "generation-child", "b", "B")
	if err := s.SettleTurnByID(ctx, "turn-b", domain.TurnStateFailed, "model_not_found", testNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListFailedLatestTurns(ctx, []domain.SessionID{session.ID})
	if err != nil || got[session.ID] != "model_not_found" {
		t.Fatalf("failed turn on the active branch = %v, %v", got, err)
	}
	activateTestBranch(t, s, session, conversation, rootBranch, "thread-root", "generation-root-2")
	got, err = s.ListFailedLatestTurns(ctx, []domain.SessionID{session.ID})
	if err != nil {
		t.Fatal(err)
	}
	if message, ok := got[session.ID]; ok {
		t.Fatalf("a failed turn on an inactive branch was reported: %q", message)
	}
}

// A failed latest turn holds the queue whoever authored its prompt (#9794), so
// the read skips what has not run (queued) or was withdrawn (cancelled) and only
// a newer turn that ran replaces the answer.
func TestConversationQueueHeldByFailedTurnReadsTheLatestTurnThatRan(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	held := func() bool {
		t.Helper()
		got, err := s.ConversationQueueHeldByFailedTurn(ctx, conversation.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if held() {
		t.Fatal("empty conversation reported a failed turn holding the queue")
	}
	appendBranchPrompt(t, s, session, conversation, "generation-root", "a", "A")
	if held() {
		t.Fatal("a turn that has not run reported as a failure holding the queue")
	}
	if err := s.SettleTurnByID(ctx, "turn-a", domain.TurnStateFailed, "You've hit your usage limit.", testNow); err != nil {
		t.Fatal(err)
	}
	if !held() {
		t.Fatal("failed latest turn not reported")
	}
	// The user's message queued behind it waits; it does not replace the failure.
	appendBranchPrompt(t, s, session, conversation, "generation-root", "b", "B")
	if !held() {
		t.Fatal("a queued turn cleared the failure holding the queue")
	}
	if err := s.CancelQueuedTurnByID(ctx, conversation.ID, "turn-b", testNow); err != nil {
		t.Fatal(err)
	}
	if !held() {
		t.Fatal("a withdrawn queued turn cleared the failure")
	}
	// A newer turn that ran and completed releases the queue.
	appendBranchPrompt(t, s, session, conversation, "generation-root", "c", "C")
	if err := s.SettleTurnByID(ctx, "turn-c", domain.TurnStateCompleted, "", testNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if held() {
		t.Fatal("a completed newer turn still reported the old failure")
	}
	// Rolling that turn back makes the failure the latest turn again.
	if _, err := s.RollbackTurns(ctx, conversation.ID, "turn-c", testNow.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !held() {
		t.Fatal("the failure behind a rolled-back turn was not reported")
	}
}

// The read follows the active branch: a failure on a branch the person switched
// away from does not hold this branch's queue.
func TestConversationQueueHeldByFailedTurnFollowsTheActiveBranch(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	rootBranch := conversation.ActiveBranchID
	appendBranchPrompt(t, s, session, conversation, "generation-root", "a", "A")
	if err := s.SettleTurnByID(ctx, "turn-a", domain.TurnStateCompleted, "", testNow); err != nil {
		t.Fatal(err)
	}
	child := domain.ConversationBranch{
		ID: "held-child", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-held-child", ParentBranchID: rootBranch,
		ForkAfterTurnID: "turn-a", ForkAfterSequence: 2,
	}
	if err := s.CreateConversationBranch(ctx, child, testNow); err != nil {
		t.Fatal(err)
	}
	activateTestBranch(t, s, session, conversation, child.ID, child.ProviderConversationID, "generation-child")
	appendBranchPrompt(t, s, session, conversation, "generation-child", "b", "B")
	if err := s.SettleTurnByID(ctx, "turn-b", domain.TurnStateFailed, "You've hit your usage limit.", testNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ConversationQueueHeldByFailedTurn(ctx, conversation.ID); err != nil || !got {
		t.Fatalf("failure on the active branch = %v, %v, want it to hold the queue", got, err)
	}
	activateTestBranch(t, s, session, conversation, rootBranch, "thread-root", "generation-root-2")
	if got, err := s.ConversationQueueHeldByFailedTurn(ctx, conversation.ID); err != nil || got {
		t.Fatalf("failure on an inactive branch = %v, %v, want it ignored", got, err)
	}
}
