package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
)

// LadoTaskID identifies a LADO task.
type LadoTaskID string

// ErrLadoIssueHasTask means the issue already belongs to a task that is not
// cancelled. One issue has at most one live task (docs/LJY-PRD/TDD.md §3.1).
var ErrLadoIssueHasTask = errors.New("the issue already has a LADO task")

// LadoTask is LADO's record of one issue it works on (docs/LJY-PRD/TDD.md
// §3.1). The issue on the project's repository is the work item; the task
// keeps the facts LADO last observed about it, and the tracker stays the
// owner of the issue's text and state.
type LadoTask struct {
	ID        LadoTaskID
	ProjectID ProjectID
	// Repo is the repository whose tracker holds the issue. A workspace
	// project has several; the task records which one, also while LADO is
	// still creating the issue.
	Repo TrackerRepo
	// IssueRef is the canonical issue id. It is empty only while LADO creates
	// the issue, and such a task is never shown.
	IssueRef IssueID
	// Source is how the task came to be: LadoTaskSourceLog for a task the
	// log watch created from a production incident, empty for one the
	// developer created or imported.
	Source string
	// Agent and Model are the developer's choices for the task's execution.
	Agent       string
	Model       string
	Issue       LadoObservedIssue
	CreatedAt   time.Time
	UpdatedAt   time.Time
	CancelledAt time.Time
	// Plan holds the facts about the task's plans that its state derives
	// from. Store reads that list or get tasks fill it.
	Plan LadoTaskPlan
	// Queue is the queue entry of the newest approval, zero when it has none.
	Queue LadoQueueEntry
	// Execution is the task's newest execution that can open its pull
	// request, a single worker's or an integration worker's, zero when it has
	// none.
	Execution LadoExecution
	// Parts is how far the parts run of Queue got, zero without one.
	Parts LadoTaskPartsSummary
}

// LadoTaskPlan is what a task's state needs to know about its plans: the
// newest plan request, the newest revision, the revision the newest approval
// covers, and the rules of that approval then and now.
type LadoTaskPlan struct {
	Request LadoPlanRequest
	// Critique is the newest review of Request's draft, zero when it has
	// none.
	Critique LadoPlanCritique
	Latest   LadoPlanRevision
	// Approval is the newest approval of any of the task's revisions. It is
	// valid only while it covers the latest revision with that revision's
	// sha256 (docs/LJY-PRD/TDD.md §3.2).
	Approval LadoPlanApproval
	// Snapshot is the rule snapshot of the newest approval. It is empty for
	// an approval given before LADO had rules.
	Snapshot LadoPolicySnapshotRef
	// PolicySHA256 is the snapshot hash the rules give the approved revision
	// now. The task service fills it; empty means it was not computed.
	PolicySHA256 string
}

// RulesChanged reports whether the rules now differ from the ones the newest
// approval fixed. Without a current hash it reports no change.
func (p LadoTaskPlan) RulesChanged() bool {
	return p.PolicySHA256 != "" && p.Snapshot.SHA256 != p.PolicySHA256
}

// ApprovalValid reports whether the newest approval covers the latest
// revision, byte for byte.
func (p LadoTaskPlan) ApprovalValid() bool {
	return p.Latest.ID != "" && p.Approval.RevisionID == p.Latest.ID && p.Approval.SHA256 == p.Latest.SHA256
}

// RequestPending reports whether the newest plan request still waits for a
// revision: no revision came after it and LADO has not given up delivering it.
func (p LadoTaskPlan) RequestPending() bool {
	if p.Request.ID == "" || !p.Request.FailedAt.IsZero() {
		return false
	}
	return p.Latest.ID == "" || p.Latest.RequestID != p.Request.ID
}

// LadoObservedIssue is what LADO last read from a task's issue.
type LadoObservedIssue struct {
	Title string
	State NormalizedIssueState
	URL   string
	// SnapshotSHA256 is the sha256 of the issue's canonical snapshot.
	SnapshotSHA256 string
	ObservedAt     time.Time
}

// LadoTaskState is a task's derived state (docs/LJY-PRD/TDD.md §3.2). It is
// computed at read time and never stored.
type LadoTaskState string

