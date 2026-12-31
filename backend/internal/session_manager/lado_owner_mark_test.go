package sessionmanager

import (
	"context"
	"slices"
	"testing"

	claudeagent "github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/claudecode"
	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/chatdriver/processenv"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// ladoOwnerRoles are the sessions whose launch must or must not carry the
// owner mark (issue #249): every execution worker role does, a read-only LADO
// session and a plain AO session never do.
func ladoOwnerRoles() map[domain.SessionID]struct {
	clientRequestID string
	worker          bool
} {
	const entry = domain.LadoQueueEntryID("lado-queue-1")
	type role = struct {
		clientRequestID string
		worker          bool
	}
	return map[domain.SessionID]role{
		"single":      {domain.LadoClientRequestID(entry, 1), true},
		"part":        {domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: entry, Role: domain.LadoRolePart, Part: "scm", Attempt: 1}), true},
		"merge":       {domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: entry, Role: domain.LadoRoleMerge, Part: "scm", Attempt: 1}), true},
		"integration": {domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: entry, Role: domain.LadoRoleIntegration, Attempt: 1}), true},
		"plan":        {domain.LadoPlanWorkerClientRequestID("req-1", domain.LadoPlanRoleDesigner, 1), false},
		"garden":      {domain.LadoGardenerClientRequestID("mer", "run-1", 1), false},
		"plain":       {"", false},
		"other":       {"client-7", false},
	}
}

// Only an execution worker's launch carries AO_LADO_OWNER, with this
// installation's key and its own id, on Claude Code and Codex alike. A value
// the project's or the daemon's environment sets is removed from every other
// launch and replaced on a worker's.
func TestLadoOwnerMarkOnlyOnExecutionWorkers(t *testing.T) {
	ctx := context.Background()
	claude := claudeagent.New()
	codex := fakeAgent{}
	st := newFakeStore()
	roles := ladoOwnerRoles()
	for id, role := range roles {
		st.sessions[id] = domain.SessionRecord{ID: id, ProjectID: "mer", ClientRequestID: role.clientRequestID}
	}
	m := New(Deps{Store: st, Agents: testAgentRegistry{domain.HarnessClaudeCode: claude, domain.HarnessCodex: codex}})
	m.SetLadoSetupHome(&fakeLadoHome{home: t.TempDir()})
	m.SetLadoOwnerKey("install-1")
	for _, harness := range []string{"claude", "codex"} {
		for id, role := range roles {
			env := map[string]string{"PATH": "/bin", domain.LadoOwnerEnv: "install-1:forged"}
			var err error
			if harness == "claude" {
				err = m.applyLadoSetupHome(ctx, claude, id, env)
			} else {
				err = m.applyLadoSetupHome(ctx, codex, id, env)
			}
			if err != nil {
				t.Fatalf("%s %s: %v", harness, id, err)
			}
			want := ""
			if role.worker {
				want = "install-1:" + string(id)
			}
			if got := env[domain.LadoOwnerEnv]; got != want {
				t.Errorf("%s %s: %s = %q, want %q", harness, id, domain.LadoOwnerEnv, got, want)
			}
		}
	}
}

// Without an installation key no launch is marked, an execution worker's
// included, and an inherited mark is still removed.
func TestLadoOwnerMarkNeedsAnInstallationKey(t *testing.T) {
	ctx := context.Background()
	claude := claudeagent.New()
	st := newFakeStore()
	st.sessions["single"] = domain.SessionRecord{ID: "single", ProjectID: "mer", ClientRequestID: "lado:lado-queue-1/1"}
	m := New(Deps{Store: st, Agents: testAgentRegistry{domain.HarnessClaudeCode: claude, domain.HarnessCodex: fakeAgent{}}})
	m.SetLadoSetupHome(&fakeLadoHome{home: t.TempDir()})
	env := map[string]string{"PATH": "/bin", domain.LadoOwnerEnv: "other:single"}
	if err := m.applyLadoSetupHome(ctx, claude, "single", env); err != nil {
		t.Fatal(err)
	}
	if v, ok := env[domain.LadoOwnerEnv]; ok {
		t.Fatalf("%s = %q without a key, want unset", domain.LadoOwnerEnv, v)
	}
	if env[domain.LadoWorkerEnv] != "1" {
		t.Fatalf("the worker lost its push guard mark: %v", env)
	}

	// A daemon with no LADO wiring removes the mark from every launch.
	bare := New(Deps{Store: st, Agents: testAgentRegistry{domain.HarnessClaudeCode: claude, domain.HarnessCodex: fakeAgent{}}})
	for _, codex := range []bool{false, true} {
		env := map[string]string{domain.LadoOwnerEnv: "other:single"}
		var err error
		if codex {
			err = bare.applyLadoSetupHome(ctx, fakeAgent{}, "single", env)
		} else {
			err = bare.applyLadoSetupHome(ctx, claude, "single", env)
		}
		if err != nil || len(env) != 0 {
			t.Fatalf("bare start = %v, env %v; want the mark removed and nothing else set", err, env)
		}
	}
}

// The installation key alone is a LADO source: a daemon that installed only
// the key still marks its execution workers, on Claude Code and Codex.
func TestLadoOwnerKeyAloneMarksWorkers(t *testing.T) {
	ctx := context.Background()
	claude := claudeagent.New()
	codex := fakeAgent{}
	st := newFakeStore()
	st.sessions["single"] = domain.SessionRecord{ID: "single", ProjectID: "mer", ClientRequestID: "lado:lado-queue-1/1"}
	m := New(Deps{Store: st, Agents: testAgentRegistry{domain.HarnessClaudeCode: claude, domain.HarnessCodex: codex}})
	m.SetLadoOwnerKey("install-1")
	for name, start := range map[string]func(map[string]string) error{
		"claude": func(env map[string]string) error { return m.applyLadoSetupHome(ctx, claude, "single", env) },
		"codex":  func(env map[string]string) error { return m.applyLadoSetupHome(ctx, codex, "single", env) },
	} {
		env := map[string]string{"PATH": "/bin"}
		if err := start(env); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := env[domain.LadoOwnerEnv]; got != "install-1:single" {
			t.Fatalf("%s: %s = %q", name, domain.LadoOwnerEnv, got)
		}
	}
}

// The owner mark stays in the shared Claude host's pool key
// (processenv.SplitSession): the host process itself, and so everything it
// starts, carries it, and two workers never share one host.
func TestLadoOwnerMarkStaysInTheSharedHostKey(t *testing.T) {
	ctx := context.Background()
	claude := claudeagent.New()
	st := newFakeStore()
	st.sessions["w-1"] = domain.SessionRecord{ID: "w-1", ProjectID: "mer", ClientRequestID: "lado:lado-queue-1/1"}
	m := New(Deps{Store: st, Agents: testAgentRegistry{domain.HarnessClaudeCode: claude}})
	m.SetLadoOwnerKey("install-1")
	env := map[string]string{"PATH": "/bin", "AO_SESSION_ID": "w-1"}
	if err := m.applyLadoSetupHome(ctx, claude, "w-1", env); err != nil {
		t.Fatal(err)
	}
	entries := make([]string, 0, len(env))
	for key, value := range env {
		entries = append(entries, key+"="+value)
	}
	slices.Sort(entries)
	shared, session := processenv.SplitSession(entries)
	if _, ok := session[domain.LadoOwnerEnv]; ok {
		t.Fatalf("the owner mark left the pool key: %v", session)
	}
	if !slices.Contains(shared, domain.LadoOwnerEnv+"=install-1:w-1") {
		t.Fatalf("the pool key %v misses the owner mark", shared)
	}
}
