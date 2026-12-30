package sessionmanager

import (
	"context"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// AO's delegation rules that a LADO project's orchestrator must not get
// (#51): they conflict with LADO's section.
var aoDelegationPhrases = []string{
	"always spawn or redirect a worker session",
	"Your job is to coordinate work, not to perform implementation",
	"ao spawn --project",
	"spawn or redirect a worker session instead of doing the work yourself",
	"When spawning workers",
	// Upstream PR 9334's clean-up request goes through `ao send`, which
	// LADO refuses an orchestrator (#80).
	"ask it with `ao send` to stop its monitors and background tasks",
}

// The rules of AO's orchestrator role a LADO project's orchestrator keeps.
var ladoOrchestratorKeeps = []string{
	"## AO Orchestrator Role (LADO mode)",
	"the LADO project section below defines your role, and it replaces AO's default orchestrator rules",
	"Do not bypass AO or LADO by writing to PTY, pipes or runtime internals, or by calling the daemon's session send API to reach a worker",
	"Do not use the agent runtime's built-in subagent or task-delegation tools for implementation work",
	"Never claim a PR into the orchestrator session",
	"Never end a turn promising to check on something later unless something will bring it back to you: a LADO notice, a worker's report, or a monitor or background task you started that is still running.",
	"`ao status`",
	"`ao session ls --project mer`",
	"`ao session get <worker-session-id>`",
	"`ao review ls <worker-session-id>`",
	"`ao review trigger <worker-session-id>` - when the developer asks for it",
	"An AO review approval is internal. It is not a GitHub approval",
	"## In-App Session Links",
	"ao://sessions/{project-id}/{session-id}/artifacts/{path}",
	"## Project Context",
	"- Project: mer",
	"## Publishing Scope",
	"## Standing-instruction confidentiality",
	"a LADO project's orchestrator assists the developer, and code changes go through LADO tasks",
}

// newLadoPromptManager is a manager for workspace project mer, with
// orchestrator rules and two child repositories, whose LADO section comes
// from source.
func newLadoPromptManager(source *recordingLadoSource) *Manager {
	st := newFakeStore()
	config := testRoleAgents()
	config.OrchestratorRules = "Ask before merging."
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repo/mer", Kind: domain.ProjectKindWorkspace, Config: config}
	st.workspaceRepo["mer"] = goldenWorkspaceRepos
	m := New(Deps{Runtime: &fakeRuntime{}, Agents: singleAgent{agent: &recordingAgent{}}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: func(string) (string, error) { return "/bin/true", nil }})
	if source != nil {
		m.SetLadoPrompt(source.section)
	}
	return m
}

func assertLadoOrchestratorPrompt(t *testing.T, prompt string) {
	t.Helper()
	for _, phrase := range aoDelegationPhrases {
		if strings.Contains(prompt, phrase) {
			t.Fatalf("LADO orchestrator prompt has AO's delegation rule %q:\n%s", phrase, prompt)
		}
	}
	for _, edit := range ladoOrchestratorEdits {
		if strings.Contains(prompt, edit.aoText) {
			t.Fatalf("LADO orchestrator prompt has AO's text %q:\n%s", edit.aoText, prompt)
		}
	}
	for _, want := range append(ladoOrchestratorKeeps, ladoOrchestratorSection) {
		if !strings.Contains(prompt, want) {
			t.Fatalf("LADO orchestrator prompt lacks %q:\n%s", want, prompt)
		}
	}
}

func TestLadoOrchestratorPromptReplacesAODelegation(t *testing.T) {
	m := newLadoPromptManager(&recordingLadoSource{})
	prompt, err := m.buildSystemPrompt(context.Background(), domain.KindOrchestrator, "mer", "mer-orchestrator-1", "", true)
	if err != nil {
		t.Fatalf("buildSystemPrompt: %v", err)
	}
	assertLadoOrchestratorPrompt(t, prompt)
	for _, want := range []string{
		"## Project-Specific Orchestrator Rules\nAsk before merging.",
		// The workspace paragraph without its sentence about spawning.
		"- web: apps/web\n\nWork can span multiple repositories, so track deliverables, pull requests, and checks by repository.",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("LADO orchestrator prompt lacks %q:\n%s", want, prompt)
		}
	}
	// AO's role first, LADO's section after the workspace paragraph.
	role := strings.Index(prompt, "## AO Orchestrator Role (LADO mode)")
	workspace := strings.Index(prompt, "## Workspace project")
	section := strings.Index(prompt, ladoOrchestratorSection)
	if role != 0 || workspace >= section {
		t.Fatalf("sections out of order (role %d, workspace %d, LADO %d):\n%s", role, workspace, section, prompt)
	}
}

