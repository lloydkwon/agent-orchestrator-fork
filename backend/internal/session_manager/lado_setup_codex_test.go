package sessionmanager

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// adoptedDocs is an MCP server LADO adopted from config.toml, with a key only
// Codex reads.
var adoptedDocs = ports.ChatMCPServerConfig{Name: "docs", Type: "http", URL: "https://docs", CodexConfig: map[string]any{"enabled_tools": []any{"read"}}}

// fakeLadoChatServers stands in for LADO's managed Codex servers: adoptedDocs
// and one named like AO's own server, which never reaches a session.
type fakeLadoChatServers struct {
	err   error
	asked []domain.SessionRecord
}

func (f *fakeLadoChatServers) servers(_ context.Context, rec domain.SessionRecord) ([]ports.ChatMCPServerConfig, error) {
	f.asked = append(f.asked, rec)
	if f.err != nil {
		return nil, f.err
	}
	return []ports.ChatMCPServerConfig{{Name: "AO", Type: "stdio", Command: "/bin/fake"}, adoptedDocs}, nil
}

func serverNames(servers []ports.ChatMCPServerConfig) []string {
	names := make([]string, 0, len(servers))
	for _, server := range servers {
		names = append(names, server.Name)
	}
	return names
}

func TestChatMCPListsCarryAdoptedCodexServers(t *testing.T) {
	ctx := context.Background()
	launcher := &recordingLauncher{}
	mgr, _, _ := newChatManager(t, launcher)
	mgr.executable = func() (string, error) { return "/opt/ao/bin/ao", nil }
	lado := &fakeLadoChatServers{}
	mgr.SetLadoChatServers(lado.servers)
	spawn := func(harness domain.AgentHarness) (domain.SessionRecord, error) {
		rec, _, _, err := mgr.Spawn(ctx, ports.SpawnConfig{
			ProjectID: chatTestProject, Kind: domain.KindWorker, Harness: harness, RequestedMode: domain.SessionModeChat,
		})
		return rec, err
	}

	// A Codex session gets AO's server and the adopted one when it spawns and
	// when it restores; a Claude Code session gets AO's only, as its servers
	// come from its config home.
	codex, err := spawn(domain.HarnessCodex)
	if err != nil {
		t.Fatalf("Spawn Codex: %v", err)
	}
	if _, err := mgr.Kill(ctx, codex.ID); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if _, err := mgr.RestoreWithMode(ctx, codex.ID); err != nil {
		t.Fatalf("RestoreWithMode: %v", err)
	}
	claude, err := spawn(domain.HarnessClaudeCode)
	if err != nil {
		t.Fatalf("Spawn Claude Code: %v", err)
	}
	if len(launcher.started) != 3 {
		t.Fatalf("started %d controllers, want 3", len(launcher.started))
	}
	for i, want := range [][]string{{"ao", "docs"}, {"ao", "docs"}, {"ao"}} {
		if got := serverNames(launcher.started[i].MCPServers); !reflect.DeepEqual(got, want) {
			t.Fatalf("start %d has servers %v, want %v", i, got, want)
		}
	}
	if got := launcher.started[0].MCPServers[1]; !reflect.DeepEqual(got, adoptedDocs) {
		t.Fatalf("the adopted server reached the driver as %+v, want %+v", got, adoptedDocs)
	}
	if len(lado.asked) != 2 || lado.asked[0].ID != codex.ID || lado.asked[1].ID != codex.ID || lado.asked[0].ProjectID != chatTestProject {
		t.Fatalf("asked for %+v, want the Codex session at its spawn and restore", lado.asked)
	}

	// A failure fails the Codex launch before a controller starts.
	lado.err = errors.New("LADO_SETUP_CODEX_FAILED")
	if _, err := spawn(domain.HarnessCodex); !errors.Is(err, lado.err) || len(launcher.started) != 3 {
		t.Fatalf("spawn with a failing hook = %v with %d controllers, want its error and no new one", err, len(launcher.started))
	}

	// A Chat provider switch to Codex gets them for its target, whose standing
	// instructions LADO builds for Codex although the row still names the
	// source. Upstream's switch copies the source's launch; LadoChatSwitchTarget
	// gives the target LADO's parts for its agent (#63).
	lado.err, lado.asked = nil, nil
	source := &recordingLadoSource{}
	mgr.SetLadoPrompt(source.section)
	aoServer := ports.ChatMCPServerConfig{Name: "ao", Type: "stdio", Command: "/opt/ao/bin/ao-mcp"}
	sourceLaunch := ports.ChatControllerStart{Harness: domain.HarnessCodex, SystemPrompt: "source prompt", MCPServers: []ports.ChatMCPServerConfig{aoServer}}
	target, err := mgr.LadoChatSwitchTarget(ctx, claude.ID, domain.HarnessCodex, sourceLaunch)
	if err != nil {
		t.Fatalf("LadoChatSwitchTarget to Codex: %v", err)
	}
	if got := serverNames(target.MCPServers); !reflect.DeepEqual(got, []string{"ao", "docs"}) || len(lado.asked) != 1 || lado.asked[0].ID != claude.ID {
		t.Fatalf("switch target servers %v after asks %+v, want AO's server and the adopted one", got, lado.asked)
	}
	if !reflect.DeepEqual(serverNames(sourceLaunch.MCPServers), []string{"ao"}) {
		t.Fatalf("the source's launch changed to %v", serverNames(sourceLaunch.MCPServers))
	}
	if asked := source.asked(); len(asked) == 0 || asked[0].harness != domain.HarnessCodex || asked[0].sessionID != claude.ID {
		t.Fatalf("the target's LADO section was asked for %+v, want Codex", asked)
	}
	if target.SystemPrompt == sourceLaunch.SystemPrompt || !strings.Contains(target.SystemPrompt, ladoWorkerSection) {
		t.Fatalf("switch target prompt = %q, want one built with LADO's section", target.SystemPrompt)
	}

	// Back to Claude Code, the managed servers leave with the Codex source.
	back, err := mgr.LadoChatSwitchTarget(ctx, claude.ID, domain.HarnessClaudeCode, target)
	if err != nil {
		t.Fatalf("LadoChatSwitchTarget to Claude Code: %v", err)
	}
	if got := serverNames(back.MCPServers); !reflect.DeepEqual(got, []string{"ao"}) {
		t.Fatalf("Claude Code target servers = %v, want AO's only", got)
	}

	// A failure refuses the switch rather than start the target without them.
	lado.err = errors.New("LADO_SETUP_CODEX_FAILED")
	if _, err := mgr.LadoChatSwitchTarget(ctx, claude.ID, domain.HarnessCodex, sourceLaunch); !errors.Is(err, lado.err) {
		t.Fatalf("switch target with a failing hook = %v, want its error", err)
	}
}

