package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ladoheavy"
)

// The suite may run inside a LADO worker or a turn (`ao lado heavy -- go
// test ./...`): its marks would turn the heavy guard on in every hook test and
// let `ao lado heavy` skip the turn.
func init() {
	for _, name := range []string{domain.LadoHeavyEnv, domain.LadoHeavyTurnEnv} {
		_ = os.Unsetenv(name)
	}
}

// ladoHeavyGuardEnv makes the test a session in the turns: the plan's
// test_commands in AO_LADO_HEAVY and a policy of two turns in its data
// folder.
func ladoHeavyGuardEnv(t *testing.T, planCommands ...string) testConfig {
	t.Helper()
	cfg := setConfigEnv(t)
	if planCommands == nil {
		planCommands = []string{}
	}
	plan, err := json.Marshal(planCommands)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(domain.LadoHeavyEnv, string(plan))
	t.Setenv(domain.LadoHeavyTurnEnv, "")
	if err := ladoheavy.WritePolicy(cfg.dataDir, ladoheavy.Policy{MaxRuns: 2}); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// ladoHeavyPayload is a Bash tool call; timeout < 0 leaves the field out.
func ladoHeavyPayload(command string, background bool, timeout int64) []byte {
	input := map[string]any{"command": command, "run_in_background": background}
	if timeout >= 0 {
		input["timeout"] = timeout
	}
	payload, _ := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": "/repo", "tool_input": input})
	return payload
}

func TestLadoHeavyGuardDecisions(t *testing.T) {
	ladoHeavyGuardEnv(t, "cd backend && ./scripts/ci.sh --all", "for n in 1 2; do ./scripts/shard.sh $n || exit 1; done",
		"sh -c 'cd web && ./scripts/web.sh'", "npx -c 'lint-all && ./scripts/site.sh'")
	const bg, fg, noTimeout, longest = true, false, int64(-1), int64(ladoHeavyTimeoutMS)
	for _, tc := range []struct {
		command    string
		background bool
		timeout    int64
		want       string // "" passes; otherwise a part of the refusal
	}{
		// The contract's examples.
		{"cd app && ./gradlew build", bg, longest, "`cd app && ao lado heavy -- ./gradlew build`"},
		{"ao lado heavy -- cd app && ./gradlew build", bg, longest, "`cd app && ao lado heavy -- ./gradlew build`"},
		{"cd app && ao lado heavy -- ./gradlew build", bg, longest, ""},
		{"ao lado heavy -- sh -c 'cd app && ./gradlew build'", bg, longest, ""},
		{"ao lado heavy sh -c 'cd app && ./gradlew build'", bg, longest, ""},
		{"sh -c 'cd app && ./gradlew build'", bg, longest, "`./gradlew build` is a heavy build or test"},
		{`bash -lc "go test ./..."`, bg, longest, "`go test ./...` is a heavy"},
		{`eval "npm test"`, bg, longest, "`npm test`"},
		// npx -c hands its line to a shell as sh -c does.
		{"npx -c 'tsc --noEmit && vitest run'", bg, longest, "`vitest run`"},
		{"npx -c 'cd web && vitest run'", bg, longest, "`vitest run`"},
		{"npx -c 'vitest run && playwright test'", bg, longest, "`vitest run`"},
		{"npx --yes --call='vitest run 2>&1 | tail -5'", bg, longest, "`vitest run`"},
		{"npm exec -c 'vitest run > out.txt'", bg, longest, "`vitest run`"},
		{"pnpm exec -c 'tsc && vitest run'", bg, longest, "`vitest run`"},
		{"npx -c 'tsc --noEmit && vitest run src/a.test.ts'", fg, noTimeout, ""},
		{"ao lado heavy -- npx -c 'tsc --noEmit && vitest run'", bg, longest, ""},
		{"CI=1 go test ./... 2>&1 | tail -20", bg, longest, "at most 2 heavy builds or tests run at once"},
		{"nice -n 5 npx vitest run", bg, longest, "`npx vitest run`"},
		{"npx vitest run --shard=1/4", bg, longest, "`npx vitest run --shard=1/4`"},
		{"go test ./...", fg, noTimeout, "`go test ./...` is a heavy"},
		{"./gradlew build", fg, noTimeout, "`./gradlew build` is a heavy"},
		{"npm test", fg, noTimeout, "`npm test` is a heavy"},
		// Narrow runs and other commands need no turn.
		{"go test ./internal/domain", fg, noTimeout, ""},
		{"go test -run X ./internal/cli/", fg, noTimeout, ""},
		{"tsc", fg, noTimeout, ""},
		{"./gradlew test --tests X", fg, noTimeout, ""},
		{"npx vitest run src/app.test.ts", fg, noTimeout, ""},
		{"git status && go vet ./internal/cli/", fg, noTimeout, ""},
		// A tool the table does not know is heavy when the plan names it.
		{"cd backend && ./scripts/ci.sh --all", bg, longest, "`./scripts/ci.sh --all`"},
		{"./scripts/ci.sh", fg, noTimeout, ""},
		{"sh -c 'cd web && ./scripts/web.sh'", bg, longest, "`./scripts/web.sh`"},
		{"npx -c 'lint-all && ./scripts/site.sh'", bg, longest, "`lint-all`"},
		// A loop in the plan makes its body heavy, not every loop.
		{"for n in 1 2; do ./scripts/shard.sh $n; done", bg, longest, "`./scripts/shard.sh $n`"},
		{"for f in a b; do cat $f; done", fg, noTimeout, ""},
		{"for n in 1 2; do ao lado heavy -- ./scripts/shard.sh $n; done", bg, longest, ""},
		// A substitution runs before the wrapper, outside the turn.
		{"echo $(go test ./...)", bg, longest, "`go test ./...`"},
		{`ao lado heavy -- echo "$(go test ./...)"`, bg, longest, "`go test ./...`"},
		// ... but one inside a wrapped script runs in the script's turn.
		{`ao lado heavy -- sh -c 'x=$(go test ./...); echo "$x"'`, bg, longest, ""},
		{`ao lado heavy -- sh -c 'out=$(go test ./... 2>&1); echo "$out" | tail -20'`, bg, longest, ""},
		{`sh -c 'x=$(go test ./...); echo "$x"'`, bg, longest, "`go test ./...`"},
		// A wrapped run goes to the background with the longest timeout.
		{"ao lado heavy -- go test ./...", fg, longest, "run_in_background: true and timeout: 7200000"},
		{"ao lado heavy -- go test ./...", bg, 600000, "longer than timeout: 600000"},
		{"ao lado heavy -- go test ./...", bg, 600000, ladoHeavyTimeoutLimitEnv},
		{"ao lado heavy -- go test ./...", bg, noTimeout, "run_in_background: true and timeout: 7200000"},
		{"ao lado heavy -- go test ./...", bg, noTimeout, ladoHeavyTimeoutLimitEnv},
		{"ao lado heavy -- go test ./...", bg, longest, ""},
		// A timeout goes inside the wrapper.
		{"timeout 600 ao lado heavy -- go test ./...", bg, longest, "`ao lado heavy -- timeout 600 go test ./...`"},
		{"timeout -k 5 600 sh -c 'ao lado heavy -- go test ./...'", bg, longest, "`ao lado heavy -- timeout -k 5 600 go test ./...`"},
		{"ao lado heavy -- timeout 600 go test ./...", bg, longest, ""},
		{"ao lado heavy --help", fg, noTimeout, ""},
		{"ao lado heavy -h && go test ./...", bg, longest, "`go test ./...` is a heavy"},
		// A line the guard cannot read passes.
		{"go test ./... 'unfinished", fg, noTimeout, ""},
	} {
		got := ladoHeavyGuardPayloadDecision(ladoHeavyPayload(tc.command, tc.background, tc.timeout))
		switch {
		case tc.want == "" && got != "":
			t.Errorf("%q (background %v, timeout %d) refused: %s", tc.command, tc.background, tc.timeout, got)
		case tc.want != "" && !strings.Contains(got, tc.want):
			t.Errorf("%q (background %v, timeout %d) = %q, want it to contain %q", tc.command, tc.background, tc.timeout, got, tc.want)
		}
		if !strings.Contains(got, "is a heavy build or test") {
			continue
		}
		// A resumed worker's instructions may not name the turns: this one
		// refusal is all it has.
		for _, form := range []string{ladoHeavyRecommendedForm, "run_in_background: true", "timeout: 7200000"} {
			if !strings.Contains(got, form) {
				t.Errorf("%q refused without %q: %s", tc.command, form, got)
			}
		}
	}
	payload, _ := json.Marshal(map[string]any{"tool_name": "Read", "tool_input": map[string]any{"command": "go test ./..."}})
	if got := ladoHeavyGuardPayloadDecision(payload); got != "" {
		t.Errorf("a tool other than Bash refused: %s", got)
	}
}

// The guard says nothing when the session is not in the turns, runs inside a
// turn, or the turns are off or unreadable.
func TestLadoHeavyGuardOff(t *testing.T) {
	payload := ladoHeavyPayload("go test ./...", false, -1)
	for name, setup := range map[string]func(t *testing.T, dataDir string){
		"not in the turns": func(t *testing.T, _ string) {
			if err := os.Unsetenv(domain.LadoHeavyEnv); err != nil {
				t.Fatal(err)
			}
		},
		"inside a turn": func(t *testing.T, _ string) { t.Setenv(domain.LadoHeavyTurnEnv, domain.LadoHeavyTurnOn) },
		"turns off": func(t *testing.T, dataDir string) {
			if err := ladoheavy.WritePolicy(dataDir, ladoheavy.Policy{MaxRuns: 0}); err != nil {
				t.Fatal(err)
			}
		},
		"no policy file": func(t *testing.T, dataDir string) {
			if err := os.RemoveAll(ladoheavy.Dir(dataDir)); err != nil {
				t.Fatal(err)
			}
		},
		"unreadable policy file": func(t *testing.T, dataDir string) {
			if err := os.WriteFile(filepath.Join(ladoheavy.Dir(dataDir), "policy.json"), []byte("{not json"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			setup(t, ladoHeavyGuardEnv(t).dataDir)
			if got := ladoHeavyGuardPayloadDecision(payload); got != "" {
				t.Fatalf("refused: %s", got)
			}
		})
	}
	t.Run("unreadable plan commands", func(t *testing.T) {
		ladoHeavyGuardEnv(t)
		t.Setenv(domain.LadoHeavyEnv, "not json")
		if got := ladoHeavyGuardPayloadDecision(payload); got == "" {
			t.Fatal("the tool table no longer judges when the plan's commands cannot be read")
		}
	})
}

// ladoHeavyHook runs the Claude hook for one Bash call, with the longest
// timeout, in a session in the turns: an execution worker's or a normal one's.
func ladoHeavyHook(t *testing.T, event string, worker bool, command string, background bool) string {
	t.Helper()
	cfg := ladoHeavyGuardEnv(t)
	t.Setenv("AO_SESSION_ID", "demo-1")
	t.Setenv("AO_REVIEW_SESSION_ID", "")
	t.Setenv(domain.LadoPlanWorkerEnv, "")
	t.Setenv(domain.LadoBaseBranchesEnv, "develop")
	mark := ""
	if worker {
		mark = "1"
	}
	t.Setenv(domain.LadoWorkerEnv, mark)
	srv, _ := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)
	payload := ladoHeavyPayload(command, background, ladoHeavyTimeoutMS)
	out, errOut, err := executeCLI(t, Deps{In: strings.NewReader(string(payload)), ProcessAlive: func(int) bool { return true }}, "hooks", "claude-code", event)
	if err != nil {
		t.Fatalf("hooks: %v\nstderr=%s", err, errOut)
	}
	return out
}

// ladoHookOutputs decodes every JSON value the hook wrote.
func ladoHookOutputs(t *testing.T, out string) []hookDecisionOutput {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(out))
	var all []hookDecisionOutput
	for {
		var res hookDecisionOutput
		err := dec.Decode(&res)
		if err == io.EOF {
			return all
		}
		if err != nil {
			t.Fatalf("decode %q: %v", out, err)
		}
		all = append(all, res)
	}
}

