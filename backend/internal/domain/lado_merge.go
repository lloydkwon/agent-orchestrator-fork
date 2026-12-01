package domain

// LADO fork (#31, docs/LJY-PRD/adr/0015-merge-on-integration-approval.md):
// what LADO does with a PR head once its integration is approved. The
// developer chooses in the approval: approve and merge now (LADO merges the
// approved head through AO's merge path once its lado/integration status is
// posted) or approve only (LADO posts the status and the PR waits for the
// developer's Merge button in the app). LADO recommends one of the two and
// the approval records the choice, the recommendation and its reasons.

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// LadoMergeMode is what the developer chose in an integration approval.
type LadoMergeMode string

// Merge modes.
const (
	// LadoMergeNow approves and lets LADO merge the approved heads, in the
	// plan's order, as soon as their statuses are posted.
	LadoMergeNow LadoMergeMode = "merge_now"
	// LadoMergeApproveOnly approves without merging: the developer merges
	// later with the app's Merge button.
	LadoMergeApproveOnly LadoMergeMode = "approve_only"
)

// Valid reports whether m is one of the merge modes.
func (m LadoMergeMode) Valid() bool { return m == LadoMergeNow || m == LadoMergeApproveOnly }

// LadoMergeState is where LADO's merge of an approved head stands.
type LadoMergeState string

// Merge states. waiting is an approve_only head before the developer's Merge
// button; queued waits for LADO's merge loop (its turn in the plan's order,
// its status posted); merging asked AO to merge and tries again while only
// what the status explains stops the host (LadoMergeRetryFor); merged is
// final. blocked stopped before merging, because the check before it
// failed; failed stopped after the host kept refusing. Both wait for the
// developer's button. db_change is a head the database change service
// merges after it applies the head's SQL (ADR 0013): this loop leaves it.
const (
	LadoMergeWaiting  LadoMergeState = "waiting"
	LadoMergeQueued   LadoMergeState = "queued"
	LadoMergeMerging  LadoMergeState = "merging"
	LadoMergeMerged   LadoMergeState = "merged"
	LadoMergeBlocked  LadoMergeState = "blocked"
	LadoMergeFailed   LadoMergeState = "failed"
	LadoMergeDBChange LadoMergeState = "db_change"
)

// LadoMergeStates are every merge state.
func LadoMergeStates() []LadoMergeState {
	return []LadoMergeState{LadoMergeWaiting, LadoMergeQueued, LadoMergeMerging, LadoMergeMerged, LadoMergeBlocked, LadoMergeFailed, LadoMergeDBChange}
}

// Requestable reports whether the developer's Merge button may queue the
// merge: an approve_only head waiting for it, or a merge that stopped.
func (s LadoMergeState) Requestable() bool {
	return s == LadoMergeWaiting || s == LadoMergeBlocked || s == LadoMergeFailed
}

// LadoMergeRetryFor is how long LADO tries a refused merge again while only
// what its own lado/integration status explains stops it, for a database
// change run and an approved head alike.
const LadoMergeRetryFor = 15 * time.Minute

// LadoMergePreflightGiveUp is how long a queued merge waits for a check that
// cannot read the host before it stops for the developer.
const LadoMergePreflightGiveUp = 15 * time.Minute

// Codes of the reasons behind a recommendation.
const (
	// LadoMergeReasonDBChange: a head has pre-merge production database SQL
	// not applied yet. LADO applies it and then merges (ADR 0013), so the
	// approval merges now and approve only is not offered.
	LadoMergeReasonDBChange = "db_change"
	// LadoMergeReasonEarlierOverlap: a LADO task of the project imported
	// before this one has not merged, and its open PR changes the same paths
	// (the rule LADO withdraws an approval by when its base moves).
	LadoMergeReasonEarlierOverlap = "earlier_overlap"
	// LadoMergeReasonApprovedWaiting: another approved PR of the project
	// waits to be merged, so this one should not go in first.
	LadoMergeReasonApprovedWaiting = "approved_waiting"
	// LadoMergeReasonMergeDeploys: the project marks a merge into its base
	// branch as a deploy (LadoProjectSettings.MergeDeploys).
	LadoMergeReasonMergeDeploys = "merge_deploys"
	// LadoMergeReasonUnknown: LADO could not compute the recommendation.
	LadoMergeReasonUnknown = "unknown"
)

