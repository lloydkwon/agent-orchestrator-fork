package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// A gardener's Bash calls pass only as read-only git commands or as the
// knowledge commands in domain's grammar, each one command whose
// here-document delimiter line comes once, last.
func TestLadoGardenerCommandDecision(t *testing.T) {
	note := "---\ntitle: Area\nkind: map\nsources:\n  - path: a.go\n---\n\n$(rm -rf /) `id` > out.txt\n"
	cases := []struct {
		name    string
		command string
		allow   bool
	}{
		{"git log", "git log --oneline -20", true},
		{"git show", "git show HEAD:README.md", true},
		{"git diff", "git -C backend diff HEAD~1 -- internal/domain", true},
		{"git status", "git status --short", true},
		{"git ls-files", "git ls-files 'backend/*.go'", true},
		{"git ls-tree", "git ls-tree --name-only origin/main backend/", true},
		{"git piped", "git diff --stat | grep lado | wc -l", true},
		{"write new", "ao lado knowledge write --note area-map <<'LADO_NOTE_EOF'\n" + note + "LADO_NOTE_EOF", true},
		{"write with base", "ao lado knowledge write --note area-map --base 3 <<'EOF'\n" + note + "EOF", true},
		{"archive", "ao lado knowledge archive --note old --base 2 <<'EOF'\nstale\nEOF", true},
		{"archive superseded", "ao lado knowledge archive --note old --base 2 --superseded-by area-map <<'EOF'\nstale\nEOF", true},
		{"merge one", "ao lado knowledge merge --into area-map --from a@1 <<'EOF'\n" + note + "EOF", true},
		{"merge with base", "ao lado knowledge merge --into area-map --base 4 --from a@1 --from b-c@12 <<'EOF'\n" + note + "EOF", true},
		{"merge twenty", "ao lado knowledge merge --into area-map" + strings.Repeat(" --from a@1", 20) + " <<'EOF'\nbody\nEOF", true},
		{"restore", "ao lado knowledge restore --note old --base 2", true},
		{"confirm", "ao lado knowledge confirm --note area-map --base 5", true},
		{"confirm trailing newline", "ao lado knowledge confirm --note area-map --base 5\n", true},
		{"garden report", "ao lado knowledge garden-report <<'EOF'\nsummary: x\nchanges: []\nEOF", true},

		{"plan submit", "ao lado plan submit --request lado-plan-request-1 <<'EOF'\nplan\nEOF", false},
		{"critique submit", "ao lado plan critique submit --request r <<'EOF'\n{}\nEOF", false},
		{"printf submit", "printf '%s' 'x' | ao lado plan submit --request lado-plan-request-1", false},
		{"gh issue view", "gh issue view 27", false},
		{"git commit", "git commit -m wip", false},
		{"git push", "git push origin HEAD", false},
		{"git output", "git diff --output=/tmp/x", false},
		{"redirection", "git log > out.txt", false},
		{"stderr redirection", "git log 2>&1", false},
		{"list", "git log; rm -rf /", false},
		{"and list", "git log && echo hi", false},
		{"tee", "git log | tee out.txt", false},
		{"cat", "cat README.md", false},
		{"filter first", "grep x a.go", false},
		{"restore then command", "ao lado knowledge restore --note old --base 2; rm -rf /", false},
		{"restore and list", "ao lado knowledge restore --note old --base 2 && rm x", false},
		{"confirm two lines", "ao lado knowledge confirm --note a --base 5\nrm -rf /", false},
		{"confirm redirected", "ao lado knowledge confirm --note a --base 5 > out", false},
		{"confirm flags swapped", "ao lado knowledge confirm --base 5 --note a", false},
		{"restore without base", "ao lado knowledge restore --note old", false},
		{"restore as here-document", "ao lado knowledge restore --note old --base 2 <<'EOF'\nx\nEOF", false},
		{"archive without base", "ao lado knowledge archive --note old <<'EOF'\nx\nEOF", false},
		{"archive flags swapped", "ao lado knowledge archive --base 2 --note old <<'EOF'\nx\nEOF", false},
		{"archive superseded first", "ao lado knowledge archive --note old --superseded-by a --base 2 <<'EOF'\nx\nEOF", false},
		{"merge base after from", "ao lado knowledge merge --into a --from b@1 --base 2 <<'EOF'\nx\nEOF", false},
		{"merge no from", "ao lado knowledge merge --into a <<'EOF'\nx\nEOF", false},
		{"merge twenty-one", "ao lado knowledge merge --into a" + strings.Repeat(" --from b@1", 21) + " <<'EOF'\nx\nEOF", false},
		{"merge from zero", "ao lado knowledge merge --into a --from b@0 <<'EOF'\nx\nEOF", false},
		{"command after delimiter", "ao lado knowledge archive --note old --base 2 <<'EOF'\nx\nEOF\nrm -rf /", false},
		{"delimiter twice", "ao lado knowledge merge --into a --from b@1 <<'EOF'\nx\nEOF\nmore\nEOF", false},
		{"list on head line", "ao lado knowledge garden-report <<'EOF' && rm x\nx\nEOF", false},
		{"redirection on head line", "ao lado knowledge write --note a <<'EOF' > out\nx\nEOF", false},
		{"unquoted delimiter", "ao lado knowledge garden-report <<EOF\nx\nEOF", false},
		{"carriage return here-document", "ao lado knowledge garden-report <<'EOF'\r\nx\r\nEOF", false},
		{"carriage return one line", "ao lado knowledge confirm --note a --base 5\r", false},
		{"report with flag", "ao lado knowledge garden-report --project p <<'EOF'\nx\nEOF", false},
		{"unknown subcommand", "ao lado knowledge delete --note a <<'EOF'\nx\nEOF", false},
		{"cat into the folder", "cat > /tmp/notes/a.md <<'EOF'\nx\nEOF", false},
		{"empty", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ladoGardenerCommand(tc.command); got != tc.allow {
				t.Fatalf("ladoGardenerCommand(%q) = %v, want %v", tc.command, got, tc.allow)
			}
		})
	}
}

