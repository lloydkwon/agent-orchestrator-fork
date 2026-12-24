package sessionmanager

// LADO fork: LADO's launch values on upstream's Chat provider switches
// (chat_cold_switch.go, PrepareChatEnvForHarness in provider_switch_tui.go).

import (
	"context"
	"slices"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// A cold Chat switch to Codex launches with LADO's section for Codex, the
// servers LADO manages for Codex and the run's plan folder; one to Claude Code runs its controller on
// the LADO config home, without those servers.
func TestColdChatSwitchCarriesLadoLaunchValues(t *testing.T) {
	ctx := context.Background()
	m, st, _ := newChatManager(t, &recordingLauncher{})
	m.executable = func() (string, error) { return "/opt/ao/bin/ao", nil }
	seedExitedChatSession(st, "mer-1")
	source := &recordingLadoSource{}
	m.SetLadoPrompt(source.section)
	servers := &fakeLadoChatServers{}
	m.SetLadoChatServers(servers.servers)
	planDir := t.TempDir()
	m.SetLadoAdditionalDirectories(func(context.Context, domain.SessionRecord) ([]string, error) { return []string{planDir}, nil })
	var got ChatStart
	keep := func(_ context.Context, cfg ChatStart) error {
		got = cfg
		return nil
	}
	if err := m.LaunchColdChatSwitch(ctx, "mer-1", domain.HarnessCodex, keep); err != nil {
		t.Fatalf("cold switch to Codex: %v", err)
	}
	if asked := source.asked(); len(asked) == 0 || asked[0].harness != domain.HarnessCodex {
		t.Fatalf("the target's LADO section was asked for %+v, want Codex", asked)
	}
	if names := serverNames(got.MCPServers); !slices.Contains(names, "docs") || slices.Contains(names, "AO") {
		t.Fatalf("Codex target servers %v, want LADO's adopted one and never one named like AO's", names)
	}
	if !slices.Contains(got.AdditionalDirectories, planDir) {
		t.Fatalf("Codex target reads %v, want the run's plan folder too", got.AdditionalDirectories)
	}

	home := &fakeLadoHome{home: t.TempDir()}
	m.SetLadoSetupHome(home)
	if err := m.LaunchColdChatSwitch(ctx, "mer-1", domain.HarnessClaudeCode, keep); err != nil {
		t.Fatalf("cold switch to Claude Code: %v", err)
	}
	if names := serverNames(got.MCPServers); slices.Contains(names, "docs") {
		t.Fatalf("Claude Code target servers %v, want none of LADO's Codex servers", names)
	}
	env, err := got.PrepareControllerEnv(ctx, got.ExpectedControllerOwner)
	if err != nil {
		t.Fatalf("PrepareControllerEnv: %v", err)
	}
	if env["CLAUDE_CONFIG_DIR"] != home.home || len(home.calls) != 1 || home.calls[0].SessionID != "mer-1" {
		t.Fatalf("controller env %v after %d home calls, want the LADO home", env, len(home.calls))
	}
}

// A live Chat switch builds its target's env here, not with the source's
// launch, so the target's LADO config home is added here.
func TestLiveChatSwitchTargetRunsOnTheLadoHome(t *testing.T) {
	ctx := context.Background()
	m, st, _ := newChatManager(t, &recordingLauncher{})
	seedExitedChatSession(st, "mer-1")
	rec := st.sessions["mer-1"]
	home := &fakeLadoHome{home: t.TempDir()}
	m.SetLadoSetupHome(home)
	env, err := m.PrepareChatEnvForHarness(ctx, "mer-1", domain.HarnessClaudeCode, rec.ControllerOwner())
	if err != nil {
		t.Fatalf("PrepareChatEnvForHarness: %v", err)
	}
	if env["CLAUDE_CONFIG_DIR"] != home.home || len(home.calls) != 1 || home.calls[0].SessionID != "mer-1" {
		t.Fatalf("target env %v after %d home calls, want the LADO home", env, len(home.calls))
	}
}
