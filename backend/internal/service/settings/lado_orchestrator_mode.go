package settings

import (
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

// ladoOrchestratorMode is the only orchestrator mode the LADO fork runs: V2
// changes the orchestrator's prompt, how workers report and who starts them,
// and LADO's plans, queue and gates know only V1 (#108).
const ladoOrchestratorMode = domain.OrchestratorModeV1

var errLadoOrchestratorV2 = apierr.Conflict("LADO_ORCHESTRATOR_V2_UNSUPPORTED",
	"Orchestrator V2 is not available in this build: LADO supports Orchestrator V1 only.", nil)
