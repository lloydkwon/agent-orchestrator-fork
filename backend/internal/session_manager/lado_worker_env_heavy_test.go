package sessionmanager

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	claudeagent "github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/claudecode"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// A LADO worker that runs this package's tests carries the turn marks (issue
// #118); none of them may reach the tests' own launches.
func init() {
	for _, name := range []string{domain.LadoHeavyEnv, domain.LadoHeavyTurnEnv} {
		_ = os.Unsetenv(name)
	}
}

func heavyCommands(commands []string, found bool, err error) LadoHeavyCommands {
	return func(context.Context, domain.SessionRecord) ([]string, bool, error) { return commands, found, err }
}

func inheritedHeavyEnv() map[string]string {
	return map[string]string{"PATH": "/bin", domain.LadoHeavyEnv: `["inherited"]`, domain.LadoHeavyTurnEnv: domain.LadoHeavyTurnOn}
}

func wantNoHeavyMarks(t *testing.T, name string, env map[string]string) {
	t.Helper()
	for _, key := range []string{domain.LadoHeavyEnv, domain.LadoHeavyTurnEnv} {
		if got, ok := env[key]; ok {
			t.Errorf("%s: %s = %q, want unset", name, key, got)
		}
	}
}

// A Claude Code execution worker of every role gets its plan's test commands
// as a JSON array. Every other session, and every Codex start, only loses the
// marks a project's environment sets.
func TestLadoHeavyMarksExecutionWorkersOnly(t *testing.T) {
	ctx := context.Background()
	claude := claudeagent.New()
	codex := fakeAgent{}
	plan := []string{"cd backend && go build ./...", "npm run lint"}
	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Kind: domain.ProjectKindSingleRepo}
	roles := ladoOwnerRoles()
	for id, role := range roles {
		st.sessions[id] = domain.SessionRecord{ID: id, ProjectID: "mer", ClientRequestID: role.clientRequestID}
	}
	m := New(Deps{Store: st, Agents: testAgentRegistry{domain.HarnessClaudeCode: claude, domain.HarnessCodex: codex}})
	m.SetLadoSetupHome(&fakeLadoHome{home: t.TempDir()})
	m.SetLadoHeavy(heavyCommands(plan, true, nil))
	for id, role := range roles {
		env := inheritedHeavyEnv()
		if err := m.applyLadoSetupHome(ctx, codex, id, env); err != nil {
			t.Fatalf("codex %s: %v", id, err)
		}
		wantNoHeavyMarks(t, "codex "+string(id), env)

		env = inheritedHeavyEnv()
		if err := m.applyLadoSetupHome(ctx, claude, id, env); err != nil {
			t.Fatalf("claude %s: %v", id, err)
		}
		if !role.worker {
			wantNoHeavyMarks(t, "claude "+string(id), env)
			continue
		}
		if got, ok := env[domain.LadoHeavyTurnEnv]; ok {
			t.Errorf("claude %s: %s = %q, want unset", id, domain.LadoHeavyTurnEnv, got)
		}
		var got []string
		if err := json.Unmarshal([]byte(env[domain.LadoHeavyEnv]), &got); err != nil || !slices.Equal(got, plan) {
			t.Errorf("claude %s: %s = %q (%v), want %q", id, domain.LadoHeavyEnv, env[domain.LadoHeavyEnv], err, plan)
		}
	}
}

// The source alone marks a worker, a plan LADO cannot use still marks it with
// an empty array, and without a source nobody is marked.
func TestLadoHeavyFallsBackToAnEmptyList(t *testing.T) {
	ctx := context.Background()
	claude := claudeagent.New()
	atCap := strings.Repeat("x", domain.LadoHeavyEnvMaxBytes-len(`[""]`))
	for name, tc := range map[string]struct {
		source LadoHeavyCommands
		want   string
	}{
		"commands":        {heavyCommands([]string{"go test ./..."}, true, nil), `["go test ./..."]`},
		"no commands":     {heavyCommands(nil, true, nil), "[]"},
		"no plan":         {heavyCommands(nil, false, nil), "[]"},
		"unreadable plan": {heavyCommands(nil, false, errors.New("disk gone")), "[]"},
		"at the cap":      {heavyCommands([]string{atCap}, true, nil), `["` + atCap + `"]`},
		"above the cap":   {heavyCommands([]string{atCap + "x"}, true, nil), "[]"},
		"no source":       {nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			st := newFakeStore()
			st.sessions["w"] = domain.SessionRecord{ID: "w", ProjectID: "mer", ClientRequestID: "lado:lado-queue-1/1"}
			m := New(Deps{Store: st, Agents: testAgentRegistry{domain.HarnessClaudeCode: claude}})
			m.SetLadoHeavy(tc.source)
			env := inheritedHeavyEnv()
			if err := m.applyLadoSetupHome(ctx, claude, "w", env); err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				wantNoHeavyMarks(t, name, env)
				return
			}
			if got := env[domain.LadoHeavyEnv]; got != tc.want {
				t.Fatalf("%s = %.80q (%d bytes), want %.80q", domain.LadoHeavyEnv, got, len(got), tc.want)
			}
		})
	}
}