// Every command example domain gives, the one the instructions show, passes
// the gardener's hook as a Bash call.
func TestLadoGardenerAllowsEveryCommandExample(t *testing.T) {
	for _, cmd := range domain.LadoKnowledgeCommands {
		example := domain.LadoKnowledgeCommandExample(cmd)
		if example == "" {
			t.Fatalf("%s: no example", cmd)
		}
		payload, _ := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": example}})
		if !ladoGardenerToolDecision(payload) {
			t.Errorf("%s: refused %q", cmd, example)
		}
	}
}

// A gardener's tools: reading passes, and every edit, web call, sub-agent and
// MCP tool is refused.
func TestLadoGardenerToolDecision(t *testing.T) {
	for tool, want := range map[string]bool{"Read": true, "Grep": true, "Glob": true, "LS": true, "TodoWrite": true,
		"Edit": false, "Write": false, "MultiEdit": false, "NotebookEdit": false, "NotebookRead": false,
		"WebFetch": false, "Task": false, "mcp__ao__preview": false} {
		payload, _ := json.Marshal(map[string]any{"tool_name": tool, "tool_input": map[string]any{"file_path": "/repo/x.go"}})
		if got := ladoGardenerToolDecision(payload); got != want {
			t.Errorf("%s = %v, want %v", tool, got, want)
		}
	}
	if ladoGardenerToolDecision([]byte("{")) {
		t.Error("allowed a payload it cannot read")
	}
}

// The plan worker's decision stays as it was: the gardener's commands other
// than write are refused to a plan worker.
func TestLadoPlanWorkerRefusesTheGardenersCommands(t *testing.T) {
	for _, cmd := range domain.LadoKnowledgeCommands {
		got := ladoPlanWorkerCommand(domain.LadoKnowledgeCommandExample(cmd))
		if want := cmd == domain.LadoKnowledgeCommandWrite; got != want {
			t.Errorf("%s: plan worker allowed = %v, want %v", cmd, got, want)
		}
	}
}

// With the gardener's mark the hook answers with the gardener's decision and
// refusal; without it, with the plan worker's.
func TestAnswerLadoPlanWorkerUsesTheGardenersDecision(t *testing.T) {
	confirm := `{"tool_name":"Bash","tool_input":{"command":"ao lado knowledge confirm --note a --base 2"}}`
	submit, _ := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "ao lado plan submit --request r <<'EOF'\nplan\nEOF"}})
	cases := []struct {
		name     string
		gardener bool
		event    string
		payload  string
		want     string
		message  string
	}{
		{"gardener confirm", true, "pre-tool-use", confirm, "allow", "gardener"},
		{"gardener submit", true, "pre-tool-use", string(submit), "deny", "LADO knowledge gardener"},
		{"gardener prompt", true, "permission-request", `{"tool_name":"Edit","tool_input":{}}`, "deny", "LADO knowledge gardener"},
		{"plan worker confirm", false, "pre-tool-use", confirm, "deny", "LADO plan worker"},
		{"plan worker submit", false, "pre-tool-use", string(submit), "allow", "plan worker"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			value := ""
			if tc.gardener {
				value = "1"
			}
			t.Setenv(domain.LadoKnowledgeGardenerEnv, value)
			var out bytes.Buffer
			if _, err := answerLadoPlanWorker(&out, tc.event, []byte(tc.payload)); err != nil {
				t.Fatal(err)
			}
			var res struct {
				HookSpecificOutput struct {
					PermissionDecision string `json:"permissionDecision"`
					Reason             string `json:"permissionDecisionReason"`
					Decision           struct {
						Behavior string `json:"behavior"`
						Message  string `json:"message"`
					} `json:"decision"`
				} `json:"hookSpecificOutput"`
			}
			if err := json.Unmarshal(out.Bytes(), &res); err != nil {
				t.Fatal(err)
			}
			got, text := res.HookSpecificOutput.PermissionDecision, res.HookSpecificOutput.Reason
			if tc.event == "permission-request" {
				got, text = res.HookSpecificOutput.Decision.Behavior, res.HookSpecificOutput.Decision.Message
			}
			if got != tc.want || !strings.Contains(text, tc.message) {
				t.Fatalf("decision = %q %q, want %q with %q", got, text, tc.want, tc.message)
			}
		})
	}
}

// A refused gardener reads every knowledge command's form and that a plan
// submission is not for it.
func TestLadoGardenerDenyMessageNamesEveryForm(t *testing.T) {
	for _, cmd := range domain.LadoKnowledgeCommands {
		if want := domain.LadoKnowledgeCommandUsage(cmd); !strings.Contains(ladoGardenerDenyMessage, want) {
			t.Errorf("deny message lacks %q", want)
		}
	}
	if !strings.Contains(ladoGardenerDenyMessage, "ao lado plan submit included") {
		t.Error("deny message does not refuse plan submit")
	}
}
