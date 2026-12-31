package daemon

// LADO fork: LADO's daemon wiring (docs/LJY-PRD/TDD.md §1.1, §5.1 and §6).

import (
	"context"
	"log/slog"
	"os"
	"runtime"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoattention"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladochrome"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoconnect"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladogate"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladompx"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladonotify"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladopolicy"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoproject"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoqueue"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladorelay"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladosetup"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladotask"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoverify"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoworkertools"
	projectsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/project"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/ladoblob"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
)

// ladoGateTarget is a component that delivers messages or starts sessions.
type ladoGateTarget interface {
	SetWorkGate(ports.WorkGate)
}

// ladoSessionTarget is the session manager: it also builds orchestrators'
// standing instructions.
type ladoSessionTarget interface {
	ladoGateTarget
	SetLadoPrompt(sessionmanager.LadoPromptSection)
}

// wireLado installs one worker gate on the session manager and the chat
// service, and LADO's section of a session's standing instructions: an
// orchestrator's in a LADO project, the rules text of a worker LADO
// dispatched, and a plan worker's role, each with the project's knowledge
// when knowledge is set. It returns LADO's project settings service for the
// API. The daemon calls it right after the session manager is built, before
// automations, tracker intake or the API can spawn or send, and before
// sessions restore.
func wireLado(store *sqlite.Store, sessions ladoSessionTarget, chat ladoGateTarget, knowledge ladoKnowledgeIndex, log *slog.Logger) *ladoproject.Service {
	gate := ladogate.New(store, store, store, store, store)
	gate.SetPlanWorkers(store)
	// A knowledge gardener (issue #113) starts only while its run in the
	// knowledge store starts that attempt; without the store none starts.
	if gardens, ok := knowledge.(ladogate.Gardens); ok {
		gate.SetGardens(gardens)
	}
	sessions.SetWorkGate(gate)
	chat.SetWorkGate(gate)
	sessions.SetLadoPrompt(ladotask.PromptSource{Settings: store, Sessions: store, Policies: store, Rules: store, Knowledge: knowledge, DBChanges: store, Log: log}.Standing)
	return ladoproject.New(ladoproject.Deps{Store: store, Projects: store})
}

// ladoWork is LADO's services wireLadoWork builds.
type ladoWork struct {
	connections *ladoconnect.Service
	// clients are LADO's own repository clients.
	clients *ladoRepoClients
	tasks   *ladotask.Service
	rules   *ladopolicy.Service
	queue   *ladoqueue.Service
	setup   *ladosetup.Service
	verify  *ladoverify.Service
	chrome  *ladochrome.Service
	// workerTools is the MCP servers and tools LADO's Claude Code workers get
	// (issue #67); it caps chrome for LADO workers.
	workerTools *ladoworkertools.Service
	// mpxSweeper sweeps the CUA MPX masters cua-driver leaves on the human
	// X display (issue #72); nil off Linux X11. The daemon starts its loop
	// with startLadoMPXSweep.
	mpxSweeper *ladompx.Sweeper
	// watch is the worker watch (issue #42), whose loop the daemon starts
	// with startLadoWatch.
	watch ladoWatchServices
	// relay relays a developer's instruction from an orchestrator to a
	// running worker (issue #49).
	relay *ladorelay.Service
	// attention is a project's attention lists: what LADO work needs from
	// the developer now and what runs (agent-orchestrator-fork#46).
	attention *ladoattention.Service
	// blobs is LADO's blob store, which the database change service keeps
	// its commands' redacted outputs in (issue #97).
	blobs *ladoblob.Store
}

