package controllers

// LADO fork: verification, integration approval and project protection
// routes (step 8 plan §15; docs/LJY-PRD/TDD.md §7.1, §8 and §13). The
// integration approval reads the raw body first, because its presence proof
// signs the body's sha256.

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoverify"
)

// LadoVerifyService is the controller-facing verification contract.
type LadoVerifyService interface {
	Head(ctx context.Context, session domain.SessionID, prURL, headSHA, target string) (ladoverify.HeadView, error)
	ApproveIntegration(ctx context.Context, in ladoverify.ApproveInput) (ladoverify.ApproveResult, error)
	RepostIntegrationStatusOf(ctx context.Context, session domain.SessionID, prURL string) (domain.LadoIntegrationApproval, error)
	RunChecksAgain(ctx context.Context, session domain.SessionID) (ladoverify.RunAgain, error)
	CheckLog(ctx context.Context, session domain.SessionID, runID string) ([]byte, error)
	Protection(ctx context.Context, projectID domain.ProjectID, refresh bool) ([]ladoverify.ProtectionRead, error)
}

const (
	ladoIntegrationApprovePath = "/api/v1/lado/executions/{sessionId}/integration-approve"
	ladoIntegrationStatusPath  = "/api/v1/lado/executions/{sessionId}/integration-status"
	ladoChecksRunPath          = "/api/v1/lado/executions/{sessionId}/checks/run"
	ladoCheckLogPath           = "/api/v1/lado/executions/{sessionId}/checks/{checkRunId}/log"
	ladoProjectProtectionPath  = "/api/v1/lado/projects/{projectId}/protection"
)

// registerVerify mounts the verification routes.
func (c *LadoController) registerVerify(r chi.Router) {
	r.Post("/lado/executions/{sessionId}/integration-approve", c.approveIntegration)
	r.Post("/lado/executions/{sessionId}/integration-status", c.repostIntegrationStatus)
	r.Post("/lado/executions/{sessionId}/checks/run", c.runChecks)
	r.Get("/lado/executions/{sessionId}/checks/{checkRunId}/log", c.getCheckLog)
	r.Get("/lado/projects/{projectId}/protection", c.getProjectProtection)
}

func (c *LadoController) approveIntegration(w http.ResponseWriter, r *http.Request) {
	if c.Verify == nil {
		apispec.NotImplemented(w, r, "POST", ladoIntegrationApprovePath)
		return
	}
	// The approval needs a presence proof over these exact bytes. Its
	// subject names the heads the body names, so the service checks it
	// first, before it reads anything but the execution.
	body, ok := readLadoPresenceBody(w, r, maxLadoPresenceBody)
	if !ok {
		return
	}
	var req ApproveLadoIntegrationRequest
	if !decodeLadoBytes(w, r, body, &req) {
		return
	}
	if problem := ladoApproveRequestProblem(req); problem != "" {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", problem, nil)
		return
	}
	in := ladoverify.ApproveInput{
		SessionID:          ladoSessionID(r),
		PRURL:              req.PRURL,
		HeadSHA:            req.HeadSHA,
		VerificationSHA256: req.VerificationSHA256,
		Acknowledge:        req.Acknowledge,
		DryRun:             req.DryRun,
		MergeMode:          domain.LadoMergeMode(req.MergeMode),
	}
	for _, pr := range req.PRs {
		in.PRs = append(in.PRs, ladoverify.ApprovePR{
			PRURL: pr.PRURL, HeadSHA: pr.HeadSHA, VerificationSHA256: pr.VerificationSHA256, Acknowledge: pr.Acknowledge,
		})
	}
	// A preview needs no confirmation, so it never checks one.
	if !req.DryRun {
		in.Presence = c.presenceCheck(r, body)
	}
	result, err := c.Verify.ApproveIntegration(r.Context(), in)
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	resp := LadoIntegrationApproveResponse{
		Verification:       ladoVerificationResponse(result.Verification, result.SHA256),
		VerificationSHA256: result.SHA256,
		Confirm:            ladoOrEmptyStrings(result.Confirm),
		Approval:           ladoIntegrationApprovalResponse(result.Approval),
		PRs:                make([]LadoIntegrationApprovePRResponse, 0, len(result.PRs)),
		Recommendation:     ladoMergeRecommendationResponse(result.Recommendation),
	}
	for _, pr := range result.PRs {
		resp.PRs = append(resp.PRs, LadoIntegrationApprovePRResponse{
			PRURL:              pr.PRURL,
			Verification:       ladoVerificationResponse(pr.Verification, pr.SHA256),
			VerificationSHA256: pr.SHA256,
			Confirm:            ladoOrEmptyStrings(pr.Confirm),
			Approval:           ladoIntegrationApprovalResponse(pr.Approval),
		})
	}
	envelope.WriteJSON(w, http.StatusOK, resp)
}

