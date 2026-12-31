package session

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

type fakeLadoMergeVerdicts struct {
	verdicts map[domain.SessionID]domain.LadoMergeVerdict
	err      error
	asked    [][]domain.SessionID
}

func (f *fakeLadoMergeVerdicts) Verdicts(_ context.Context, ids []domain.SessionID) (map[domain.SessionID]domain.LadoMergeVerdict, error) {
	f.asked = append(f.asked, ids)
	return f.verdicts, f.err
}

var ladoMergeAt = time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)

func ladoMergePR(id domain.SessionID, url string) domain.PRFacts {
	return domain.PRFacts{
		URL:          url,
		Number:       7,
		CI:           domain.CIPassing,
		Review:       domain.ReviewNone,
		Mergeability: domain.MergeMergeable,
		SourceBranch: "orchestrator/" + string(id) + "/root",
		TargetBranch: "main",
		HeadSHA:      "head-" + string(id),
		UpdatedAt:    ladoMergeAt,
	}
}

// githubMergeablePR is a GitHub PR the host calls mergeable. Where
// lado/integration is a required check that is only after LADO approved the
// head.
func githubMergeablePR(id domain.SessionID) domain.PRFacts {
	return ladoMergePR(id, "https://github.com/acme/api/pull/"+string(id))
}

// gitlabMergeablePR is a GitLab merge request the host calls mergeable on its
// passing pipeline alone, before anyone approved it.
func gitlabMergeablePR(id domain.SessionID) domain.PRFacts {
	return ladoMergePR(id, "https://gitlab.com/acme/api/-/merge_requests/"+string(id))
}

// hostApprovedPR is a PR a person approved on the host whose mergeability the
// host has not answered yet: it reads Approved, not Mergeable.
func hostApprovedPR(id domain.SessionID) domain.PRFacts {
	pr := githubMergeablePR(id)
	pr.Review = domain.ReviewApproved
	pr.ExternalApproved = true
	pr.Mergeability = domain.MergeUnknown
	return pr
}

func ladoMergedPR(id domain.SessionID) domain.PRFacts {
	pr := githubMergeablePR(id)
	pr.Merged = true
	return pr
}

type ladoMergeSeed struct {
	id         domain.SessionID
	requestID  string
	pr         func(domain.SessionID) domain.PRFacts
	terminated bool
}

var ladoMergeSeeds = []ladoMergeSeed{
	{id: "mer-1", requestID: "lado:entry-1/1", pr: githubMergeablePR},
	{id: "mer-2", pr: githubMergeablePR},
	{id: "mer-3", requestID: "lado:entry-3/1", pr: ladoMergedPR},
	{id: "mer-4", requestID: "lado:entry-4/1", pr: githubMergeablePR, terminated: true},
	{id: "mer-5", requestID: "lado:entry-5/1", pr: githubMergeablePR},
	{id: "mer-6", requestID: "lado:entry-6/1", pr: gitlabMergeablePR},
	{id: "mer-7", requestID: "lado:entry-7/1", pr: githubMergeablePR},
	{id: "mer-8", requestID: "lado:entry-8/1", pr: gitlabMergeablePR},
	{id: "mer-9", requestID: "lado:entry-9/1", pr: hostApprovedPR},
}

// ladoMergeLive are the seeded sessions that are live with an open PR: the
// only ones a verdict is read for.
var ladoMergeLive = []domain.SessionID{"mer-1", "mer-2", "mer-5", "mer-6", "mer-7", "mer-8", "mer-9"}

