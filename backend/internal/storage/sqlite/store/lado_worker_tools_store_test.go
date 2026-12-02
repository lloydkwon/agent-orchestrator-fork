package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

func countLadoWorkerToolsAudit(t *testing.T, raw *sql.DB) int {
	t.Helper()
	var n int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM lado_audit_events WHERE action = 'lado.worker_tools.changed'`).Scan(&n); err != nil {
		t.Fatalf("count audit events: %v", err)
	}
	return n
}

func ladoWorkerToolsEvent(at time.Time) domain.LadoAuditEvent {
	return domain.LadoAuditEvent{
		At: at, Actor: "human", Action: "lado.worker_tools.changed",
		SubjectKind: "daemon", SubjectID: "worker_tools",
		Payload: json.RawMessage(`{"from":{"trim":true,"mcpServers":["atuin"]},"to":{"trim":true,"mcpServers":["atuin","rea"]}}`),
	}
}

// 넓히는 변경은 증명과 감사 이벤트가 한 트랜잭션으로 남고, 같은 nonce 를 다시
// 쓰면 ErrLadoPresenceReplayed 이며 아무것도 더 남지 않는다.
func TestRecordLadoWorkerToolsChangeStoresProofAndAuditTogether(t *testing.T) {
	ctx := context.Background()
	s, raw := openLadoAuditStore(t)
	at := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	proof := &domain.LadoPresenceProof{
		Nonce: "worker-tools-nonce-0001", Action: domain.LadoPresenceWorkerToolsWiden, SubjectID: "rea",
		ExpiresAt: at.Add(time.Minute), UsedAt: at,
	}
	if err := s.RecordLadoWorkerToolsChange(ctx, proof, ladoWorkerToolsEvent(at)); err != nil {
		t.Fatalf("RecordLadoWorkerToolsChange: %v", err)
	}
	used, err := s.LadoPresenceProofUsed(ctx, proof.Nonce)
	if err != nil || !used {
		t.Fatalf("proof used = %v, %v; want stored", used, err)
	}
	if n := countLadoWorkerToolsAudit(t, raw); n != 1 {
		t.Fatalf("audit events = %d, want 1", n)
	}

	err = s.RecordLadoWorkerToolsChange(ctx, proof, ladoWorkerToolsEvent(at.Add(time.Second)))
	if !errors.Is(err, domain.ErrLadoPresenceReplayed) {
		t.Fatalf("replayed proof = %v, want ErrLadoPresenceReplayed", err)
	}
	if n := countLadoWorkerToolsAudit(t, raw); n != 1 {
		t.Fatalf("audit events after replay = %d, want still 1", n)
	}
}

// 좁히는 변경은 증명 없이 감사 이벤트만 남긴다.
func TestRecordLadoWorkerToolsChangeWithoutProofWritesOnlyAudit(t *testing.T) {
	ctx := context.Background()
	s, raw := openLadoAuditStore(t)
	if err := s.RecordLadoWorkerToolsChange(ctx, nil, ladoWorkerToolsEvent(time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC))); err != nil {
		t.Fatalf("RecordLadoWorkerToolsChange: %v", err)
	}
	if n := countLadoWorkerToolsAudit(t, raw); n != 1 {
		t.Fatalf("audit events = %d, want 1", n)
	}
}
