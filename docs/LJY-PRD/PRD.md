# LADO — Requirements (AO extension spec)

- Version: 2.0
- Date: 2026-10-19
- Base: this repository, a fork of `OrchestratorInc/agent-orchestrator` (origin `LJY981008/agent-orchestrator-fork`), mapped at `55b02b848`
- Related: [TDD.md](TDD.md) (extension points and design), [HARNESS.md](HARNESS.md) (rules and local harness), [adr/](adr/)
- Previous version: [v1/PRD.md](v1/PRD.md) (1.2). v1 judged AO as a candidate base. v2 treats this repository as the product and lists only what LADO adds.

Paths: Go code under `backend/internal/` is cited without that prefix (for example `session_manager/manager.go:945`). Other paths start at the repo root.

## 1. What LADO is

LADO (Local AI Development Orchestrator) is this AO fork with three additions:

1. **Approved work before AO sessions.** Issue → versioned plan → human approval → execution as an AO session → verification → human-approved integration. Work items are issues on the project's connected GitHub or GitLab repository: LADO creates one from the developer's request ("I'll build X") or imports an existing one.
2. **Rules (the "LADO harness").** Global / Project / Task rules resolved into an immutable snapshot per execution. The developer's existing local agent setup (CLAUDE.md, AGENTS.md, hooks, skills, plugins, MCP servers) is adopted into one LADO-managed location and managed there.
3. **Windows-first operation and fork-owned distribution defaults.**

Everything else is AO and stays AO: the daemon, sessions, worktrees, agent adapters, Chat/TUI controllers, PR/CI observation, review, artifacts, the board, accounts and usage. Section 4 says for each requirement what AO already has.

Target user: one developer on Windows. Open-source distribution may follow. Multi-tenant accounts and cloud execution are not planned.

### 1.1 Vocabulary

AO already uses several of LADO's words with other meanings. These docs use the right column.

| Term | AO meaning (upstream code) | LADO meaning (these docs) |
|---|---|---|
| harness | Agent adapter id: `sessions.harness`, `domain.AgentHarness` (`claude-code`, `codex`, ...) | Rules plus adopted local agent setup that govern an agent. Code and UI say **rules**; `DESIGN.md:287` bans "Harness" as a settings label |
| task | The New Task dialog, which spawns a session immediately | LADO's record of one issue it works on (`lado_tasks`), created before any session |
| issue | Read-only tracker data: `sessions.issue_id`, and tracker intake, which spawns a worker for each open issue (`observe/trackerintake/observer.go:183-217`) | The work item itself, on the project's connected repository. LADO creates, imports and tracks it (TDD §5.1) |
| plan | The agent's own in-turn steps (`domain.ConversationPlan`, `domain/conversation.go:465-493`) | A plan artifact revision, approved by its sha256 |
| review | AO code review of a PR (`review/`) | Same thing; VER-002 uses it |
| approval | A Chat tool-permission request (`conversation_activities`, kind approval) | Human approval of a plan revision or an integration, through the human-presence channel |
| execution | — | One AO session linked to a task, a plan revision and a rule snapshot (`lado_executions`) |
| orchestrator | Project coordinator session that spawns workers with `ao spawn` (`session_manager/prompt.go:197-267`) | Same session. In LADO projects it is the developer's work assistant in place of AO's delegating role: it investigates, keeps the tracker and LADO cards in order, requests plans, carries out operations the developer asks for, relays LADO's one-line notices and keeps the project knowledge store up to date (from #24, with every other LADO session). It does not change source code, spawn or message workers, or start unapproved work; from #27 it writes no plans (TDD §5.1) |
| plan worker | — | A read-only AO worker session LADO starts for one plan request: the designer writes the plan, and a separate critic reviews the draft unless the plan is small ([adr/0007](adr/0007-plan-workers.md)) |

### 1.2 Goals

- Run AI coding work in the background without keeping many IDE windows open.
- Keep work items where the code lives: as issues on the project's GitHub or GitLab repository.
- Keep the human in control of plans, merges and rule changes.
- Make every outcome traceable: plan hash, rule snapshot, base SHA, head SHA, checks, review.
- Manage all agent rules and local agent setup from one place, with toggles, history and restore.
- Use both subscription CLIs and the metered API-key agents that AO already integrates.

### 1.3 Non-goals

Cloud execution, multi-user collaboration, automatic production deployment, unattended merge, and defending against a deliberately adversarial agent (T2, §2).

## 2. Threat model and what the controls guarantee

Recorded in [adr/0001](adr/0001-threat-model-t1-first.md).

- **T1, in scope: agent mistakes and prompt drift.** The agent leaves the approved plan, starts extra workers, edits outside scope, merges or pushes, writes non-compliant commits, skips tests, or reports success that the checks do not support.
- **T2, out of scope for now: a prompt-injected agent that tries to evade controls.** Agents run as the same OS user as the human. They can call the unauthenticated loopback API (`AGENTS.md:108`; requests without an `Origin` header pass CORS, `httpd/cors.go:13-27`) and have `ao` on PATH (`agentlaunch/env.go:74-95`). From a worktree they can move local `main` with `git update-ref refs/heads/main HEAD` and skip commit hooks with `--no-verify` (both reproduced). Defending against this needs OS isolation, such as a separate OS user or an AppContainer (the direction upstream records in `docs/adr/0002-secure-interactive-reviewer-gateway.md`).

