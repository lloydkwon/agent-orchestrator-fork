package sessionmanager

// LADO fork (#101): 리뷰 엔진은 LADO 실행 워커의 AO 리뷰어를 판정 뒤 닫는다
// (review/lado_reviewer_retire.go). 워커 세션을 복구하면(재부팅 뒤 시작 복구,
// 사람의 Restore) relaunchRestoredSession 이 그 워커의 리뷰어도 다시 띄우는데,
// 닫힌 리뷰어가 그렇게 돌아오면 다음 판정 때까지 워커 폴더에 남아 git 갱신을
// 막는다. 그래서 워커 복구에 딸린 리뷰어 복구는 리뷰 서비스의 LADO 메서드를
// 거친다. 그 메서드가 없는 ReviewerTerminator 는 원래대로 RestoreReviewer 다.
// 사람이 리뷰어 화면에서 누르는 Resume 은 이 길을 지나지 않는다.

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// LadoWorkerReviewerRestorer 는 워커를 복구할 때 리뷰어를 복구하는 리뷰
// 서비스의 LADO 쪽이다(service/review/lado_reviewer_retire.go).
type LadoWorkerReviewerRestorer interface {
	LadoRestoreReviewerWithWorker(ctx context.Context, workerID domain.SessionID) error
}

// ladoRestoreReviewerWithWorker 는 복구한 워커 id 의 리뷰어를 복구한다.
func ladoRestoreReviewerWithWorker(ctx context.Context, reviewer ReviewerTerminator, id domain.SessionID) error {
	if lado, ok := reviewer.(LadoWorkerReviewerRestorer); ok {
		return lado.LadoRestoreReviewerWithWorker(ctx, id)
	}
	return reviewer.RestoreReviewer(ctx, id)
}
