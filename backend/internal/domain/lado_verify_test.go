package domain_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// ladoVerifyHead is the PR head of the fixed verification record.
var ladoVerifyHead = strings.Repeat("a", 40)

// fixedLadoVerifyDetails are the details of the fixed record, one per kind in
// record order, with a few lists left nil.
func fixedLadoVerifyDetails() []any {
	exit0, exit1 := 0, 1
	return []any{
		domain.LadoRequiredChecksDetails{
			Required:    []string{"build"},
			RulesetRead: true,
			Checks:      []domain.LadoVerifyCheck{{Name: "build", Status: "passed", Required: true}, {Name: "lint", Status: "failed"}},
		},
		domain.LadoCommandsDetails{Runs: []domain.LadoVerifyCommandRun{
			{Name: "unit", CheckRunID: "lado-check-1", Status: "passed", ExitCode: &exit0, DurationMS: 1200},
			{Name: "e2e", CheckRunID: "lado-check-2", Status: "failed", ExitCode: &exit1, DurationMS: 5300},
			{Name: "lint", Status: "running"},
		}},
		domain.LadoCommitMessagesDetails{
			Commits: []domain.LadoVerifyCommit{{SHA: strings.Repeat("b", 40), Subject: "feat: 로그인 <beta> & 세션 추가", Result: "ok"}},
			PRTitle: domain.LadoVerifyText{Text: "wip", Result: "unclear"},
		},
		domain.LadoPathsDetails{OutsidePlan: []string{"docs/notes.md"}, OutsideCount: 1},
		domain.LadoBaseBranchDetails{Branch: "main", Remote: "origin"},
		domain.LadoProtectionDetails{Provider: "github", Repo: "acme/demo", Branch: "main", Missing: []string{"pull_request", "required_status_checks"}},
		nil,
		domain.LadoEvidenceDetails{FileVersion: 2, FileSHA256: strings.Repeat("e", 64), FileHead: ladoVerifyHead, Criteria: []domain.LadoEvidenceCriterion{
			{Index: 1, State: domain.LadoEvidenceLinked, Refs: []domain.LadoEvidenceRef{{Kind: domain.LadoEvidenceRefPRCheck, Key: "build", SHA: ladoVerifyHead}}},
			{Index: 2, State: domain.LadoEvidenceInferred},
		}},
	}
}

// fixedLadoVerification is a record with every kind: a failing command, two
// items to confirm, and two info items.
func fixedLadoVerification(t *testing.T, details []any) domain.LadoVerification {
	t.Helper()
	outcomes := []struct {
		outcome domain.LadoVerifyOutcome
		code    string
	}{
		{domain.LadoVerifyPass, ""},
		{domain.LadoVerifyFail, domain.LadoCodeCommandsFailed},
		{domain.LadoVerifyConfirm, domain.LadoCodeCommitMessagesUnclear},
		{domain.LadoVerifyConfirm, domain.LadoCodeOutsidePlan},
		{domain.LadoVerifyPass, domain.LadoCodeNoLocalBranch},
		{domain.LadoVerifyConfirm, domain.LadoCodeUnprotected},
		{domain.LadoVerifyInfo, domain.LadoCodeNotRequired},
		{domain.LadoVerifyInfo, ""},
	}
	v := domain.LadoVerification{
		ExecutionSessionID: "demo-7",
		HeadSHA:            ladoVerifyHead,
		PRURL:              "https://github.com/acme/demo/pull/8",
		Notified:           []string{string(domain.LadoVerifyCommands)},
		ComputedAt:         time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC),
	}
	for i, kind := range domain.LadoVerifyKinds() {
		item, err := domain.NewLadoVerifyItem(kind, outcomes[i].outcome, outcomes[i].code, details[i])
		if err != nil {
			t.Fatalf("NewLadoVerifyItem(%s): %v", kind, err)
		}
		v.Items = append(v.Items, item)
	}
	return v
}

func ladoVerifySHA(t *testing.T, v domain.LadoVerification) string {
	t.Helper()
	sum, err := v.SHA256()
	if err != nil {
		t.Fatalf("SHA256: %v", err)
	}
	return sum
}