// LadoMergeReason is one reason behind a recommendation: its code and, for
// another task's PR, that task, its issue number, the PR and the paths both
// change (at most LadoMergeReasonPathsMax).
type LadoMergeReason struct {
	Code     string     `json:"code"`
	TaskID   LadoTaskID `json:"taskId,omitempty"`
	Issue    int        `json:"issue,omitempty"`
	PRURL    string     `json:"prUrl,omitempty"`
	PRNumber int        `json:"prNumber,omitempty"`
	Paths    []string   `json:"paths,omitempty"`
}

// LadoMergeReasonPathsMax caps the paths a reason names.
const LadoMergeReasonPathsMax = 5

// LadoMergeRecommendation is what LADO recommends for an integration
// approval, and why. Fixed says the other mode cannot be chosen.
type LadoMergeRecommendation struct {
	Mode    LadoMergeMode
	Reasons []LadoMergeReason
	Fixed   bool
}

// LadoRecommendMerge turns the reasons LADO found into its recommendation:
// merge now without a reason, merge now and nothing else for a head with
// database SQL to apply, approve only for any other reason. The reasons keep
// their order, database SQL first.
func LadoRecommendMerge(reasons []LadoMergeReason) LadoMergeRecommendation {
	reasons = slices.Clone(reasons)
	if reasons == nil {
		reasons = []LadoMergeReason{}
	}
	slices.SortStableFunc(reasons, func(a, b LadoMergeReason) int {
		return ladoMergeReasonRank(a.Code) - ladoMergeReasonRank(b.Code)
	})
	switch {
	case len(reasons) == 0:
		return LadoMergeRecommendation{Mode: LadoMergeNow, Reasons: reasons}
	case reasons[0].Code == LadoMergeReasonDBChange:
		return LadoMergeRecommendation{Mode: LadoMergeNow, Reasons: reasons, Fixed: true}
	}
	return LadoMergeRecommendation{Mode: LadoMergeApproveOnly, Reasons: reasons}
}

// ladoMergeReasonRank orders the reasons as a recommendation shows them.
func ladoMergeReasonRank(code string) int {
	order := []string{LadoMergeReasonDBChange, LadoMergeReasonEarlierOverlap, LadoMergeReasonApprovedWaiting, LadoMergeReasonMergeDeploys, LadoMergeReasonUnknown}
	if at := slices.Index(order, code); at >= 0 {
		return at
	}
	return len(order)
}

// LadoMergeReasonLine is the one Korean line a reason shows as, as the
// phone and the orchestrator read it; the desktop app writes its own in the
// app's language.
func LadoMergeReasonLine(r LadoMergeReason) string {
	switch r.Code {
	case LadoMergeReasonDBChange:
		return "운영 DB SQL 이 있어 LADO가 SQL 을 적용한 뒤 바로 병합합니다"
	case LadoMergeReasonEarlierOverlap:
		return ladoMergeRef(r) + " 이 먼저 병합돼야 합니다 — 같은 경로를 고치는 앞선 작업이 아직 병합되지 않음"
	case LadoMergeReasonApprovedWaiting:
		return ladoMergeRef(r) + " 이 승인된 채 병합을 기다립니다 — 앞의 것보다 먼저 들어가지 않게"
	case LadoMergeReasonMergeDeploys:
		return "이 프로젝트는 기준 브랜치에 병합하면 곧 배포됩니다"
	case LadoMergeReasonUnknown:
		return "LADO가 추천을 계산하지 못했습니다"
	}
	return ladoLogNoticeText(r.Code)
}

// ladoMergeRef names the other task of a reason: its issue, else its PR.
func ladoMergeRef(r LadoMergeReason) string {
	switch {
	case r.Issue > 0:
		return fmt.Sprintf("#%d", r.Issue)
	case r.PRNumber > 0:
		return fmt.Sprintf("PR #%d", r.PRNumber)
	}
	return "다른 작업"
}

