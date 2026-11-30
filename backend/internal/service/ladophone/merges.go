package ladophone

// The Merge button of an approved head on the phone (#31): a head approved
// only, or one whose merge LADO stopped, merges once the developer signs it
// with the phone's passkey. The list names one merge per execution, of its
// first PR in merge order that waits for the button, as the desktop shows
// it; the detail runs LADO's check before the merge as a dry run.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoqueue"
)

// recommendationLine is the line beside the recommended choice: the reason
// that decides, else why merging now is recommended.
func recommendationLine(rec domain.LadoMergeRecommendation) string {
	if len(rec.Reasons) > 0 {
		return domain.LadoMergeReasonLine(rec.Reasons[0])
	}
	return "막을 이유가 없어 바로 병합을 추천합니다"
}

// mergeablePR is the first open PR of exec in merge order whose approved
// head waits for the Merge button, false when none does. A PR after one
// still open waits for it, so only the first can merge.
func mergeablePR(exec domain.LadoExecution) (domain.LadoExecutionTrackedPR, bool) {
	for _, pr := range openPRs(exec) {
		if pr.Integration.HeadApproved && pr.Integration.MergeState.Requestable() {
			return pr, len(domain.LadoMergeBlockers(exec, pr.PR.URL)) == 0
		}
	}
	return domain.LadoExecutionTrackedPR{}, false
}

// mergeItem is the list's merge of task, with base's title, project and
// issue, false when the task has none to merge.
func (s *Service) mergeItem(task domain.LadoTask, base approvalItem) (approvalItem, bool) {
	if s.merges == nil {
		return approvalItem{}, false
	}
	pr, ok := mergeablePR(task.Execution)
	if !ok {
		return approvalItem{}, false
	}
	base.Kind, base.ID = kindMerge, string(task.Execution.SessionID)
	base.Line = fmt.Sprintf("%s PR #%d → %s", mergeStateWord(pr.Integration.MergeState), pr.PR.Number, excerpt(pr.PR.TargetBranch, maxExampleChars))
	return base, true
}

// mergeStateWord says where a head the Merge button may merge stands.
func mergeStateWord(state domain.LadoMergeState) string {
	switch state {
	case domain.LadoMergeBlocked:
		return "병합 보류"
	case domain.LadoMergeFailed:
		return "병합 실패"
	}
	return "승인됨 · 병합 대기"
}

// mergeFacts are an execution's PR whose approved head waits for the Merge
// button, LADO's check before the merge and the binding a merge signs.
type mergeFacts struct {
	view       ladoqueue.ExecutionView
	pr         domain.LadoExecutionTrackedPR
	binding    mergeBinding
	approvable bool
	reason     string
}

// mergeFacts reads the execution and, when a PR waits for the Merge button,
// runs LADO's check before the merge as a dry run, unless the phone's
// session (phone, its key) ran too many lately (slowDown).
func (s *Service) mergeFacts(ctx context.Context, phone string, session domain.SessionID) (mergeFacts, error) {
	if s.executions == nil || s.merges == nil {
		return mergeFacts{}, approvalsUnavailable()
	}
	view, err := s.executions.Execution(ctx, session)
	if err != nil {
		return mergeFacts{}, err
	}
	f := mergeFacts{view: view, binding: mergeBinding{SessionID: string(session)}}
	pr, ok := mergeablePR(view.Execution)
	switch {
	case pr.PR.URL == "":
		f.reason = "병합 버튼으로 병합할 PR 이 없습니다. «바로 병합»으로 승인한 PR 은 LADO가 병합합니다."
		return f, nil
	case !ok:
		f.pr = pr
		f.reason = "계획 순서상 앞 PR 이 먼저 병합돼야 합니다."
		return f, nil
	}
	f.pr = pr
	f.binding.PRURL, f.binding.Head = pr.PR.URL, strings.ToLower(pr.PR.HeadSHA)
	if !s.dryRuns.allow(phone, s.now()) {
		return mergeFacts{}, slowDown()
	}
	_, err = s.merges.RequestMerge(ctx, domain.LadoMergeRequest{SessionID: session, PRURL: pr.PR.URL, HeadSHA: pr.PR.HeadSHA, DryRun: true}, nil)
	if err != nil {
		line, refused := mergeRefusalLine(err)
		if !refused {
			return mergeFacts{}, err
		}
		f.reason = line
		return f, nil
	}
	f.approvable = true
	return f, nil
}

