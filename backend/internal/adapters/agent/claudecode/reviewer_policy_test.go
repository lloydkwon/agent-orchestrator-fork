package claudecode

import "testing"

func TestReviewerSubmitCommandAllowed(t *testing.T) {
	post := func(body string) string {
		return `printf '%s' '{"event":"COMMENT","body":"` + body + `"}' | ` +
			`gh api --method POST repos/acme/app/pulls/12/reviews --input - --jq '.id'`
	}
	submit := func(session string) string {
		return `printf '%s' 'ok' | ao review submit --session ` + session + ` --run run-1 --verdict approved --body -`
	}
	// LADO fork (#104): GitLab 지시문의 묶음 제출. args 는 --session 뒤의 인자다.
	const batchJSON = `'{ "reviews": [ { "runId": "run-1", "verdict": "approved", "body": "it'\''s fine" } ] }'`
	batch := func(session, args string) string {
		return `printf '%s' ` + batchJSON + ` | ao review submit --session ` + session + ` ` + args
	}
	batchHeredoc := func(session, args, body string) string {
		return `ao review submit --session ` + session + ` ` + args + " <<'AO_REVIEW_EOF'\n" + body + "AO_REVIEW_EOF"
	}
	tests := []struct {
		name    string
		command string
		worker  string
		want    bool
	}{
		{"review POST", post("looks good"), "w-1", true},
		{"apostrophe escaped as '\\''", post(`it'\''s fine`), "w-1", true},
		{"apostrophe escaped as '\"'\"'", post(`it'"'"'s fine`), "w-1", true},
		{"command substitution between quotes", post(`x'"$(id)"'y`), "w-1", false},
		{"unescaped apostrophe", post(`it's fine`), "w-1", false},
		{"chained command", post("ok") + "; touch pwned", "w-1", false},
		{"submit for the worker", submit("w-1"), "w-1", true},
		{"submit for another worker", submit("w-2"), "w-1", false},
		{"submit for a dotted worker id", submit("acme.dev-2"), "acme.dev-2", true},
		{"submit for a dotted prefix of the worker", submit("acme.dev"), "acme.dev-2", false},
		{"submit with a trailing dot", submit("acme."), "acme.", false},
		{"launch without a worker", post("ok"), "", false},
		// LADO fork (#104): --reviews - 는 이 워커의 표준 입력 묶음만 받는다.
		{"batch pipe for the worker", batch("w-1", "--reviews -"), "w-1", true},
		{"batch heredoc for the worker", batchHeredoc("w-1", "--reviews -", "{ \"reviews\": [ { \"body\": \"it's $(fine)\" } ] }\n"), "w-1", true},
		{"batch pipe for a dotted worker id", batch("acme.dev-2", "--reviews -"), "acme.dev-2", true},
		{"batch pipe for another worker", batch("w-2", "--reviews -"), "w-1", false},
		{"batch heredoc for another worker", batchHeredoc("w-2", "--reviews -", "{}\n"), "w-1", false},
		{"batch from a file path", `ao review submit --session w-1 --reviews /tmp/r.json`, "w-1", false},
		{"batch pipe naming a file path", batch("w-1", "--reviews /tmp/r.json"), "w-1", false},
		{"batch with a file redirect", `ao review submit --session w-1 --reviews - < /tmp/r.json`, "w-1", false},
		{"batch pipe with a file redirect", batch("w-1", "--reviews - < /tmp/r.json"), "w-1", false},
		{"batch with --run after", batch("w-1", "--reviews - --run run-1"), "w-1", false},
		{"batch with --verdict after", batch("w-1", "--reviews - --verdict approved"), "w-1", false},
		{"batch with --body after", batch("w-1", "--reviews - --body -"), "w-1", false},
		{"batch with --review-id after", batch("w-1", "--reviews - --review-id 42"), "w-1", false},
		{"single-run flags then batch", batch("w-1", "--run run-1 --verdict approved --body - --reviews -"), "w-1", false},
		{"batch heredoc with --run after", batchHeredoc("w-1", "--reviews - --run run-1", "{}\n"), "w-1", false},
		{"batch with an equals sign", batch("w-1", "--reviews=-"), "w-1", false},
		{"batch with command substitution after the operand", `printf '%s' '{}'$(id) | ao review submit --session w-1 --reviews -`, "w-1", false},
		{"batch with a chained command", batch("w-1", "--reviews -") + "; touch pwned", "w-1", false},
		{"batch heredoc body ends early then runs a command", batchHeredoc("w-1", "--reviews -", "{}\nAO_REVIEW_EOF\ntouch pwned\n"), "w-1", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ReviewerSubmitCommandAllowed(tt.command, tt.worker); got != tt.want {
				t.Fatalf("ReviewerSubmitCommandAllowed(%q) = %v, want %v", tt.command, got, tt.want)
			}
		})
	}
}