// ladoApproveRequestProblem says what is wrong with the PRs an integration
// approval names in prs, empty when nothing is: each needs its PR and head,
// and prs leaves the single PR's fields out. A body without prs goes to the
// service as it did before the task's PRs were approved together.
func ladoApproveRequestProblem(req ApproveLadoIntegrationRequest) string {
	if len(req.PRs) == 0 {
		return ""
	}
	if req.PRURL != "" || req.HeadSHA != "" || req.VerificationSHA256 != "" || len(req.Acknowledge) > 0 {
		return "Name the pull requests in prs, or one in prUrl and headSha, not both"
	}
	for _, pr := range req.PRs {
		if pr.PRURL == "" || pr.HeadSHA == "" {
			return "Name each pull request of prs and its head"
		}
	}
	return ""
}

// repostIntegrationStatus posts the approved head's lado/integration status
// again: of the open tracked PR the prUrl query names, else of the first in
// merge order. The head is approved already and the same status goes up, so
// it needs no presence proof.
func (c *LadoController) repostIntegrationStatus(w http.ResponseWriter, r *http.Request) {
	if c.Verify == nil {
		apispec.NotImplemented(w, r, "POST", ladoIntegrationStatusPath)
		return
	}
	approval, err := c.Verify.RepostIntegrationStatusOf(r.Context(), ladoSessionID(r), r.URL.Query().Get("prUrl"))
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ladoIntegrationApprovalResponse(&approval))
}

func (c *LadoController) runChecks(w http.ResponseWriter, r *http.Request) {
	if c.Verify == nil {
		apispec.NotImplemented(w, r, "POST", ladoChecksRunPath)
		return
	}
	again, err := c.Verify.RunChecksAgain(r.Context(), ladoSessionID(r))
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusAccepted, LadoRunChecksResponse{HeadSHA: again.HeadSHA, Commands: ladoOrEmptyStrings(again.Commands)})
}

func (c *LadoController) getCheckLog(w http.ResponseWriter, r *http.Request) {
	if c.Verify == nil {
		apispec.NotImplemented(w, r, "GET", ladoCheckLogPath)
		return
	}
	log, err := c.Verify.CheckLog(r.Context(), ladoSessionID(r), chi.URLParam(r, "checkRunId"))
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	// The log is what a command printed; it is never rendered as markup.
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(log) //nolint:gosec // G705: served as text/plain with nosniff, never as markup.
}

func (c *LadoController) getProjectProtection(w http.ResponseWriter, r *http.Request) {
	if c.Verify == nil {
		apispec.NotImplemented(w, r, "GET", ladoProjectProtectionPath)
		return
	}
	refresh := false
	if raw := r.URL.Query().Get("refresh"); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_QUERY", "refresh must be true or false", nil)
			return
		}
		refresh = value
	}
	projectID := ladoProjectID(r)
	reads, err := c.Verify.Protection(r.Context(), projectID, refresh)
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	resp := LadoProjectProtectionResponse{ProjectID: string(projectID), Repositories: make([]LadoBranchProtectionResponse, 0, len(reads))}
	for _, read := range reads {
		resp.Repositories = append(resp.Repositories, ladoBranchProtectionResponse(read))
	}
	envelope.WriteJSON(w, http.StatusOK, resp)
}

func ladoSessionID(r *http.Request) domain.SessionID {
	return domain.SessionID(chi.URLParam(r, "sessionId"))
}

// ladoOrEmptyStrings returns values, or an empty list for nil.
func ladoOrEmptyStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

// ladoProtectionStates maps the protection item's codes to a branch's
// state; a plain pass is protected.
var ladoProtectionStates = map[string]string{
	"":                               "protected",
	domain.LadoCodeUnprotected:       "unprotected",
	domain.LadoCodeProtectionUnknown: "unknown",
	domain.LadoCodeUnprotectedGitLab: "unsupported",
}

// ladoBranchProtectionResponse evaluates a read of a base branch's rules as
// the protection item does, with its error redacted.
func ladoBranchProtectionResponse(read ladoverify.ProtectionRead) LadoBranchProtectionResponse {
	resp := LadoBranchProtectionResponse{
		Repository:     domain.LadoRepoRef(read.Repo),
		Branch:         read.Branch,
		State:          "unknown",
		Missing:        []string{},
		RequiredChecks: []string{},
		CheckedAt:      ladoOptionalTime(read.ReadAt),
	}
	item, err := ladoverify.EvaluateProtection(read)
	var details domain.LadoProtectionDetails
	if err == nil {
		err = json.Unmarshal(item.Details, &details)
	}
	if err != nil {
		resp.Error = "LADO could not evaluate the rules."
		return resp
	}
	if state, ok := ladoProtectionStates[item.Code]; ok {
		resp.State = state
	}
	resp.Missing = ladoOrEmptyStrings(details.Missing)
	resp.RequiredChecks = ladoOrEmptyStrings(details.RequiredChecks)
	resp.Error = read.ErrorMessage()
	return resp
}

