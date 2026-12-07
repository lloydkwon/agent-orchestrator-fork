package sessionmanager

// LADO fork (#101): 워커를 복구할 때 리뷰어 복구는 리뷰 서비스의 LADO 메서드를
// 거친다.

import (
	"context"
	"reflect"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// ladoFakeReviewerRestorer 는 LADO 메서드가 있는 리뷰 서비스다.
type ladoFakeReviewerRestorer struct {
	fakeReviewerTerminator
	ladoRestoreCalls []domain.SessionID
}

func (f *ladoFakeReviewerRestorer) LadoRestoreReviewerWithWorker(_ context.Context, id domain.SessionID) error {
	f.ladoRestoreCalls = append(f.ladoRestoreCalls, id)
	return nil
}

func TestRestore_WorkerReviewerGoesThroughTheLadoRestore(t *testing.T) {
	m, st, _, _ := newManager()
	reviewer := &ladoFakeReviewerRestorer{}
	m.SetReviewerTerminator(reviewer)
	seedTerminal(st, "mer-1", domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", AgentSessionID: "agent-x"})
	rec := st.sessions["mer-1"]
	rec.Kind = domain.KindWorker
	rec.Harness = domain.HarnessClaudeCode
	st.sessions["mer-1"] = rec

	if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
		t.Fatalf("RestoreWithMode: %v", err)
	}
	if !reflect.DeepEqual(reviewer.ladoRestoreCalls, []domain.SessionID{"mer-1"}) || len(reviewer.restoreCalls) != 0 {
		t.Fatalf("LADO restores = %v, plain restores = %v; want the worker's reviewer restored through LADO only",
			reviewer.ladoRestoreCalls, reviewer.restoreCalls)
	}
}