// A LADO section that does not replace AO's role leaves AO's orchestrator
// prompt as it is outside LADO: the pinned role and workspace paragraph, and
// the section added after them.
func TestOrchestratorPromptKeepsAORoleUnlessLadoReplacesIt(t *testing.T) {
	ctx := context.Background()
	plain := newLadoPromptManager(nil)
	upstream, err := plain.buildSystemPrompt(ctx, domain.KindOrchestrator, "mer", "mer-orchestrator-1", "", true)
	if err != nil {
		t.Fatalf("buildSystemPrompt without LADO: %v", err)
	}
	record, err := plain.loadProject(ctx, "mer")
	if err != nil {
		t.Fatal(err)
	}
	kept, err := newLadoPromptManager(&recordingLadoSource{keepAORole: true}).buildSystemPrompt(ctx, domain.KindOrchestrator, "mer", "mer-orchestrator-1", "", true)
	if err != nil {
		t.Fatalf("buildSystemPrompt: %v", err)
	}
	if got := strings.Replace(kept, "\n\n"+ladoOrchestratorSection, "", 1); got != upstream {
		t.Fatalf("prompt with a section that keeps AO's role differs from AO's beyond the section:\n%s\n---\n%s", kept, upstream)
	}
	project := promptProjectContext("mer", record)
	for _, want := range []string{orchestratorSystemPrompt(project), workspaceOrchestratorPrompt(goldenWorkspaceRepos), systemPromptGuard()} {
		if !strings.Contains(upstream, want) {
			t.Fatalf("AO's orchestrator prompt lacks its pinned part:\n%s\n---\n%s", want, upstream)
		}
	}
}

// The prompt text itself: only LadoOrchestrator swaps AO's role and guard;
// rules, publishing scope and additional sections stay.
func TestBuildSystemPromptTextSwapsTheRoleOnlyForLado(t *testing.T) {
	cfg := goldenOrchestratorConfig()
	cfg.LadoOrchestrator = true
	cfg.AdditionalSections = append(cfg.AdditionalSections, ladoOrchestratorSection)
	got := buildSystemPromptText(cfg)
	assertLadoOrchestratorPrompt(t, got)
	for _, want := range []string{"## Project-Specific Orchestrator Rules\nAsk before merging.", "## Extra\n\nAn additional section.", "- Repository: https://github.com/acme/mercury"} {
		if !strings.Contains(got, want) {
			t.Fatalf("LADO orchestrator prompt lacks %q:\n%s", want, got)
		}
	}
	// Workers never get LADO's orchestrator role.
	worker := buildSystemPromptText(systemPromptConfig{Role: sessionPromptRoleWorker, Project: cfg.Project, LadoOrchestrator: true})
	if strings.Contains(worker, "AO Orchestrator Role") || !strings.Contains(worker, "## Worker Role") {
		t.Fatalf("worker prompt with LadoOrchestrator set:\n%s", worker)
	}
}

func TestLadoWorkspaceOrchestratorPromptDropsOnlyTheSpawnSentence(t *testing.T) {
	upstream := workspaceOrchestratorPrompt(goldenWorkspaceRepos)
	got := ladoWorkspaceOrchestratorPrompt(upstream)
	if strings.Contains(got, "When spawning workers") || len(upstream)-len(got) != len(ladoWorkspaceEdit.aoText) {
		t.Fatalf("LADO workspace paragraph = %q", got)
	}
	if ladoWorkspaceOrchestratorPrompt("") != "" {
		t.Fatal("a project that is not a workspace gets a workspace paragraph")
	}
}

// Every piece of AO's text LADO rewrites or leaves out is still in the prompt
// AO builds. One that upstream reworded would stay in LADO's prompts, or make
// the checks above pass on nothing (#108).
func TestLadoPromptReplacementsMatchAOText(t *testing.T) {
	plain := newLadoPromptManager(nil)
	orchestrator, err := plain.buildSystemPrompt(context.Background(), domain.KindOrchestrator, "mer", "mer-orchestrator-1", "", true)
	if err != nil {
		t.Fatalf("AO's orchestrator prompt: %v", err)
	}
	for _, edit := range ladoOrchestratorEdits {
		if n := strings.Count(orchestrator, edit.aoText); n != 1 {
			t.Errorf("AO's orchestrator prompt has %q %d times, want once", edit.aoText, n)
		}
	}
	for _, phrase := range aoDelegationPhrases {
		if !strings.Contains(orchestrator, phrase) {
			t.Errorf("AO's orchestrator prompt lacks %q", phrase)
		}
	}
	if section := ladoOrchestratorLinksSection(promptProject{ID: "mer"}); !strings.Contains(orchestrator, section) || !strings.HasPrefix(section, orchestratorLinksHeading) {
		t.Errorf("AO's orchestrator prompt lacks the link rules LADO takes from it: %q", section)
	}
	worker := buildSystemPromptText(systemPromptConfig{Role: sessionPromptRoleWorker, Project: promptProject{ID: "mer", Repo: "org/mer"}})
	for _, edit := range ladoWorkerEdits {
		if n := strings.Count(worker, edit.aoText); n != 1 {
			t.Errorf("AO's worker prompt has %q %d times, want once", edit.aoText, n)
		}
	}
}

