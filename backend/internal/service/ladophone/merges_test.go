package ladophone

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

// bindingWith is a detail's binding with one field changed, as the phone
// sends it after the developer picked another choice.
func bindingWith(t *testing.T, raw json.RawMessage, key string, value any) map[string]any {
	t.Helper()
	var b map[string]any
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	b[key] = value
	return b
}

func TestIntegrationDetailSelectsTheRecommendation(t *testing.T) {
	h := newApprovalHarness(t)
	cookie := h.login()
	d := h.detail(cookie, kindIntegration, string(testSession))
	if d.Recommendation == nil || d.Recommendation.Mode != "merge_now" || !strings.Contains(d.Recommendation.Line, "바로 병합을 추천") {
		t.Fatalf("recommendation = %+v, want merge now", d.Recommendation)
	}
	if b := bindingWith(t, d.Binding, "x", nil); b["mergeMode"] != "merge_now" {
		t.Fatalf("binding = %v, want merge_now selected", b)
	}

	h.lado.set(func(f *fakeLado) {
		f.recommendation = domain.LadoMergeRecommendation{Mode: domain.LadoMergeApproveOnly, Reasons: []domain.LadoMergeReason{
			{Code: domain.LadoMergeReasonEarlierOverlap, Issue: 26, PRNumber: 27},
		}}
	})
	d = h.detail(cookie, kindIntegration, string(testSession))
	want := "#26 이 먼저 병합돼야 합니다 — 같은 경로를 고치는 앞선 작업이 아직 병합되지 않음"
	if d.Recommendation == nil || d.Recommendation.Mode != "approve_only" || d.Recommendation.Line != want {
		t.Fatalf("recommendation = %+v, want approve only with %q", d.Recommendation, want)
	}
	if b := bindingWith(t, d.Binding, "x", nil); b["mergeMode"] != "approve_only" {
		t.Fatalf("binding = %v, want approve_only selected", b)
	}
	if !strings.Contains(d.Next, "«승인만»이면 나중에 병합 버튼으로 병합합니다") {
		t.Fatalf("next = %q, want both choices explained", d.Next)
	}
}

func TestIntegrationApprovedAgainstTheRecommendation(t *testing.T) {
	h := newApprovalHarness(t)
	h.lado.set(func(f *fakeLado) {
		f.recommendation = domain.LadoMergeRecommendation{Mode: domain.LadoMergeApproveOnly, Reasons: []domain.LadoMergeReason{{Code: domain.LadoMergeReasonMergeDeploys}}}
	})
	cookie := h.login()
	d := h.detail(cookie, kindIntegration, string(testSession))
	w := h.approveBegin(cookie, kindIntegration, bindingWith(t, d.Binding, "mergeMode", "merge_now"))
	if w.Code != http.StatusOK {
		t.Fatalf("begin against the recommendation: %d %s", w.Code, w.Body)
	}
	b := decodeInto[assertionView](t, w)
	if fw := h.approveFinish(cookie, b.Ceremony, h.key.get(t, b.asBegin(), iPhoneFlags)); fw.Code != http.StatusOK {
		t.Fatalf("finish: %d %s\n%s", fw.Code, fw.Body, h.logs)
	}
	h.lado.read(func(f *fakeLado) {
		if len(f.approveCalls) != 1 || f.approveCalls[0].MergeMode != domain.LadoMergeNow {
			t.Fatalf("approvals = %+v, want one with merge_now", f.approveCalls)
		}
		if p := f.integrated[0].proof; p.SubjectID != string(testSession)+"@"+testHead+"#merge_now" {
			t.Fatalf("proof subject = %q, want the chosen mode", p.SubjectID)
		}
	})
}

func TestIntegrationBindingNeedsAMergeMode(t *testing.T) {
	h := newApprovalHarness(t)
	cookie := h.login()
	d := h.detail(cookie, kindIntegration, string(testSession))
	for _, mode := range []any{"", "later", nil} {
		wantError(t, "a binding without a valid mode", h.approveBegin(cookie, kindIntegration, bindingWith(t, d.Binding, "mergeMode", mode)),
			http.StatusBadRequest, "LADO_PHONE_BAD_REQUEST")
	}
	noApprovals(t, h)
}

// seedApprovedOnly marks the integration's head approved only, its status
// posted, so it waits for the Merge button.
func (h *approvalHarness) seedApprovedOnly(state domain.LadoMergeState, mergeErr string) {
	h.lado.set(func(f *fakeLado) {
		view := f.execs[testSession]
		view.Execution.Integration = domain.LadoExecutionIntegration{
			HeadApproved: true, StatusState: domain.LadoIntegrationStatusPosted,
			MergeMode: domain.LadoMergeApproveOnly, MergeState: state, MergeError: mergeErr,
		}
		view.Task.Execution = view.Execution
		f.execs[testSession] = view
		f.tasks[testProject] = replaceTask(f.tasks[testProject], view.Task)
	})
}

