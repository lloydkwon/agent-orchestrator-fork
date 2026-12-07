package cli

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// ladoKnowledgeExampleArgs splits a domain command example as a shell would
// run it: the first line's words after "ao" (the here-document operator left
// out) and, for a here-document, the body up to the delimiter line as stdin.
func ladoKnowledgeExampleArgs(t *testing.T, cmd domain.LadoKnowledgeCommand) ([]string, string) {
	t.Helper()
	example := domain.LadoKnowledgeCommandExample(cmd)
	if example == "" {
		t.Fatalf("no example for %s", cmd)
	}
	lines := strings.Split(example, "\n")
	head, stdin := lines[0], ""
	if op := " <<'" + domain.LadoKnowledgeHeredocDelimiter + "'"; strings.HasSuffix(head, op) {
		head = strings.TrimSuffix(head, op)
		if lines[len(lines)-1] != domain.LadoKnowledgeHeredocDelimiter {
			t.Fatalf("%s example does not end with its delimiter:\n%s", cmd, example)
		}
		stdin = strings.Join(lines[1:len(lines)-1], "\n") + "\n"
	}
	words := strings.Fields(head)
	if len(words) < 4 || words[0] != "ao" {
		t.Fatalf("%s example head = %q", cmd, head)
	}
	return words[1:], stdin
}