// LadoIntegrationMerge is LADO's merge of one approved head, recorded with
// its approval (ApprovalID): the mode the developer chose, what LADO
// recommended and why, and where the merge stands. Error is the last reason
// it stopped or was refused, without secrets; StartedAt is when LADO began
// to merge, which LadoMergeRetryFor counts from; RequestedBy is the audit
// actor of the developer's Merge button and ProofNonce its presence proof.
type LadoIntegrationMerge struct {
	ApprovalID         string
	ExecutionSessionID SessionID
	PRURL              string
	HeadSHA            string
	Mode               LadoMergeMode
	Recommended        LadoMergeMode
	Reasons            []LadoMergeReason
	State              LadoMergeState
	Error              string
	Attempts           int
	StartedAt          time.Time
	UpdatedAt          time.Time
	RequestedBy        string
	ProofNonce         string
}

// LadoInitialMergeState is the state an approval's merge starts in: db_change
// for a head with pre-merge SQL to apply, queued for merge now, waiting for
// approve only.
func LadoInitialMergeState(mode LadoMergeMode, dbChange bool) LadoMergeState {
	switch {
	case dbChange:
		return LadoMergeDBChange
	case mode == LadoMergeNow:
		return LadoMergeQueued
	}
	return LadoMergeWaiting
}

// LadoIntegrationApproveSubject is the presence subject of an integration
// approval: the session, the heads in merge order joined by "," and the mode
// chosen, "<session>@<heads>#<mode>". A proof of approve only therefore
// never stands for merge now.
func LadoIntegrationApproveSubject(session SessionID, heads []string, mode LadoMergeMode) string {
	return string(session) + "@" + strings.Join(heads, ",") + "#" + string(mode)
}

// LadoIntegrationMergeSubject is the presence subject of the developer's
// Merge button on an approved head: "<session>@<head>".
func LadoIntegrationMergeSubject(session SessionID, head string) string {
	return string(session) + "@" + strings.ToLower(head)
}

// LadoAuditIntegrationMergeRequested is the audit action of the developer's
// Merge button on an approved head.
const LadoAuditIntegrationMergeRequested = "integration.merge_requested"

// LadoMergeRequest is the developer's Merge button on one approved PR head
// of an execution. DryRun checks it without presence and changes nothing.
type LadoMergeRequest struct {
	SessionID SessionID
	PRURL     string
	HeadSHA   string
	DryRun    bool
}

// The merge notice lines, after LadoNoticePrefix, each starting with the task
// and its PR as ladoNoticeRef names them. Reasons come from the host, so they
// are cleaned to one line without backticks before they go in.
const (
	ladoNoticeMergeFailed  = "%s병합 실패 — %s, 앱에서 확인"
	ladoNoticeMergeBlocked = "%s병합 보류 — %s. LADO가 병합하지 않았습니다, 앱에서 확인"
)

// LadoNoticeMergeFailed is the line for an approved head of the PR at prURL
// the host kept refusing to merge.
func LadoNoticeMergeFailed(issue int, prURL, reason string) string {
	return ladoNoticeLine(ladoNoticeMergeFailed, ladoNoticeRef(issue, prURL), ladoMergeNoticeReasons([]string{reason}))
}

// LadoNoticeMergeBlocked is the line for an approved head of the PR at prURL
// LADO did not merge because the check before the merge failed, with its
// reasons.
func LadoNoticeMergeBlocked(issue int, prURL string, reasons []string) string {
	return ladoNoticeLine(ladoNoticeMergeBlocked, ladoNoticeRef(issue, prURL), ladoMergeNoticeReasons(reasons))
}

// ladoMergeNoticeReasons joins reasons, each cleaned to one line, "알 수 없는
// 이유" for none.
func ladoMergeNoticeReasons(reasons []string) string {
	cleaned := make([]string, 0, len(reasons))
	for _, reason := range reasons {
		if reason = ladoLogNoticeText(reason); reason != "" {
			cleaned = append(cleaned, reason)
		}
	}
	if len(cleaned) == 0 {
		return "알 수 없는 이유"
	}
	return strings.Join(cleaned, ", ")
}