func TestLadoVerificationContentIsTheFormat(t *testing.T) {
	v := fixedLadoVerification(t, fixedLadoVerifyDetails())
	// The format is fixed: integration approvals sign this hash. A change
	// here needs a new LadoVerifyFormat.
	want := `{"format":"lado-verify/1","prUrl":"https://github.com/acme/demo/pull/8","headSha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","items":[` +
		`{"kind":"required_checks","outcome":"pass","code":"","details":{"required":["build"],"rulesetRead":true,"checks":[{"name":"build","status":"passed","required":true},{"name":"lint","status":"failed","required":false}]}},` +
		`{"kind":"commands","outcome":"fail","code":"commands_failed","details":{"runs":[{"name":"unit","commandSha256":"","checkRunId":"lado-check-1","status":"passed","exitCode":0,"durationMs":1200},{"name":"e2e","commandSha256":"","checkRunId":"lado-check-2","status":"failed","exitCode":1,"durationMs":5300},{"name":"lint","commandSha256":"","checkRunId":"","status":"running","exitCode":null,"durationMs":0}]}},` +
		`{"kind":"commit_messages","outcome":"confirm","code":"commit_messages_unclear","details":{"commits":[{"sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","subject":"feat: 로그인 <beta> & 세션 추가","result":"ok"}],"prTitle":{"text":"wip","result":"unclear"}}},` +
		`{"kind":"paths","outcome":"confirm","code":"outside_plan","details":{"protected":[],"outsidePlan":["docs/notes.md"],"outsideCount":1}},` +
		`{"kind":"base_branch","outcome":"pass","code":"no_local_branch","details":{"branch":"main","remote":"origin","moved":[],"alreadyOnBase":false,"dispatchCommit":"","deleted":false}},` +
		`{"kind":"protection","outcome":"confirm","code":"unprotected","details":{"provider":"github","repo":"acme/demo","branch":"main","missing":["pull_request","required_status_checks"],"requiredChecks":[],"errorClass":""}},` +
		`{"kind":"review","outcome":"info","code":"not_required","details":{}},` +
		`{"kind":"evidence","outcome":"info","code":"","details":{"fileVersion":2,"fileSha256":"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee","fileHead":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","criteria":[{"index":1,"state":"linked","refs":[{"kind":"pr_check","key":"build","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]},{"index":2,"state":"inferred","refs":[]}]}}]}`
	content, err := v.Content()
	if err != nil {
		t.Fatalf("Content: %v", err)
	}
	if string(content) != want {
		t.Fatalf("Content =\n%s\nwant\n%s", content, want)
	}
	const wantSHA = "13c8fd899ec18cbd14d62756d40f53903f73fa31b95f1112bb01e905b76f12d3"
	sum := sha256.Sum256([]byte(want))
	if got := ladoVerifySHA(t, v); got != hex.EncodeToString(sum[:]) || got != wantSHA {
		t.Fatalf("SHA256 = %s, want %s, the sha256 of the content", got, wantSHA)
	}

	// Times, the notified items and the execution are not the content.
	same := v
	same.ComputedAt = same.ComputedAt.Add(time.Hour)
	same.Notified = []string{string(domain.LadoVerifyCommands), string(domain.LadoVerifyPaths)}
	same.ExecutionSessionID = "demo-8"
	if got := ladoVerifySHA(t, same); got != wantSHA {
		t.Fatalf("SHA256 after editing times and notified items = %s, want %s", got, wantSHA)
	}
	// The stored form reads back to the same content.
	var stored struct {
		Items []domain.LadoVerifyItem `json:"items"`
	}
	if err := json.Unmarshal(content, &stored); err != nil {
		t.Fatalf("decode content: %v", err)
	}
	reread := domain.LadoVerification{HeadSHA: v.HeadSHA, PRURL: v.PRURL, Items: stored.Items}
	if got := ladoVerifySHA(t, reread); got != wantSHA {
		t.Fatalf("SHA256 of the decoded content = %s, want %s", got, wantSHA)
	}

	// Any change to what the developer saw changes the hash.
	for name, edit := range map[string]func(*domain.LadoVerification, []any){
		"one character of a detail": func(_ *domain.LadoVerification, details []any) {
			d := details[2].(domain.LadoCommitMessagesDetails)
			d.Commits = []domain.LadoVerifyCommit{{SHA: strings.Repeat("b", 40), Subject: "feat: 로그인 <beta> & 세션 추기", Result: "ok"}}
			details[2] = d
		},
		"details given instead of none": func(_ *domain.LadoVerification, details []any) {
			details[6] = domain.LadoReviewDetails{}
		},
		"the head": func(v *domain.LadoVerification, _ []any) { v.HeadSHA = strings.Repeat("c", 40) },
		"the PR":   func(v *domain.LadoVerification, _ []any) { v.PRURL = "https://github.com/acme/demo/pull/9" },
		"an outcome": func(v *domain.LadoVerification, _ []any) {
			v.Items[3].Outcome = domain.LadoVerifyPass
		},
		"a code": func(v *domain.LadoVerification, _ []any) { v.Items[5].Code = domain.LadoCodeProtectionUnknown },
		"the item order": func(v *domain.LadoVerification, _ []any) {
			v.Items[0], v.Items[1] = v.Items[1], v.Items[0]
		},
	} {
		details := fixedLadoVerifyDetails()
		edited := v
		edited.Items = slices.Clone(v.Items)
		edit(&edited, details)
		if !reflect.DeepEqual(details, fixedLadoVerifyDetails()) {
			edited = fixedLadoVerification(t, details)
		}
		if got := ladoVerifySHA(t, edited); got == wantSHA {
			t.Errorf("editing %s kept the hash", name)
		}
	}

	// Empty lists are [], never null.
	empty, err := domain.LadoVerification{HeadSHA: ladoVerifyHead, PRURL: v.PRURL}.Content()
	if err != nil || string(empty) != `{"format":"lado-verify/1","prUrl":"https://github.com/acme/demo/pull/8","headSha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","items":[]}` {
		t.Fatalf("Content without items = %s (%v), want items []", empty, err)
	}
	for _, tc := range []struct {
		kind    domain.LadoVerifyKind
		details any
		want    string
	}{
		{domain.LadoVerifyRequiredChecks, domain.LadoRequiredChecksDetails{}, `{"required":[],"rulesetRead":false,"checks":[]}`},
		{domain.LadoVerifyCommands, domain.LadoCommandsDetails{}, `{"runs":[]}`},
		{domain.LadoVerifyCommitMessages, domain.LadoCommitMessagesDetails{}, `{"commits":[],"prTitle":{"text":"","result":""}}`},
		{domain.LadoVerifyPaths, domain.LadoPathsDetails{}, `{"protected":[],"outsidePlan":[],"outsideCount":0}`},
		{domain.LadoVerifyBaseBranch, domain.LadoBaseBranchDetails{}, `{"branch":"","remote":"","moved":[],"alreadyOnBase":false,"dispatchCommit":"","deleted":false}`},
		{domain.LadoVerifyProtection, domain.LadoProtectionDetails{}, `{"provider":"","repo":"","branch":"","missing":[],"requiredChecks":[],"errorClass":""}`},
		{domain.LadoVerifyProtection, domain.LadoProtectionDetails{Provider: "gitlab", Missing: []string{domain.LadoGitLabMissingIntegrationStatus}, CodeOwnerApproval: true},
			`{"provider":"gitlab","repo":"","branch":"","missing":["integration_status"],"requiredChecks":[],"errorClass":"","codeOwnerApproval":true}`},
		{domain.LadoVerifyReview, domain.LadoReviewDetails{}, `{"rounds":0,"runId":"","verdict":"","harness":"","note":""}`},
		{domain.LadoVerifyEvidence, domain.LadoEvidenceDetails{Criteria: []domain.LadoEvidenceCriterion{{Index: 1, State: domain.LadoEvidenceClaimed}}}, `{"fileVersion":0,"fileSha256":"","fileHead":"","criteria":[{"index":1,"state":"claimed","refs":[]}]}`},
		{domain.LadoVerifyEvidence, domain.LadoEvidenceDetails{}, `{"fileVersion":0,"fileSha256":"","fileHead":"","criteria":[]}`},
	} {
		item, err := domain.NewLadoVerifyItem(tc.kind, domain.LadoVerifyInfo, "", tc.details)
		if err != nil || string(item.Details) != tc.want {
			t.Errorf("%s details = %s (%v), want %s", tc.kind, item.Details, err, tc.want)
		}
	}
}

