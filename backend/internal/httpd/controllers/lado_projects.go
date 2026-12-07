package controllers

// LADO fork: LADO's project settings routes (docs/LJY-PRD/TDD.md §13).

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoproject"
)

// LadoProjectService is the controller-facing LADO project settings contract.
type LadoProjectService interface {
	Settings(ctx context.Context, projectID domain.ProjectID) (domain.LadoProjectSettings, error)
	UpdateSettings(ctx context.Context, projectID domain.ProjectID, in ladoproject.UpdateInput) (domain.LadoProjectSettings, error)
}

// LadoController owns the /api/v1/lado routes. A nil service answers 501, so
// the routes stay mounted for the route/spec parity test.
type LadoController struct {
	Projects    LadoProjectService
	Connections LadoConnectionService
	Tasks       LadoTaskService
	Rules       LadoRuleService
	Queue       LadoQueueService
	Setup       LadoSetupService
	Verify      LadoVerifyService
	Chrome      LadoClaudeChromeService
	// WorkerTools is the MCP servers and tools LADO's Claude Code workers get
	// (issue #67).
	WorkerTools LadoWorkerToolsService
	// Usage adds up what tasks' sessions spent (issue #42).
	Usage LadoUsageService
	// Watch serves the worker watch settings and alerts (issue #42).
	Watch LadoWatchService
	// Compact tells a project's compact window and the settings that turn
	// auto-compact off, for the effective view (issue #42). Nil leaves the
	// view's compact fields at the default window without warnings.
	Compact LadoCompactService
	// Knowledge is the projects' knowledge store (issue #24).
	Knowledge LadoKnowledgeService
	// Presence checks the human-presence proofs approval routes need. Nil
	// refuses every such route.
	Presence LadoPresence
	// Relay relays a developer's instruction from an orchestrator to a
	// running worker and lists a task's relays (issue #49).
	Relay LadoRelayService
	// LogWatch is the production log watch of each project (issue #87).
	LogWatch LadoLogWatchService
	// AccountLimits lists the account usage limits LADO holds new workers
	// for and releases one by hand (issue #92).
	AccountLimits LadoAccountLimitService
	// Background lists the live sessions' background tasks (LADO fork,
	// 2026-11-27).
	Background LadoBackgroundService
	// DBChanges ties the production database SQL of a PR to its
	// integration approval (#97).
	DBChanges LadoDBChangeService
	// Merges is LADO's merge of approved heads (#31): the Merge button of a
	// head approved only. Nil answers 501 until the daemon wires it.
	Merges LadoMergeService
	// Phone is approving plans and integrations with a phone passkey: the
	// desktop app's routes that turn it on and enroll passkeys. Nil answers
	// 501 until the daemon wires it.
	Phone LadoPhoneService
	// Notices reads one orchestrator notice for its desktop notification.
	// Nil answers 501.
	Notices LadoNoticeService
	// Attention is a project's attention lists: what LADO work needs from
	// the developer now and what runs (agent-orchestrator-fork#46). Nil
	// answers 501.
	Attention LadoAttentionService
	// ChatRetention cleans the parts of chats that only pile up
	// (agent-orchestrator-fork#93). Nil answers 501.
	ChatRetention LadoChatRetentionService
}

const (
	ladoProjectSettingsPath = "/api/v1/lado/projects/{projectId}/settings"
	// maxLadoSettingsBody fits ten check commands of 2000 characters each,
	// escaped.
	maxLadoSettingsBody = 128 << 10
)