// The LADO section is asked for the agent the prompt is for: the spawn's,
// before a task preparation's row names it, and else none, for the source to
// read the row's when its section depends on it.
func TestLadoPromptSectionKnowsTheHarness(t *testing.T) {
	ctx := context.Background()
	m, st, _ := newChatManager(t, &recordingLauncher{})
	m.workspace.(*fakeWorkspace).path = t.TempDir()
	m.runBackground = func(work func()) { work() }
	source := &recordingLadoSource{}
	m.SetLadoPrompt(source.section)
	token, err := m.PrepareTaskWorkspace(ctx, st.projects[string(chatTestProject)])
	if err != nil {
		t.Fatal(err)
	}
	rec, _, _, err := m.Spawn(ctx, ports.SpawnConfig{
		ProjectID: chatTestProject, Kind: domain.KindWorker, Harness: domain.HarnessCodex,
		RequestedMode: domain.SessionModeChat, TaskPreparation: token,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if _, err := m.buildSystemPrompt(ctx, domain.KindWorker, chatTestProject, rec.ID, "", true); err != nil {
		t.Fatalf("buildSystemPrompt: %v", err)
	}
	want := []ladoSectionCall{{domain.KindWorker, chatTestProject, rec.ID, domain.HarnessCodex}, {domain.KindWorker, chatTestProject, rec.ID, ""}}
	if got := source.asked(); !reflect.DeepEqual(got, want) {
		t.Fatalf("asked %+v, want %+v", got, want)
	}

}

// A terminal provider switch publishes the target's row before its relaunch
// builds the prompt, so the section the source reads for the row's agent is
// the target's (#63: upstream's SwitchTUIProvider replaced SwitchAgent, which
// named the target in the context).
func TestTUIProviderSwitchBuildsTheTargetsLadoSection(t *testing.T) {
	ctx := context.Background()
	settle, poll := tuiSwitchTargetSettle, tuiSwitchTargetSettlePoll
	tuiSwitchTargetSettle, tuiSwitchTargetSettlePoll = 20*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { tuiSwitchTargetSettle, tuiSwitchTargetSettlePoll = settle, poll })
	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rec := mkLive("mer-1")
	rec.Harness, rec.Mode, rec.Kind = domain.HarnessClaudeCode, domain.SessionModeTUI, domain.KindWorker
	rec.Metadata.Branch, rec.Metadata.AgentSessionID = "branch", "source-native"
	rec.Activity.State = domain.ActivityIdle
	st.sessions[rec.ID] = rec
	runtime := &childProbeRuntime{fakeRuntime: &fakeRuntime{}, childAlive: true}
	m := New(Deps{Runtime: runtime, Agents: singleAgent{agent: &recordingAgent{}},
		Workspace: &fakeWorkspace{}, Store: &launchOptionsFakeStore{fakeStore: st}, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st},
		LookPath: func(string) (string, error) { return "/bin/true", nil }})
	var read []domain.AgentHarness
	m.SetLadoPrompt(func(_ context.Context, _ domain.SessionKind, _ domain.ProjectID, id domain.SessionID, harness domain.AgentHarness) (domain.LadoStandingSection, error) {
		if harness == "" {
			harness = st.sessions[id].Harness
		}
		read = append(read, harness)
		return domain.LadoStandingSection{Text: ladoWorkerSection}, nil
	})

	if err := m.SwitchTUIProvider(ctx, rec.ID, domain.ProviderSwitchRequest{TargetHarness: domain.HarnessCodex}); err != nil {
		t.Fatalf("SwitchTUIProvider: %v", err)
	}
	if len(read) == 0 || !slices.Contains(read, domain.HarnessCodex) || slices.Contains(read, domain.HarnessClaudeCode) {
		t.Fatalf("the LADO section was read for %v, want the Codex target only", read)
	}
}