// Task states (docs/LJY-PRD/TDD.md §3.2).
const (
	LadoTaskDraft          LadoTaskState = "draft"
	LadoTaskPlanned        LadoTaskState = "planned"
	LadoTaskReviewRequired LadoTaskState = "review_required"
	LadoTaskBlocked        LadoTaskState = "blocked"
	// LadoTaskApproved stays for the API's state enum, but State no longer
	// returns it: a valid approval now has its queue entry, so the task is
	// Queued or later, and an approval given before the queue existed asks to
	// be approved again (LadoReviewApprovedBeforeQueue).
	LadoTaskApproved    LadoTaskState = "approved"
	LadoTaskQueued      LadoTaskState = "queued"
	LadoTaskDispatching LadoTaskState = "dispatching"
	LadoTaskRunning     LadoTaskState = "running"
	// LadoTaskValidating, LadoTaskIntegrationPending and LadoTaskIntegrating
	// follow an execution's open PR: its current head is being verified,
	// verified and waiting for the integration approval, or approved.
	LadoTaskValidating         LadoTaskState = "validating"
	LadoTaskIntegrationPending LadoTaskState = "integration_pending"
	LadoTaskIntegrating        LadoTaskState = "integrating"
	LadoTaskFailed             LadoTaskState = "failed"
	LadoTaskCompleted          LadoTaskState = "completed"
	LadoTaskCancelled          LadoTaskState = "cancelled"
	LadoTaskClosedUnmerged     LadoTaskState = "closed_unmerged"
)

// Reasons of the states after a PR. A Validating task's reason is otherwise
// the code of the verification item that fails or waits first (LadoCode*).
const (
	// LadoValidatingVerifying means the PR's current head has no
	// verification record yet.
	LadoValidatingVerifying = "verifying"
	// LadoIntegratingStatusNotPosted means LADO could not post the
	// lado/integration commit status on the approved head; it tries again.
	LadoIntegratingStatusNotPosted = "status_not_posted"
	// LadoIntegratingMergeWaiting means the head was approved without
	// merging (LadoMergeApproveOnly) and waits for the developer's Merge
	// button (#31).
	LadoIntegratingMergeWaiting = "merge_waiting"
	// LadoIntegratingMerging means LADO merges the approved head: it waits
	// for its turn in the plan's order or its status, or the host to accept
	// the merge (#31).
	LadoIntegratingMerging = "merging"
	// LadoIntegratingMergeBlocked means LADO did not merge the approved head
	// because the check before the merge failed, and
	// LadoIntegratingMergeFailed that the host kept refusing the merge. Both
	// wait for the developer's Merge button (#31).
	LadoIntegratingMergeBlocked = "merge_blocked"
	LadoIntegratingMergeFailed  = "merge_failed"
	// LadoCompletedWithoutApproval means the PR merged a head that had no
	// integration approval.
	LadoCompletedWithoutApproval = "merged_without_approval"
	// LadoValidatingMergeConflict means the open PR conflicts with the
	// branch it merges into.
	LadoValidatingMergeConflict = "merge_conflict"
	// LadoValidatingResolving means a LADO resolve worker takes the base
	// into the PR's branch, its run's own session having ended.
	LadoValidatingResolving = "resolving"
	// LadoValidatingConflictUnresolved means LADO's resolve workers failed
	// LadoMaxResolveAttempts times in a row, or one asked for a person: the
	// owner resolves the PR.
	LadoValidatingConflictUnresolved = "conflict_unresolved"
	// LadoValidatingPRMissing means a repository the execution is expected
	// to open a PR in has none yet (#64, LadoExecution.MissingPRRepos).
	LadoValidatingPRMissing = "pr_missing"
	// LadoRunningReportedPRUntracked means the worker reported a PR its
	// session does not have (#71, LadoExecution.ReportedPRs): a Running
	// execution without a PR, or one with several PRs that LADO still
	// attaches a reported PR to before it may be approved.
	LadoRunningReportedPRUntracked = "reported_pr_untracked"
)

// State derives the task's state now, as StateAt does.
func (t LadoTask) State() LadoTaskState {
	return t.StateAt(time.Now())
}