// Register mounts the LADO routes.
func (c *LadoController) Register(r chi.Router) {
	r.Get("/lado/projects/{projectId}/settings", c.getProjectSettings)
	r.Put("/lado/projects/{projectId}/settings", c.putProjectSettings)
	r.Get("/lado/projects/{projectId}/issues", c.listProjectIssues)
	r.Get("/lado/projects/{projectId}/repositories", c.listProjectRepositories)
	r.Get("/lado/projects/{projectId}/usage", c.getProjectUsage)
	r.Post("/lado/connections/check", c.checkConnection)
	r.Post("/lado/connections", c.createConnection)
	r.Get("/lado/credentials", c.listCredentials)
	r.Put("/lado/credentials/{host}", c.storeCredential)
	r.Delete("/lado/credentials/{host}", c.deleteCredential)
	r.Get("/lado/tasks", c.listTasks)
	r.Post("/lado/tasks", c.createTask)
	r.Post("/lado/tasks/imports", c.importTasks)
	r.Get("/lado/tasks/{taskId}", c.getTask)
	r.Patch("/lado/tasks/{taskId}", c.updateTask)
	r.Post("/lado/tasks/{taskId}/cancel", c.cancelTask)
	r.Post("/lado/tasks/{taskId}/plan-requests", c.requestPlan)
	r.Post("/lado/tasks/{taskId}/issue-plan", c.planFromIssue)
	r.Get("/lado/tasks/{taskId}/plans", c.listPlans)
	r.Get("/lado/plans/{revisionId}", c.getPlan)
	r.Post("/lado/plans/{revisionId}/approve", c.approvePlan)
	r.Post("/lado/plan-requests/{requestId}/submit", c.submitPlan)
	r.Post("/lado/plan-requests/{requestId}/critique", c.submitCritique)
	r.Get("/lado/rules", c.listRules)
	r.Post("/lado/rules", c.createRule)
	r.Get("/lado/rules/{ruleId}", c.getRule)
	r.Patch("/lado/rules/{ruleId}", c.updateRule)
	r.Delete("/lado/rules/{ruleId}", c.deleteRule)
	r.Put("/lado/bindings", c.setBinding)
	r.Get("/lado/effective", c.getEffective)
	r.Get("/lado/queue", c.listQueue)
	r.Get("/lado/executions/{sessionId}", c.getExecution)
	r.Get("/lado/tasks/{taskId}/parts", c.getTaskParts)
	r.Get("/lado/tasks/{taskId}/timings", c.getTaskTimings)
	r.Get("/lado/tasks/{taskId}/usage", c.getTaskUsage)
	r.Get("/lado/timings", c.getTimings)
	r.Get("/lado/dispatch-settings", c.getDispatchSettings)
	r.Put("/lado/dispatch-settings", c.putDispatchSettings)
	r.Get("/lado/claude-chrome", c.getClaudeChrome)
	r.Put("/lado/claude-chrome", c.putClaudeChrome)
	r.Get("/lado/sessions/{sessionId}/claude-chrome", c.getSessionClaudeChrome)
	r.Get("/lado/worker-tools", c.getWorkerTools)
	r.Put("/lado/worker-tools", c.putWorkerTools)
	c.registerSetup(r)
	c.registerVerify(r)
	c.registerWatch(r)
	c.registerKnowledge(r)
	c.registerRelay(r)
	c.registerLogWatch(r)
	c.registerAccountLimits(r)
	c.registerBackground(r)
	c.registerDBChanges(r)
	c.registerMerges(r)
	c.registerPhone(r)
	c.registerNotices(r)
	c.registerAttention(r)
	c.registerChatRetention(r)
}

func (c *LadoController) getProjectSettings(w http.ResponseWriter, r *http.Request) {
	if c.Projects == nil {
		apispec.NotImplemented(w, r, "GET", ladoProjectSettingsPath)
		return
	}
	settings, err := c.Projects.Settings(r.Context(), ladoProjectID(r))
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ladoProjectSettingsResponse(settings))
}

func (c *LadoController) putProjectSettings(w http.ResponseWriter, r *http.Request) {
	if c.Projects == nil {
		apispec.NotImplemented(w, r, "PUT", ladoProjectSettingsPath)
		return
	}
	// Turning LADO mode off and changing the check commands need a presence
	// proof over these exact bytes.
	body, ok := readLadoPresenceBody(w, r, maxLadoSettingsBody)
	if !ok {
		return
	}
	var req UpdateLadoProjectSettingsRequest
	if !decodeLadoBytes(w, r, body, &req) {
		return
	}
	in := ladoproject.UpdateInput{
		LadoMode:              req.LadoMode,
		MaxConcurrent:         req.MaxConcurrent,
		CheckTimeoutMinutes:   req.CheckTimeoutMinutes,
		CheckCommandsBase:     req.CheckCommandsBase,
		OverlapWait:           req.OverlapWait,
		RunDirectly:           req.RunDirectly,
		MergeDeploys:          req.MergeDeploys,
		OverlapIgnore:         req.OverlapIgnore,
		OverlapIgnoreDefaults: req.OverlapIgnoreDefaults,
		Presence:              c.presenceCheck(r, body),
	}
	if req.CheckCommands != nil {
		commands := make([]domain.LadoCheckCommand, 0, len(*req.CheckCommands))
		for _, command := range *req.CheckCommands {
			commands = append(commands, domain.LadoCheckCommand{Name: command.Name, Command: command.Command})
		}
		in.CheckCommands = &commands
	}
	settings, err := c.Projects.UpdateSettings(r.Context(), ladoProjectID(r), in)
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ladoProjectSettingsResponse(settings))
}

func ladoProjectID(r *http.Request) domain.ProjectID {
	return domain.ProjectID(chi.URLParam(r, "projectId"))
}

func ladoProjectSettingsResponse(settings domain.LadoProjectSettings) LadoProjectSettingsResponse {
	commands := make([]LadoCheckCommandBody, 0, len(settings.CheckCommands))
	for _, command := range settings.CheckCommands {
		commands = append(commands, LadoCheckCommandBody{Name: command.Name, Command: command.Command})
	}
	return LadoProjectSettingsResponse{
		ProjectID:              string(settings.ProjectID),
		LadoMode:               settings.LadoMode,
		MaxConcurrent:          settings.MaxConcurrent,
		CheckCommands:          commands,
		CheckCommandsSHA256:    domain.LadoCheckCommandsSHA256(settings.CheckCommands),
		CheckTimeoutMinutes:    settings.CheckTimeoutMinutes,
		OverlapWait:            settings.OverlapWait,
		RunDirectly:            settings.RunDirectly,
		MergeDeploys:           settings.MergeDeploys,
		OverlapIgnore:          settings.OverlapIgnoreOrDefault(),
		OverlapIgnoreIsDefault: settings.OverlapIgnore == nil,
	}
}
