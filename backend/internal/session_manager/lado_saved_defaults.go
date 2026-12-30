package sessionmanager

// LADO fork (#114, docs/LJY-PRD/TDD.md §6.4): a session LADO starts runs on
// the model and permission mode its approved plan and policy snapshot gave
// it. Upstream v0.16.3 fills a spawn that names neither from Settings (the
// app-wide permission mode and the default model and effort); a spawn LADO
// made, whose client request id begins with "lado:", takes neither.

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

func (m *Manager) savedModelDefaultOutsideLado(ctx context.Context, cfg ports.SpawnConfig, project domain.ProjectConfig) ports.SpawnConfig {
	if domain.IsLadoWorkerClientRequestID(cfg.ClientRequestID) {
		return cfg
	}
	return m.withSavedModelDefault(ctx, cfg, project)
}

func appPermissionsOutsideLado(cfg ports.SpawnConfig, appWide domain.PermissionMode) domain.PermissionMode {
	if domain.IsLadoWorkerClientRequestID(cfg.ClientRequestID) {
		return ""
	}
	return appWide
}