// A worker LADO started gets AO's worker role without the sections and rules
// its gate refuses; every other worker gets them all, and a project's own
// rules stay whatever their heading. Upstream v0.16.3 leaves the reports out
// of a worker with nobody to report to; LADO reads a worker's reports itself,
// so one it started keeps them while no orchestrator runs (#114).
func TestLadoWorkerPromptOmitsWhatTheGateRefuses(t *testing.T) {
	ctx := context.Background()
	m := newLadoPromptManager(&recordingLadoSource{})
	st := m.store.(*fakeStore)
	project := st.projects["mer"]
	project.Config.AgentRules = "Keep changes small.\n\n## Subagents\n\nOur own rule."
	project.RepoOriginURL = "https://github.com/acme/mercury"
	st.projects["mer"] = project
	for id, request := range map[domain.SessionID]string{
		"run": "lado:lado-queue-1/1", "plan": "lado:plan:req-1/planner/1", "person": "", "automation": "automation:1",
	} {
		st.sessions[id] = domain.SessionRecord{ID: id, ProjectID: "mer", Kind: domain.KindWorker, ClientRequestID: request}
		for _, chat := range []bool{true, false} {
			prompt, err := m.buildSystemPrompt(ctx, domain.KindWorker, "mer", id, "", chat)
			if err != nil {
				t.Fatalf("%s: %v", id, err)
			}
			role, rules, found := strings.Cut(prompt, "## Project Rules\n")
			if !found || !strings.Contains(rules, "## Subagents\n\nOur own rule.") {
				t.Fatalf("%s: the project's own rules changed:\n%s", id, prompt)
			}
			lado := strings.HasPrefix(request, "lado:")
			for _, heading := range ladoWorkerOmits {
				if strings.Contains(role, heading+"\n") == lado {
					t.Errorf("%s (chat %v): %q in the worker role = %v, want %v", id, chat, heading, !lado, lado)
				}
			}
			for _, edit := range ladoWorkerEdits {
				if strings.Contains(role, edit.aoText) == lado {
					t.Errorf("%s (chat %v): %q in the worker role = %v, want %v", id, chat, edit.aoText, !lado, lado)
				}
			}
			for _, heading := range []string{"## Worker Role", "## Task Source", "## Background Work and Monitoring", "## Docker Containers"} {
				if !strings.Contains(role, heading+"\n") {
					t.Errorf("%s (chat %v): the worker role lacks %q", id, chat, heading)
				}
			}
			if reports := strings.Contains(role, "## Worker Reports\n\nReport meaningful progress to Orchestrator:"); reports != lado {
				t.Errorf("%s (chat %v): reports with no orchestrator running = %v, want %v", id, chat, reports, lado)
			}
		}
	}
}

// A LADO worker keeps upstream's "Background Work and Monitoring" section
// (upstream PR 9334) in its role, with LADO's rules after it; its task adds
// the final report LADO reads (ladoqueue/final_report.go, #80).
func TestLadoWorkerPromptKeepsUpstreamBackgroundWorkSection(t *testing.T) {
	m := newLadoPromptManager(&recordingLadoSource{})
	prompt, err := m.buildSystemPrompt(context.Background(), domain.KindWorker, "mer", "mer-1", "", false)
	if err != nil {
		t.Fatalf("buildSystemPrompt: %v", err)
	}
	section, _, _ := strings.Cut(workerBackgroundWorkRules("", ""), "\n\nWhen your task is complete")
	background := strings.Index(prompt, section)
	lado := strings.Index(prompt, ladoWorkerSection)
	if background < 0 || lado < 0 || background > lado {
		t.Fatalf("worker prompt: want upstream's section (at %d) before LADO's rules (at %d):\n%s", background, lado, prompt)
	}
	if !strings.HasPrefix(section, "## Background Work and Monitoring\n") {
		t.Fatalf("upstream's section changed its heading:\n%s", section)
	}
}