// Every start that returns before it reaches the worker marks still loses the
// inherited ones: a manager with no LADO hook, and a session it cannot read.
func TestLadoHeavyInheritedMarksGoOnEveryReturn(t *testing.T) {
	ctx := context.Background()
	claude := claudeagent.New()
	codex := fakeAgent{}
	st := newFakeStore()
	st.sessions["w"] = domain.SessionRecord{ID: "w", ProjectID: "mer", ClientRequestID: "lado:lado-queue-1/1"}
	registry := testAgentRegistry{domain.HarnessClaudeCode: claude, domain.HarnessCodex: codex}
	bare := New(Deps{Store: st, Agents: registry})
	sourced := New(Deps{Store: st, Agents: registry})
	sourced.SetLadoHeavy(heavyCommands([]string{"go test ./..."}, true, nil))
	for name, start := range map[string]func(map[string]string) error{
		"bare claude":       func(env map[string]string) error { return bare.applyLadoSetupHome(ctx, claude, "w", env) },
		"bare codex":        func(env map[string]string) error { return bare.applyLadoSetupHome(ctx, codex, "w", env) },
		"unreadable claude": func(env map[string]string) error { return sourced.applyLadoSetupHome(ctx, claude, "gone", env) },
		"unreadable codex":  func(env map[string]string) error { return sourced.applyLadoSetupHome(ctx, codex, "gone", env) },
	} {
		env := inheritedHeavyEnv()
		if err := start(env); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		wantNoHeavyMarks(t, name, env)
	}
}

// A Chat and a terminal spawn both reach the mark: an execution worker gets
// its plan's commands over its project's value, a plain session loses it.
func TestLadoHeavyReachesChatAndTerminalSpawns(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []domain.SessionMode{domain.SessionModeChat, domain.SessionModeTUI} {
		for _, tc := range []struct {
			name            string
			clientRequestID string
			marked          bool
		}{
			{"worker", "lado:lado-queue-1/1", true},
			{"plain", "", false},
		} {
			t.Run(string(mode)+"/"+tc.name, func(t *testing.T) {
				launcher := &recordingLauncher{}
				m, st, rt := newChatManager(t, launcher)
				project := st.projects[string(chatTestProject)]
				project.Config.Env = map[string]string{domain.LadoHeavyEnv: `["inherited"]`, domain.LadoHeavyTurnEnv: domain.LadoHeavyTurnOn}
				st.projects[string(chatTestProject)] = project
				m.SetLadoHeavy(heavyCommands([]string{"go test ./..."}, true, nil))
				if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{
					ProjectID: chatTestProject, Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
					RequestedMode: mode, ClientRequestID: tc.clientRequestID,
				}); err != nil {
					t.Fatalf("Spawn: %v", err)
				}
				env := rt.lastCfg.Env
				if mode == domain.SessionModeChat {
					if len(launcher.started) != 1 {
						t.Fatalf("Chat starts = %d, want 1", len(launcher.started))
					}
					env = launcher.started[0].Env
				}
				if len(env) == 0 {
					t.Fatal("the start carried no environment")
				}
				if !tc.marked {
					wantNoHeavyMarks(t, tc.name, env)
					return
				}
				if got, ok := env[domain.LadoHeavyTurnEnv]; ok {
					t.Fatalf("%s = %q, want unset", domain.LadoHeavyTurnEnv, got)
				}
				if got := env[domain.LadoHeavyEnv]; got != `["go test ./..."]` {
					t.Fatalf("%s = %q, want the plan's commands", domain.LadoHeavyEnv, got)
				}
			})
		}
	}
}
