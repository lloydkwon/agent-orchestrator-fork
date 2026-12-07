package controllers_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	chatsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/chat"
)

// snapshotActivityDetail returns the wire detail of one activity, nil when it has none.
func snapshotActivityDetail(t *testing.T, activity domain.ConversationActivity) map[string]any {
	t.Helper()
	activity.ID = "act-1"
	activity.Status = domain.ActivityStatusCompleted
	activity.Summary = "what happened"
	activity.CreatedAt = time.Now().UTC()
	body := conversationSnapshotBody(t, chatsvc.Snapshot{
		SessionID: domain.SessionID("p1-1"), Mode: domain.SessionModeChat,
		Activities: []domain.ConversationActivity{activity},
	})
	activities := body["activities"].([]any)
	if len(activities) != 1 {
		t.Fatalf("activities = %#v, want the row to stay", activities)
	}
	row := activities[0].(map[string]any)
	if row["summary"] != "what happened" {
		t.Fatalf("summary = %#v", row["summary"])
	}
	detail, _ := row["detail"].(map[string]any)
	return detail
}

// The chat retention cleanup leaves a column empty with its truncated flag set. Each
// column and kind says so under its own key, and text the cleanup keeps stays text.
func TestSnapshotReportsPrunedActivityText(t *testing.T) {
	prunedKeys := []string{"outputPruned", "terminalInputPruned", "progressPruned", "patchOutputPruned", "textPruned", "streamedTextPruned"}
	for _, tc := range []struct {
		name     string
		activity domain.ConversationActivity
		want     map[string]any
	}{
		{"command output and keystrokes", domain.ConversationActivity{
			Kind: domain.ActivityKindCommand, Detail: json.RawMessage(`{"command":"go test"}`),
			CommandOutputTruncated: true, StreamedTextTruncated: true,
		}, map[string]any{"command": "go test", "outputPruned": true, "terminalInputPruned": true}},
		{"no stored detail", domain.ConversationActivity{
			Kind: domain.ActivityKindCommand, CommandOutputTruncated: true,
		}, map[string]any{"outputPruned": true}},
		{"provider aggregate stands", domain.ConversationActivity{
			Kind: domain.ActivityKindCommand, Detail: json.RawMessage(`{"output":"ok"}`),
			CommandOutputTruncated: true,
		}, map[string]any{"output": "ok"}},
		{"structured provider output stands", domain.ConversationActivity{
			Kind: domain.ActivityKindCommand, Detail: json.RawMessage(`{"output":{"text":"ok"}}`),
			CommandOutputTruncated: true,
		}, map[string]any{"output": map[string]any{"text": "ok"}}},
		{"empty provider output does not", domain.ConversationActivity{
			Kind: domain.ActivityKindCommand, Detail: json.RawMessage(`{"output":""}`),
			CommandOutputTruncated: true,
		}, map[string]any{"output": "", "outputPruned": true}},
		{"mcp progress", domain.ConversationActivity{
			Kind: domain.ActivityKindMCPTool, Detail: json.RawMessage(`{"result":"r"}`), StreamedTextTruncated: true,
		}, map[string]any{"result": "r", "progressPruned": true}},
		{"file change patch", domain.ConversationActivity{
			Kind: domain.ActivityKindFileChange, StreamedTextTruncated: true,
		}, map[string]any{"patchOutputPruned": true}},
		{"reasoning keeps its text", domain.ConversationActivity{
			Kind: domain.ActivityKindReasoning, StreamedText: "because",
		}, map[string]any{"text": "because"}},
		{"nested agent keeps its response", domain.ConversationActivity{
			Kind: domain.ActivityKindMCPTool, Detail: json.RawMessage(`{"nestedAgent":true}`), StreamedText: "found it",
		}, map[string]any{"nestedAgent": true, "progress": "found it"}},
		{"nested agent is never called pruned", domain.ConversationActivity{
			Kind: domain.ActivityKindMCPTool, Detail: json.RawMessage(`{"nestedAgent":true}`), StreamedTextTruncated: true,
		}, map[string]any{"nestedAgent": true}},
		{"reasoning is never called pruned", domain.ConversationActivity{
			Kind: domain.ActivityKindReasoning, StreamedTextTruncated: true,
		}, map[string]any{}},
		{"other kinds are never called pruned", domain.ConversationActivity{
			Kind: domain.ActivityKindSystem, StreamedTextTruncated: true,
		}, map[string]any{}},
		{"capped text is not pruned", domain.ConversationActivity{
			Kind: domain.ActivityKindCommand, CommandOutput: "long", CommandOutputTruncated: true,
			StreamedText: "^C", StreamedTextTruncated: true,
		}, map[string]any{"output": "long", "outputTruncated": true, "terminalInput": "^C", "terminalInputTruncated": true}},
		{"a command that printed nothing is not pruned", domain.ConversationActivity{
			Kind: domain.ActivityKindCommand, Detail: json.RawMessage(`{"command":"true"}`),
		}, map[string]any{"command": "true"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			detail := snapshotActivityDetail(t, tc.activity)
			for key, want := range tc.want {
				got, _ := json.Marshal(detail[key])
				expected, _ := json.Marshal(want)
				if string(got) != string(expected) {
					t.Errorf("detail[%q] = %s, want %s", key, got, expected)
				}
			}
			for _, key := range prunedKeys {
				if _, wanted := tc.want[key]; wanted {
					continue
				}
				if _, present := detail[key]; present {
					t.Errorf("detail carries %s: %#v", key, detail)
				}
			}
		})
	}
}