// mergeRefusalLine words LADO's refusal of a merge, false for an error that
// is not one.
func mergeRefusalLine(err error) (string, bool) {
	var e *apierr.Error
	if !errors.As(err, &e) || e.Kind == apierr.KindInternal {
		return "", false
	}
	switch e.Code {
	case "LADO_MERGE_PREFLIGHT_BLOCKED":
		reasons := ""
		if list, ok := e.Details["reasons"].([]string); ok {
			reasons = ": " + excerpt(strings.Join(list, ", "), maxExampleChars)
		}
		return "병합 전 확인이 어긋나 병합할 수 없습니다" + reasons, true
	case "LADO_INTEGRATION_MERGE_ORDER":
		return "계획 순서상 앞 PR 이 먼저 병합돼야 합니다.", true
	case "LADO_MERGE_HEAD_CHANGED":
		return "PR 의 head 가 바뀌었습니다. 새 head 를 다시 승인하세요.", true
	case "LADO_MERGE_PREFLIGHT_UNAVAILABLE":
		return "LADO가 호스트에서 PR 을 읽지 못했습니다. 잠시 뒤 다시 읽으세요.", true
	case "LADO_MERGE_NOT_REQUESTABLE":
		return "LADO가 이 head 를 직접 병합하거나 이미 병합했습니다.", true
	case "LADO_INTEGRATION_NOT_APPROVED":
		return "이 head 의 통합 승인이 없습니다.", true
	}
	return "지금은 병합할 수 없습니다 (" + excerpt(e.Code, maxExampleChars) + ").", true
}

func (f mergeFacts) detail() approvalDetail {
	d := approvalDetail{
		Kind: kindMerge, ID: f.binding.SessionID, Approvable: f.approvable, Reason: f.reason, Binding: f.binding,
		Lines: []string{"작업: " + oneLine(f.view.Task.Issue.Title)},
	}
	pr := f.pr
	if pr.PR.URL == "" {
		d.Title = "병합할 PR 이 없습니다"
		return d
	}
	d.Title = fmt.Sprintf("병합할까요? PR #%d → %s", pr.PR.Number, orDash(oneLine(pr.PR.TargetBranch)))
	if pr.Repo != "" {
		d.Lines = append(d.Lines, "저장소: "+excerpt(pr.Repo, maxExampleChars))
	}
	d.Lines = append(d.Lines, "head: "+short(strings.ToLower(pr.PR.HeadSHA), 12), mergeStateWord(pr.Integration.MergeState))
	// A queued or merging head keeps the error of a check LADO tries again.
	if stopped := pr.Integration.MergeState == domain.LadoMergeBlocked || pr.Integration.MergeState == domain.LadoMergeFailed; stopped && pr.Integration.MergeError != "" {
		d.Lines = append(d.Lines, "LADO가 멈춘 이유: "+excerpt(oneLine(pr.Integration.MergeError), maxExampleChars))
	}
	if rest := slices.DeleteFunc(openPRs(f.view.Execution), func(o domain.LadoExecutionTrackedPR) bool { return o.PR.URL == pr.PR.URL }); len(rest) > 0 {
		d.Lines = append(d.Lines, fmt.Sprintf("이 작업의 다른 열린 PR %d개는 이 PR 이 병합된 뒤 차례로 병합합니다.", len(rest)))
	}
	d.Next = "서명하면 LADO가 호스트의 head·병합 관문·병합 막힘을 다시 확인하고 AO 의 병합 경로로 병합합니다. 확인이 어긋나면 병합하지 않습니다."
	return d
}

func (s *Service) handleMergeDetail(w http.ResponseWriter, r *http.Request) {
	key, ok := s.readSession(w, r)
	if !ok {
		return
	}
	f, err := s.mergeFacts(r.Context(), key, domain.SessionID(r.PathValue("id")))
	if err != nil {
		s.writeServiceError(w, "read a merge", err)
		return
	}
	writePhoneJSON(w, f.detail())
}