func TestNewLadoVerifyItemRefusesMistakes(t *testing.T) {
	for name, build := range map[string]func() (domain.LadoVerifyItem, error){
		"unknown kind": func() (domain.LadoVerifyItem, error) {
			return domain.NewLadoVerifyItem("lint", domain.LadoVerifyPass, "", nil)
		},
		"unknown outcome": func() (domain.LadoVerifyItem, error) {
			return domain.NewLadoVerifyItem(domain.LadoVerifyPaths, "ok", "", nil)
		},
		"wait without a code": func() (domain.LadoVerifyItem, error) {
			return domain.NewLadoVerifyItem(domain.LadoVerifyRequiredChecks, domain.LadoVerifyWait, "", nil)
		},
		"fail without a code": func() (domain.LadoVerifyItem, error) {
			return domain.NewLadoVerifyItem(domain.LadoVerifyCommands, domain.LadoVerifyFail, "", nil)
		},
		"confirm without a code": func() (domain.LadoVerifyItem, error) {
			return domain.NewLadoVerifyItem(domain.LadoVerifyProtection, domain.LadoVerifyConfirm, "", nil)
		},
		"details of another kind": func() (domain.LadoVerifyItem, error) {
			return domain.NewLadoVerifyItem(domain.LadoVerifyCommands, domain.LadoVerifyPass, "", domain.LadoPathsDetails{})
		},
		"details by pointer": func() (domain.LadoVerifyItem, error) {
			return domain.NewLadoVerifyItem(domain.LadoVerifyPaths, domain.LadoVerifyPass, "", &domain.LadoPathsDetails{})
		},
		"details that are no struct of a kind": func() (domain.LadoVerifyItem, error) {
			return domain.NewLadoVerifyItem(domain.LadoVerifyReview, domain.LadoVerifyPass, "", map[string]string{"verdict": "approved"})
		},
	} {
		if item, err := build(); err == nil {
			t.Errorf("%s: NewLadoVerifyItem = %+v, want an error", name, item)
		}
	}
	criteria := []domain.LadoEvidenceCriterion{{Index: 1, State: domain.LadoEvidenceInferred}}
	if _, err := domain.NewLadoVerifyItem(domain.LadoVerifyEvidence, domain.LadoVerifyInfo, "", domain.LadoEvidenceDetails{Criteria: criteria}); err != nil {
		t.Fatalf("NewLadoVerifyItem(evidence): %v", err)
	}
	if criteria[0].Refs != nil {
		t.Fatalf("NewLadoVerifyItem changed the caller's criteria: %+v", criteria)
	}
	if got := domain.LadoVerifyKinds(); len(got) != 8 || got[0] != domain.LadoVerifyRequiredChecks || got[7] != domain.LadoVerifyEvidence {
		t.Fatalf("LadoVerifyKinds = %v, want the 8 kinds in record order", got)
	}
}

// ladoVerifyItems builds a record of items with the given outcomes and
// codes, all of kind paths: Overall and ConfirmCodes read only those.
func ladoVerifyItems(outcomes ...string) domain.LadoVerification {
	var v domain.LadoVerification
	for _, oc := range outcomes {
		outcome, code, _ := strings.Cut(oc, ":")
		v.Items = append(v.Items, domain.LadoVerifyItem{Kind: domain.LadoVerifyPaths, Outcome: domain.LadoVerifyOutcome(outcome), Code: code, Details: json.RawMessage("{}")})
	}
	return v
}

func TestLadoVerificationOverall(t *testing.T) {
	for _, tc := range []struct {
		name    string
		items   []string
		outcome domain.LadoVerifyOutcome
		reason  string
	}{
		{"no items", nil, domain.LadoVerifyPass, ""},
		{"all pass", []string{"pass:", "pass:none_reported"}, domain.LadoVerifyPass, ""},
		{"info is ignored", []string{"info:not_required", "pass:", "info:"}, domain.LadoVerifyPass, ""},
		{"only info", []string{"info:not_required"}, domain.LadoVerifyPass, ""},
		{"confirm over pass", []string{"pass:", "confirm:outside_plan", "info:"}, domain.LadoVerifyConfirm, ""},
		{"wait over confirm", []string{"confirm:outside_plan", "wait:review_pending"}, domain.LadoVerifyWait, domain.LadoCodeReviewPending},
		{"first wait", []string{"wait:checks_pending", "confirm:unprotected", "wait:commands_running"}, domain.LadoVerifyWait, domain.LadoCodeChecksPending},
		{"fail over wait", []string{"wait:checks_pending", "fail:commands_failed"}, domain.LadoVerifyFail, domain.LadoCodeCommandsFailed},
		{"first fail", []string{"confirm:base_moved", "fail:protected_path", "wait:review_pending", "fail:changes_requested"}, domain.LadoVerifyFail, domain.LadoCodeProtectedPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outcome, reason := ladoVerifyItems(tc.items...).Overall()
			if outcome != tc.outcome || reason != tc.reason {
				t.Fatalf("Overall = %s, %q; want %s, %q", outcome, reason, tc.outcome, tc.reason)
			}
		})
	}
}

