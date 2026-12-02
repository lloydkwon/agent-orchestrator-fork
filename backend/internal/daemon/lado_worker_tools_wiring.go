package daemon

// LADO fork (#67): LADO 워커 도구 설정. 설정은 <DataDir>/lado/worker-tools.json
// 에 있고, 세션 관리자는 LADO 가 시작하는 Claude Code 워커마다 그 값으로 엄격
// MCP 모드와 허용 서버 파일을 정한다. Claude in Chrome 서비스는 같은 값을 LADO
// 워커의 위쪽 한도로 쓴다(wireLadoClaudeChrome).

import (
	"context"
	"log/slog"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/claudecode"
	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoworkertools"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
)

// 세션 관리자는 Claude Code 어댑터가 허용 서버 파일을 쓸 수 있는지 실행 중에
// 형 단언으로 본다. 어댑터가 그 인터페이스를 채우지 않게 바뀌면 워커가 조용히
// 서버 없이 시작하므로, 컴파일 때 여기서 막는다.
var _ sessionmanager.LadoWorkerMCPAgent = (*claudecode.Plugin)(nil)

// ladoWorkerToolsSessions 는 세션 관리자의 워커 도구 훅이다. 세션 관리자의
// 시험 대역은 이것을 갖지 않아도 된다.
type ladoWorkerToolsSessions interface {
	SetLadoWorkerTools(sessionmanager.LadoWorkerTools)
}

// wireLadoWorkerTools 는 워커 도구 서비스를 만들고, sessions 가 세션 관리자면
// 무엇이든 시작하거나 되살리기 전에 그 설정의 소스로 둔다.
func wireLadoWorkerTools(cfg config.Config, store *sqlite.Store, sessions any, log *slog.Logger) *ladoworkertools.Service {
	tools := ladoworkertools.New(ladoworkertools.Options{DataDir: cfg.DataDir, Store: store, Log: log})
	if hook, ok := sessions.(ladoWorkerToolsSessions); ok {
		hook.SetLadoWorkerTools(tools)
	}
	return tools
}

// ladoWorkerChromeAllowed 는 Claude in Chrome 서비스에 넘기는 한도다: 워커 도구
// 설정이 claude-in-chrome 을 허용하는지(줄이기가 꺼졌거나 허용 목록에 있다).
// 설정을 읽지 못하면 허용하지 않는다(가장 좁은 쪽). tools 가 nil 이면 한도가
// 없다.
func ladoWorkerChromeAllowed(tools sessionmanager.LadoWorkerTools) func() bool {
	if tools == nil {
		return nil
	}
	return func() bool {
		settings, err := tools.Settings(context.Background())
		return err == nil && settings.AllowsClaudeInChrome()
	}
}
