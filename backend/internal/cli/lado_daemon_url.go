package cli

import (
	"context"
	"fmt"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/runfile"
)

// daemonURL 은 running.json 이 가리키는 살아 있는 daemon 의 path 주소다. run-file 이
// 없거나 그 PID 가 죽었으면 daemonUnavailableError 를 준다. 응답을 JSON 한 덩이로 받지
// 않는 명령(ao attach 의 /mux, ao board 의 이벤트 스트림)이 쓴다.
func (c *commandContext) daemonURL(ctx context.Context, path string) (string, error) {
	cfg, err := config.Load()
	if err != nil {
		return "", err
	}
	info, err := runfile.Read(cfg.RunFilePath)
	if err != nil {
		return "", err
	}
	if info == nil {
		return "", daemonUnavailableError{message: "Orchestrator daemon is not running", cause: errDaemonNotRunning, hint: startDaemonHint}
	}
	if !c.daemonAlive(ctx, info) {
		return "", daemonUnavailableError{message: fmt.Sprintf("Orchestrator daemon is not running (stale run-file at %s)", cfg.RunFilePath), cause: errDaemonNotRunning, hint: startDaemonHint}
	}
	return fmt.Sprintf("http://%s:%d%s", config.LoopbackHost, info.Port, path), nil
}