// Every command example the instructions show parses with the CLI as it is
// and sends what the grammar says: the gardener's hook takes the same
// strings (domain.LadoKnowledgeCommandMatches).
func TestLadoKnowledgeCommandExamplesParseAsTheyAre(t *testing.T) {
	cases := map[domain.LadoKnowledgeCommand]struct {
		method, path, resp string
		body               map[string]any
		out                string
	}{
		domain.LadoKnowledgeCommandWrite: {
			http.MethodPut, "/api/v1/lado/knowledge/notes/area-map", `{"slug":"area-map","revision":5}`,
			map[string]any{"baseRevision": float64(4)}, "LADO saved area-map as revision 5.\n",
		},
		domain.LadoKnowledgeCommandArchive: {
			http.MethodPost, "/api/v1/lado/knowledge/notes/old-part-map/archive", `{"slug":"old-part-map","revision":2,"supersededBy":"area-map"}`,
			map[string]any{"baseRevision": float64(2), "supersededBy": "area-map", "reason": "<why the note is archived, one paragraph>"},
			"LADO archived old-part-map at revision 2, superseded by area-map. Restore it with: ao lado knowledge restore --note old-part-map --base 2\n",
		},
		domain.LadoKnowledgeCommandMerge: {
			http.MethodPost, "/api/v1/lado/knowledge/merges",
			`{"note":{"slug":"area-map","revision":5},"archived":[{"slug":"part-a-map","revision":2},{"slug":"part-b-map","revision":1}]}`,
			map[string]any{"into": "area-map", "baseRevision": float64(4), "from": []any{
				map[string]any{"slug": "part-a-map", "revision": float64(2)},
				map[string]any{"slug": "part-b-map", "revision": float64(1)},
			}},
			"LADO saved area-map as revision 5 and archived part-a-map@2, part-b-map@1.\n",
		},
		domain.LadoKnowledgeCommandRestore: {
			http.MethodPost, "/api/v1/lado/knowledge/notes/old-part-map/restore", `{"slug":"old-part-map","revision":3}`,
			map[string]any{"baseRevision": float64(2)}, "LADO restored old-part-map as revision 3.\n",
		},
		domain.LadoKnowledgeCommandConfirm: {
			http.MethodPost, "/api/v1/lado/knowledge/notes/area-map/confirm", `{"slug":"area-map","revision":6}`,
			map[string]any{"baseRevision": float64(5)}, "LADO confirmed area-map as revision 6.\n",
		},
		domain.LadoKnowledgeCommandGardenReport: {
			http.MethodPost, "/api/v1/lado/knowledge/garden/report",
			`{"id":"r1","state":"done","counts":{"confirm":4,"update":3,"merge":2,"archive":1,"restore":0}}`,
			map[string]any{}, "LADO ended gardener run r1: 4 confirmed, 3 updated, 2 merged, 1 archived, 0 restored.\n",
		},
	}
	for _, cmd := range domain.LadoKnowledgeCommands {
		t.Run(string(cmd), func(t *testing.T) {
			tc, ok := cases[cmd]
			if !ok {
				t.Fatalf("no case for %s", cmd)
			}
			args, stdin := ladoKnowledgeExampleArgs(t, cmd)
			if ok, err := domain.LadoKnowledgeCommandMatches(cmd, domain.LadoKnowledgeCommandExample(cmd)); err != nil || !ok {
				t.Fatalf("the example does not match its own grammar: %v", err)
			}
			t.Setenv("AO_SESSION_ID", "demo-7")
			cfg := setConfigEnv(t)
			srv, capture, method := ladoKnowledgeServer(t, tc.resp)
			writeRunFileFor(t, cfg, srv)
			out, errOut, err := executeCLI(t, Deps{In: strings.NewReader(stdin), ProcessAlive: func(int) bool { return true }}, args...)
			if err != nil {
				t.Fatalf("%v: %v\nstderr=%s", args, err, errOut)
			}
			if *method != tc.method || capture.path != tc.path {
				t.Fatalf("%s %s, want %s %s", *method, capture.path, tc.method, tc.path)
			}
			var raw map[string]any
			if err := json.Unmarshal([]byte(capture.body), &raw); err != nil {
				t.Fatalf("body %q: %v", capture.body, err)
			}
			if raw["sessionId"] != "demo-7" {
				t.Fatalf("body = %s", capture.body)
			}
			for k, want := range tc.body {
				if got, _ := json.Marshal(raw[k]); string(got) != mustJSON(t, want) {
					t.Fatalf("%s = %s, want %s (body %s)", k, got, mustJSON(t, want), capture.body)
				}
			}
			// A here-document's body is the content, except an archive's
			// reason, which goes trimmed.
			if stdin != "" && cmd != domain.LadoKnowledgeCommandArchive && raw["content"] != stdin {
				t.Fatalf("content = %q, want %q", raw["content"], stdin)
			}
			if out != tc.out {
				t.Fatalf("out = %q, want %q", out, tc.out)
			}
		})
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// An archive without --superseded-by and a merge into a new note leave those
// fields out.
func TestLadoKnowledgeArchiveAndMergeLeaveOptionalFieldsOut(t *testing.T) {
	t.Setenv("AO_SESSION_ID", "demo-7")
	cfg := setConfigEnv(t)
	srv, capture, _ := ladoKnowledgeServer(t, `{"slug":"old","revision":2,"note":{"slug":"area","revision":1},"archived":[{"slug":"a","revision":1}]}`)
	writeRunFileFor(t, cfg, srv)

	out, _, err := executeCLI(t, Deps{In: strings.NewReader("  Nothing uses it.\n\n"), ProcessAlive: func(int) bool { return true }},
		"lado", "knowledge", "archive", "--note", "old", "--base", "2")
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	_ = json.Unmarshal([]byte(capture.body), &raw)
	if _, has := raw["supersededBy"]; has || raw["reason"] != "Nothing uses it." {
		t.Fatalf("archive body = %s", capture.body)
	}
	if !strings.HasPrefix(out, "LADO archived old at revision 2. ") {
		t.Fatalf("out = %q", out)
	}

	if _, _, err := executeCLI(t, Deps{In: strings.NewReader("note\n"), ProcessAlive: func(int) bool { return true }},
		"lado", "knowledge", "merge", "--from", "a@1", "--into", "area"); err != nil {
		t.Fatal(err)
	}
	raw = nil
	_ = json.Unmarshal([]byte(capture.body), &raw)
	if _, has := raw["baseRevision"]; has || raw["into"] != "area" || capture.path != "/api/v1/lado/knowledge/merges" {
		t.Fatalf("merge body = %s", capture.body)
	}
}

func TestLadoKnowledgeGardenCommandsUsageErrors(t *testing.T) {
	twentyOne := []string{"lado", "knowledge", "merge", "--into", "area"}
	for i := range 21 {
		twentyOne = append(twentyOne, "--from", "n"+strings.Repeat("x", i)+"@1")
	}
	cases := []struct {
		name    string
		session string
		in      string
		args    []string
	}{
		{"archive outside a session", "", "why", []string{"archive", "--note", "a", "--base", "1"}},
		{"archive without base", "demo-7", "why", []string{"archive", "--note", "a"}},
		{"archive base zero", "demo-7", "why", []string{"archive", "--note", "a", "--base", "0"}},
		{"archive without note", "demo-7", "why", []string{"archive", "--base", "1"}},
		{"archive slug escapes", "demo-7", "why", []string{"archive", "--note", "../a", "--base", "1"}},
		{"archive superseded by itself", "demo-7", "why", []string{"archive", "--note", "a", "--base", "1", "--superseded-by", "a"}},
		{"archive bad superseded-by", "demo-7", "why", []string{"archive", "--note", "a", "--base", "1", "--superseded-by", "B"}},
		{"archive empty reason", "demo-7", " \n", []string{"archive", "--note", "a", "--base", "1"}},
		{"archive two paragraphs", "demo-7", "one\n\ntwo\n", []string{"archive", "--note", "a", "--base", "1"}},
		{"archive reason too long", "demo-7", strings.Repeat("가", domain.LadoKnowledgeArchiveReasonMaxRunes+1), []string{"archive", "--note", "a", "--base", "1"}},
		{"merge outside a session", "", "note", []string{"merge", "--into", "area", "--from", "a@1"}},
		{"merge without from", "demo-7", "note", []string{"merge", "--into", "area"}},
		{"merge without into", "demo-7", "note", []string{"merge", "--from", "a@1"}},
		{"merge from without revision", "demo-7", "note", []string{"merge", "--into", "area", "--from", "a"}},
		{"merge from revision zero", "demo-7", "note", []string{"merge", "--into", "area", "--from", "a@0"}},
		{"merge from uppercase", "demo-7", "note", []string{"merge", "--into", "area", "--from", "A@1"}},
		{"merge from into", "demo-7", "note", []string{"merge", "--into", "area", "--from", "area@1"}},
		{"merge from twice", "demo-7", "note", []string{"merge", "--into", "area", "--from", "a@1", "--from", "a@2"}},
		{"merge 21 from", "demo-7", "note", twentyOne[2:]},
		{"merge base zero", "demo-7", "note", []string{"merge", "--into", "area", "--base", "0", "--from", "a@1"}},
		{"merge empty stdin", "demo-7", "", []string{"merge", "--into", "area", "--from", "a@1"}},
		{"restore without base", "demo-7", "", []string{"restore", "--note", "a"}},
		{"restore outside a session", "", "", []string{"restore", "--note", "a", "--base", "1"}},
		{"confirm base not a number", "demo-7", "", []string{"confirm", "--note", "a", "--base", "x"}},
		{"confirm without note", "demo-7", "", []string{"confirm", "--base", "1"}},
		{"garden-report outside a session", "", "summary: x\n", []string{"garden-report"}},
		{"garden-report empty", "demo-7", "\n", []string{"garden-report"}},
		{"garden-report over the cap", "demo-7", strings.Repeat("a", domain.LadoGardenReportMaxBytes+1), []string{"garden-report"}},
		{"garden-report flag", "demo-7", "summary: x\n", []string{"garden-report", "--project", "x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AO_SESSION_ID", tc.session)
			cfg := setConfigEnv(t)
			srv, capture := ladoServer(t, http.StatusOK, `{}`)
			writeRunFileFor(t, cfg, srv)
			args := append([]string{"lado", "knowledge"}, tc.args...)
			_, _, err := executeCLI(t, Deps{In: strings.NewReader(tc.in), ProcessAlive: func(int) bool { return true }}, args...)
			if code := ExitCode(err); code != 2 {
				t.Fatalf("exit code = %d (err %v), want 2", code, err)
			}
			if capture.hits != 0 {
				t.Fatalf("the daemon was called: %s", capture.body)
			}
		})
	}
}

// A refusal comes back as the daemon's envelope, with a runtime exit code.
func TestLadoKnowledgeGardenCommandsShowTheDaemonsRefusal(t *testing.T) {
	cases := []struct {
		name, code, message string
		in                  string
		args                []string
	}{
		{"archive over the cap", "LADO_KNOWLEDGE_GARDEN_LIMIT", "This gardener run reached its cap of 50 changes.", "why", []string{"archive", "--note", "a", "--base", "1"}},
		{"merge of a changed note", "LADO_KNOWLEDGE_CHANGED", "part-a-map is at revision 3 now.", "note", []string{"merge", "--into", "area", "--from", "part-a-map@2"}},
		{"restore over a note", "LADO_KNOWLEDGE_EXISTS", "a is in the notes.", "", []string{"restore", "--note", "a", "--base", "1"}},
		{"confirm in a workspace", "LADO_KNOWLEDGE_UNCHECKABLE", "LADO cannot compare this project's notes.", "", []string{"confirm", "--note", "a", "--base", "1"}},
		{"report after the run", "LADO_KNOWLEDGE_GARDEN_CLOSED", "The run has ended.", "summary: x\n", []string{"garden-report"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AO_SESSION_ID", "demo-7")
			cfg := setConfigEnv(t)
			srv, _ := ladoServer(t, http.StatusConflict, `{"code":"`+tc.code+`","message":"`+tc.message+`","requestId":"req-1"}`)
			writeRunFileFor(t, cfg, srv)
			_, _, err := executeCLI(t, Deps{In: strings.NewReader(tc.in), ProcessAlive: func(int) bool { return true }},
				append([]string{"lado", "knowledge"}, tc.args...)...)
			if err == nil {
				t.Fatal("a refusal succeeded")
			}
			for _, want := range []string{tc.message, "(" + tc.code + ")", "[request req-1]"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q lacks %q", err, want)
				}
			}
			if code := ExitCode(err); code != 1 {
				t.Fatalf("exit code = %d, want 1", code)
			}
		})
	}
}

// Each command's help shows the grammar the instructions and the hook use.
func TestLadoKnowledgeGardenCommandsHelpShowsTheGrammar(t *testing.T) {
	for _, cmd := range domain.LadoKnowledgeCommands {
		out, _, err := executeCLI(t, Deps{}, "lado", "knowledge", string(cmd), "--help")
		if err != nil {
			t.Fatalf("%s --help: %v", cmd, err)
		}
		if cmd != domain.LadoKnowledgeCommandWrite && !strings.Contains(out, domain.LadoKnowledgeCommandUsage(cmd)) {
			t.Errorf("%s help lacks %q:\n%s", cmd, domain.LadoKnowledgeCommandUsage(cmd), out)
		}
	}
}