// wireLadoWork builds LADO's repository connections, the local setup it
// manages with its session hooks, its rules with the built-in ones seeded,
// issue-backed tasks with their plans, which plan workers write and whose
// notices reach the orchestrators, whose approvals fix the rules and the
// setup and queue the plans, the dispatcher that starts the queued plans'
// workers and stops the worker of a cancelled task, and the loop that
// verifies the workers' PRs, and the relay of the developer's instructions
// from an orchestrator to a running worker. The daemon calls it once AO's project service
// exists, after installLadoCredentials opened the token store and before
// sessions restore, and starts the dispatcher, then the verification loop,
// once workers may spawn. Without AO's session service the dispatcher only
// reads; it must not start.
func wireLadoWork(ctx context.Context, cfg config.Config, store *sqlite.Store, projects ladoProjectCloner, work ladoWorkDeps, log *slog.Logger) ladoWork {
	if ladoStoredTokens == nil {
		installLadoCredentials(cfg, log)
	}
	// The environment's config, not one with the stored tokens in it, so a
	// stored token is read on every call and a replaced one is used at once.
	clients := newLadoRepoClients(ladoGitLabBase(cfg))
	// A token saved or deleted here reaches AO's GitLab adapters without a
	// daemon restart (issue #19).
	var credentialsChanged func(context.Context)
	if hub := ladoGitLabHub; hub != nil {
		credentialsChanged = hub.Reload
	}
	connections := ladoconnect.New(ladoconnect.Deps{
		Credentials:        ladoStoredTokens,
		Clients:            clients,
		Projects:           store,
		Cloner:             ladoCloner{projects: projects},
		Log:                log,
		CredentialsChanged: credentialsChanged,
	})
	blobs := ladoblob.New(cfg.StateDir)
	setup := wireLadoSetup(cfg, store, blobs, work.setup, log)
	// The worker watch's hooks go in with the setup's, before anything
	// spawns; its account limits hold the new workers below.
	var sessionHooks any
	if work.setup.sessions != nil {
		sessionHooks = work.setup.sessions
	}
	watch := wireLadoWatch(cfg, store, ladoWatchHooks{sessions: sessionHooks, agents: work.setup.agents, reviewerEnv: work.setup.reviewerEnv}, work.accounts, work.sender, work.notifier, log)
	rules := ladopolicy.New(ladopolicy.Deps{Store: store, Projects: store, Blobs: blobs, AOBuild: cfg.Telemetry.AppVersion, Setup: setup, Log: log})
	setup.SetPolicy(rules)
	// A failed seed leaves the permission ceiling missing, which resolves to
	// a blocking problem the app shows, so the daemon still starts.
	if err := rules.EnsureBuiltins(ctx); err != nil {
		log.Error("LADO could not seed its built-in rules", "err", err)
	}
	deps := ladotask.Deps{Store: store, Projects: store, Clients: clients, IssueGone: ladoIssueGone, Log: log, Blobs: blobs, Policy: rules, DataDir: cfg.DataDir, AccountLimits: watch.watch}
	if work.preflight != nil {
		deps.Preflight = work.preflight
	}
	var notices *ladonotify.Service
	if work.sender != nil {
		deps.Orchestrators = ladoOrchestrators{sender: work.sender, store: store, dataDir: cfg.DataDir}
		notices = ladonotify.New(ladonotify.Deps{Store: store, Orchestrators: ladoNoticeOrchestrators{store: store, sender: work.sender}, Log: log})
		deps.Notices = notices
	}
	if work.sessions != nil && work.sender != nil {
		deps.PlanSessions = ladoPlanSessions{sessions: work.sessions, sender: work.sender, store: store}
	}
	if work.artifacts != nil {
		deps.Artifacts = ladoArtifacts{capturer: work.artifacts, store: store}
	}
	// The knowledge gardener's loop (issue #113) runs in the plan loop and
	// starts its sessions through PlanSessions.
	if work.knowledge != nil {
		deps.Gardens = work.knowledge
	}
	tasks := ladotask.New(deps)
	// An execution worker's heavy builds and tests take turns across the
	// computer (#118): the launch carries its plan's test commands.
	wireLadoHeavy(sessionHooks, ladotask.NewPlanDirResolver(store, cfg.DataDir), tasks, log)
	// A project's attention lists read the tasks as the board does, and
	// every delivery of the notices ends with their status line (#46).
	attention := ladoattention.New(ladoattention.Deps{Projects: store, Tasks: tasks, Store: store, Log: log})
	if notices != nil {
		notices.SetStatus(attention)
	}
	queueDeps := ladoqueue.Deps{
		Store:    store,
		Tasks:    tasks,
		Policy:   rules,
		Sessions: work.sessions,
		Projects: store,
		Branches: work.branches,
		Memory:   work.memory,
		FreeDisk: ladoqueue.FreeDiskBytes,
		DataDir:  cfg.DataDir,
		Log:      log,
		// The worker watch's account limits and the agent check hold new
		// workers without spending an attempt (issue #42).
		AccountLimits: watch.watch,
		Preflight:     work.preflight,
		// A worker's wait for its heavy run turns moves its deadline (#118).
		HeavyRuns: ladoHeavyBoard(cfg),
	}
	// The integration worker hears which notes the run's workers made, to
	// merge them into the area's notes (issue #113).
	if work.knowledge != nil {
		queueDeps.Knowledge = work.knowledge
	}
	// A running resolve worker hears of a new conflict from the daemon
	// (issue #53); the remote branches it reads use the system git.
	queueDeps.Sender = ladoQueueSender(work.sender)
	queue := ladoqueue.New(queueDeps)
	if work.sessions != nil {
		tasks.SetKiller(queue)
	}
	tasks.SetPlanQueue(queue)
	verify := wireLadoVerify(store, blobs, clients, work, log)
	// Before Claude in Chrome: the worker tools setting caps what LADO workers
	// get from it (issue #67).
	workerTools := wireLadoWorkerTools(cfg, store, work.setup.sessions, log)
	chrome := wireLadoClaudeChrome(cfg, store, work.setup.sessions, workerTools, log)
	// Before anything spawns too: LADO workers' own X display (issue #72).
	mpxSweeper := wireLadoWorkerDisplay(cfg, work.setup.sessions, os.Getenv, runtime.GOOS, log)
	relay := wireLadoRelay(store, blobs, work.sender, log)
	return ladoWork{connections: connections, clients: clients, tasks: tasks, rules: rules, queue: queue, setup: setup, verify: verify, chrome: chrome, workerTools: workerTools, mpxSweeper: mpxSweeper, watch: watch, relay: relay, attention: attention, blobs: blobs}
}