func TestLadoHeavyHookRefusesOnlyAnExecutionWorker(t *testing.T) {
	cwdCommand := "cd app && ./gradlew build"
	outs := ladoHookOutputs(t, ladoHeavyHook(t, "pre-tool-use", true, cwdCommand, true))
	if len(outs) != 1 || outs[0].HookSpecificOutput.PermissionDecision != "deny" ||
		!strings.Contains(outs[0].HookSpecificOutput.Reason, ladoHeavyRecommendedForm) {
		t.Fatalf("pre-tool-use = %+v, want one refusal with the form", outs)
	}
	outs = ladoHookOutputs(t, ladoHeavyHook(t, "permission-request", true, cwdCommand, true))
	if len(outs) != 1 || outs[0].HookSpecificOutput.Decision.Behavior != "deny" {
		t.Fatalf("permission-request = %+v, want one refusal", outs)
	}
	if out := ladoHeavyHook(t, "pre-tool-use", true, "cd app && ao lado heavy -- ./gradlew build", true); out != "" {
		t.Fatalf("a wrapped run was refused: %s", out)
	}
	if out := ladoHeavyHook(t, "pre-tool-use", false, cwdCommand, false); out != "" {
		t.Fatalf("a normal session's hook wrote %s", out)
	}
}

// When the push guard and the heavy guard would both refuse, the hook writes
// the push guard's refusal only.
func TestLadoHeavyHookWritesOneRefusal(t *testing.T) {
	for _, command := range []string{
		"git push origin HEAD:main && go test ./...",
		"ao lado heavy -- go test ./...; git push origin HEAD:main",
	} {
		for _, event := range []string{"pre-tool-use", "permission-request"} {
			outs := ladoHookOutputs(t, ladoHeavyHook(t, event, true, command, false))
			if len(outs) != 1 {
				t.Fatalf("%s %q wrote %d outputs, want 1: %+v", event, command, len(outs), outs)
			}
			reason := outs[0].HookSpecificOutput.Reason + outs[0].HookSpecificOutput.Decision.Message
			if strings.Contains(reason, "heavy") || reason == "" {
				t.Fatalf("%s %q gave %q, want the push guard's refusal", event, command, reason)
			}
		}
	}
}

// The push guard reads the command `ao lado heavy` runs, as it reads one
// `sh -c` runs.
func TestLadoHeavyWrapperPushGuard(t *testing.T) {
	git := fakeLadoGit{branch: "ao/x/root"}
	bare := newLadoPushGuard(git, nil).decide("git push origin main", "/repo")
	if bare == "" {
		t.Fatal("git push origin main passed the push guard")
	}
	for _, command := range []string{
		"ao lado heavy -- git push origin main",
		"ao lado heavy git push origin main",
		"ao lado heavy -- sh -c 'git push origin main'",
		"sh -c 'ao lado heavy -- git push origin main'",
		"cd sub && ao lado heavy -- env CI=1 git push origin main",
	} {
		if got := newLadoPushGuard(git, nil).decide(command, "/repo"); got != bare {
			t.Errorf("decide(%q) = %q, want the bare push's %q", command, got, bare)
		}
	}
	if got := ladoStripCommandPrefix([]string{"timeout", "60", "ao", "lado", "heavy", "--", "nice", "git", "push"}); strings.Join(got, " ") != "git push" {
		t.Errorf("ladoStripCommandPrefix = %q, want the wrapped command", got)
	}
}
