package domain_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

func noteErrorField(t *testing.T, err error) string {
	t.Helper()
	var ne *domain.LadoKnowledgeNoteError
	if !errors.As(err, &ne) {
		t.Fatalf("err = %v, want a note error", err)
	}
	return ne.Field
}

func TestValidateLadoKnowledgeArchiveReason(t *testing.T) {
	for in, want := range map[string]string{
		"x":                      "x",
		"  근거 파일이 사라졌다.\n":       "근거 파일이 사라졌다.",
		"첫 줄\n둘째 줄":              "첫 줄\n둘째 줄",
		"a\r\nb":                 "a\nb",
		strings.Repeat("가", 500): strings.Repeat("가", 500),
	} {
		got, err := domain.ValidateLadoKnowledgeArchiveReason(in)
		if err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", in, got, err, want)
		}
	}
	for name, bad := range map[string]string{
		"empty":     "",
		"blank":     " \n\t",
		"too long":  strings.Repeat("가", 501),
		"two paras": "a\n\nb",
		"blank ws":  "a\n  \nb",
		"control":   "a\x00b",
		"not utf8":  "a\xffb",
		"secret":    "token ghp_" + strings.Repeat("A1", 18),
	} {
		_, err := domain.ValidateLadoKnowledgeArchiveReason(bad)
		if field := noteErrorField(t, err); field != "reason" {
			t.Errorf("%s: field = %q", name, field)
		}
	}
}

func TestLadoKnowledgeArchiveFile(t *testing.T) {
	if got := domain.LadoKnowledgeArchiveFile("area-map", 12); got != "area-map.r12.md" {
		t.Fatalf("file = %s", got)
	}
}