func ladoMergeFixture(verdicts *fakeLadoMergeVerdicts) *Service {
	st := newFakeStore()
	for _, seed := range ladoMergeSeeds {
		st.sessions[seed.id] = domain.SessionRecord{
			ID: seed.id, ProjectID: "mer", Kind: domain.KindWorker, ClientRequestID: seed.requestID,
			IsTerminated: seed.terminated, CreatedAt: ladoMergeAt, UpdatedAt: ladoMergeAt,
		}
		st.prFacts[seed.id] = []domain.PRFacts{seed.pr(seed.id)}
	}
	svc := NewWithDeps(Deps{Store: st})
	svc.clock = func() time.Time { return ladoMergeAt.Add(time.Minute) }
	if verdicts != nil {
		svc.SetLadoMergeVerdicts(verdicts)
	}
	return svc
}

func listedByID(t *testing.T, svc *Service) map[domain.SessionID]domain.Session {
	t.Helper()
	got, err := svc.List(context.Background(), ListFilter{ProjectID: "mer"})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[domain.SessionID]domain.Session{}
	for _, sess := range got {
		byID[sess.ID] = sess
	}
	return byID
}

type sessionFace struct {
	status  domain.SessionStatus
	column  domain.KanbanColumn
	display domain.DisplayStatus
	scm     domain.SessionStatus
}

func faceOf(sess domain.Session) sessionFace {
	return sessionFace{status: sess.Status, column: sess.KanbanColumn, display: sess.DisplayStatus, scm: sess.SCMStatus}
}

var (
	mergeableFace = sessionFace{status: domain.StatusMergeable, column: domain.KanbanReady, display: "Mergeable", scm: domain.StatusMergeable}
	approvedFace  = sessionFace{status: domain.StatusApproved, column: domain.KanbanReady, display: "Approved", scm: domain.StatusApproved}
	onHoldFace    = sessionFace{status: domain.StatusPROpen, column: domain.KanbanValidating, display: domain.DisplayMergeOnHold, scm: domain.StatusPROpen}
)