// StateAt derives the task's state at now. A cancelled task is Cancelled.
// After dispatch its execution decides: Completed once the PR merged, Closed
// unmerged once the PR closed without a merge, Failed when the run timed out
// or its session ended without a PR, and Running while it has no PR. With
// its PR open, a conflict LADO's resolve workers could not resolve, one they
// resolve, a conflict and a base that moved under the head with a change to
// the same paths keep it Validating, in that order and even when the head
// was approved. Otherwise the PR's current head decides: Integrating once it has an
// integration approval, Integration pending once its verification record
// passes or needs confirming, and Validating while it has no record or one
// that waits or fails. A failed run leaves a task whose issue is closed
// Closed unmerged, and a run of an older approval no longer counts once it
// ended without a merge: it still does while it runs, is verified or is
// integrated. Without an execution, a closed issue makes the task Closed
// unmerged. A valid approval needs review when the rules changed since it or
// its queue entry was marked so, and is Blocked when its snapshot holds a
// blocking problem or the entry was blocked; review wins over Blocked. An
// entry out of attempts is Failed, one a lease holds is Dispatching, and one
// that waits is Queued. A valid approval without an entry that can still run
// needs review too: approving again queues the task. A task whose latest
// revision has no valid approval is Planned, and one without a revision a
// Draft.
func (t LadoTask) StateAt(now time.Time) LadoTaskState {
	state, _ := t.stateAt(now)
	return state
}

// StateReason returns the reason behind the task's state now: what needs
// review (LadoReview*), what blocks it (LadoBlocked*), why it failed
// (LadoFailed*), why its queue entry waits (LadoWaiting*), what its PR's
// head waits for or fails on (LadoValidatingVerifying or a LadoCode*), that
// the PR conflicts or LADO resolves it (LadoValidatingMergeConflict,
// LadoValidatingResolving, LadoValidatingConflictUnresolved), that
// the approved head's commit status is not posted
// (LadoIntegratingStatusNotPosted), where LADO's merge of the approved head
// stands (LadoIntegratingMerge*, #31), or that the merged head had no
// integration approval (LadoCompletedWithoutApproval). Other states have
// none.
func (t LadoTask) StateReason() string {
	_, reason := t.stateAt(time.Now())
	return reason
}

// CurrentExecution returns the task's execution when it still decides the
// task's state: it ran for the newest approval, or it runs, is verified, is
// integrated or merged. A run of an older approval that ended without a
// merge (it failed, or its PR closed) is history: a task approved again
// after such a run shows its new entry, and false comes back.
func (t LadoTask) CurrentExecution() (LadoExecution, bool) {
	e := t.Execution
	if e.SessionID == "" {
		return LadoExecution{}, false
	}
	if e.PlanApprovalID == t.Plan.Approval.ID {
		return e, true
	}
	switch state, _ := e.taskState(); state {
	case LadoTaskRunning, LadoTaskValidating, LadoTaskIntegrationPending, LadoTaskIntegrating, LadoTaskCompleted:
		return e, true
	}
	return LadoExecution{}, false
}

func (t LadoTask) stateAt(now time.Time) (LadoTaskState, string) {
	if !t.CancelledAt.IsZero() {
		return LadoTaskCancelled, ""
	}
	closed := t.Issue.State == IssueDone || t.Issue.State == IssueCancelled
	if e, current := t.CurrentExecution(); current {
		if state, reason := e.taskState(); state != LadoTaskFailed || !closed {
			return state, reason
		}
	}
	if closed {
		return LadoTaskClosedUnmerged, ""
	}
	// The approval's facts, its queue entry among them, count only while it
	// covers the latest revision.
	if !t.Plan.ApprovalValid() {
		if t.Plan.Latest.ID != "" {
			return LadoTaskPlanned, ""
		}
		return LadoTaskDraft, ""
	}
	// Task reads carry the newest approval's entry; another one is not this
	// approval's.
	var entryState LadoQueueState
	if t.Queue.ID != "" && t.Queue.PlanApprovalID == t.Plan.Approval.ID {
		entryState = t.Queue.State(now)
	}
	if entryState == LadoQueueRunningParts {
		// The parts' workers run, and the integration worker, which opens
		// the pull request, has not started yet. As with a dispatched
		// worker, later rule changes do not stop them.
		return LadoTaskRunning, ""
	}
	switch {
	case t.Plan.RulesChanged():
		return LadoTaskReviewRequired, LadoReviewRulesChanged
	case entryState == LadoQueueReviewRequired:
		return LadoTaskReviewRequired, t.Queue.ReviewRequiredReason
	case t.Plan.Snapshot.Blocking:
		return LadoTaskBlocked, LadoBlockedSnapshot
	case entryState == LadoQueueBlocked:
		return LadoTaskBlocked, t.Queue.BlockedReason
	case entryState == LadoQueueFailed:
		return LadoTaskFailed, LadoFailedAttemptsExhausted
	case entryState == LadoQueueDispatching:
		return LadoTaskDispatching, ""
	case entryState == LadoQueueQueued || entryState == LadoQueueWaiting:
		return LadoTaskQueued, t.Queue.WaitingReason
	case entryState == LadoQueueDispatched:
		// Task reads carry a dispatched entry's execution; without it, the
		// entry still says a session runs.
		return LadoTaskRunning, ""
	default:
		// No entry, or one that was superseded or cancelled.
		return LadoTaskReviewRequired, LadoReviewApprovedBeforeQueue
	}
}