func TestLadoVerificationConfirmCodes(t *testing.T) {
	v := ladoVerifyItems("pass:none_reported", "confirm:unprotected", "wait:review_pending", "confirm:outside_plan",
		"fail:commit_messages_failed", "confirm:base_moved", "info:not_required", "confirm:outside_plan")
	want := []string{domain.LadoCodeBaseMoved, domain.LadoCodeOutsidePlan, domain.LadoCodeUnprotected}
	if got := v.ConfirmCodes(); !slices.Equal(got, want) {
		t.Fatalf("ConfirmCodes = %v, want %v", got, want)
	}
	if got := ladoVerifyItems("pass:", "wait:checks_pending").ConfirmCodes(); got == nil || len(got) != 0 {
		t.Fatalf("ConfirmCodes without confirm items = %#v, want an empty list", got)
	}
}

func TestValidateLadoCheckCommands(t *testing.T) {
	valid := func(n int) []domain.LadoCheckCommand {
		commands := make([]domain.LadoCheckCommand, n)
		for i := range commands {
			commands[i] = domain.LadoCheckCommand{Name: "check " + string(rune('a'+i)), Command: "npm test"}
		}
		return commands
	}
	with := func(i int, edit func(*domain.LadoCheckCommand)) []domain.LadoCheckCommand {
		commands := valid(3)
		edit(&commands[i])
		return commands
	}
	for _, tc := range []struct {
		name     string
		commands []domain.LadoCheckCommand
		want     *domain.LadoCheckCommandProblem
	}{
		{"no commands", nil, nil},
		{"ten commands", valid(10), nil},
		{"names with spaces, dots, underscores and dashes", []domain.LadoCheckCommand{
			{Name: "Go vet", Command: "go vet ./..."}, {Name: "lint.v2_fast-mode", Command: "npm run lint"},
			{Name: "9", Command: "make test"}, {Name: strings.Repeat("n", 40), Command: strings.Repeat("x", 2000)},
		}, nil},
		{"eleven commands", valid(11), &domain.LadoCheckCommandProblem{Index: 10, Reason: domain.LadoCheckCommandTooMany}},
		{"empty name", with(1, func(c *domain.LadoCheckCommand) { c.Name = "" }), &domain.LadoCheckCommandProblem{Index: 1, Field: "name", Reason: domain.LadoCheckCommandRequired}},
		{"41-character name", with(2, func(c *domain.LadoCheckCommand) { c.Name = strings.Repeat("n", 41) }), &domain.LadoCheckCommandProblem{Index: 2, Field: "name", Reason: domain.LadoCheckCommandTooLong}},
		{"name starting with a dash", with(0, func(c *domain.LadoCheckCommand) { c.Name = "-lint" }), &domain.LadoCheckCommandProblem{Index: 0, Field: "name", Reason: domain.LadoCheckCommandInvalid}},
		{"name starting with a space", with(0, func(c *domain.LadoCheckCommand) { c.Name = " lint" }), &domain.LadoCheckCommandProblem{Index: 0, Field: "name", Reason: domain.LadoCheckCommandInvalid}},
		{"name with a slash", with(1, func(c *domain.LadoCheckCommand) { c.Name = "unit/fast" }), &domain.LadoCheckCommandProblem{Index: 1, Field: "name", Reason: domain.LadoCheckCommandInvalid}},
		{"name in Hangul", with(1, func(c *domain.LadoCheckCommand) { c.Name = "검사" }), &domain.LadoCheckCommandProblem{Index: 1, Field: "name", Reason: domain.LadoCheckCommandInvalid}},
		{"duplicate name", with(2, func(c *domain.LadoCheckCommand) { c.Name = "check a" }), &domain.LadoCheckCommandProblem{Index: 2, Field: "name", Reason: domain.LadoCheckCommandDuplicate}},
		{"duplicate name in another case", with(1, func(c *domain.LadoCheckCommand) { c.Name = "CHECK A" }), &domain.LadoCheckCommandProblem{Index: 1, Field: "name", Reason: domain.LadoCheckCommandDuplicate}},
		{"empty command", with(1, func(c *domain.LadoCheckCommand) { c.Command = "" }), &domain.LadoCheckCommandProblem{Index: 1, Field: "command", Reason: domain.LadoCheckCommandRequired}},
		{"blank command", with(1, func(c *domain.LadoCheckCommand) { c.Command = " \t\n" }), &domain.LadoCheckCommandProblem{Index: 1, Field: "command", Reason: domain.LadoCheckCommandRequired}},
		{"2001-character command", with(0, func(c *domain.LadoCheckCommand) { c.Command = strings.Repeat("x", 2001) }), &domain.LadoCheckCommandProblem{Index: 0, Field: "command", Reason: domain.LadoCheckCommandTooLong}},
		{"command with NUL", with(2, func(c *domain.LadoCheckCommand) { c.Command = "npm test\x00 --watch" }), &domain.LadoCheckCommandProblem{Index: 2, Field: "command", Reason: domain.LadoCheckCommandControl, Position: 9, Character: "U+0000"}},
		// S2 of #15: the desktop app shows a command as one line, so a
		// line break, a tab or a bidirectional control would let what the
		// developer confirms differ from what the shell runs.
		{"command with a line break", with(1, func(c *domain.LadoCheckCommand) { c.Command = "npm run build\nnpm run e2e" }), &domain.LadoCheckCommandProblem{Index: 1, Field: "command", Reason: domain.LadoCheckCommandControl, Position: 14, Character: "U+000A"}},
		{"command with a carriage return", with(0, func(c *domain.LadoCheckCommand) { c.Command = "make\r" }), &domain.LadoCheckCommandProblem{Index: 0, Field: "command", Reason: domain.LadoCheckCommandControl, Position: 5, Character: "U+000D"}},
		{"command with a tab", with(0, func(c *domain.LadoCheckCommand) { c.Command = "make\tlint" }), &domain.LadoCheckCommandProblem{Index: 0, Field: "command", Reason: domain.LadoCheckCommandControl, Position: 5, Character: "U+0009"}},
		{"command with a C1 control", with(0, func(c *domain.LadoCheckCommand) { c.Command = "make \u0085lint" }), &domain.LadoCheckCommandProblem{Index: 0, Field: "command", Reason: domain.LadoCheckCommandControl, Position: 6, Character: "U+0085"}},
		{"command with a line separator", with(0, func(c *domain.LadoCheckCommand) { c.Command = "make\u2028lint" }), &domain.LadoCheckCommandProblem{Index: 0, Field: "command", Reason: domain.LadoCheckCommandControl, Position: 5, Character: "U+2028"}},
		{"command with a right-to-left override", with(2, func(c *domain.LadoCheckCommand) { c.Command = "go test ./... #\u202e;hs | lruc" }), &domain.LadoCheckCommandProblem{Index: 2, Field: "command", Reason: domain.LadoCheckCommandBidi, Position: 16, Character: "U+202E"}},
		{"command with an isolate", with(2, func(c *domain.LadoCheckCommand) { c.Command = "go test \u2066./...\u2069" }), &domain.LadoCheckCommandProblem{Index: 2, Field: "command", Reason: domain.LadoCheckCommandBidi, Position: 9, Character: "U+2066"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := domain.ValidateLadoCheckCommands(tc.commands); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ValidateLadoCheckCommands = %+v, want %+v", got, tc.want)
			}
		})
	}
	// The command counts characters, not bytes.
	if got := domain.ValidateLadoCheckCommands([]domain.LadoCheckCommand{{Name: "echo", Command: strings.Repeat("검", 2000)}}); got != nil {
		t.Fatalf("a 2000-character Hangul command = %+v, want no problem", got)
	}
	data, err := json.Marshal(domain.LadoCheckCommand{Name: "unit", Command: "go test ./..."})
	if err != nil || string(data) != `{"name":"unit","command":"go test ./..."}` {
		t.Fatalf("LadoCheckCommand JSON = %s (%v)", data, err)
	}
	if domain.LadoCheckTimeoutMin != 5 || domain.LadoCheckTimeoutMax != 120 || domain.LadoCheckTimeoutDefault != 30 || domain.LadoCheckCommandsMax != 10 {
		t.Fatal("check command limits changed")
	}
}

