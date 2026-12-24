package project

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

// refuseLadoAddRepo refuses AddRepo for a project in LADO mode (LADO fork,
// #108). AddRepo registers a repository that lies anywhere on disk and moves
// the project's root into the data folder first, while LADO's dispatch,
// connections, database changes, log watch and knowledge find the
// repositories under the project's folder. LADO projects gain repositories by
// their LADO connections instead (CloneIntoWorkspace).
func (m *Service) refuseLadoAddRepo(ctx context.Context, row domain.ProjectRecord) error {
	settings, err := m.store.LadoProjectSettings(ctx, domain.ProjectID(row.ID))
	if err != nil {
		return apierr.Internal("PROJECT_LOAD_FAILED", "Failed to load the project's LADO settings")
	}
	if !settings.LadoMode {
		return nil
	}
	return apierr.Conflict("LADO_PROJECT_ADD_REPO_BLOCKED",
		"This project is in LADO mode: a repository added here would move the project's root, and LADO would lose its repositories. Connect the repository in the project's LADO settings instead.",
		map[string]any{"projectId": row.ID})
}
