package ladoverify

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

// changeKindsTestPatterns are patterns as the plan review settings hold
// them, one or two a kind, with a data_deletion pattern the item never reads
// (D4 of #96).
func changeKindsTestPatterns() map[string][]string {
	return map[string][]string{
		domain.LadoChangeDBSchema:     {"**/migrations*/**", "**/*.sql"},
		domain.LadoChangeExternalAPI:  {"**/openapi*", "**/apispec/**"},
		domain.LadoChangeAuth:         {"**/auth/**", "**/*auth*"},
		domain.LadoChangeDataDeletion: {"**/*.go"},
	}
}

func changeKindsDetailsOf(t *testing.T, record domain.LadoVerification) domain.LadoChangeKindsDetails {
	t.Helper()
	details, ok, err := record.ChangeKinds()
	if err != nil || !ok {
		t.Fatalf("ChangeKinds = %v, %v; want the item (items %+v)", ok, err, record.Items)
	}
	return details
}

// #96: the item lists each kind's changed paths in LadoChangeKinds order, in
// byte order, once, at most LadoChangeKindFilesMax with the count of all; a
// kind the plan does not declare needs confirming; no match leaves no item.
func TestEvaluateChangeKinds(t *testing.T) {
	patterns := changeKindsTestPatterns()
	if _, ok, err := EvaluateChangeKinds(ChangeKindsInput{Changed: []string{"src/login.go", "README.md"}, Patterns: patterns}); ok || err != nil {
		t.Fatalf("no matching path = %v, %v; want no item", ok, err)
	}
	// Patterns match with case, as the plan review's: OAuthCallback is not
	// an "*auth*" path.
	if _, ok, _ := EvaluateChangeKinds(ChangeKindsInput{Changed: []string{"web/OAuthCallback.tsx"}, Patterns: patterns}); ok {
		t.Fatal("OAuthCallback.tsx matched **/*auth*")
	}

	item, ok, err := EvaluateChangeKinds(ChangeKindsInput{
		Changed: []string{
			"src/auth/session.go", "api/openapi.yaml", "db/002_b.sql", "Db/001_a.sql", "src/auth/session.go",
			"backend/internal/httpd/apispec/openapi.yaml", "src/login.go",
		},
		Patterns: patterns,
		Declared: []string{domain.LadoChangeExternalAPI},
	})
	if err != nil || !ok {
		t.Fatalf("EvaluateChangeKinds = %v, %v", ok, err)
	}
	if item.Kind != domain.LadoVerifyChangeKinds || item.Outcome != domain.LadoVerifyConfirm || item.Code != domain.LadoCodeChangeKindUnplanned {
		t.Fatalf("item = %s %s %s, want change_kinds confirm change_kind_unplanned", item.Kind, item.Outcome, item.Code)
	}
	var details domain.LadoChangeKindsDetails
	if err := json.Unmarshal(item.Details, &details); err != nil {
		t.Fatal(err)
	}
	want := domain.LadoChangeKindsDetails{
		Kinds: []domain.LadoChangeKindFiles{
			{Kind: domain.LadoChangeDBSchema, Files: []string{"Db/001_a.sql", "db/002_b.sql"}, Count: 2},
			{Kind: domain.LadoChangeExternalAPI, Files: []string{"api/openapi.yaml", "backend/internal/httpd/apispec/openapi.yaml"}, Count: 2, Planned: true},
			{Kind: domain.LadoChangeAuth, Files: []string{"src/auth/session.go"}, Count: 1},
		},
		Unplanned: []string{domain.LadoChangeDBSchema, domain.LadoChangeAuth},
	}
	if !reflect.DeepEqual(details, want) {
		t.Fatalf("details = %+v\nwant %+v", details, want)
	}

	// Only declared kinds: a pass without a code.
	item, ok, err = EvaluateChangeKinds(ChangeKindsInput{Changed: []string{"api/openapi.yaml"}, Patterns: patterns, Declared: []string{domain.LadoChangeExternalAPI}})
	if err != nil || !ok || item.Outcome != domain.LadoVerifyPass || item.Code != "" {
		t.Fatalf("declared kind = %+v, %v, %v; want a pass without a code", item, ok, err)
	}

	// Many paths of one kind: the first 50 in byte order and the count.
	var many []string
	for i := 73; i > 0; i-- {
		many = append(many, fmt.Sprintf("src/auth/f%03d.go", i))
	}
	item, _, err = EvaluateChangeKinds(ChangeKindsInput{Changed: many, Patterns: patterns})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(item.Details, &details); err != nil {
		t.Fatal(err)
	}
	if got := details.Kinds; len(got) != 1 || got[0].Count != 73 || len(got[0].Files) != domain.LadoChangeKindFilesMax ||
		got[0].Files[0] != "src/auth/f001.go" || got[0].Files[49] != "src/auth/f050.go" {
		t.Fatalf("kinds of 73 auth paths = %+v; want f001..f050 and count 73", got)
	}

	// data_deletion's patterns are not read (D4): a Go file alone leaves no
	// item, and no kind lists data_deletion.
	if _, ok, _ := EvaluateChangeKinds(ChangeKindsInput{Changed: []string{"src/login.go"}, Patterns: patterns}); ok {
		t.Fatal("a data_deletion pattern made a change_kinds item")
	}

	// D5: a db_schema the db_changes item asks about stays listed, not
	// planned, and does not make this item confirm.
	item, _, err = EvaluateChangeKinds(ChangeKindsInput{Changed: []string{"db/001_a.sql"}, Patterns: patterns, DBUnplanned: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(item.Details, &details); err != nil {
		t.Fatal(err)
	}
	if item.Outcome != domain.LadoVerifyPass || len(details.Unplanned) != 0 || len(details.Kinds) != 1 ||
		details.Kinds[0].Kind != domain.LadoChangeDBSchema || details.Kinds[0].Planned {
		t.Fatalf("db_schema left to db_changes = %s %+v; want a pass listing db_schema not planned", item.Outcome, details)
	}
}

// #96: with patterns that match, the record ends with db_changes and then
// change_kinds; without a match it has no such item and keeps the hash it
// had before the item existed (no patterns stand for the code before #96).
func TestChangeKindsItemComesLastOnlyWhenAPathMatches(t *testing.T) {
	f := newVerifyFixture(t)
	db := newFakeDBChanges(t)
	f.svc.SetDBChanges(db)
	exec := f.addExecution("1", verifyHead1)
	f.git.setBranch(verifyHead1, nil, []string{"src/login.go"})
	f.tick()
	before := f.record(exec.SessionID, verifyHead1)
	sum := verifySHA(t, before)

	f.store.setReviewPatterns(changeKindsTestPatterns(), nil)
	f.clock.advance(time.Minute)
	f.tick()
	unmatched := f.record(exec.SessionID, verifyHead1)
	if _, has, _ := unmatched.ChangeKinds(); has || len(unmatched.Items) != len(before.Items) || verifySHA(t, unmatched) != sum {
		t.Fatalf("record without a matching path = %d items, hash %s; want %d items and hash %s", len(unmatched.Items), verifySHA(t, unmatched), len(before.Items), sum)
	}

	f.git.setBranch(verifyHead1, nil, []string{"src/login.go", "backend/internal/httpd/apispec/openapi.yaml"})
	f.clock.advance(time.Minute)
	f.tick()
	matched := f.record(exec.SessionID, verifyHead1)
	n := len(matched.Items)
	if n != len(domain.LadoVerifyKinds())+2 || matched.Items[n-2].Kind != domain.LadoVerifyDBChanges || matched.Items[n-1].Kind != domain.LadoVerifyChangeKinds {
		t.Fatalf("items = %v; want the eight, db_changes, change_kinds", verifyKinds(matched))
	}
	details := changeKindsDetailsOf(t, matched)
	want := []domain.LadoChangeKindFiles{{Kind: domain.LadoChangeExternalAPI, Files: []string{"backend/internal/httpd/apispec/openapi.yaml"}, Count: 1}}
	if !reflect.DeepEqual(details.Kinds, want) || !slices.Equal(details.Unplanned, []string{domain.LadoChangeExternalAPI}) {
		t.Fatalf("details = %+v; want the API file, unplanned", details)
	}
	if verifySHA(t, matched) == sum {
		t.Fatal("the change_kinds item left the record's hash as it was")
	}
}

func verifyKinds(record domain.LadoVerification) []domain.LadoVerifyKind {
	kinds := make([]domain.LadoVerifyKind, len(record.Items))
	for i, item := range record.Items {
		kinds[i] = item.Kind
	}
	return kinds
}

// #96: a kind the plan's change_kinds lacks is a code the approval must
// acknowledge, also for a plan that went ahead without a review (affected
// paths "**", no change_kinds); a declared kind only lists its files.
func TestChangeKindsUnplannedNeedsConfirming(t *testing.T) {
	f := newApproveFixture(t)
	f.store.setReviewPatterns(changeKindsTestPatterns(), nil)
	changed := []string{"src/login.go", "src/auth/token.go"}

	undeclared := f.add("1", verifyHead1)
	f.git.setBranch(verifyHead1, nil, changed)
	preview := f.preview(undeclared)
	if item := verifyItemOf(t, preview.Verification, domain.LadoVerifyChangeKinds); item.Outcome != domain.LadoVerifyConfirm || item.Code != domain.LadoCodeChangeKindUnplanned {
		t.Fatalf("undeclared auth = %s %s, want confirm change_kind_unplanned", item.Outcome, item.Code)
	}
	if !slices.Contains(preview.Verification.ConfirmCodes(), domain.LadoCodeChangeKindUnplanned) || !slices.Contains(preview.Confirm, domain.LadoCodeChangeKindUnplanned) {
		t.Fatalf("confirm codes = %v, want change_kind_unplanned among them", preview.Confirm)
	}
	without := slices.DeleteFunc(slices.Clone(preview.Confirm), func(code string) bool { return code == domain.LadoCodeChangeKindUnplanned })
	_, err := f.approve(undeclared, preview.SHA256, without, "nonce-unacknowledged")
	requireAPIError(t, err, apierr.KindInvalid, "LADO_INTEGRATION_ACK_MISMATCH")

	declared := f.add("2", verifyHead2)
	f.reads.updatePlan(declared.PlanRevisionID, func(plan *domain.LadoPlan) { plan.ChangeKinds = []string{domain.LadoChangeAuth} })
	f.git.setBranch(verifyHead2, nil, changed)
	preview = f.preview(declared)
	if item := verifyItemOf(t, preview.Verification, domain.LadoVerifyChangeKinds); item.Outcome != domain.LadoVerifyPass || item.Code != "" {
		t.Fatalf("declared auth = %s %s, want a pass", item.Outcome, item.Code)
	}
	if slices.Contains(preview.Confirm, domain.LadoCodeChangeKindUnplanned) {
		t.Fatalf("confirm codes of a declared kind = %v", preview.Confirm)
	}
	if details := changeKindsDetailsOf(t, preview.Verification); len(details.Kinds) != 1 || !details.Kinds[0].Planned || len(details.Unplanned) != 0 {
		t.Fatalf("declared details = %+v", details)
	}

	direct := f.add("3", verifyHead3)
	f.reads.updatePlan(direct.PlanRevisionID, func(plan *domain.LadoPlan) { plan.AffectedPaths, plan.ChangeKinds = []string{"**"}, nil })
	f.git.setBranch(verifyHead3, nil, changed)
	preview = f.preview(direct)
	if !slices.Contains(preview.Confirm, domain.LadoCodeChangeKindUnplanned) || slices.Contains(preview.Confirm, domain.LadoCodeOutsidePlan) {
		t.Fatalf("confirm codes of a direct plan = %v, want change_kind_unplanned without outside_plan", preview.Confirm)
	}
}

// D5 of #96: when the db_changes item asks about the SQL already
// (db_change_unplanned), change_kinds lists db_schema as not planned without
// asking again, so a head that changes only SQL has one code for it. With
// another db_changes outcome change_kinds asks itself.
func TestChangeKindsLeavesDBSchemaToDBChanges(t *testing.T) {
	f := newApproveFixture(t)
	f.store.setReviewPatterns(changeKindsTestPatterns(), nil)
	db := newFakeDBChanges(t)
	unplanned, err := domain.NewLadoVerifyItem(domain.LadoVerifyDBChanges, domain.LadoVerifyConfirm, domain.LadoCodeDBChangeUnplanned,
		domain.LadoDBChangesDetails{Files: []domain.LadoDBChangeFileRef{dbChangesTestFile}})
	if err != nil {
		t.Fatal(err)
	}
	db.set(func(f *fakeDBChanges) { f.item = unplanned })
	f.svc.SetDBChanges(db)
	exec := f.add("1", verifyHead1)
	f.reads.updatePlan(exec.PlanRevisionID, func(plan *domain.LadoPlan) { plan.AffectedPaths = []string{"**"} })
	f.git.setBranch(verifyHead1, nil, []string{dbChangesTestFile.Path})

	preview := f.preview(exec)
	item := verifyItemOf(t, preview.Verification, domain.LadoVerifyChangeKinds)
	details := changeKindsDetailsOf(t, preview.Verification)
	want := domain.LadoChangeKindsDetails{Kinds: []domain.LadoChangeKindFiles{{Kind: domain.LadoChangeDBSchema, Files: []string{dbChangesTestFile.Path}, Count: 1}}, Unplanned: []string{}}
	if item.Outcome != domain.LadoVerifyPass || !reflect.DeepEqual(details, want) {
		t.Fatalf("change_kinds = %s %+v; want a pass with %+v", item.Outcome, details, want)
	}
	// no_tests is the fixture's: it has no check commands.
	if got := preview.Verification.ConfirmCodes(); !slices.Equal(got, []string{domain.LadoCodeDBChangeUnplanned, domain.LadoCodeNoTests}) {
		t.Fatalf("ConfirmCodes = %v; want db_change_unplanned (and the fixture's no_tests)", got)
	}

	// The settings off, or no SQL their paths name: change_kinds asks.
	db.set(func(f *fakeDBChanges) {
		f.item, err = domain.NewLadoVerifyItem(domain.LadoVerifyDBChanges, domain.LadoVerifyPass, domain.LadoCodeNoDBChanges, domain.LadoDBChangesDetails{})
	})
	if err != nil {
		t.Fatal(err)
	}
	preview = f.preview(exec)
	if details := changeKindsDetailsOf(t, preview.Verification); !slices.Equal(details.Unplanned, []string{domain.LadoChangeDBSchema}) {
		t.Fatalf("db_schema with no_db_changes = %+v, want it unplanned", details)
	}
	if got := preview.Verification.ConfirmCodes(); !slices.Equal(got, []string{domain.LadoCodeChangeKindUnplanned, domain.LadoCodeNoTests}) {
		t.Fatalf("ConfirmCodes = %v; want change_kind_unplanned (and the fixture's no_tests)", got)
	}
}

// #96 D3: each record reads the patterns as the settings hold them then, a
// read that fails makes the item wait, and data_deletion's patterns are not
// read. Paths match from the project root, as the paths item's (D6).
func TestChangeKindsReadThePatternsEachTime(t *testing.T) {
	f := newVerifyFixture(t)
	exec := f.addExecution("1", verifyHead1)
	f.git.setBranch(verifyHead1, nil, []string{"src/auth/login.go", "api/openapi.yaml", "src/login.go"})
	f.store.setReviewPatterns(map[string][]string{domain.LadoChangeAuth: {"**/auth/**"}}, nil)
	f.tick()
	if details := changeKindsDetailsOf(t, f.record(exec.SessionID, verifyHead1)); len(details.Kinds) != 1 || details.Kinds[0].Kind != domain.LadoChangeAuth {
		t.Fatalf("kinds with the auth pattern = %+v", details.Kinds)
	}

	f.store.setReviewPatterns(map[string][]string{domain.LadoChangeExternalAPI: {"**/openapi*"}, domain.LadoChangeDataDeletion: {"**/*.go"}}, nil)
	f.clock.advance(time.Minute)
	f.tick()
	details := changeKindsDetailsOf(t, f.record(exec.SessionID, verifyHead1))
	if len(details.Kinds) != 1 || details.Kinds[0].Kind != domain.LadoChangeExternalAPI || !slices.Equal(details.Kinds[0].Files, []string{"api/openapi.yaml"}) {
		t.Fatalf("kinds after the patterns changed = %+v; want external_api only, without data_deletion", details.Kinds)
	}

	f.store.setReviewPatterns(nil, errors.New("database is locked"))
	f.clock.advance(time.Minute)
	f.tick()
	if item := verifyItemOf(t, f.record(exec.SessionID, verifyHead1), domain.LadoVerifyChangeKinds); item.Outcome != domain.LadoVerifyWait || item.Code != domain.LadoValidatingVerifying {
		t.Fatalf("item with unreadable patterns = %s %s, want wait verifying", item.Outcome, item.Code)
	}

	// In a workspace the paths carry the repository's folder.
	f.store.setReviewPatterns(map[string][]string{domain.LadoChangeExternalAPI: {"api/openapi*"}}, nil)
	ws, _ := f.addWorkspaceExecution("2", verifyHead2)
	f.git.setBranch(verifyHead2, nil, []string{"openapi.yaml"})
	f.tick()
	if details := changeKindsDetailsOf(t, f.record(ws.SessionID, verifyHead2)); len(details.Kinds) != 1 || !slices.Equal(details.Kinds[0].Files, []string{"api/openapi.yaml"}) {
		t.Fatalf("workspace kinds = %+v; want api/openapi.yaml", details.Kinds)
	}
}

// #96 D3: when the changed paths cannot be read the paths item waits and
// the record has no change_kinds item yet.
func TestChangeKindsWaitForTheChangedPaths(t *testing.T) {
	f := newVerifyFixture(t)
	f.store.setReviewPatterns(changeKindsTestPatterns(), nil)
	exec := f.addExecution("1", verifyHead1)
	f.git.setBranch(verifyHead1, nil, []string{"src/auth/login.go"})
	f.git.breakRepo(f.reads.project("p1").Path)
	f.tick()
	record := f.record(exec.SessionID, verifyHead1)
	if item := verifyItemOf(t, record, domain.LadoVerifyPaths); item.Outcome != domain.LadoVerifyWait {
		t.Fatalf("paths item of a broken repository = %s %s, want it to wait", item.Outcome, item.Code)
	}
	if _, has, _ := record.ChangeKinds(); has {
		t.Fatalf("record without changed paths has a change_kinds item: %v", verifyKinds(record))
	}
}

// #96 D8: the default authentication globs, as the integration reads them
// with MatchPath, name token files and not design tokens or token counts.
// The paths are this repository's files; the same table runs against the
// plan review's matcher in domain/lado_plan_worker_test.go
// (TestDefaultLadoPlanReviewPatternsNameTokenFiles).
func TestChangeKindsDefaultPatterns(t *testing.T) {
	patterns := domain.DefaultLadoPlanReviewPatterns()
	auth := patterns[domain.LadoChangeAuth]
	matched := []string{
		"backend/internal/adapters/agent/authprobe/token_identity.go",
		"backend/internal/adapters/agent/authprobe/token_identity_test.go",
		"backend/internal/daemon/lado_tokens.go",
		"backend/internal/daemon/lado_tokens_test.go",
		"backend/internal/httpd/auth.go",
		"frontend/src/main/browser-runtime-token.test.ts",
		"frontend/src/main/browser-runtime-token.ts",
	}
	unmatched := []string{
		"frontend/src/styles/tokens.css",
		"frontend/src/docs/src/styles/tokens.css",
		"frontend/src/renderer/lib/design-tokens.ts",
		"frontend/src/renderer/lib/theme-tokens.ts",
		"frontend/src/renderer/lib/theme-tokens.test.ts",
		"frontend/src/renderer/lib/format-token-count.ts",
		"frontend/src/renderer/lib/format-token-count.test.ts",
		"packages/mobile/lib/tokens.ts",
		"packages/mobile/lib/tokens.test.ts",
		"frontend/src/main/test-fixtures/browser-runtime-token-worker.mjs",
	}
	matches := func(p string) bool {
		return slices.ContainsFunc(auth, func(pattern string) bool { return MatchPath(pattern, p) })
	}
	for _, p := range matched {
		if !matches(p) {
			t.Errorf("auth patterns %q miss %s", auth, p)
		}
	}
	for _, p := range unmatched {
		if matches(p) {
			t.Errorf("auth patterns %q match %s", auth, p)
		}
	}

	// A head of all of them lists the token files under auth alone.
	item, ok, err := EvaluateChangeKinds(ChangeKindsInput{Changed: append(slices.Clone(unmatched), matched...), Patterns: patterns})
	if err != nil || !ok {
		t.Fatalf("EvaluateChangeKinds = %v, %v; want an item", ok, err)
	}
	var details domain.LadoChangeKindsDetails
	if err := json.Unmarshal(item.Details, &details); err != nil {
		t.Fatal(err)
	}
	want := []domain.LadoChangeKindFiles{{Kind: domain.LadoChangeAuth, Files: matched, Count: len(matched)}}
	if !reflect.DeepEqual(details.Kinds, want) {
		t.Fatalf("kinds = %+v, want %+v", details.Kinds, want)
	}

	// Design tokens alone leave no item.
	if _, ok, err := EvaluateChangeKinds(ChangeKindsInput{Changed: unmatched, Patterns: patterns}); ok || err != nil {
		t.Fatalf("design and count token files made an item (%v)", err)
	}
}