// A LADO execution that is not ready lowers what the PR facts alone would
// show, on a GitHub PR and on a GitLab merge request alike, and only that
// session. One a person acts on next keeps what the host says (#115).
func TestListLowersMergeableLadoSessionsThatAreNotReady(t *testing.T) {
	before := listedByID(t, ladoMergeFixture(nil))

	pending := domain.LadoMergeVerdict{Ready: true, State: domain.LadoTaskIntegrationPending}
	rows := []struct {
		name    string
		id      domain.SessionID
		plain   sessionFace
		verdict domain.LadoMergeVerdict
		want    sessionFace
	}{
		{
			name: "GitHub PR, mergeable once approved, while LADO merges it", id: "mer-1", plain: mergeableFace,
			verdict: domain.LadoMergeVerdict{State: domain.LadoTaskIntegrating, Reason: domain.LadoIntegratingMerging},
			want:    onHoldFace,
		},
		{
			name: "GitLab merge request, mergeable on its pipeline alone, whose head must be verified again", id: "mer-6", plain: mergeableFace,
			verdict: domain.LadoMergeVerdict{State: domain.LadoTaskValidating, Reason: domain.LadoCodeBaseOverlap},
			want:    onHoldFace,
		},
		{
			name: "held behind an earlier task that changes the same files", id: "mer-8", plain: mergeableFace,
			verdict: pending.HeldBehind(domain.LadoMergeReason{
				Code: domain.LadoMergeReasonEarlierOverlap, Issue: 41, PRNumber: 42, PRURL: "https://gitlab.com/acme/api/-/merge_requests/42",
			}),
			want: onHoldFace,
		},
		{
			name: "approved on the host, its merge stopped", id: "mer-9", plain: approvedFace,
			verdict: domain.LadoMergeVerdict{State: domain.LadoTaskIntegrating, Reason: domain.LadoIntegratingMergeBlocked},
			want:    onHoldFace,
		},
		{
			name: "waiting for the integration approval", id: "mer-5", plain: mergeableFace,
			verdict: pending,
			want:    mergeableFace,
		},
		{
			name: "approved without merging, waiting for the Merge button", id: "mer-7", plain: mergeableFace,
			verdict: domain.LadoMergeVerdict{Ready: true, State: domain.LadoTaskIntegrating, Reason: domain.LadoIntegratingMergeWaiting},
			want:    mergeableFace,
		},
	}
	verdicts := &fakeLadoMergeVerdicts{verdicts: map[domain.SessionID]domain.LadoMergeVerdict{}}
	for _, row := range rows {
		verdicts.verdicts[row.id] = row.verdict
	}
	svc := ladoMergeFixture(verdicts)
	after := listedByID(t, svc)

	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			if got := faceOf(before[row.id]); got != row.plain {
				t.Fatalf("without verdicts = %+v, want %+v", got, row.plain)
			}
			sess := after[row.id]
			if got := faceOf(sess); got != row.want {
				t.Fatalf("with the verdict = %+v, want %+v", got, row.want)
			}
			if sess.LadoMerge == nil || !reflect.DeepEqual(*sess.LadoMerge, row.verdict) {
				t.Fatalf("ladoMerge = %+v, want %+v", sess.LadoMerge, row.verdict)
			}
			one, err := svc.Get(context.Background(), row.id)
			if err != nil {
				t.Fatal(err)
			}
			if faceOf(one) != row.want || one.LadoMerge == nil || !reflect.DeepEqual(*one.LadoMerge, row.verdict) {
				t.Fatalf("Get = %+v ladoMerge %+v, want the listed card", faceOf(one), one.LadoMerge)
			}
		})
	}
	if earlier := after["mer-8"].LadoMerge.Earlier; earlier == nil || earlier.Issue != 41 || earlier.PRNumber != 42 {
		t.Fatalf("mer-8 earlier = %+v, want issue 41 and PR 42", earlier)
	}
	for _, id := range []domain.SessionID{"mer-2", "mer-3", "mer-4"} {
		if faceOf(after[id]) != faceOf(before[id]) || after[id].LadoMerge != nil {
			t.Fatalf("%s = %+v ladoMerge %+v, want unchanged %+v without ladoMerge", id, faceOf(after[id]), after[id].LadoMerge, faceOf(before[id]))
		}
	}
	if len(verdicts.asked) == 0 {
		t.Fatal("the list read no verdicts")
	}
	listRead := slices.Sorted(slices.Values(verdicts.asked[0]))
	if !slices.Equal(listRead, ladoMergeLive) {
		t.Fatalf("list read verdicts of %v, want one read of the live sessions with an open PR %v", listRead, ladoMergeLive)
	}
	if singles := verdicts.asked[1:]; len(singles) != len(rows) {
		t.Fatalf("verdict reads after the list = %v, want one per Get", singles)
	}
}

// When the LADO state cannot be read, only LADO workers stop looking mergeable.
func TestListFailsClosedOnlyForLadoWorkersWhenVerdictsCannotBeRead(t *testing.T) {
	before := listedByID(t, ladoMergeFixture(nil))
	after := listedByID(t, ladoMergeFixture(&fakeLadoMergeVerdicts{err: errors.New("database is locked")}))

	for _, id := range []domain.SessionID{"mer-1", "mer-5", "mer-6", "mer-7", "mer-8", "mer-9"} {
		sess := after[id]
		if got := faceOf(sess); got != onHoldFace {
			t.Fatalf("%s = %+v, want %+v", id, got, onHoldFace)
		}
		if sess.LadoMerge == nil || !reflect.DeepEqual(*sess.LadoMerge, domain.LadoMergeUnreadable()) {
			t.Fatalf("%s ladoMerge = %+v, want %+v", id, sess.LadoMerge, domain.LadoMergeUnreadable())
		}
	}
	for _, id := range []domain.SessionID{"mer-2", "mer-3", "mer-4"} {
		if faceOf(after[id]) != faceOf(before[id]) || after[id].LadoMerge != nil {
			t.Fatalf("%s = %+v ladoMerge %+v, want unchanged %+v", id, faceOf(after[id]), after[id].LadoMerge, faceOf(before[id]))
		}
	}
}