// ladoVerificationResponse is a verification record with its hash, and the
// evidence of each acceptance criterion from its evidence item.
func ladoVerificationResponse(v domain.LadoVerification, sum string) LadoVerificationResponse {
	outcome, reason := v.Overall()
	resp := LadoVerificationResponse{
		HeadSHA:    v.HeadSHA,
		PRURL:      v.PRURL,
		Outcome:    string(outcome),
		Reason:     reason,
		SHA256:     sum,
		Items:      make([]LadoVerifyItemResponse, 0, len(v.Items)),
		Evidence:   []LadoEvidenceCriterionResponse{},
		ComputedAt: v.ComputedAt,
	}
	for _, item := range v.Items {
		entry := LadoVerifyItemResponse{Kind: string(item.Kind), Outcome: string(item.Outcome), Code: item.Code}
		// Details are the kind's struct, stored as JSON with the same keys;
		// a record that cannot be read keeps empty details.
		if len(item.Details) > 0 {
			_ = json.Unmarshal(item.Details, &entry.Details)
		}
		if item.Kind == domain.LadoVerifyProtection {
			// The read's message is kept next to the record, outside its hash.
			entry.Details.Error = v.ProtectionError
		}
		if item.Kind == domain.LadoVerifyEvidence && entry.Details.Criteria != nil {
			resp.Evidence = entry.Details.Criteria
		}
		resp.Items = append(resp.Items, entry)
	}
	return resp
}

// ladoHeadVerificationResponse is the execution view's record, nil without
// one, with the PR's unresolved review threads beside it (LADO #85).
func ladoHeadVerificationResponse(head ladoverify.HeadView) *LadoVerificationResponse {
	if head.Verification == nil {
		return nil
	}
	resp := ladoVerificationResponse(*head.Verification, head.SHA256)
	resp.UnresolvedReviewThreads = head.UnresolvedReviewThreads
	return &resp
}

func ladoIntegrationApprovalResponse(approval *domain.LadoIntegrationApproval) *LadoIntegrationApprovalResponse {
	if approval == nil {
		return nil
	}
	return &LadoIntegrationApprovalResponse{
		ID:                 approval.ID,
		HeadSHA:            approval.HeadSHA,
		TargetBranch:       approval.TargetBranch,
		VerificationSHA256: approval.VerificationSHA256,
		Acknowledged:       ladoOrEmptyStrings(approval.Acknowledged),
		Actor:              approval.Actor,
		ApprovedAt:         approval.ApprovedAt,
		StatusState:        string(approval.StatusState),
		StatusAttempts:     approval.StatusAttempts,
		StatusPostedAt:     ladoOptionalTime(approval.StatusPostedAt),
		StatusError:        approval.StatusError,
		Merge:              ladoIntegrationMergeResponse(approval.Merge),
	}
}

// ladoIntegrationMergeResponse is an approval's merge, nil without one.
func ladoIntegrationMergeResponse(m *domain.LadoIntegrationMerge) *LadoIntegrationMergeResponse {
	if m == nil {
		return nil
	}
	return &LadoIntegrationMergeResponse{
		PRURL:           m.PRURL,
		HeadSHA:         m.HeadSHA,
		Mode:            string(m.Mode),
		RecommendedMode: string(m.Recommended),
		Reasons:         ladoMergeReasonResponses(m.Reasons),
		State:           string(m.State),
		Error:           m.Error,
		Attempts:        m.Attempts,
		StartedAt:       ladoOptionalTime(m.StartedAt),
		UpdatedAt:       m.UpdatedAt,
		RequestedBy:     m.RequestedBy,
	}
}

// ladoMergeRecommendationResponse is LADO's merge recommendation.
func ladoMergeRecommendationResponse(rec domain.LadoMergeRecommendation) LadoMergeRecommendationResponse {
	mode := rec.Mode
	if !mode.Valid() {
		mode = domain.LadoMergeNow
	}
	return LadoMergeRecommendationResponse{Mode: string(mode), Reasons: ladoMergeReasonResponses(rec.Reasons), Fixed: rec.Fixed}
}

func ladoMergeReasonResponses(reasons []domain.LadoMergeReason) []LadoMergeReasonResponse {
	out := make([]LadoMergeReasonResponse, 0, len(reasons))
	for _, r := range reasons {
		out = append(out, LadoMergeReasonResponse{
			Code: r.Code, TaskID: string(r.TaskID), Issue: r.Issue, PRURL: r.PRURL, PRNumber: r.PRNumber, Paths: r.Paths,
		})
	}
	return out
}