func TestParseLadoKnowledgeRevisionRef(t *testing.T) {
	got, err := domain.ParseLadoKnowledgeRevisionRef("part-a@12")
	if err != nil || got != (domain.LadoKnowledgeRevisionRef{Slug: "part-a", Revision: 12}) || got.String() != "part-a@12" {
		t.Fatalf("ref = %+v, %v", got, err)
	}
	for _, bad := range []string{"", "a", "a@", "@1", "a@0", "a@01", "A@1", "a@1@2", "a@-1", "a@1234567890"} {
		if _, err := domain.ParseLadoKnowledgeRevisionRef(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestValidateLadoKnowledgeMerge(t *testing.T) {
	refs := func(n int) []domain.LadoKnowledgeRevisionRef {
		var out []domain.LadoKnowledgeRevisionRef
		for i := range n {
			out = append(out, domain.LadoKnowledgeRevisionRef{Slug: fmt.Sprintf("n-%d", i), Revision: 1})
		}
		return out
	}
	for _, n := range []int{1, domain.LadoKnowledgeMergeMaxFrom} {
		if err := domain.ValidateLadoKnowledgeMerge("into", refs(n)); err != nil {
			t.Errorf("%d from: %v", n, err)
		}
	}
	cases := map[string]struct {
		into  string
		from  []domain.LadoKnowledgeRevisionRef
		field string
	}{
		"bad into":  {"Into", refs(1), "into"},
		"none":      {"into", nil, "from"},
		"too many":  {"into", refs(domain.LadoKnowledgeMergeMaxFrom + 1), "from"},
		"bad slug":  {"into", []domain.LadoKnowledgeRevisionRef{{Slug: "-x", Revision: 1}}, "from[0]"},
		"zero rev":  {"into", []domain.LadoKnowledgeRevisionRef{{Slug: "x", Revision: 0}}, "from[0]"},
		"into self": {"x", []domain.LadoKnowledgeRevisionRef{{Slug: "a", Revision: 1}, {Slug: "x", Revision: 1}}, "from[1]"},
		"twice":     {"into", []domain.LadoKnowledgeRevisionRef{{Slug: "a", Revision: 1}, {Slug: "a", Revision: 2}}, "from[1]"},
	}
	for name, c := range cases {
		if field := noteErrorField(t, domain.ValidateLadoKnowledgeMerge(c.into, c.from)); field != c.field {
			t.Errorf("%s: field = %q, want %q", name, field, c.field)
		}
	}
}

func TestLadoKnowledgeGardenSettings(t *testing.T) {
	d := domain.DefaultLadoKnowledgeGardenSettings()
	want := domain.LadoKnowledgeGardenSettings{Enabled: true, NoteRatio: 80, StaleCount: 30, IndexOverflow: true, MaxChanges: 50, MinIntervalHours: 24}
	if d != want {
		t.Fatalf("defaults = %+v", d)
	}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if d.NoteThreshold() != 400 || d.MinInterval() != 24*time.Hour {
		t.Fatalf("threshold %d, interval %v", d.NoteThreshold(), d.MinInterval())
	}
	if s := (domain.LadoKnowledgeGardenSettings{NoteRatio: 51}); s.NoteThreshold() != 255 {
		t.Fatalf("51%% threshold = %d", s.NoteThreshold())
	}

	edges := []struct {
		field  string
		set    func(*domain.LadoKnowledgeGardenSettings, int)
		lo, hi int
	}{
		{"noteRatio", func(s *domain.LadoKnowledgeGardenSettings, v int) { s.NoteRatio = v }, 50, 100},
		{"staleCount", func(s *domain.LadoKnowledgeGardenSettings, v int) { s.StaleCount = v }, 1, 500},
		{"maxChanges", func(s *domain.LadoKnowledgeGardenSettings, v int) { s.MaxChanges = v }, 10, 200},
		{"minIntervalHours", func(s *domain.LadoKnowledgeGardenSettings, v int) { s.MinIntervalHours = v }, 1, 168},
	}
	for _, e := range edges {
		for _, v := range []int{e.lo, e.hi} {
			s := d
			e.set(&s, v)
			if err := s.Validate(); err != nil {
				t.Errorf("%s = %d: %v", e.field, v, err)
			}
		}
		for _, v := range []int{e.lo - 1, e.hi + 1} {
			s := d
			e.set(&s, v)
			if field := noteErrorField(t, s.Validate()); field != e.field {
				t.Errorf("%s = %d: field %q", e.field, v, field)
			}
		}
	}

	var partial domain.LadoKnowledgeGardenSettings
	if err := json.Unmarshal([]byte(`{"enabled":false,"maxChanges":20}`), &partial); err != nil {
		t.Fatal(err)
	}
	if partial.Enabled || partial.MaxChanges != 20 || partial.NoteRatio != 80 || !partial.IndexOverflow || partial.MinIntervalHours != 24 {
		t.Fatalf("partial = %+v", partial)
	}
	data, _ := json.Marshal(d)
	var back domain.LadoKnowledgeGardenSettings
	if err := json.Unmarshal(data, &back); err != nil || back != d {
		t.Fatalf("round trip = %+v, %v", back, err)
	}
}

func TestParseLadoKnowledgeGardenReport(t *testing.T) {
	r, err := domain.ParseLadoKnowledgeGardenReport([]byte(`summary: "  지도 노트 둘을 합쳤다.  "
changes:
  - note: a-map
    action: merge
    into: area-map
    reason: 같은 영역
  - note: area-map
    action: update
  - note: b
    action: keep
`))
	if err != nil {
		t.Fatal(err)
	}
	if r.Summary != "지도 노트 둘을 합쳤다." || len(r.Changes) != 3 || r.Changes[0] != (domain.LadoKnowledgeGardenReportChange{Note: "a-map", Action: domain.LadoGardenMerge, Into: "area-map", Reason: "같은 영역"}) {
		t.Fatalf("report = %+v", r)
	}
	if r, err := domain.ParseLadoKnowledgeGardenReport([]byte("summary: 바꿀 것이 없다\n")); err != nil || len(r.Changes) != 0 {
		t.Fatalf("summary only = %+v, %v", r, err)
	}

	change := func(i int) string {
		return fmt.Sprintf("  - note: n-%d\n    action: keep\n    reason: %s\n", i, strings.Repeat("가", 300))
	}
	var full strings.Builder
	full.WriteString("summary: " + strings.Repeat("나", 300) + "\nchanges:\n")
	for i := range domain.LadoGardenReportMaxChanges {
		full.WriteString(change(i))
	}
	// 200 changes with 300-character reasons pass 64 KiB; the largest report
	// that passes has shorter reasons.
	if full.Len() <= domain.LadoGardenReportMaxBytes {
		t.Fatalf("expected the long report over the byte cap, %d bytes", full.Len())
	}
	if _, err := domain.ParseLadoKnowledgeGardenReport([]byte(full.String())); noteErrorField(t, err) != "" {
		t.Fatalf("over the byte cap: %v", err)
	}
	var most strings.Builder
	most.WriteString("summary: " + strings.Repeat("나", 300) + "\nchanges:\n")
	for i := range domain.LadoGardenReportMaxChanges {
		fmt.Fprintf(&most, "  - note: n-%d\n    action: keep\n    reason: %s\n", i, strings.Repeat("x", 250))
	}
	if most.Len() > domain.LadoGardenReportMaxBytes {
		t.Fatalf("largest report is %d bytes", most.Len())
	}
	if _, err := domain.ParseLadoKnowledgeGardenReport([]byte(most.String())); err != nil {
		t.Fatalf("largest report: %v", err)
	}

	var tooMany strings.Builder
	tooMany.WriteString("summary: s\nchanges:\n")
	for i := range domain.LadoGardenReportMaxChanges + 1 {
		fmt.Fprintf(&tooMany, "  - {note: n-%d, action: keep}\n", i)
	}
	cases := map[string]struct{ content, field string }{
		"no summary":    {"changes: []\n", "summary"},
		"long summary":  {"summary: " + strings.Repeat("가", 301) + "\n", "summary"},
		"too many":      {tooMany.String(), "changes"},
		"bad note":      {"summary: s\nchanges:\n  - {note: A, action: keep}\n", "changes[0].note"},
		"bad action":    {"summary: s\nchanges:\n  - {note: a, action: delete}\n", "changes[0].action"},
		"merge no into": {"summary: s\nchanges:\n  - {note: a, action: merge}\n", "changes[0].into"},
		"merge self":    {"summary: s\nchanges:\n  - {note: a, action: merge, into: a}\n", "changes[0].into"},
		"into on keep":  {"summary: s\nchanges:\n  - {note: a, action: keep, into: b}\n", "changes[0].into"},
		"long reason":   {"summary: s\nchanges:\n  - {note: a, action: keep, reason: " + strings.Repeat("가", 301) + "}\n", "changes[0].reason"},
		"unknown field": {"summary: s\nnotes: []\n", ""},
		"not yaml":      {"summary: [\n", ""},
		"not utf8":      {"summary: \xff\n", ""},
		"secret":        {"summary: glpat-" + strings.Repeat("c", 20) + "\n", ""},
	}
	for name, c := range cases {
		_, err := domain.ParseLadoKnowledgeGardenReport([]byte(c.content))
		if field := noteErrorField(t, err); field != c.field {
			t.Errorf("%s: field = %q (%v), want %q", name, field, err, c.field)
		}
	}
}

func TestLadoGardenerClientRequestID(t *testing.T) {
	id := domain.LadoGardenerClientRequestID("my-project", "run-1", 2)
	if id != "lado:garden/my-project/run-1/2" {
		t.Fatalf("id = %s", id)
	}
	project, run, attempt, ok := domain.ParseLadoGardenerClientRequestID(id)
	if !ok || project != "my-project" || run != "run-1" || attempt != 2 {
		t.Fatalf("parsed = %s %s %d %v", project, run, attempt, ok)
	}
	if !domain.IsLadoGardenerClientRequestID(id) || !domain.IsLadoReadOnlyClientRequestID(id) {
		t.Fatal("gardener id not read-only")
	}
	if _, ok := domain.ParseLadoRunClientRequestID(id); ok {
		t.Fatal("a gardener id parsed as an execution")
	}
	if domain.IsLadoRunClientRequestID(id) {
		t.Fatal("a gardener id is an execution worker's")
	}
	for _, bad := range []string{
		"lado:garden/p/r/0", "lado:garden/p/r/01", "lado:garden/p/r", "lado:garden//r/1", "lado:garden/p//1",
		"lado:garden/p/r/1/2", "lado:garden/-p/r/1", "lado:garden/p/r/x", "lado:plan/r/design/1", "lado:e/a/1", "garden/p/r/1",
	} {
		if domain.IsLadoGardenerClientRequestID(bad) {
			t.Errorf("%s parsed as a gardener", bad)
		}
	}
	// Nothing under the gardener prefix reads as an execution, three fields
	// or two included.
	for _, s := range []string{"lado:garden/p/1", "lado:garden/1", "lado:garden/a/b/1"} {
		if _, ok := domain.ParseLadoRunClientRequestID(s); ok {
			t.Errorf("%s parsed as an execution", s)
		}
	}

	plan := domain.LadoPlanWorkerClientRequestID("lado-plan-1", domain.LadoPlanRoleDesigner, 1)
	if !domain.IsLadoReadOnlyClientRequestID(plan) || domain.IsLadoGardenerClientRequestID(plan) {
		t.Fatal("plan worker id")
	}
	runID := domain.LadoRunClientRequestID(domain.LadoRunRequest{Entry: "lado-queue-1", Role: domain.LadoRolePart, Part: "a", Attempt: 1})
	if domain.IsLadoReadOnlyClientRequestID(runID) {
		t.Fatal("an execution id is read-only")
	}

	hash := domain.LadoGardenerHash(id)
	if len(hash) != 64 || hash == domain.LadoPlanWorkerHash(id) || hash == domain.LadoGardenerHash(id+"x") || hash != domain.LadoGardenerHash(id) {
		t.Fatalf("hash = %s", hash)
	}
	if domain.LadoKnowledgeGardenerEnv != "AO_LADO_KNOWLEDGE_GARDENER" {
		t.Fatal(domain.LadoKnowledgeGardenerEnv)
	}
}

func TestLadoKnowledgeCommandExamplesMatchTheirHeads(t *testing.T) {
	heads := domain.LadoKnowledgeCommandHeads()
	if len(heads) != len(domain.LadoKnowledgeCommands) {
		t.Fatalf("%d heads for %d commands", len(heads), len(domain.LadoKnowledgeCommands))
	}
	for i, cmd := range domain.LadoKnowledgeCommands {
		if heads[i].Command != cmd {
			t.Errorf("head %d is %s, want %s", i, heads[i].Command, cmd)
		}
		example := domain.LadoKnowledgeCommandExample(cmd)
		if example == "" || domain.LadoKnowledgeCommandUsage(cmd) == "" {
			t.Errorf("%s has no example or usage", cmd)
			continue
		}
		if !strings.HasPrefix(example, "ao lado knowledge "+string(cmd)+" ") && example != "ao lado knowledge "+string(cmd) &&
			!strings.HasPrefix(example, "ao lado knowledge "+string(cmd)+" <<") {
			t.Errorf("%s example starts %q", cmd, example)
		}
		for _, other := range domain.LadoKnowledgeCommands {
			ok, err := domain.LadoKnowledgeCommandMatches(other, example)
			if err != nil {
				t.Fatal(err)
			}
			if ok != (other == cmd) {
				t.Errorf("%s example matches %s: %v", cmd, other, ok)
			}
		}
		if heads[i].HereDocument != strings.Contains(example, "\n") {
			t.Errorf("%s: here-document %v, example %q", cmd, heads[i].HereDocument, example)
		}
		if heads[i].HereDocument && !strings.HasSuffix(example, "\n"+domain.LadoKnowledgeHeredocDelimiter) {
			t.Errorf("%s example does not end with the delimiter", cmd)
		}
	}
	if domain.LadoKnowledgeCommandExample("delete") != "" || domain.LadoKnowledgeCommandUsage("delete") != "" {
		t.Fatal("unknown command has an example")
	}
	if _, err := domain.LadoKnowledgeCommandMatches("delete", "x"); !errors.Is(err, domain.ErrLadoKnowledgeUnknownCommand) {
		t.Fatalf("unknown command err = %v", err)
	}

	// The report example is a report LADO takes.
	report := domain.LadoKnowledgeCommandExample(domain.LadoKnowledgeCommandGardenReport)
	body := report[strings.Index(report, "\n")+1 : strings.LastIndex(report, "\n")]
	if _, err := domain.ParseLadoKnowledgeGardenReport([]byte(body)); err != nil {
		t.Fatalf("report example: %v", err)
	}
}

func TestLadoKnowledgeCommandGrammar(t *testing.T) {
	end := "\nbody\nEOF"
	cases := []struct {
		cmd     domain.LadoKnowledgeCommand
		command string
		want    bool
	}{
		{domain.LadoKnowledgeCommandWrite, "ao lado knowledge write --note a <<'EOF'" + end, true},
		{domain.LadoKnowledgeCommandWrite, "ao lado knowledge write --note a --base 3 <<'EOF'" + end, true},
		{domain.LadoKnowledgeCommandWrite, "ao lado knowledge write --base 3 --note a <<'EOF'" + end, false},
		{domain.LadoKnowledgeCommandWrite, "ao lado knowledge write --note a <<EOF" + end, false},
		{domain.LadoKnowledgeCommandArchive, "ao lado knowledge archive --note a --base 1 <<'EOF'" + end, true},
		{domain.LadoKnowledgeCommandArchive, "ao lado knowledge archive --note a --base 1 --superseded-by b <<'EOF'" + end, true},
		{domain.LadoKnowledgeCommandArchive, "ao lado knowledge archive --note a <<'EOF'" + end, false},
		{domain.LadoKnowledgeCommandArchive, "ao lado knowledge archive --note a --superseded-by b --base 1 <<'EOF'" + end, false},
		{domain.LadoKnowledgeCommandArchive, "ao lado knowledge archive --note a --base 0 <<'EOF'" + end, false},
		{domain.LadoKnowledgeCommandMerge, "ao lado knowledge merge --into a --from b@1 <<'EOF'" + end, true},
		{domain.LadoKnowledgeCommandMerge, "ao lado knowledge merge --into a --base 2 --from b@1 --from c@3 <<'EOF'" + end, true},
		{domain.LadoKnowledgeCommandMerge, "ao lado knowledge merge --into a <<'EOF'" + end, false},
		{domain.LadoKnowledgeCommandMerge, "ao lado knowledge merge --from b@1 --into a <<'EOF'" + end, false},
		{domain.LadoKnowledgeCommandMerge, "ao lado knowledge merge --into a --from b <<'EOF'" + end, false},
		{domain.LadoKnowledgeCommandMerge, "ao lado knowledge merge --into a" + strings.Repeat(" --from b@1", 20) + " <<'EOF'" + end, true},
		{domain.LadoKnowledgeCommandMerge, "ao lado knowledge merge --into a" + strings.Repeat(" --from b@1", 21) + " <<'EOF'" + end, false},
		{domain.LadoKnowledgeCommandRestore, "ao lado knowledge restore --note a --base 7", true},
		{domain.LadoKnowledgeCommandRestore, "ao lado knowledge restore --note a", false},
		{domain.LadoKnowledgeCommandRestore, "ao lado knowledge restore --note a --base 7; rm -rf x", false},
		{domain.LadoKnowledgeCommandRestore, "ao lado knowledge restore --note a --base 7 && ls", false},
		{domain.LadoKnowledgeCommandConfirm, "ao lado knowledge confirm --note a --base 7", true},
		{domain.LadoKnowledgeCommandConfirm, "ao lado knowledge confirm --note a --base 7 2>&1", false},
		{domain.LadoKnowledgeCommandConfirm, "ao lado knowledge confirm --note a --base 7\n", false},
		{domain.LadoKnowledgeCommandGardenReport, "ao lado knowledge garden-report <<'EOF'" + end, true},
		{domain.LadoKnowledgeCommandGardenReport, "ao lado knowledge garden-report --x <<'EOF'" + end, false},
		// The delimiter line comes once, last, and a carriage return is refused.
		{domain.LadoKnowledgeCommandWrite, "ao lado knowledge write --note a <<'EOF'\nbody\nEOF\nrm -rf x", false},
		{domain.LadoKnowledgeCommandWrite, "ao lado knowledge write --note a <<'EOF'\nEOF\nrm x\nEOF", false},
		{domain.LadoKnowledgeCommandWrite, "ao lado knowledge write --note a <<'EOF'\r\nbody\r\nEOF", false},
		{domain.LadoKnowledgeCommandWrite, "ao lado knowledge write --note a <<'EOF'", false},
		{domain.LadoKnowledgeCommandWrite, "ao lado knowledge write --note a <<'EOF' > /tmp/x\nbody\nEOF", false},
	}
	for _, c := range cases {
		got, err := domain.LadoKnowledgeCommandMatches(c.cmd, c.command)
		if err != nil || got != c.want {
			t.Errorf("%s %q = %v, %v; want %v", c.cmd, c.command, got, err, c.want)
		}
	}
}