// State is the state the execution gives its task, and its reason: what the
// run panel shows for the run itself, as the daemon derives it (decision l;
// a task shows another state only when it was cancelled, its issue closed
// or it was approved again after this run failed).
func (e LadoExecution) State() (LadoTaskState, string) {
	return e.taskState()
}

// taskState is the state an execution gives its task. An execution with at
// most one tracked PR and at most one expected repository gets its PR's state
// (prState). One with more gathers its tracked PRs' states (#64), in merge
// order: a closed PR makes it Closed unmerged, and it is Completed once every
// PR merged and none is missing, without approval when any merged head had
// none. Otherwise the first open PR that is Validating gives its reason, then
// a repository still without a PR keeps it Validating (LadoValidatingPRMissing),
// then so does a reported PR LADO still attaches to the session
// (LadoRunningReportedPRUntracked, PendingReportedPRs), then a PR waiting
// for its approval makes it Integration pending, and it is Integrating once
// every open PR's head is approved. Before any PR opens it is Running or
// Failed as with one PR.
func (e LadoExecution) taskState() (LadoTaskState, string) {
	if len(e.PRs) <= 1 && len(e.PRRepos) <= 1 {
		return e.prState()
	}
	tracked := e.TrackedPRs()
	if len(tracked) == 0 {
		return e.prState()
	}
	states := make([]LadoTaskState, len(tracked))
	reasons := make([]string, len(tracked))
	for i, pr := range tracked {
		states[i], reasons[i] = e.TrackedPRState(pr)
	}
	missing := len(e.MissingPRRepos()) > 0
	if slices.Contains(states, LadoTaskClosedUnmerged) {
		return LadoTaskClosedUnmerged, ""
	}
	if !missing && !slices.ContainsFunc(states, func(s LadoTaskState) bool { return s != LadoTaskCompleted }) {
		for i := range states {
			if reasons[i] == LadoCompletedWithoutApproval {
				return LadoTaskCompleted, LadoCompletedWithoutApproval
			}
		}
		return LadoTaskCompleted, ""
	}
	if i := slices.Index(states, LadoTaskValidating); i >= 0 {
		return LadoTaskValidating, reasons[i]
	}
	if missing {
		return LadoTaskValidating, LadoValidatingPRMissing
	}
	// A reported PR LADO still attaches may be one more PR to approve.
	if len(e.PendingReportedPRs()) > 0 {
		return LadoTaskValidating, LadoRunningReportedPRUntracked
	}
	if slices.Contains(states, LadoTaskIntegrationPending) {
		return LadoTaskIntegrationPending, ""
	}
	for i := range states {
		if states[i] == LadoTaskIntegrating && reasons[i] != "" {
			return LadoTaskIntegrating, reasons[i]
		}
	}
	return LadoTaskIntegrating, ""
}

