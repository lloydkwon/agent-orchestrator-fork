package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// 데몬이 다시 뜨면 새 컨트롤러가 남겨 둔 provider 이벤트를 다시 투영한다. provider
// item id 가 없는 요청(ACP 의 입력·승인 요청)은 요청 id 로만 구별되는데, 같은 요청을
// 다시 넣으면 (conversation_id, request_id) UNIQUE 에 걸려 컨트롤러가 멈췄다
// (2026-11-28 water_ai-55). 요청 id 는 chat-host 마다 새로 뽑는 identity 를 담으므로,
// 같은 id 는 같은 요청이다. 다시 투영해도 실패하지 않고 이미 있는 행을 그대로 둔다.
func TestUpsertActivityReplayedRequestKeepsTheRecordedRow(t *testing.T) {
	cases := []struct {
		name       string
		kind       domain.ActivityKind
		answer     bool
		wantStatus domain.ActivityStatus
	}{
		{name: "pending input", kind: domain.ActivityKindUserInput, wantStatus: domain.ActivityStatusPending},
		{name: "answered input", kind: domain.ActivityKindUserInput, answer: true, wantStatus: domain.ActivityStatusResolved},
		{name: "pending approval", kind: domain.ActivityKindApproval, wantStatus: domain.ActivityStatusPending},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, conversation := conversationFixture(t)
			ctx := context.Background()
			const requestID = "acp-request:relay-identity:1"
			request := domain.ConversationActivity{
				ID:        "request-1",
				Kind:      tc.kind,
				Status:    domain.ActivityStatusPending,
				Summary:   "질문 두 개",
				Detail:    []byte(`{"inputMode":"form"}`),
				RequestID: requestID,
			}
			if err := s.UpsertActivity(ctx, conversation, "", request, histClock); err != nil {
				t.Fatalf("first projection: %v", err)
			}
			if tc.answer {
				if err := s.ResolveApproval(ctx, conversation, requestID, `{"action":"accept"}`, histClock.Add(time.Second)); err != nil {
					t.Fatalf("answer: %v", err)
				}
			}

			replay := request
			replay.ID = "request-1-replayed"
			if err := s.UpsertActivity(ctx, conversation, "", replay, histClock.Add(2*time.Second)); err != nil {
				t.Fatalf("replayed projection of the same request: %v", err)
			}

			snapshot, err := s.LoadConversationSnapshot(ctx, conversation)
			if err != nil {
				t.Fatalf("snapshot: %v", err)
			}
			var matches []domain.ConversationActivity
			for _, a := range snapshot.Activities {
				if a.RequestID == requestID {
					matches = append(matches, a)
				}
			}
			if len(matches) != 1 || matches[0].ID != "request-1" || matches[0].Status != tc.wantStatus {
				t.Fatalf("activities for the request = %+v, want only request-1 with status %s", matches, tc.wantStatus)
			}
		})
	}
}

func TestUpsertActivityStillRecordsANewRequest(t *testing.T) {
	s, _, conversation := conversationFixture(t)
	ctx := context.Background()
	for i, requestID := range []string{"acp-request:relay-identity:1", "acp-request:relay-identity:2"} {
		if err := s.UpsertActivity(ctx, conversation, "", domain.ConversationActivity{
			ID:        requestID + "-row",
			Kind:      domain.ActivityKindUserInput,
			Status:    domain.ActivityStatusPending,
			Summary:   "질문",
			RequestID: requestID,
		}, histClock.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatalf("record %s: %v", requestID, err)
		}
	}

	snapshot, err := s.LoadConversationSnapshot(ctx, conversation)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(snapshot.Activities) != 2 {
		t.Fatalf("activities = %+v, want two distinct requests", snapshot.Activities)
	}
}