| Control | Against T1 | Against T2 |
|---|---|---|
| Spawn/send gate in the daemon | Prevents | Bypassable (direct process or DB access) |
| GitHub ruleset with a required `lado/integration` check | Prevents remote merge | Bypassable (the agent holds the same GitHub token) |
| Local base-ref check (SHA and reflog) | Detects | Detects unless the reflog is rewritten |
| Commit validator on `base..head` | Detects and blocks integration | Same |
| Human-presence approval | Prevents approval by an agent | Forgeable (a same-user process can read the key from the app's or daemon's memory) |
| Prompt rules | Advisory | None |

Every UI and doc surface labels a control with its real strength: prevents, detects or advisory. Nothing is described as sandboxed.

## 3. User journey on AO surfaces

| # | Step | AO today | LADO change |
|---|---|---|---|
| 1 | Connect the repository and pick the base branch | Add Project and Clone flows (`frontend/src/renderer/components/CreateProjectFlow.tsx`; `POST /api/v1/projects/clone`, `httpd/controllers/projects.go:29-31`); `ProjectConfig.DefaultBranch` (`domain/projectconfig.go:24-26`); tokens only from env and the `gh`/`glab` CLIs | Connect with an access token and SSH, cloning when no local checkout exists (PRJ-006). Add a per-project LADO mode switch |
| 2 | Project knowledge | None | Add a project knowledge store every LADO session reads and writes (P0, PRJ-002; #24) |
| 3 | Issue | New Task spawns at once; the tracker port is read-only (`ports/tracker.go:9,21-25`) and nothing writes issues | Create an issue from the developer's request, or import open issues; each becomes a task in the Plan lane (TASK-001, TASK-002) |
| 4 | Plan revision and approval | Orchestrator session (`session_manager/prompt.go:197-267`); artifact versions with sha256 (`storage/sqlite/migrations/0196_session_artifact_versions.sql`) | A read-only plan worker writes a plan from a pinned copy of the issue, and a critic reviews the draft (#27); plan revision = pinned artifact version; approval bound to its sha256 |
| 5 | Preview rules, permissions and base | None | Add an effective-rules preview |
| 6 | Execute | `Manager.Spawn` (`session_manager/manager.go:945`) in worktree branch `ao/<session>/root` | Keep. Only the LADO dispatcher may start workers in LADO projects |
| 7 | Checks and review | PR checks (`pr_checks`), AO review (`review/review.go`) | Add required-check gate, local runner, commit validator, review policy |
| 8 | Integration | Merge route `POST /api/v1/prs/{id}/merge` (`httpd/controllers/prs.go:26-55`) | Add integration approval, `lado/integration` status, GitHub ruleset check |
| 9 | Record and clean up | Archive, worktree cleanup, worker reports (`storage/sqlite/migrations/0153_reports.sql`) | Add audit log and evidence links |

## 4. Requirements and AO status

Status: **HAVE** = AO has it and LADO uses it as is. **EXTEND** = AO has the base and LADO adds new files and small hooks. **ADD** = new LADO code. Priority: P0 = first usable LADO, P1 = next, P2 = later.

### 4.1 Projects and knowledge

| ID | P | Requirement | Status | AO today | LADO change |
|---|---|---|---|---|---|
| PRJ-001 | P0 | Register, edit and remove projects, repository and base branch | HAVE | `service/project/service.go` (Add :194, UpdateSettings :704, Remove :827 archives); routes `httpd/controllers/projects.go:26-38`; `DefaultBranch` ("auto" = repo default) | Add LADO mode and LADO project settings in `lado_project_settings`, not in `projects.config` (TDD §4) |
| PRJ-002 | P0 | Explicit sync into a versioned knowledge snapshot with provenance and commit SHA | ADD | None. Nearest: orchestrator prompt, `AgentRulesFile`; Claude Code's automatic memory per folder | From #24: a knowledge store per project id under `<state>/lado/knowledge/`, Markdown notes with revisions, authors and source blobs; sessions read its index in their standing instructions and write through `ao lado knowledge write`; freshness by blob ([adr/0010](adr/0010-project-knowledge-store.md), TDD §5.1). Replaces the pinned `knowledge.md` |
| PRJ-003 | P1 | Incremental sync, staleness, conventions, build/test command discovery | ADD | Setup and cleanup scripts `PostCreate`/`PreRemove` (`domain/projectconfig.go:35-38`); run configurations in `.ao/launch.json` (`previewserver/manager.go:31-32`); no build/test command field | LADO project settings hold check commands (feeds VER-001; built in step 8, TDD §8.2); staleness = snapshot SHA vs base head |
| PRJ-004 | P1 | Per-project specialist profiles from approved knowledge | EXTEND | Role overrides `Worker`/`Orchestrator` (`domain/projectconfig.go:49-53,160-163`), `Reviewers` (:58) | Profile = role + agent config + rule set, stored by LADO |
| PRJ-005 | P2 | Cross-project dependencies, CI/ops signals | ADD | — | Later |
| PRJ-006 | P0 | Connect a project to its GitHub or GitLab repository with an access token and SSH; clone it when no local checkout exists | EXTEND | Clone flow that takes SSH URLs and uses the machine's git credentials with prompts off (`service/project/clone.go:21-29,165-166`); repository identity from `origin` (`service/project/service.go:800-810`, `domain/repository_identity.go:24,36`). Tokens come from env and the `gh`/`glab` CLIs (`daemon/scm_wiring.go:47-63`, `daemon/tracker_wiring.go:21-87`); AO stores a GitHub token that nothing reads (`service/githubpat/githubpat.go:62-64,384`); self-managed GitLab hosts come from env only (`config/config.go:95-106,366-384`). No SSH key handling | Connect flow: one token per host, checked and stored; the SSH URL checked with `git ls-remote`, with an optional key file; link the registered project with the same `origin`, or clone through AO (TDD §5.1, [adr/0006](adr/0006-issues-as-work-items.md)) |

### 4.2 Tasks (issues) and plans

| ID | P | Requirement | Status | AO today | LADO change |
|---|---|---|---|---|---|
| TASK-001 | P0 | Each task is one issue on the project's connected repository, with tags, priority and agent preferences; the task shows the issue's current title and state | EXTEND | No task table or route (searched migrations, `domain/`, `frontend/src/renderer/routes/`). Issue facts: `domain.Issue` (`domain/tracker.go:49-57`); canonical ids `github:owner/repo#N` and `gitlab:group/project#N`, plus `@host` for self-managed GitLab (`observe/trackerintake/observer.go:255-274`); `sessions.issue_id` (`0001_init.sql:25`). No issue table, and nothing observes an issue after spawn | `lado_tasks` with a required `issue_ref` in AO's canonical form, one task per issue unless that task was cancelled; LADO refreshes the issue's title and state; status is derived (§5) |
| TASK-002 | P0 | Create an issue from the developer's request ("I'll build X"), or import existing open issues | EXTEND | Read-only tracker port `Get`, `List`, `Preflight` (`ports/tracker.go:21-25`) over GitHub REST (`adapters/tracker/github/tracker.go:160,250`) and GitLab REST v4 (`adapters/tracker/gitlab/tracker.go`). No issue write anywhere; upstream defers it to its issue #40 (`adapters/tracker/github/tracker.go:26-29`). Tracker intake spawns a worker for each open issue, with no human choice (`observe/trackerintake/observer.go:183-217`) | New issue write port with GitHub and GitLab adapters; import uses `Tracker.List`. Intake stays off in LADO projects ([adr/0003](adr/0003-enforcement-points.md)); import replaces it ([adr/0006](adr/0006-issues-as-work-items.md)) |
| TASK-003 | P0 | Versioned plan: steps, acceptance criteria, affected paths, test commands | EXTEND | `session_artifact_versions` (sha256, version per path); at most 50 versions per path, older ones pruned (`artifactversions/capture.go:27-37`); deleted with the session on kill with `deleteArtifacts` (`artifactversions/delete.go:33-60`) | `lado_plan_revisions` points at (session, path, version, sha256) and at the issue snapshot it was planned from. LADO copies the bytes into its own content store so pruning cannot remove an approved plan. The plan may follow an issue comment written by someone who can work on the repository; the revision names it (`plan_source`, TDD §5.1) |
| TASK-007 | P0 | Plans are written by a read-only plan worker per request, reviewed by a separate critic unless small, and answered in the plan; the orchestrator gets one-line notices only | ADD | The orchestrator wrote every plan in its own conversation (steps 4a–4b); a repository's own plan subagents ran inside one session | Designer and critic Chat sessions (`lado:plan/...` ids the gate grants only to LADO), the submission routes and `ao lado`, the review decision from Settings → Runs, the role instructions as built-in rules, metrics per revision, a notice outbox ([adr/0007](adr/0007-plan-workers.md), TDD §5.1) |
| TASK-004 | P0 | Human approval of one exact plan revision before code runs; later edits to the issue never change what was approved | ADD | None; AO approvals are tool-permission requests | `lado_plan_approvals` bound to sha256, through the human-presence channel ([adr/0002](adr/0002-human-presence-approval-channel.md)). An issue edit after approval sends the queue entry to Review required (TDD §5.3) |
| TASK-005 | P1 | Dependency graph, conflict warnings, plan revalidation against changed code | ADD | — | Task dependency table; dispatcher checks base drift and overlapping paths |
| TASK-006 | P1 | Write progress back to the issue (plan link, status comments) without making the tracker the source of execution state | EXTEND | Tracker reads (`adapters/tracker/github/tracker.go`); `lifecycle/reactions.go:645` `ApplyTrackerFacts` exists but is not wired | Comments through the issue write port. A plan copied into a comment is never read back. LADO's own comments carry a `<!-- lado-comment:` marker for that reason; people's comments may hold the plan |

### 4.3 Agents and providers

| ID | P | Requirement | Status | AO today | LADO change |
|---|---|---|---|---|---|
| AI-001 | P0 | One structured CLI driver verified on real Windows, with streaming, cancel and process-tree cleanup | HAVE, verify | Codex app-server and Claude ACP drivers (`adapters/chatdriver/registry/registry.go:82-101`) in detached per-session hosts (`docs/architecture.md:10-14`) | Chat mode first; verify on Windows (TDD §10) |
| AI-002 | P1 | Metered API runtime with tool loop, usage tracking, key storage | HAVE | API-key adapters such as OpenHands, OpenCode, Aider, Goose, Qwen, Crush, Cline (`adapters/agent/*/auth.go`); AO's built-in Unreal Agent with OpenAI/OpenRouter/Fireworks/Ollama providers | Use the existing adapters; no new runtime |
| AI-003 | P1 | Multiple providers, model and credential profiles, per-role assignment | HAVE / EXTEND | 37 TUI adapters (`adapters/agent/registry/registry.go:55-96`), 16 Chat drivers; per-folder Claude/Codex accounts (`0210_agent_accounts.sql`, `service/agentaccounts/`); role overrides | Per-role assignment comes from LADO profiles |
| AI-004 | P1 | Capability detection, explicit fallback, blocking of unsupported operations | HAVE / EXTEND | `ports.ChatCapability` flags (`ports/chat.go:170-234`), production floor (:246-251), optional adapter interfaces (`ports/agent.go`) | Map rule enforcement classes to capabilities; an unsupported mandatory rule blocks dispatch (HARNESS §7) |
| AI-005 | P1 | Token and cost estimates when available; never invent quota | HAVE | Usage collector for claude-code, codex, kimi (`service/usage/collector.go:60-97`); account limits read from the CLIs (`service/agentaccounts/`); Chat cost is nil for subscriptions (`ports/chat.go:598-616`) | Show per execution. #42: a task's Usage tab adds up every session of the task (estimated cost at API prices, tokens, the subagents' share, elapsed time) and shows each session's role, context and compactions; the board shows each task's total cost. Labelled as an estimate that can differ from a subscription's bill |

### 4.4 Rules and local harness (details in HARNESS.md)

| ID | P | Requirement | Status | AO today | LADO change |
|---|---|---|---|---|---|
| HAR-001 | P0 | Global, Project and Task scopes | EXTEND | Project-only prompt rules `AgentRules`, `AgentRulesFile`, `OrchestratorRules` (`domain/projectconfig.go:40-47`), injected by the system prompt builder (`session_manager/prompt.go:82-98,147-169`). No global setting exists | `lado_rule_*` tables. AO project rules appear as read-only Project-scope entries. Built in step 5 (`service/ladopolicy`, TDD §15) |
| HAR-002 | P0 | Toggle ordinary rules ON/OFF; OFF does not delete | ADD | — | HARNESS §4. Step 5: the Global switch in Settings → Rules; archive and delete are separate actions (HARNESS §12) |
| HAR-003 | P0 | INHERIT / FORCE_ON / FORCE_OFF at Project and Task scope | ADD | — | HARNESS §4. Step 5: `PUT /lado/bindings`, project settings → Rules and the task view's Rules tab |
| HAR-004 | P0 | Protected gates cannot be disabled from lower scopes | ADD | — | HARNESS §4, §14. Step 5: `plan.approval.required` and `agent.permission.ceiling`; the ceiling's mode changes only with presence |
| HAR-005 | P0 | Effective preview; snapshot fixed at queue admission; a relevant change before start triggers review, never silent replacement | ADD | — | HARNESS §8. Step 5: `GET /lado/effective`; the snapshot is written in the plan approval transaction (TDD §5.2), and a rule change after approval shows the task as Review required (TDD §3.2). Step 6: the approval's queue entry points at its snapshot, and the dispatcher resolves the rules again before it spawns; a different hash sends the entry to Review required instead of starting the worker (TDD §5.3). Setup items and drift join with step 7. Step 7: the snapshot (`lado-policy/2`) also holds the ON setup items of the task's agent tool, the AO system layer's hash and the accepted conflicts, and pins the item versions, so a setup change, a kept drift or an acceptance after approval shows Review required too, while a running worker keeps its pinned setup (HARNESS §8). |
| HAR-006 | P1 | AI-drafted rule changes with preview and approval | EXTEND | One-shot `chat.Service.RunBackgroundTask` (`service/chat/background.go:13-46`), no HTTP route | LADO route wraps it; the result is a draft |
| HAR-007 | P1 | Triggers and enforcement: prompt, validator, tool policy, workflow gate | EXTEND | Prompt: system prompt builder. Tool policy: permission modes, `LaunchConfig.AllowedTools/DisallowedTools` (`ports/agent.go:707-735`). Gates: none | HARNESS §6 |
| HAR-008 | P1 | Conflict detection, versioning, application log, diagnostics | ADD | — | HARNESS §10 |
| HAR-009 | P2 | Import/export of rule templates and profiles | ADD | — | Later |
| HAR-010 | P0 | Discover local agent setup for Claude Code and Codex: user- and project-level instruction files, settings (hooks, permissions), skills, subagents, commands, plugins, MCP servers | ADD | No listing UI (searched `httpd/controllers/`, `frontend/src/renderer/components/settings/`). Chat-only skills list (`httpd/controllers/conversations_skills.go:16-40`). Codex app-server offers unused `config/read` with layers and origins (`adapters/chatdriver/codexappserver/codexproto/protocol.gen.go:1225-1277`) | Inventory of path, tool, kind, scope, sha256 (HARNESS §9.1). Step 7: `GET /lado/setup/inventory` lists the Claude folder, `~/.claude.json`, the Codex folder and each registered project's setup files, every entry with a status and a stable reason, in Settings → Local setup; plugins, Codex's own folders and untracked project files are listed but never adopted (HARNESS §9.1). |
| HAR-011 | P0 | Adopt into one LADO-managed location: back up the original, copy it into the LADO path, remove it from the original location; AO-launched sessions use the managed copy | ADD | AO account homes link `skills`, `plugins`, `agents`, `commands`, `hooks` and top-level `*.md` from `~/.claude` (`adapters/agentaccount/claude.go:26-30,268-274`) and recreate missing ones there (`adapters/agentaccount/share.go:35-38,62-76`) | Managed home under `~/.ao/lado/harness/`; account linking reads from it ([adr/0005](adr/0005-local-harness-adoption.md)). Step 7: an adoption confirmed in the desktop app backs up, copies into `~/.ao/lado/harness/` and removes the originals, keeping the item folders, so AO's account linker stays unchanged; sessions get the items through a config home per Claude Code session and Codex launch options, and adoption runs on Linux only until step 9 measures Windows and macOS (HARNESS §9.2-§9.4). |
| HAR-012 | P0 | Toggle, create, edit and delete adopted items after a diff preview and approval; versioned | ADD | — | Repo-tracked files are not moved; they change through git (HARNESS §9.5). Step 7: Global, Project and Task bindings, text items edited in the app with a diff and a dry run, folder items turned on or off and deleted, every version a blob, and the desktop app's confirmation for changes that can run code or widen access (`setup.change.requires_presence`); repo-tracked files open a New Task instead and are not hashed into the snapshot (HARNESS §9.5). |
| HAR-013 | P0 | Detect conflicts among AO's own injected setup, LADO rules, adopted items and repo files | ADD | AO injects worktree hooks into `.claude/settings.local.json` (`adapters/agent/claudecode/hooks.go:11-16`), Codex hooks as `-c` flags (`adapters/agent/codex/hooks.go:72-116`), an `ao` MCP server (`session_manager/chat_spawn.go:345-373`) and a system prompt | HARNESS §10. Step 7: eleven deterministic checks plus an info result for unreadable plugin hooks, in Settings → Local setup, the effective preview and the snapshot; blocking results block, and warnings can be accepted per item version and scope. The AI comparison of instructions comes later (HARNESS §10). |
| HAR-014 | P1 | Detect drift: items that reappear at original locations; offer re-adoption | ADD | — | HARNESS §9.6. Step 7: drift is computed at daemon start, on demand and after each LADO write; an edited managed copy is kept as a new version or reverted, and a new item at an original location is offered for adoption and never moved by itself (HARNESS §9.6). |
| HAR-015 | P0 | Restore adopted items to their original locations from backup | ADD | — | Ships together with HAR-011. Step 7: restore per adoption, confirmed in the desktop app and allowed on every OS, byte for byte, beside anything new as `.lado-restored`, keys only where absent, with a report (HARNESS §9.7). |

### 4.5 Execution and integration

| ID | P | Requirement | Status | AO today | LADO change |
|---|---|---|---|---|---|
| EXEC-001 | P0 | Persistent daemon, durable approved-execution queue, isolated worktree per execution | EXTEND | Daemon with detached Chat hosts; `AO_KEEP_DAEMON` defaults off (`frontend/src/main/daemon-owner.ts:12-15`), so the daemon stops 5 s after the app quits (`daemon/daemon.go:1083-1097`); one worktree per session (`adapters/workspace/gitworktree/workspace.go:277-355`); claim/lease pattern for automations (`storage/sqlite/queries/automations.sql:111-161`) | Keep-daemon on by default and start at login; `lado_queue_entries` with claim/lease; dispatcher (TDD §5.3). Step 6: each plan approval writes its queue entry in the same transaction; the dispatcher starts with the daemon, claims entries with a 2-minute lease every 15 s, starts each worker in Chat in its own AO worktree and recovers its claims after a restart (gate 13). Checks on a real Windows install wait for step 9 |
| EXEC-002 | P0 | Event streaming, cancel, timeout, recovery and reports | HAVE / EXTEND | CDC → SSE, kill and restore, worker reports (`0153_reports.sql`) | Per-execution timeout in the dispatcher. Step 6: a maximum run time (8 hours by default; off, or 1 to 24 hours in Settings → Runs) stops the worker through AO and shows the task Failed; cancelling a task stops its running worker; a worker that does not start is tried three times, 30 s and 2 min apart; queue and execution changes reach the app as LADO change events. Reports stay AO's |
| EXEC-003 | P1 | Parallel workers with concurrency, CPU/RAM and budget admission | ADD | No session limit or admission control (searched `session_manager/`, `service/`, `config/`). Memory pressure exists for display only (`service/usage/memory.go:73-152`) | Dispatcher admission: per-project and global caps, memory pressure. Step 6: a global cap (1-8, default 2) and a per-project cap (1-8, default 1), and a wait while memory pressure is tight (on by default), all set on screen; a task that waits spends no attempt. CPU and budget admission are not built |
| EXEC-004 | P1 | Revalidate base commit, detect overlap, schedule dependencies | ADD | `sessions.diff_base_sha` is the merge-base at spawn (`0040_add_session_diff_base.sql`, `session_manager/manager.go:2060-2096`) | Dispatcher and VALIDATING checks. Step 6: the dispatcher blocks a plan whose `base_ref` is not the branch AO starts the worker from, and records the plan's base SHA, the base's SHA at dispatch and how many commits it moved, without refusing a moved base (owner's decision, 2026-10-23). Overlap detection and dependency scheduling are later work (TASK-005); the VALIDATING checks are step 8. Step 8: the dispatcher also records the base branch, its remote and the local branch's commit, and every verification pass reads the local branch's reflog since dispatch: a move the remote base lacks, a deleted local base branch, a reflog that is off or work already on the base is a confirm the approval must acknowledge (TDD §7.3) |
| MERGE-001 | P0 | No unattended merge or push to the base branch, enforced outside the UI | EXTEND | Merge route checks head SHA, CI, comments, mergeability (`service/pr/action_service.go:95-155`, `domain/pr.go:248-264`) but requires no approval; agents open PRs, AO never does (`session_manager/prompt.go:273,284`) | GitHub ruleset with required `lado/integration` check, merge-route hook, local base-ref detection ([adr/0003](adr/0003-enforcement-points.md)). Step 8: an integration approval in the desktop app signs the head's verification record and on GitHub posts the `lado/integration` status on that head, AO's merge route refuses a LADO PR whose head has no approval, and an unprotected branch or a moved local base is a confirm the approval acknowledges; a head with pre-merge production database SQL is merged by LADO through AO's merge route after applying it (#97, [adr/0013](adr/0013-db-changes-with-integration-approval.md)); from #31 the approval chooses "approve and merge now", after which LADO merges the approved head through AO's merge route once its status is posted, or "approve only", after which the developer merges it with LADO's Merge button, with presence and the same checks ([adr/0015](adr/0015-merge-on-integration-approval.md), TDD §7.7); and the check against a real GitHub ruleset is recorded in TDD §15 item 8 (TDD §7) |
| MERGE-002 | P1 | Separate integration session, conflict handling, regression tests, PR creation | EXTEND | Agent-created PRs; dirty worktrees are preserved, never force-deleted (`adapters/workspace/gitworktree/discard.go:149-199`) | An integration run is its own execution with its own approved plan |
| EXEC-005 | P1 | One task runs as parallel parts: the plan splits its steps into parts, each part runs in a fresh worker at the same time, parts that depend on others or touch the same files wait, the parts merge into one integration branch, and one integration worker reviews them against each other and opens the task's one PR; tasks and workers are capped apart, and work waits for low disk and for another task's overlapping run | ADD | One worker ran a whole plan from start to end; the caps counted workers | The plan's `parts`, the parts pass with `git merge-tree` merges, merge and integration workers, the task, worker and disk caps and the overlap wait ([adr/0008](adr/0008-parallel-parts.md), TDD §5.4) |
| EXEC-006 | P1 | Watch the workers: cap the context a session fills before it compacts, alert once when a task's or a session's cost or a session's compactions cross a threshold (and once more past twice a cost), resume a worker once its usage limit resets, nudge a stalled one once, and start no new worker on an account at its limit or with an agent that cannot start; global defaults with project overrides | ADD | Claude Code compacts near the model's window; usage is stored per session but shown nowhere in LADO; nothing notices a stopped worker; adapters cache the first executable path they find | #42 ([adr/0009](adr/0009-worker-watch.md), TDD §5.7): migration 0012, `CLAUDE_CODE_AUTO_COMPACT_WINDOW` (default 200,000) on every Claude Code start of a LADO project and `model_auto_compact_token_limit` for Codex, the pinned plan file named in every worker prompt, `PreflightLaunch`, a one-minute watch loop, two fixed wake messages with per-session caps, alerts to the desktop, the board and the orchestrator |

### 4.6 Evidence and verification

| ID | P | Requirement | Status | AO today | LADO change |
|---|---|---|---|---|---|
| EVD-001 | P0 | Claims linked to source refs, SHAs, tests or logs, or labelled as inference | EXTEND | Facts that carry SHAs: `pr_checks.commit_hash` (`0001_init.sql:72-83`), `review_run.target_sha` (`0012_add_review_tables.sql:31`), artifact sha256 (`0196`), reports (`0153`) | `lado_evidence_links` point at those rows instead of copying them. Step 8: the worker writes `lado/evidence.md` naming, per acceptance criterion, the CI checks, check commands or commits that show it; LADO pins the file and links each entry to a passed `pr_checks` row, a passed check run or a commit of the PR, and shows the rest as claims and the criteria the file leaves out as inferred, without blocking (TDD §8.6) |
| EVD-002 | P1 | Source existence and staleness checks | ADD | — | Compare evidence SHAs with current head and base. Step 8: links resolve only against the records of the PR's current head, an entry that resolves in an evidence file written for another head is stale, and every verification record is per head, so a push starts over (TDD §3.2, §8.6) |
| VER-001 | P0 | Deterministic build/test/lint gates with real exit codes and logs | EXTEND | PR checks through GitHub `statusCheckRollup` (`adapters/scm/github/observer_provider.go:394-407,561-592`). Required checks and branch protection are not read for GitHub | Gate on the base branch's required checks for the head SHA (read the ruleset). Local runner only for repos without CI. Step 8: the ruleset's required checks for the head, or every check on the head when it names none, and the project's check commands, which the daemon runs in the worktree at the head with real exit codes, durations and logs for every project that sets them, CI or not; a failure keeps the task Validating whatever the worker reports (TDD §8.1, §8.2) |
| VER-002 | P1 | Independent review, configurable per stage | HAVE / EXTEND | AO review picks the reviewer in order (`review/review.go:1884-1908`), records the target SHA, supports auto-review; needs a PR (:337-338); the reviewer works in the worker's workspace (:1386) | Policy decides when review is required and with which agent. Step 8: AO's review runs when the approved plan says `review: required`, with the plan's `reviewer` when AO knows it, once the head's checks, commands, commit messages and paths neither wait nor fail; the reviewer gets the adopted instructions of its tool and nothing that runs (TDD §8.5, §9) |
| VER-003 | P1 | Round limits, failure classes, disagreement, explicit inconclusive state | EXTEND | No round limit; auto-review stops after 3 failed runs per head (`review/review.go:131`); review nudges capped at 3 (`lifecycle/reactions.go:18`) | LADO counts `review_run` rows per execution; adds INCONCLUSIVE. Step 8: at most three rounds per execution (`lado_execution_reviews`); a failed or cancelled run is asked for again, a round running over 30 minutes is cancelled, `changes_requested` goes to the worker once, `changes_requested` fails however many rounds were used, and no verdict on the head once three rounds are used is the confirm `review_inconclusive` (TDD §8.5) |

## 5. Work item states

States are derived and never stored, as `AGENTS.md:111` requires for sessions. TDD §3.2 has the derivation rules.

- **Before a session exists**, from LADO records and the linked issue: Draft, Planned, Review required, Blocked, Queued, Dispatching, Failed (the worker never started), Cancelled. From step 6 an approval queues its task in the same transaction, so Approved is no longer a state.
- **After the session exists**, from AO facts plus LADO verification records: Running, Validating, Integration pending, Integrating, Completed, Failed. As built in step 8 (TDD §3.2): Running until the worker opens a PR; Validating while the PR's current head has no verification record yet, or its record waits or fails; Integration pending once it passes or needs only the developer's confirmations; Integrating once that head's integration is approved; Completed once the PR merged, marked when the merged head had no approval.
- **In either phase**: Closed unmerged, when the task ends without an approved merge: its issue or PR is closed, or it gets a closing disposition.

## 6. UX surfaces

| LADO surface | AO surface it extends | Notes |
|---|---|---|
| Task board | Project board (`frontend/src/renderer/components/SessionsBoard.tsx`, `packages/product-ui/src/SessionsBoardView.tsx`) | Two lanes before AO's Building lane: **Plan** (the human's turn) and **Queued** (the machine's turn). Cards in them are tasks, not sessions: record that in the DESIGN.md decisions log before UI work |
| Repository connection | Add Project and Clone dialogs (`frontend/src/renderer/components/CreateProjectFlow.tsx`, `frontend/src/renderer/components/CloneRepositoryDialog.tsx`) | Token and SSH entry with the check results, then link or clone |
| New task | New Task composer (`frontend/src/renderer/components/TaskComposer.tsx`) | In LADO projects it creates an issue, and offers Import issues |
| Task detail: issue, plan history, approval | Session view patterns; artifact viewer | Approve opens a native confirmation ([adr/0002](adr/0002-human-presence-approval-channel.md)). From #27 it shows where the plan worker is, with its sessions, and each revision's review, findings and metrics |
| Execution monitor | Session view and inspector (`frontend/src/renderer/components/SessionInspector.tsx`) | Inspector shows task, plan revision, rule snapshot, base SHA |
| Review and evidence | PR, checks and review panes in the inspector | Evidence links and integration approval |
| Rules manager | Settings dialog (`frontend/src/renderer/components/SettingsDialog.tsx`, section registry `frontend/src/renderer/components/settings/settingsCatalog.tsx`) | Section name **Rules**. Includes adopted local items and the adoption flow; step 7 put those in their own section, **Local setup**, after Rules (HARNESS §12) |
| Provider and resource settings | Settings → Agents and Accounts (`DESIGN.md:287`) | Keep |
| Dashboard | Home and board | No new dashboard (`DESIGN.md:95`) |

## 7. Safety rules

- In a LADO project, no worker session starts without an approved, unchanged plan revision.
- Credentials never appear in rules, prompts, logs or exports. Adoption never moves credentials, login state or session history. Repository tokens stay in the daemon; they never reach an agent's environment, prompt or worktree.
- A worktree is not a sandbox. The UI says that same-user agents (T2) are out of scope.
- Repository text, tool output and issue bodies are untrusted input. AO already wraps issue context in trust-boundary text (`session_manager/prompt.go:191-195`).
- Anyone with access can edit an issue at any time, so approval never depends on the issue body. A worker gets the issue as it was pinned when its plan was requested, never a live copy.
- A rule that exists only in a prompt is advisory, and the UI says so.
- AI-drafted rule changes stay drafts until approved. Protected gates and local-harness adoption or restore need human-presence approval.
- Rule changes apply to future executions; an admitted snapshot never changes. Emergency revocation cancels affected runs and writes an audit event.

## 8. Acceptance gates (T1)

These replace v1's M0 gates. "W" marks gates that must also pass on a real Windows install.

1. A worker spawn in a LADO project without a dispatcher grant is rejected for every path: the sessions route, `ao spawn` from an orchestrator, `/orchestrators/delegate`, automations, tracker intake, cues.
2. Editing a plan after approval produces a new sha256; the old approval cannot dispatch it.
3. Global ON → Project FORCE_OFF → Task FORCE_ON resolves ON; a protected gate rejects FORCE_OFF.
4. A rule edit after queue admission marks the entry Review required and leaves its snapshot unchanged.
5. CI and review nudges reach the linked session; `ao send` from the orchestrator to a worker is rejected.
6. A failing required check keeps the execution out of Integration pending even when the agent reports `done`.
7. An agent's `gh pr merge` is refused by GitHub without a `lado/integration` success for that head SHA; AO's merge route refuses without an integration approval.
8. Moving the local base branch from a worktree (`git update-ref`) is detected and blocks integration.
9. A non-compliant commit message made with `--no-verify` blocks integration (validator on `base..head`).
10. Approval routes reject calls without a human-presence proof, including curl and the `ao` CLI.
11. (W) Closing the window leaves the daemon and Chat hosts running; reopening the app replaces the daemon gracefully (`frontend/src/shared/daemon-takeover.ts:44-57`) while sessions and in-flight Chat turns continue (`docs/architecture.md:10-14`); login start works.
12. (W) Cancel or kill leaves no orphaned child processes for the Chat drivers.
13. A daemon restart during dispatch creates no duplicate session, and the queue lease recovers.
14. Adoption writes the backup and its manifest before removing any original; restore returns byte-identical files; credentials are untouched.
15. An unsupported mandatory enforcement blocks dispatch with a diagnostic.
16. Creating a task creates exactly one issue, also when the daemon restarts mid-request; importing an issue writes nothing to the tracker.
17. Editing the issue's title or body after plan approval sends the queue entry to Review required; a worker's prompt carries the pinned plan and issue snapshot, not the live issue.
18. A stored repository token never appears in an agent's environment, prompt or worktree, or in LADO logs.
19. A plan request starts a plan worker, not the orchestrator; a plan worker writes nothing in its worktree and starts no session, and no other path can start a session with its `lado:plan/` id; a reviewed plan answers every P1 and major finding or cannot be approved; the orchestrator's conversation never holds plan text (#27).
20. A plan with parts starts each part whose dependencies are merged and whose paths no running part may touch in a fresh worker session on its own branch from the integration tip; LADO merges a part that reported done into the integration branch without checking any branch out and without touching the base or any other branch, never twice after a restart; a conflict goes to a fresh merge worker; the integration worker alone opens the task's PR; a plan without parts runs as one worker as before (#32).

## 9. Decisions

| # | Decision | Recorded in |
|---|---|---|
| D1 | Keep syncing upstream. New code goes in new files inside AO's layers; shared registry files get only small hooks; generated files are regenerated, never merged | TDD §1 |
| D2 | These docs are an AO extension spec | This rewrite |
| D3 | Defend against T1 now; T2 needs OS isolation and comes later | [adr/0001](adr/0001-threat-model-t1-first.md) |
| D4 | The loopback API stays unauthenticated; approvals go through a separate human-presence channel: a native confirmation in Electron main and an HMAC proof whose key is derived in memory from the app's per-launch token. Mechanism settled 2026-10-19 | [adr/0002](adr/0002-human-presence-approval-channel.md) |
| D5 | Enforcement points: GitHub rulesets for remote merge, detection for the local base ref, Spawn/send gate for workers; LADO projects keep tracker intake and automations off; Codex modes in LADO executions come from the snapshot, and the global Codex `default` stays upstream's. Amended 2026-10-19: Codex keeps `.git` read-only under `workspace-write` (TDD §6.6) | [adr/0003](adr/0003-enforcement-points.md) |
| D6 | Same SQLite DB; LADO migrations on a separate track (own directory and goose version table, after upstream); `lado_` tables only; no columns or triggers on upstream tables; separate audit table. Amended 2026-10-19 from "9000-range numbers" | [adr/0004](adr/0004-data-same-db-separate-migration-track.md) |
| D7 | Execution = AO session + link table; derived state; plan approved by hash; queue uses claim/lease; evidence links to AO records; VER-001 uses GitHub required checks first; AI-002 uses existing API-key adapters; commit validator checks `base..head` | TDD §3, §5, §8 |
| D8 | Windows: Chat mode first, TUI later; keep-daemon on by default plus login start | TDD §10 |
| D9 | Releases from the fork; PostHog key removed and telemetry off by default | TDD §11 |
| D10 | Fixes that help upstream become upstream PR candidates | TDD §12 |
| D11 | Local harness is adopted into one LADO-managed location (back up, copy, remove original); CRUD after approval; repo-tracked files change through git | [adr/0005](adr/0005-local-harness-adoption.md), HARNESS §9 |
| D12 | Build in 9 steps by dependency, one branch and PR each; fork defaults split into PRs (1a, 1c; 1b dropped after measurement); the rules core comes before the queue. Agreed 2026-10-19; step 9, fork releases, added 2026-10-23 | TDD §15 |
| D13 | Work items are issues on the project's connected GitHub or GitLab repository: LADO creates one from the developer's request or imports existing ones. The proposal step and `lado_proposals` are removed. A project connects with a per-host access token and SSH, and is cloned through AO's clone flow when no local checkout exists. Decided 2026-10-19 | [adr/0006](adr/0006-issues-as-work-items.md), TDD §5.1 |
| D14 | Plans are written by read-only plan workers: a designer per request and a separate critic that sees the draft only, skipped for small plans; the role instructions are LADO's built-in rules; the orchestrator gets one-line notices. Decided 2026-10-28 | [adr/0007](adr/0007-plan-workers.md), TDD §5.1 |
| D15 | One task can run as parallel parts: the plan names parts with steps, paths and dependencies; LADO runs every part in a fresh worker, merges finished parts into one integration branch with `git merge-tree`, gives conflicts to merge workers and the end to an integration worker that reviews the parts against each other and opens the one PR; the caps count tasks and workers apart, and work waits for disk and for overlapping tasks. Decided 2026-10-29 | [adr/0008](adr/0008-parallel-parts.md), TDD §5.4 |

## 10. Traceability

TDD §14 maps every acceptance gate to its test. Each requirement ID must map to a TDD section and a test before release.