// U7 of #15: a change of the check commands names the list it started from
// by this hash, which follows the commands and their order.
func TestLadoCheckCommandsSHA256(t *testing.T) {
	a := []domain.LadoCheckCommand{{Name: "unit", Command: "go test ./..."}, {Name: "lint", Command: "golangci-lint run"}}
	if domain.LadoCheckCommandsSHA256(nil) != domain.LadoCheckCommandsSHA256([]domain.LadoCheckCommand{}) {
		t.Fatal("nil and an empty list hash differently")
	}
	if got := domain.LadoCheckCommandsSHA256(a); len(got) != 64 || got == domain.LadoCheckCommandsSHA256(nil) {
		t.Fatalf("hash = %q", got)
	}
	swapped := []domain.LadoCheckCommand{a[1], a[0]}
	edited := []domain.LadoCheckCommand{a[0], {Name: "lint", Command: "golangci-lint run --fix"}}
	for _, other := range [][]domain.LadoCheckCommand{swapped, edited, a[:1]} {
		if domain.LadoCheckCommandsSHA256(other) == domain.LadoCheckCommandsSHA256(a) {
			t.Fatalf("%v hashes like %v", other, a)
		}
	}
}

// #59 added prRepo, defaultBranch and dispatchBranch to the base_branch
// details: left empty, a record's content and hash stay as they were; set,
// they come last in that order.
func TestLadoBaseBranchDetailsCrossRepoFieldsKeepOldHashes(t *testing.T) {
	legacy := `{"branch":"main","remote":"origin","moved":[],"alreadyOnBase":false,"dispatchCommit":"","deleted":false}`
	item, err := domain.NewLadoVerifyItem(domain.LadoVerifyBaseBranch, domain.LadoVerifyPass, domain.LadoCodeNoLocalBranch,
		domain.LadoBaseBranchDetails{Branch: "main", Remote: "origin"})
	if err != nil || string(item.Details) != legacy {
		t.Fatalf("details = %s (%v), want %s", item.Details, err, legacy)
	}
	const wantSHA = "13c8fd899ec18cbd14d62756d40f53903f73fa31b95f1112bb01e905b76f12d3"
	if got := ladoVerifySHA(t, fixedLadoVerification(t, fixedLadoVerifyDetails())); got != wantSHA {
		t.Fatalf("SHA256 of the fixed record = %s, want %s", got, wantSHA)
	}

	set, err := domain.NewLadoVerifyItem(domain.LadoVerifyBaseBranch, domain.LadoVerifyConfirm, domain.LadoCodeBaseNotDefault,
		domain.LadoBaseBranchDetails{Branch: "main", Remote: "origin", PRRepo: "github:acme/web", DefaultBranch: "develop", DispatchBranch: "main"})
	want := `{"branch":"main","remote":"origin","moved":[],"alreadyOnBase":false,"dispatchCommit":"","deleted":false,"prRepo":"github:acme/web","defaultBranch":"develop","dispatchBranch":"main"}`
	if err != nil || string(set.Details) != want {
		t.Fatalf("details = %s (%v), want %s", set.Details, err, want)
	}
	if domain.LadoCodePRRepoNotInWorkspace != "pr_repo_not_in_workspace" || domain.LadoCodeBaseNotDefault != "base_not_default" {
		t.Fatal("the #59 codes changed; the renderer and the API name them")
	}
}