// ladoQueueSender is how the dispatcher tells a running resolve worker about
// a new conflict: through the session manager as the daemon, as the
// verification loop tells a worker what failed. Without the session manager
// the dispatcher tells nobody.
func ladoQueueSender(sender ladoMessageSender) ladoqueue.Sender {
	if sender == nil {
		return nil
	}
	return ladoVerifySender{sender: sender}
}

// ladoProjectCloner is AO's clone flow, with LADO's clones into a workspace.
type ladoProjectCloner interface {
	Clone(ctx context.Context, in projectsvc.CloneInput) (projectsvc.Project, error)
	CloneIntoNewWorkspace(ctx context.Context, parent, name string, in projectsvc.LadoWorkspaceCloneInput) (projectsvc.Project, error)
	CloneIntoWorkspace(ctx context.Context, id domain.ProjectID, in projectsvc.LadoWorkspaceCloneInput) (projectsvc.Project, error)
}

// ladoCloner clones through AO's clone flow, which registers the project or
// the workspace's new repository.
type ladoCloner struct {
	projects ladoProjectCloner
}

func (c ladoCloner) Clone(ctx context.Context, in ladoconnect.CloneRequest) (domain.ProjectID, error) {
	var (
		project projectsvc.Project
		err     error
	)
	workspaceClone := projectsvc.LadoWorkspaceCloneInput{RemoteURL: in.RemoteURL, GitConfig: in.GitConfig}
	switch in.Placement {
	case ladoconnect.PlaceNewWorkspace:
		project, err = c.projects.CloneIntoNewWorkspace(ctx, in.DestinationParent, in.WorkspaceName, workspaceClone)
	case ladoconnect.PlaceWorkspace:
		project, err = c.projects.CloneIntoWorkspace(ctx, in.WorkspaceID, workspaceClone)
	default:
		project, err = c.projects.Clone(ctx, projectsvc.CloneInput{
			RemoteURL:         in.RemoteURL,
			DestinationParent: in.DestinationParent,
			GitConfig:         in.GitConfig,
		})
	}
	if err != nil {
		return "", err
	}
	return project.ID, nil
}
