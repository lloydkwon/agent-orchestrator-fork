package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

const ladoAttentionBody = `{"projectId":"mer","computedAt":"2026-12-01T05:00:00Z","archived":false,"ladoMode":true,
"human":[
 {"kind":"plan_approval","label":"계획 승인 대기","taskId":"lado-task-7","issue":{"ref":"github:acme/demo#7","number":7,"title":"로그인 추가"},
  "prs":[],"state":"planned","since":"2026-12-01T04:00:00Z","action":"approve_plan","actionText":"칸반 «계획 검토»에서 계획을 읽고 승인","lane":"plan_review","revisionNumber":2},
 {"kind":"integration_approval","label":"통합 승인 대기","taskId":"lado-task-12","issue":{"ref":"github:acme/demo#12","number":12,"title":"결제 화면"},
  "prs":[{"number":41,"url":"https://github.com/acme/demo/pull/41"}],"state":"integration_pending","action":"approve_integration","actionText":"PR 카드에서 통합 승인","lane":"board","sessionId":"mer-9","noCiResult":true}],
"inProgress":[
 {"kind":"running","label":"실행 중","taskId":"lado-task-15","issue":{"ref":"github:acme/demo#15","number":15,"title":"설정 화면"},
  "prs":[],"state":"running","since":"2026-12-01T03:30:00Z","lane":"queued","parts":{"total":3,"merged":1}}],
"recent":[],
"lanes":{"plan":1,"planReview":1,"queued":1,"board":2},
"statusLine":"LADO 현황(14:00): 계획 승인 대기 1 — 이슈 #7 로그인 추가 / 통합 승인 대기 1 — 이슈 #12 (PR #41) 결제 화면 (CI 결과 없음) / 진행 중: 실행 중 1"}`

// LADO fork (agent-orchestrator-fork#46): `ao lado todo` reads the project's
// attention lists, its project from the flag or AO_PROJECT_ID as given, and
// prints the status line first, then a table per list with what the
// developer does; --json prints the daemon's answer.
func TestLadoTodoPrintsTheLists(t *testing.T) {
	cfg := setConfigEnv(t)
	srv, req := ladoTimingsServer(t, http.StatusOK, ladoAttentionBody)
	writeRunFileFor(t, cfg, srv)
	t.Setenv("AO_PROJECT_ID", "mer")
	out, errOut, err := executeCLI(t, aliveDeps(), "lado", "todo")
	if err != nil {
		t.Fatalf("todo: %v\nstderr=%s", err, errOut)
	}
	if req.Method != http.MethodGet || req.URL.Path != "/api/v1/lado/projects/mer/attention" {
		t.Fatalf("request = %s %s", req.Method, req.URL)
	}
	for _, want := range []string{
		"LADO 현황(14:00): 계획 승인 대기 1 — 이슈 #7 로그인 추가",
		"사람이 할 일 2건", "진행 중 1건", "24시간 안에 완료 0건",
		"이슈 #7", "로그인 추가", "리비전 2", "칸반 «계획 검토»에서 계획을 읽고 승인",
		"PR #41", "CI 결과 없음 · 세션 mer-9", "PR 카드에서 통합 승인",
		"파트 3개 중 1개 병합",
		"칸반: 계획 1 · 계획 검토 1 · 대기 1 · 세션 카드 2",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("out has no %q:\n%s", want, out)
		}
	}

	out, errOut, err = executeCLI(t, aliveDeps(), "lado", "todo", "--project", "other", "--json")
	if err != nil {
		t.Fatalf("todo --json: %v\nstderr=%s", err, errOut)
	}
	if req.URL.Path != "/api/v1/lado/projects/other/attention" {
		t.Fatalf("--project request = %s", req.URL)
	}
	var decoded ladoAttention
	if err := json.Unmarshal([]byte(out), &decoded); err != nil || len(decoded.Human) != 2 || decoded.StatusLine == "" {
		t.Fatalf("--json out = %v, %s", err, out)
	}
}

// The columns line up in a terminal, whose wide characters (Hangul) take two
// columns each.
func TestLadoTodoTableLinesUpWideCharacters(t *testing.T) {
	var res ladoAttention
	if err := json.Unmarshal([]byte(ladoAttentionBody), &res); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := writeLadoAttention(&out, res, time.FixedZone("KST", 9*3600)); err != nil {
		t.Fatal(err)
	}
	var header, row string
	for _, line := range strings.Split(out.String(), "\n") {
		switch {
		case strings.HasPrefix(line, "  종류") && header == "":
			header = line
		case strings.HasPrefix(line, "  통합 승인 대기"):
			row = line
		}
	}
	if header == "" || row == "" {
		t.Fatalf("no header or row:\n%s", out.String())
	}
	column := func(line, cell string) int { return ladoCellWidth(line[:strings.Index(line, cell)]) }
	if column(header, "할 일") != column(row, "PR 카드에서") {
		t.Fatalf("the time column does not line up:\n%s\n%s", header, row)
	}
	if !strings.Contains(out.String(), "12-01 13:00") {
		t.Fatalf("times are not in the given zone:\n%s", out.String())
	}

	res.Archived = true
	out.Reset()
	if err := writeLadoAttention(&out, res, time.UTC); err != nil || !strings.Contains(out.String(), "보관된 프로젝트라 LADO 작업이 없습니다.") {
		t.Fatalf("archived = %v:\n%s", err, out.String())
	}
}

// The PR column names a GitHub pull request "PR #N" and a GitLab merge
// request "MR !N", and the issue column the issue "이슈 #N", never a bare
// "#N" (agent-orchestrator-fork#47).
func TestLadoTodoPRsNameMergeRequests(t *testing.T) {
	var item ladoAttentionItem
	if err := json.Unmarshal([]byte(`{"prs":[{"number":41,"url":"https://github.com/acme/demo/pull/41"},
		{"number":5,"url":"https://gitlab.com/acme/demo/-/merge_requests/5"}]}`), &item); err != nil {
		t.Fatal(err)
	}
	if got := ladoTodoPRs(item); got != "PR #41, MR !5" {
		t.Fatalf("PR column = %q, want PR #41, MR !5", got)
	}
	item.Issue.Number = 7
	if got := ladoTodoIssue(item); got != "이슈 #7" {
		t.Fatalf("issue column = %q, want 이슈 #7", got)
	}
}
