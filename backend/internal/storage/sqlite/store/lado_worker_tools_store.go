package store

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// RecordLadoWorkerToolsChange 는 LADO 워커 도구 설정의 변경(#67)을 남긴다:
// 그 변경을 허락한 증명(넓힐 때만)과 감사 이벤트를 한 트랜잭션에 넣는다. 이미
// 쓴 nonce 는 domain.ErrLadoPresenceReplayed 를 돌려주고 아무것도 남기지 않는다.
// 설정 값은 이것이 성공한 뒤 서비스가 쓰는 파일에 있다.
func (s *Store) RecordLadoWorkerToolsChange(ctx context.Context, proof *domain.LadoPresenceProof, event domain.LadoAuditEvent) error {
	if err := s.writeMu.LockContext(ctx); err != nil {
		return err
	}
	defer s.writeMu.Unlock()
	err := s.inTx(ctx, "record LADO worker tools change", func(q *gen.Queries) error {
		if err := insertLadoPresenceProofIfAny(ctx, q, proof); err != nil {
			return err
		}
		_, err := appendLadoAuditEventTx(ctx, q, event)
		return err
	})
	return unwrapLadoSentinel(err)
}
