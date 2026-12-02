package controllers

// LADO fork (#67): LADO 가 시작하는 Claude Code 워커가 받는 MCP 서버와 도구의
// 설정.

import (
	"context"
	"net/http"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
)

// LadoWorkerToolsService is the LADO worker tools setting.
// *ladoworkertools.Service implements it.
type LadoWorkerToolsService interface {
	Settings(ctx context.Context) (domain.LadoWorkerToolsSettings, error)
	SetSettings(ctx context.Context, next domain.LadoWorkerToolsSettings, presence func(action, subject string) (domain.LadoPresenceProof, error)) (domain.LadoWorkerToolsSettings, error)
}

const ladoWorkerToolsPath = "/api/v1/lado/worker-tools"

func (c *LadoController) getWorkerTools(w http.ResponseWriter, r *http.Request) {
	if c.WorkerTools == nil {
		apispec.NotImplemented(w, r, "GET", ladoWorkerToolsPath)
		return
	}
	settings, err := c.WorkerTools.Settings(r.Context())
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ladoWorkerToolsSettingsResponse(settings))
}

func (c *LadoController) putWorkerTools(w http.ResponseWriter, r *http.Request) {
	if c.WorkerTools == nil {
		apispec.NotImplemented(w, r, "PUT", ladoWorkerToolsPath)
		return
	}
	// 넓히는 변경(서버 더하기, 줄이기 끄기)은 바로 이 바이트에 대한 확인 증명이
	// 있어야 한다. 서비스가 넓히는지 판단해 그때만 검사를 부른다.
	body, ok := readLadoPresenceBody(w, r, maxLadoSmallBody)
	if !ok {
		return
	}
	next, ok := readLadoWorkerToolsSettings(w, r, body)
	if !ok {
		return
	}
	settings, err := c.WorkerTools.SetSettings(r.Context(), next, c.presenceCheck(r, body))
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ladoWorkerToolsSettingsResponse(settings))
}

// readLadoWorkerToolsSettings 는 PUT 본문을 설정 값으로 바꾼다. trim 과
// mcpServers 가 둘 다 있어야 하고, 아니면 400 을 쓰고 false 를 돌려준다.
func readLadoWorkerToolsSettings(w http.ResponseWriter, r *http.Request, body []byte) (domain.LadoWorkerToolsSettings, bool) {
	var req LadoWorkerToolsSettingsRequest
	if !decodeLadoBytes(w, r, body, &req) {
		return domain.LadoWorkerToolsSettings{}, false
	}
	if req.Trim == nil || req.MCPServers == nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "validation",
			"LADO_WORKER_TOOLS_INVALID", "Send trim and mcpServers.", nil)
		return domain.LadoWorkerToolsSettings{}, false
	}
	return domain.LadoWorkerToolsSettings{Trim: *req.Trim, MCPServers: *req.MCPServers}, true
}