func (h *approvalHarness) list(cookie string) listView {
	h.t.Helper()
	w := h.send(http.MethodGet, "/api/approvals", nil, cookie)
	if w.Code != http.StatusOK {
		h.t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	return decodeInto[listView](h.t, w)
}

func TestMergeButtonOnThePhone(t *testing.T) {
	h := newApprovalHarness(t)
	h.seedApprovedOnly(domain.LadoMergeWaiting, "")
	cookie := h.login()
	var item *struct {
		Kind    string `json:"kind"`
		ID      string `json:"id"`
		Title   string `json:"title"`
		Project string `json:"project"`
		Issue   string `json:"issue"`
		Line    string `json:"line"`
	}
	l := h.list(cookie)
	for i := range l.Items {
		if l.Items[i].Kind == kindMerge {
			item = &l.Items[i]
		}
	}
	if item == nil || item.ID != string(testSession) || item.Line != "승인됨 · 병합 대기 PR #7 → main" {
		t.Fatalf("list = %+v, want the merge of the approved-only head", l.Items)
	}

	d := h.detail(cookie, kindMerge, string(testSession))
	if !d.Approvable || d.Title != "병합할까요? PR #7 → main" {
		t.Fatalf("detail = %+v", d)
	}
	b := h.beginOK(cookie, d)
	if fw := h.approveFinish(cookie, b.Ceremony, h.key.get(t, b.asBegin(), iPhoneFlags)); fw.Code != http.StatusOK {
		t.Fatalf("finish: %d %s\n%s", fw.Code, fw.Body, h.logs)
	}
	h.lado.read(func(f *fakeLado) {
		if len(f.merges) != 1 {
			t.Fatalf("merges = %+v, want one", f.merges)
		}
		m := f.merges[0]
		if m.req.PRURL != testPRURL || m.req.HeadSHA != testHead || m.req.DryRun ||
			m.proof.Action != domain.LadoPresenceIntegrationMerge || m.proof.SubjectID != string(testSession)+"@"+testHead ||
			!strings.HasPrefix(m.proof.Via, domain.LadoPresenceViaPasskey) {
			t.Fatalf("merge = %+v", m)
		}
		if len(f.approveCalls) != 0 {
			t.Fatalf("a merge approved an integration: %+v", f.approveCalls)
		}
	})
	if ev := h.audits.last(t, AuditApproved); ev.SubjectID != string(testSession) {
		t.Fatalf("audit = %+v", ev)
	}
}

func TestMergeButtonRefusedOnThePhone(t *testing.T) {
	h := newApprovalHarness(t)
	h.seedApprovedOnly(domain.LadoMergeBlocked, "head_changed")
	cookie := h.login()
	d := h.detail(cookie, kindMerge, string(testSession))
	if !d.Approvable || !strings.Contains(strings.Join(d.Lines, "\n"), "LADO가 멈춘 이유: head_changed") {
		t.Fatalf("detail = %+v, want a blocked merge with its reason", d)
	}
	h.lado.set(func(f *fakeLado) {
		f.mergeErr = apierr.Conflict("LADO_MERGE_PREFLIGHT_BLOCKED", "blocked", map[string]any{"reasons": []string{"ci_failing"}})
	})
	h.clock.advance(time.Minute) // the phone's dry runs are rate limited
	refused := h.detail(cookie, kindMerge, string(testSession))
	if refused.Approvable || refused.Reason != "병합 전 확인이 어긋나 병합할 수 없습니다: ci_failing" {
		t.Fatalf("detail = %+v, want the check's refusal", refused)
	}
	h.clock.advance(time.Minute)
	wantError(t, "begin a merge the check refuses", h.approveBegin(cookie, kindMerge, d.Binding), http.StatusConflict, "LADO_PHONE_NOT_APPROVABLE")
	h.lado.read(func(f *fakeLado) {
		if len(f.merges) != 0 {
			t.Fatalf("merged %+v", f.merges)
		}
	})
}

func TestNoMergeButtonForHeadsLADOMerges(t *testing.T) {
	for _, state := range []domain.LadoMergeState{domain.LadoMergeQueued, domain.LadoMergeMerging, domain.LadoMergeDBChange} {
		t.Run(string(state), func(t *testing.T) {
			h := newApprovalHarness(t)
			h.seedApprovedOnly(state, "")
			cookie := h.login()
			for _, item := range h.list(cookie).Items {
				if item.Kind == kindMerge {
					t.Fatalf("list = %+v, want no merge", item)
				}
			}
			if d := h.detail(cookie, kindMerge, string(testSession)); d.Approvable {
				t.Fatalf("detail = %+v, want nothing to merge", d)
			}
		})
	}
}