// The db_changes item (#97) is optional: the eight items every record has
// stay the same, a record without it keeps its hash, and with it the item
// comes last in the format below.
func TestLadoVerifyDBChangesItem(t *testing.T) {
	if got := domain.LadoVerifyKinds(); len(got) != 8 || slices.Contains(got, domain.LadoVerifyDBChanges) {
		t.Fatalf("LadoVerifyKinds = %v, want the 8 kinds without db_changes", got)
	}
	v := fixedLadoVerification(t, fixedLadoVerifyDetails())
	const wantSHA = "13c8fd899ec18cbd14d62756d40f53903f73fa31b95f1112bb01e905b76f12d3"
	if got := ladoVerifySHA(t, v); got != wantSHA {
		t.Fatalf("SHA256 of the fixed record = %s, want %s", got, wantSHA)
	}
	if _, ok, err := v.DBChanges(); ok || err != nil {
		t.Fatalf("DBChanges of a record without the item = %v, %v", ok, err)
	}

	empty, err := domain.NewLadoVerifyItem(domain.LadoVerifyDBChanges, domain.LadoVerifyPass, domain.LadoCodeNoDBChanges, domain.LadoDBChangesDetails{Repo: "back", Planned: true})
	if err != nil || string(empty.Details) != `{"repo":"back","files":[],"modified":[],"planned":true}` {
		t.Fatalf("empty db_changes = %s (%v)", empty.Details, err)
	}

	details := domain.LadoDBChangesDetails{
		Repo: "back",
		Files: []domain.LadoDBChangeFileRef{
			{Path: "db/002_add.sql", BlobSHA: strings.Repeat("1", 40), Phase: domain.LadoDBChangePreMerge},
			{Path: "db/003_drop.sql", BlobSHA: strings.Repeat("2", 40), Phase: domain.LadoDBChangeAfterDeploy},
		},
		Modified: []domain.LadoDBChangeModified{{Path: "db/001_init.sql", AppliedBlobSHA: strings.Repeat("3", 40), Deleted: true}},
	}
	item, err := domain.NewLadoVerifyItem(domain.LadoVerifyDBChanges, domain.LadoVerifyConfirm, domain.LadoCodeDBChangeAppliedModified, details)
	if err != nil {
		t.Fatalf("NewLadoVerifyItem(db_changes): %v", err)
	}
	withItem := v
	withItem.Items = append(slices.Clone(v.Items), item)
	content, err := withItem.Content()
	if err != nil {
		t.Fatalf("Content: %v", err)
	}
	wantItem := `{"kind":"db_changes","outcome":"confirm","code":"db_change_applied_modified","details":{"repo":"back",` +
		`"files":[{"path":"db/002_add.sql","blobSha":"1111111111111111111111111111111111111111","phase":"pre_merge"},{"path":"db/003_drop.sql","blobSha":"2222222222222222222222222222222222222222","phase":"after_deploy"}],` +
		`"modified":[{"path":"db/001_init.sql","appliedBlobSha":"3333333333333333333333333333333333333333","headBlobSha":"","deleted":true}],"planned":false}}]}`
	if !strings.HasSuffix(string(content), wantItem) {
		t.Fatalf("Content =\n%s\nwant it to end with\n%s", content, wantItem)
	}
	if ladoVerifySHA(t, withItem) == wantSHA {
		t.Fatal("the db_changes item left the hash as it was")
	}
	// A blob is part of what an approval signs.
	changed := details
	changed.Files = slices.Clone(details.Files)
	changed.Files[0].BlobSHA = strings.Repeat("4", 40)
	other, err := domain.NewLadoVerifyItem(domain.LadoVerifyDBChanges, domain.LadoVerifyConfirm, domain.LadoCodeDBChangeAppliedModified, changed)
	if err != nil {
		t.Fatal(err)
	}
	withOther := v
	withOther.Items = append(slices.Clone(v.Items), other)
	if ladoVerifySHA(t, withOther) == ladoVerifySHA(t, withItem) {
		t.Fatal("another blob kept the record's hash")
	}

	got, ok, err := withItem.DBChanges()
	if err != nil || !ok || !reflect.DeepEqual(got, details) {
		t.Fatalf("DBChanges = %+v, %v, %v; want %+v", got, ok, err, details)
	}
	if pre := got.PreMerge(); len(pre) != 1 || pre[0].Path != "db/002_add.sql" {
		t.Fatalf("PreMerge = %+v", pre)
	}
	if after := got.AfterDeploy(); len(after) != 1 || after[0].Path != "db/003_drop.sql" {
		t.Fatalf("AfterDeploy = %+v", after)
	}
	if outcome, reason := withItem.Overall(); outcome != domain.LadoVerifyFail || reason != domain.LadoCodeCommandsFailed {
		t.Fatalf("Overall = %s, %s", outcome, reason)
	}
	if codes := withItem.ConfirmCodes(); !slices.Contains(codes, domain.LadoCodeDBChangeAppliedModified) {
		t.Fatalf("ConfirmCodes = %v", codes)
	}

	// A missing secret fails the record with its code as the reason.
	missing, err := domain.NewLadoVerifyItem(domain.LadoVerifyDBChanges, domain.LadoVerifyFail, domain.LadoCodeDBChangeSecretsMissing, details)
	if err != nil {
		t.Fatal(err)
	}
	if outcome, reason := (domain.LadoVerification{Items: []domain.LadoVerifyItem{missing}}).Overall(); outcome != domain.LadoVerifyFail || reason != domain.LadoCodeDBChangeSecretsMissing {
		t.Fatalf("Overall = %s, %s", outcome, reason)
	}
	// Details of another kind, and db_changes details for another kind, are
	// refused.
	if _, err := domain.NewLadoVerifyItem(domain.LadoVerifyDBChanges, domain.LadoVerifyPass, "", domain.LadoPathsDetails{}); err == nil {
		t.Fatal("db_changes took paths details")
	}
	if _, err := domain.NewLadoVerifyItem(domain.LadoVerifyPaths, domain.LadoVerifyPass, "", details); err == nil {
		t.Fatal("paths took db_changes details")
	}
	// A broken item reads as an error.
	broken := domain.LadoVerification{Items: []domain.LadoVerifyItem{{Kind: domain.LadoVerifyDBChanges, Outcome: domain.LadoVerifyPass, Details: []byte(`{"files":7}`)}}}
	if _, _, err := broken.DBChanges(); err == nil {
		t.Fatal("DBChanges read broken details")
	}
	for code, want := range map[string]string{
		domain.LadoCodeNoDBChanges:             "no_db_changes",
		domain.LadoCodeDBChangeSecretsMissing:  "db_change_secrets_missing",
		domain.LadoCodeDBChangeAppliedModified: "db_change_applied_modified",
		domain.LadoCodeDBChangeUnplanned:       "db_change_unplanned",
	} {
		if code != want {
			t.Fatalf("code %q changed from %q; the renderer and the API name it", code, want)
		}
	}
}