// The sessions v0.16 starts on paths of its own, an AO subagent and a bot,
// carry what LADO adopted from Codex when they start and when they resume:
// adoption took both from the places Codex reads (#108).
func TestSubagentsAndBotsCarryAdoptedCodexSetup(t *testing.T) {
	ctx := context.Background()
	requireSetup := func(t *testing.T, what string, start ChatStart) {
		t.Helper()
		if got := serverNames(start.MCPServers); !reflect.DeepEqual(got, []string{"ao", "docs"}) {
			t.Errorf("%s has servers %v, want AO's and the adopted one", what, got)
		}
		if n := strings.Count(start.SystemPrompt, ladoWorkerSection); n != 1 {
			t.Errorf("%s has LADO's section %d times, want once", what, n)
		}
	}
	install := func(m *Manager) *fakeLadoChatServers {
		m.executable = func() (string, error) { return "/opt/ao/bin/ao", nil }
		lado := &fakeLadoChatServers{}
		m.SetLadoChatServers(lado.servers)
		m.SetLadoPrompt((&recordingLadoSource{}).section)
		return lado
	}

	t.Run("subagent", func(t *testing.T) {
		launcher := &recordingLauncher{}
		m, st, _ := newChatManager(t, launcher)
		deferred := deferredBackground(m)
		lado := install(m)
		parent := subagentParent(t, st, ports.PermissionModeAuto)
		start := func() domain.SessionID {
			t.Helper()
			rec, _, _, err := m.Spawn(ctx, subagentConfig(parent.ID))
			if err != nil {
				t.Fatalf("Spawn: %v", err)
			}
			for _, work := range *deferred {
				work()
			}
			*deferred = nil
			return rec.ID
		}
		id := start()
		if _, err := m.resumeSubagent(ctx, "resume", st.sessions[id], false, false, ""); err != nil {
			t.Fatalf("resumeSubagent: %v", err)
		}
		if len(launcher.started) != 2 {
			t.Fatalf("started %d controllers, want 2", len(launcher.started))
		}
		requireSetup(t, "the first start", launcher.started[0])
		requireSetup(t, "the resume", launcher.started[1])

		lado.err = errors.New("LADO_SETUP_CODEX_FAILED")
		if id := start(); len(launcher.started) != 2 || st.sessions[id].ProvisionState != domain.SessionProvisionFailed {
			t.Fatalf("a failing hook left %d controllers and state %q, want no new one and a failed start", len(launcher.started), st.sessions[id].ProvisionState)
		}
	})

	t.Run("bot", func(t *testing.T) {
		f := newBotFixture(t)
		lado := install(f.m)
		bot := f.st.bots["bot-1"]
		bot.Settings.Orchestrator.Harness = domain.HarnessCodex
		f.st.bots["bot-1"] = bot
		home := f.spawnHome(t)
		if _, err := f.m.Kill(ctx, home.ID); err != nil {
			t.Fatalf("Kill: %v", err)
		}
		if _, err := f.m.RestoreWithMode(ctx, home.ID); err != nil {
			t.Fatalf("RestoreWithMode: %v", err)
		}
		if len(f.chat.started) != 2 {
			t.Fatalf("started %d controllers, want 2", len(f.chat.started))
		}
		requireSetup(t, "the first start", f.chat.started[0])
		requireSetup(t, "the restore", f.chat.started[1])

		if _, err := f.m.Kill(ctx, home.ID); err != nil {
			t.Fatalf("Kill: %v", err)
		}
		lado.err = errors.New("LADO_SETUP_CODEX_FAILED")
		if _, err := f.m.RestoreWithMode(ctx, home.ID); !errors.Is(err, lado.err) || len(f.chat.started) != 2 {
			t.Fatalf("restore with a failing hook = %v with %d controllers, want its error and no new one", err, len(f.chat.started))
		}
	})
}

// A Claude Code bot's controller runs on LADO's config home when it starts
// and when it is restored, as every other Claude Code session does (#108).
func TestBotControllersRunOnTheLadoHome(t *testing.T) {
	ctx := context.Background()
	f := newBotFixture(t)
	lado := &fakeLadoHome{home: t.TempDir()}
	f.m.SetLadoSetupHome(lado)
	home := f.spawnHome(t)
	if _, err := f.m.Kill(ctx, home.ID); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if _, err := f.m.RestoreWithMode(ctx, home.ID); err != nil {
		t.Fatalf("RestoreWithMode: %v", err)
	}
	if len(f.chat.started) != 2 {
		t.Fatalf("started %d controllers, want 2", len(f.chat.started))
	}
	for i, start := range f.chat.started {
		if got := start.Env["CLAUDE_CONFIG_DIR"]; got != lado.home {
			t.Errorf("start %d runs on config home %q, want %q", i, got, lado.home)
		}
	}
}