// TrackedPRState is the state one tracked PR of the execution gives its
// task on its own (#64): the PR with its verification and integration
// approval, and the execution's resolve when it is for that PR.
func (e LadoExecution) TrackedPRState(pr LadoExecutionTrackedPR) (LadoTaskState, string) {
	one := e
	one.PRs, one.PRRepos = nil, nil
	one.PR, one.Verification, one.Integration = pr.PR, pr.Verification, pr.Integration
	if e.Resolve.PRURL != "" && e.Resolve.PRURL != pr.PR.URL {
		one.Resolve = LadoExecutionResolve{}
	}
	return one.prState()
}

// ladoMergeReason is the reason an approved head's merge gives its
// Integrating state (#31): none while LADO applies the head's database SQL
// (the database change panel tells), or for an approval recorded before #31.
func ladoMergeReason(state LadoMergeState) string {
	switch state {
	case LadoMergeWaiting:
		return LadoIntegratingMergeWaiting
	case LadoMergeQueued, LadoMergeMerging:
		return LadoIntegratingMerging
	case LadoMergeBlocked:
		return LadoIntegratingMergeBlocked
	case LadoMergeFailed:
		return LadoIntegratingMergeFailed
	}
	return ""
}

// prState is the state one PR of an execution gives its task: e.PR, with
// e.Verification, e.Integration and e.Resolve. A PR decides once there is
// one: a run stopped at its deadline while its PR opened still has the PR to
// review, as the run time limit stops once a PR is open. A merge without an
// integration approval counts only for an execution dispatched under
// integration approval. Without a PR, a running execution whose worker
// reported one its session does not have says so
// (LadoRunningReportedPRUntracked), refused or not.
func (e LadoExecution) prState() (LadoTaskState, string) {
	switch {
	case e.PR.Merged && e.IntegrationGated && !e.Integration.MergedHeadApproved:
		return LadoTaskCompleted, LadoCompletedWithoutApproval
	case e.PR.Merged:
		return LadoTaskCompleted, ""
	case e.PR.Closed:
		return LadoTaskClosedUnmerged, ""
	case e.PR.URL == "" && !e.TimedOutAt.IsZero():
		return LadoTaskFailed, LadoFailedTimedOut
	case e.PR.URL == "" && e.SessionTerminated:
		return LadoTaskFailed, LadoFailedEndedWithoutPR
	case e.PR.URL == "" && len(e.ReportedPRs) > 0:
		// The worker opened a PR its session does not have (#71).
		return LadoTaskRunning, LadoRunningReportedPRUntracked
	case e.PR.URL == "":
		return LadoTaskRunning, ""
	}
	// The PR is open. A conflict with its base, or a base that moved under
	// its head with a change to the same paths, comes before an approval:
	// the head has to take in the base, so the approval no longer merges.
	overlap := e.Verification.BaseOverlap && e.Verification.HeadSHA == e.PR.HeadSHA
	conflicting := e.PR.Mergeability == MergeConflicting
	switch {
	// A person resolves once the workers gave up, while the PR still
	// conflicts or its head still overlaps the base.
	case e.Resolve.State == LadoResolveNeedsHuman && (conflicting || overlap):
		return LadoTaskValidating, LadoValidatingConflictUnresolved
	case e.Resolve.State == LadoResolveResolving:
		return LadoTaskValidating, LadoValidatingResolving
	case conflicting:
		return LadoTaskValidating, LadoValidatingMergeConflict
	case overlap:
		return LadoTaskValidating, LadoCodeBaseOverlap
	}
	// Otherwise its current head decides. A record of another head says
	// nothing about this one.
	v := e.Verification
	switch {
	case e.Integration.HeadApproved && e.Integration.StatusState == LadoIntegrationStatusFailed:
		return LadoTaskIntegrating, LadoIntegratingStatusNotPosted
	case e.Integration.HeadApproved:
		return LadoTaskIntegrating, ladoMergeReason(e.Integration.MergeState)
	case v.HeadSHA == "" || v.HeadSHA != e.PR.HeadSHA:
		return LadoTaskValidating, LadoValidatingVerifying
	case v.Outcome == LadoVerifyPass || v.Outcome == LadoVerifyConfirm:
		return LadoTaskIntegrationPending, ""
	case v.Reason != "" && (v.Outcome == LadoVerifyWait || v.Outcome == LadoVerifyFail):
		// A record that waits or fails names its first such item.
		return LadoTaskValidating, v.Reason
	default:
		return LadoTaskValidating, LadoValidatingVerifying
	}
}