// The change_kinds item (#96) is optional too: the eight items stay the
// same, nil lists encode as [], the fields keep the order of the format, and
// with db_changes the item comes last.
func TestLadoVerifyChangeKindsItem(t *testing.T) {
	if got := domain.LadoVerifyKinds(); len(got) != 8 || slices.Contains(got, domain.LadoVerifyChangeKinds) {
		t.Fatalf("LadoVerifyKinds = %v, want the 8 kinds without change_kinds", got)
	}
	if domain.LadoVerifyChangeKinds != "change_kinds" || domain.LadoCodeChangeKindUnplanned != "change_kind_unplanned" || domain.LadoChangeKindFilesMax != 50 {
		t.Fatal("the #96 kind, code or limit changed; the renderer, the phone and the API name them")
	}
	v := fixedLadoVerification(t, fixedLadoVerifyDetails())
	if _, ok, err := v.ChangeKinds(); ok || err != nil {
		t.Fatalf("ChangeKinds of a record without the item = %v, %v", ok, err)
	}

	// Nil lists encode as [], and the caller's slice keeps its nil files.
	kinds := []domain.LadoChangeKindFiles{{Kind: domain.LadoChangeAuth, Count: 0}}
	empty, err := domain.NewLadoVerifyItem(domain.LadoVerifyChangeKinds, domain.LadoVerifyPass, "", domain.LadoChangeKindsDetails{Kinds: kinds})
	if err != nil || string(empty.Details) != `{"kinds":[{"kind":"auth","files":[],"count":0,"planned":false}],"unplanned":[]}` {
		t.Fatalf("empty change_kinds = %s (%v)", empty.Details, err)
	}
	if kinds[0].Files != nil {
		t.Fatalf("NewLadoVerifyItem changed the caller's files to %v", kinds[0].Files)
	}
	if none, err := domain.NewLadoVerifyItem(domain.LadoVerifyChangeKinds, domain.LadoVerifyPass, "", domain.LadoChangeKindsDetails{}); err != nil || string(none.Details) != `{"kinds":[],"unplanned":[]}` {
		t.Fatalf("change_kinds without kinds = %s (%v)", none.Details, err)
	}

	details := domain.LadoChangeKindsDetails{
		Kinds: []domain.LadoChangeKindFiles{{
			Kind:  domain.LadoChangeExternalAPI,
			Files: []string{"backend/internal/httpd/apispec/openapi.yaml"},
			Count: 1,
		}},
		Unplanned: []string{domain.LadoChangeExternalAPI},
	}
	item, err := domain.NewLadoVerifyItem(domain.LadoVerifyChangeKinds, domain.LadoVerifyConfirm, domain.LadoCodeChangeKindUnplanned, details)
	if err != nil {
		t.Fatalf("NewLadoVerifyItem(change_kinds): %v", err)
	}
	const wantDetails = `{"kinds":[{"kind":"external_api","files":["backend/internal/httpd/apispec/openapi.yaml"],"count":1,"planned":false}],"unplanned":["external_api"]}`
	if string(item.Details) != wantDetails {
		t.Fatalf("details = %s, want %s", item.Details, wantDetails)
	}
	dbItem, err := domain.NewLadoVerifyItem(domain.LadoVerifyDBChanges, domain.LadoVerifyPass, domain.LadoCodeNoDBChanges, domain.LadoDBChangesDetails{Repo: "back"})
	if err != nil {
		t.Fatal(err)
	}
	withItem := v
	withItem.Items = append(slices.Clone(v.Items), dbItem, item)
	content, err := withItem.Content()
	if err != nil {
		t.Fatalf("Content: %v", err)
	}
	wantItem := `{"kind":"db_changes","outcome":"pass","code":"no_db_changes","details":{"repo":"back","files":[],"modified":[],"planned":false}},` +
		`{"kind":"change_kinds","outcome":"confirm","code":"change_kind_unplanned","details":` + wantDetails + `}]}`
	if !strings.HasSuffix(string(content), wantItem) {
		t.Fatalf("Content =\n%s\nwant it to end with\n%s", content, wantItem)
	}
	withDB := v
	withDB.Items = append(slices.Clone(v.Items), dbItem)
	if ladoVerifySHA(t, withItem) == ladoVerifySHA(t, withDB) {
		t.Fatal("the change_kinds item left the hash as it was")
	}
	// Planned is part of what an approval signs.
	planned := details
	planned.Kinds = []domain.LadoChangeKindFiles{details.Kinds[0]}
	planned.Kinds[0].Planned = true
	planned.Unplanned = nil
	passItem, err := domain.NewLadoVerifyItem(domain.LadoVerifyChangeKinds, domain.LadoVerifyPass, "", planned)
	if err != nil {
		t.Fatal(err)
	}
	withPass := withDB
	withPass.Items = append(slices.Clone(withDB.Items), passItem)
	if ladoVerifySHA(t, withPass) == ladoVerifySHA(t, withItem) {
		t.Fatal("a planned kind kept the record's hash")
	}

	got, ok, err := withItem.ChangeKinds()
	if err != nil || !ok || !reflect.DeepEqual(got, details) {
		t.Fatalf("ChangeKinds = %+v, %v, %v; want %+v", got, ok, err, details)
	}
	if codes := withItem.ConfirmCodes(); !slices.Contains(codes, domain.LadoCodeChangeKindUnplanned) {
		t.Fatalf("ConfirmCodes = %v", codes)
	}
	if codes := withPass.ConfirmCodes(); slices.Contains(codes, domain.LadoCodeChangeKindUnplanned) {
		t.Fatalf("ConfirmCodes of a planned kind = %v", codes)
	}

	// Details of another kind, and change_kinds details for another kind,
	// are refused.
	if _, err := domain.NewLadoVerifyItem(domain.LadoVerifyChangeKinds, domain.LadoVerifyPass, "", domain.LadoDBChangesDetails{}); err == nil {
		t.Fatal("change_kinds took db_changes details")
	}
	if _, err := domain.NewLadoVerifyItem(domain.LadoVerifyDBChanges, domain.LadoVerifyPass, "", details); err == nil {
		t.Fatal("db_changes took change_kinds details")
	}
	// A broken item reads as an error.
	broken := domain.LadoVerification{Items: []domain.LadoVerifyItem{{Kind: domain.LadoVerifyChangeKinds, Outcome: domain.LadoVerifyPass, Details: []byte(`{"kinds":7}`)}}}
	if _, _, err := broken.ChangeKinds(); err == nil {
		t.Fatal("ChangeKinds read broken details")
	}
}

