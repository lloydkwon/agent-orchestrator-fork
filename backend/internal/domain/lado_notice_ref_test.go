package domain_test

import (
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

const (
	noticePR41 = "https://github.com/acme/demo/pull/41"
	noticePR42 = "https://github.com/acme/demo/pull/42"
	noticePR43 = "https://github.com/acme/api/pull/43"
	noticeMR42 = "https://gitlab.com/acme/demo/-/merge_requests/42"
)

// LADO fork: a notice names the task's issue as "이슈 #41" and its pull
// requests as "PR #42" ("MR !42" on GitLab), never a bare "#41": the
// orchestrator and the developer could not tell an issue from a PR. A board
// card shows its issue as "#41" but not its PR (agent-orchestrator-fork#47).
func TestLadoNoticesTellTheIssueFromThePR(t *testing.T) {
	for _, tc := range []struct {
		name string
		got  string
		want string
	}{
		{"integration pending", domain.LadoNoticeIntegrationPending(41, false, noticePR42),
			"LADO 알림: 이슈 #41 (PR #42) 통합 승인 대기 — 칸반에서 승인"},
		{"integration pending without CI", domain.LadoNoticeIntegrationPending(41, true, noticePR42),
			"LADO 알림: 이슈 #41 (PR #42) 통합 승인 대기 (CI 결과 없음) — 칸반에서 확인 후 승인"},
		{"PRs of two repositories", domain.LadoNoticeIntegrationPending(41, false, noticePR42, noticePR43),
			"LADO 알림: 이슈 #41 (PR #42, PR #43) 통합 승인 대기 — 칸반에서 승인"},
		{"a PR named once", domain.LadoNoticeCompleted(41, noticePR42, noticePR42+"/"),
			"LADO 알림: 이슈 #41 (PR #42) 완료"},
		{"GitLab merge request", domain.LadoNoticeIntegrationPending(41, false, noticeMR42),
			"LADO 알림: 이슈 #41 (MR !42) 통합 승인 대기 — 칸반에서 승인"},
		{"GitLab short reference", domain.LadoNoticeCompleted(41, "acme/demo!42"),
			"LADO 알림: 이슈 #41 (MR !42) 완료"},
		{"run failed with its PR", domain.LadoNoticeRunFailed(41, domain.LadoFailedTimedOut, noticePR42),
			"LADO 알림: 이슈 #41 (PR #42) 실행 실패: 실행 시간 초과"},
		{"run failed without a PR", domain.LadoNoticeRunFailed(41, domain.LadoFailedAttemptsExhausted),
			"LADO 알림: 이슈 #41 실행 실패: 워커를 띄우지 못함"},
		{"PR without an issue", domain.LadoNoticeCompleted(0, noticePR42),
			"LADO 알림: PR #42 완료"},
		{"neither", domain.LadoNoticeStarted(0),
			"LADO 알림: 실행 시작"},
		{"PR opened", domain.LadoNoticePROpened(41, noticePR42),
			"LADO 알림: 이슈 #41 PR #42 열림"},
		{"MR opened", domain.LadoNoticePROpened(41, noticeMR42),
			"LADO 알림: 이슈 #41 MR !42 열림"},
		{"merge blocked", domain.LadoNoticeMergeBlocked(41, noticePR42, []string{"head_changed"}),
			"LADO 알림: 이슈 #41 (PR #42) 병합 보류 — head_changed. LADO가 병합하지 않았습니다, 앱에서 확인"},
		{"merge failed", domain.LadoNoticeMergeFailed(41, noticeMR42, "conflict"),
			"LADO 알림: 이슈 #41 (MR !42) 병합 실패 — conflict, 앱에서 확인"},
		{"database change", domain.LadoNoticeDBChangeAfterDeploy(41, noticePR42, 2),
			"LADO 알림: 이슈 #41 (PR #42) 배포 뒤 적용할 SQL 2개 남음 — 배포가 끝나면 앱에서 적용"},
		{"relay", domain.LadoNoticeRelayDelivered(41),
			"LADO 알림: 이슈 #41 워커에 지시 전달됨(앱에서 확인)"},
		{"relay without an issue", domain.LadoNoticeRelayRejected(0),
			"LADO 알림: 워커 지시를 개발자가 앱에서 거절함 — 전달하지 않음"},
		{"watch alert", domain.LadoAlert{Kind: domain.LadoAlertStalled, SessionID: "demo-7", Value: 130}.Line(41),
			"LADO 알림: 이슈 #41 세션 demo-7 가 130분 넘게 멈춤"},
		{"log incident", domain.LadoNoticeLogRecurred(44, 41, "ValueError", domain.LadoLogPlanOff),
			"LADO 알림: 서버 오류 감지 — 이슈 #44 (ValueError, 이전 이슈 #41, 자동 계획 꺼짐)"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: notice = %q\nwant %q", tc.name, tc.got, tc.want)
		}
	}
}

// bareNumber finds a "#N" that "이슈 " or "PR " does not name, and a "!N"
// that "MR " does not: the submatch is what stands before it.
var bareNumber = regexp.MustCompile(`(^|.{0,3})([#!])[0-9]`)

// Every notice line LADO sends the orchestrator names its numbers, and stays
// within one line of LadoNoticeMaxRunes, also with PRs and a long reason.
func TestLadoNoticeLinesNeverWriteABareNumber(t *testing.T) {
	long := strings.Repeat("긴 이유 ", 60)
	prs := []string{noticePR41, noticePR42, noticePR43, noticeMR42}
	lines := []string{
		domain.LadoNoticeRequested(41),
		domain.LadoNoticeRevision(41, 3),
		domain.LadoNoticePlanFailed(41, domain.LadoPlanWorkerNoPlan),
		domain.LadoNoticeStarted(41),
		domain.LadoNoticePartsStarted(41, 4),
		domain.LadoNoticePartsStarted(41, 0),
		domain.LadoNoticeIntegrationStarted(41),
		domain.LadoNoticePROpened(41, noticePR42),
		domain.LadoNoticePROpened(41, noticeMR42),
		domain.LadoNoticeCompleted(41, prs...),
		domain.LadoNoticeIntegrationPending(41, false, prs...),
		domain.LadoNoticeIntegrationPending(41, true, prs...),
		domain.LadoNoticeRunFailed(41, domain.LadoFailedEndedWithoutPR, prs...),
		domain.LadoNoticeMergeBlocked(41, noticePR42, []string{long}),
		domain.LadoNoticeMergeFailed(41, noticeMR42, long),
		domain.LadoNoticeDBChangeFailed(41, noticePR42, long),
		domain.LadoNoticeDBChangeMergeFailed(41, noticePR42),
		domain.LadoNoticeDBChangePreflightBlocked(41, noticePR42, []string{long}),
		domain.LadoNoticeDBChangeAfterDeploy(41, noticePR42, 1),
		domain.LadoNoticeDBChangeMergedOutside(41, noticeMR42, 1),
		domain.LadoNoticeDBChangeUnknown(41, noticePR42),
		domain.LadoNoticeRelayDelivered(41),
		domain.LadoNoticeRelayRejected(41),
		domain.LadoNoticeRelayExpired(41),
		domain.LadoNoticeRelayFailed(41, long),
		domain.LadoNoticeLogIncident(41, "NullPointerException", 3, domain.LadoLogPlanRequested),
		domain.LadoNoticeLogRecurred(44, 41, "ValueError", domain.LadoLogPlanOff),
	}
	for _, kind := range domain.LadoAlertKinds {
		lines = append(lines, domain.LadoAlert{Kind: kind, SessionID: "demo-7", Value: 12, Threshold: 10}.Line(41))
	}
	for _, line := range lines {
		if utf8.RuneCountInString(line) > domain.LadoNoticeMaxRunes || strings.Contains(line, "\n") {
			t.Errorf("line %q is longer than one notice", line)
		}
		if !strings.Contains(line, "이슈 #41") && !strings.Contains(line, "이슈 #44") {
			t.Errorf("line %q does not name the issue", line)
		}
		for _, m := range bareNumber.FindAllStringSubmatch(line, -1) {
			before, sign := m[1], m[2]
			if sign == "#" && !strings.HasSuffix(before, "이슈 ") && !strings.HasSuffix(before, "PR ") ||
				sign == "!" && !strings.HasSuffix(before, "MR ") {
				t.Errorf("line %q writes a bare %q after %q", line, sign, before)
			}
		}
	}
}