// LadoTaskMarker is the hidden marker LADO appends to the body of an issue it
// creates for a task. After an interrupted request, LADO finds the issue by
// its marker (docs/LJY-PRD/TDD.md §5.1).
func LadoTaskMarker(id LadoTaskID) string {
	return "<!-- lado-task:" + string(id) + " -->"
}

// SplitLadoTaskText splits New Task composer text into an issue title, the
// first non-blank line, and a body, the lines after it.
func SplitLadoTaskText(text string) (title, body string) {
	text = strings.TrimLeft(strings.ReplaceAll(text, "\r\n", "\n"), " \t\n")
	first, rest, _ := strings.Cut(text, "\n")
	lines := strings.Split(rest, "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	return strings.TrimSpace(first), strings.TrimRight(strings.Join(lines, "\n"), " \t\n")
}

// LadoIssueSnapshot is an issue as LADO pins it: its canonical id, title and
// body (docs/LJY-PRD/TDD.md §5.1). A plan request also pins the comments a
// plan may draw on (NewLadoIssueSnapshot). Its hash shows whether an issue
// changed.
type LadoIssueSnapshot struct {
	ID    IssueID `json:"id"`
	Title string  `json:"title"`
	Body  string  `json:"body"`
	// Comments and OmittedComments are left out of the JSON when empty, so a
	// snapshot without comments keeps the hash it had before comments were
	// pinned.
	Comments        []LadoSnapshotComment `json:"comments,omitempty"`
	OmittedComments int                   `json:"omitted_comments,omitempty"`
}

// CanonicalJSON is the snapshot's stored form: the fields in declaration
// order, with HTML characters left as they are. Changing it changes every
// snapshot hash.
func (s LadoIssueSnapshot) CanonicalJSON() []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	// Encoding strings, an int and a slice of string structs cannot fail.
	_ = enc.Encode(s)
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

// SHA256 returns the hex sha256 of the canonical JSON.
func (s LadoIssueSnapshot) SHA256() string {
	sum := sha256.Sum256(s.CanonicalJSON())
	return hex.EncodeToString(sum[:])
}

// LadoIssueRef returns an issue's canonical id, in the form AO stores in
// sessions.issue_id: "github:owner/repo#N", "gitlab:group/project#N", plus
// "@host" for self-managed GitLab.
func LadoIssueRef(id TrackerID) IssueID {
	native := strings.TrimSpace(id.Native)
	if native == "" {
		return ""
	}
	provider := id.Provider
	if provider == "" {
		provider = TrackerProviderGitHub
	}
	ref := string(provider) + ":" + native
	if host := strings.TrimSpace(id.Host); host != "" {
		ref += "@" + host
	}
	return IssueID(ref)
}

// ParseLadoIssueRef parses a canonical issue id back into a tracker id. It
// accepts only the exact form LadoIssueRef produces.
func ParseLadoIssueRef(ref IssueID) (TrackerID, error) {
	provider, repo, host, number, err := parseLadoRef(string(ref), true)
	if err != nil {
		return TrackerID{}, fmt.Errorf("invalid issue ref %q: %w", string(ref), err)
	}
	return TrackerID{Provider: provider, Native: repo + "#" + number, Host: host}, nil
}

// LadoRepoRef returns a repository's canonical id: the canonical issue id
// form without the issue number, such as "github:owner/repo" or
// "gitlab:group/project@host".
func LadoRepoRef(repo TrackerRepo) string {
	native := strings.TrimSpace(repo.Native)
	if native == "" {
		return ""
	}
	provider := repo.Provider
	if provider == "" {
		provider = TrackerProviderGitHub
	}
	ref := string(provider) + ":" + native
	if host := strings.TrimSpace(repo.Host); host != "" {
		ref += "@" + host
	}
	return ref
}

// ParseLadoRepoRef parses a canonical repository id back. It accepts only
// the exact form LadoRepoRef produces.
func ParseLadoRepoRef(ref string) (TrackerRepo, error) {
	provider, repo, host, _, err := parseLadoRef(ref, false)
	if err != nil {
		return TrackerRepo{}, fmt.Errorf("invalid repository ref %q: %w", ref, err)
	}
	return TrackerRepo{Provider: provider, Native: repo, Host: host}, nil
}

// LadoIssueRepo returns the repository an issue belongs to.
func LadoIssueRepo(id TrackerID) TrackerRepo {
	native := id.Native
	if hash := strings.LastIndexByte(native, '#'); hash >= 0 {
		native = native[:hash]
	}
	return TrackerRepo{Provider: id.Provider, Native: native, Host: id.Host}
}

// parseLadoRef reads "provider:path[#number][@host]". withNumber says
// whether the "#number" part is required (issue refs) or refused
// (repository refs).
func parseLadoRef(raw string, withNumber bool) (provider TrackerProvider, repo, host, number string, err error) {
	name, rest, ok := strings.Cut(raw, ":")
	if !ok || strings.TrimSpace(raw) != raw {
		return "", "", "", "", errors.New("want provider:path")
	}
	provider = TrackerProvider(name)
	if at := strings.LastIndexByte(rest, '@'); at >= 0 {
		rest, host = rest[:at], rest[at+1:]
		if host == "" || provider != TrackerProviderGitLab {
			return "", "", "", "", errors.New("only self-managed GitLab refs name a host")
		}
	}
	repo = rest
	if hash := strings.LastIndexByte(rest, '#'); hash >= 0 {
		if !withNumber {
			return "", "", "", "", errors.New("a repository ref has no #number")
		}
		repo, number = rest[:hash], rest[hash+1:]
		if n, convErr := strconv.Atoi(number); convErr != nil || n <= 0 || strconv.Itoa(n) != number {
			return "", "", "", "", errors.New("bad issue number")
		}
	} else if withNumber {
		return "", "", "", "", errors.New("missing #number")
	}
	segments := strings.Split(repo, "/")
	switch provider {
	case TrackerProviderGitHub:
		if len(segments) != 2 {
			return "", "", "", "", errors.New("want owner/repo")
		}
	case TrackerProviderGitLab:
		if len(segments) < 2 {
			return "", "", "", "", errors.New("want group/project")
		}
	default:
		return "", "", "", "", errors.New("unknown provider")
	}
	for _, segment := range segments {
		if segment == "" || strings.ContainsAny(segment, "#@ \t\r\n") {
			return "", "", "", "", errors.New("bad path segment")
		}
	}
	return provider, repo, host, number, nil
}

// LadoIssueNumber returns the issue number of a tracker id, or 0 when the id
// has none.
func LadoIssueNumber(id TrackerID) int {
	hash := strings.LastIndexByte(id.Native, '#')
	if hash < 0 {
		return 0
	}
	n, err := strconv.Atoi(id.Native[hash+1:])
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// LadoTrackerRepoFromOrigin returns the tracker repository a project's origin
// names. LADO supports github.com, gitlab.com and self-managed GitLab; GitHub
// Enterprise is out because AO's GitHub API base is fixed to api.github.com.
// The host drops any port, because an SSH port says nothing about the API.
func LadoTrackerRepoFromOrigin(origin string) (TrackerRepo, error) {
	identity, err := ParseRepositoryIdentity(origin)
	if err != nil {
		return TrackerRepo{}, err
	}
	host := identity.Host
	if hostname, _, err := net.SplitHostPort(host); err == nil {
		host = hostname
	}
	host = strings.ToLower(host)
	native := identity.Namespace + "/" + identity.Name
	if RepositoryProvider(host) == "github" {
		if host != "github.com" && host != "www.github.com" {
			return TrackerRepo{}, fmt.Errorf("repository host %s: LADO supports GitHub on github.com only", host)
		}
		return TrackerRepo{Provider: TrackerProviderGitHub, Native: native}, nil
	}
	if host == "gitlab.com" || host == "www.gitlab.com" {
		host = ""
	}
	return TrackerRepo{Provider: TrackerProviderGitLab, Native: native, Host: host}, nil
}

// LadoSameRepo reports whether two tracker repositories are the same one.
// Repository paths compare without case, as GitHub and GitLab treat them.
func LadoSameRepo(a, b TrackerRepo) bool {
	return a.Provider == b.Provider && strings.EqualFold(a.Host, b.Host) && strings.EqualFold(a.Native, b.Native)
}