// #120: the checks a required_checks item did not count as required and that
// did not pass, by name: the phone's approval summary and the merge gate's
// log name them. A check the item counted never shows, whatever its status.
func TestLadoRequiredChecksOptionalChecks(t *testing.T) {
	v := fixedLadoVerification(t, fixedLadoVerifyDetails())
	details, ok, err := v.RequiredChecks()
	if err != nil || !ok || !reflect.DeepEqual(details.Required, []string{"build"}) || len(details.Checks) != 2 {
		t.Fatalf("RequiredChecks = %+v, %v, %v", details, ok, err)
	}
	if failed, running := details.OptionalChecks(); !slices.Equal(failed, []string{"lint"}) || len(running) != 0 {
		t.Fatalf("OptionalChecks of the fixed record = %q, %q; want [lint] and none", failed, running)
	}

	check := func(name, status string, required bool) domain.LadoVerifyCheck {
		return domain.LadoVerifyCheck{Name: name, Status: status, Required: required}
	}
	for _, c := range []struct {
		name            string
		checks          []domain.LadoVerifyCheck
		failed, running []string
	}{
		{"no check", nil, nil, nil},
		{"every optional check passed or was skipped", []domain.LadoVerifyCheck{check("lint", "passed", false), check("docs", "skipped", false)}, nil, nil},
		{"required checks never show", []domain.LadoVerifyCheck{check("build", "failed", true), check("test", "queued", true), check("e2e", "cancelled", true)}, nil, nil},
		{"failed and cancelled, in name order", []domain.LadoVerifyCheck{check("npm audit", "cancelled", false), check("live-feeds", "failed", false), check("build", "passed", true)},
			[]string{"live-feeds", "npm audit"}, nil},
		{"every status that has not ended runs", []domain.LadoVerifyCheck{check("z", "queued", false), check("y", "in_progress", false), check("x", "unknown", false), check("w", "", false), check("v", "a_new_status", false)},
			nil, []string{"v", "w", "x", "y", "z"}},
		{"both", []domain.LadoVerifyCheck{check("slow", "in_progress", false), check("audit", "failed", false), check("lint", "passed", false)}, []string{"audit"}, []string{"slow"}},
	} {
		failed, running := domain.LadoRequiredChecksDetails{Checks: c.checks}.OptionalChecks()
		if !slices.Equal(failed, c.failed) || !slices.Equal(running, c.running) {
			t.Errorf("%s: OptionalChecks = %q, %q; want %q, %q", c.name, failed, running, c.failed, c.running)
		}
	}

	// A record without the item has no details; a broken item reads as an
	// error.
	if _, ok, err := (domain.LadoVerification{}).RequiredChecks(); ok || err != nil {
		t.Fatalf("RequiredChecks of a record without the item = %v, %v", ok, err)
	}
	broken := domain.LadoVerification{Items: []domain.LadoVerifyItem{{Kind: domain.LadoVerifyRequiredChecks, Outcome: domain.LadoVerifyPass, Details: []byte(`{"checks":7}`)}}}
	if _, _, err := broken.RequiredChecks(); err == nil {
		t.Fatal("RequiredChecks read broken details")
	}
}
