package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// LadoVerifyFormat names the canonical JSON of a verification record. The
// integration approval signs its sha256, so the form never changes under
// this name.
const LadoVerifyFormat = "lado-verify/1"

// LadoVerifyKind is one thing LADO verifies about a PR head
// (docs/LJY-PRD/TDD.md §8).
type LadoVerifyKind string

// Verification items, in the order a record lists them.
const (
	LadoVerifyRequiredChecks LadoVerifyKind = "required_checks"
	LadoVerifyCommands       LadoVerifyKind = "commands"
	LadoVerifyCommitMessages LadoVerifyKind = "commit_messages"
	LadoVerifyPaths          LadoVerifyKind = "paths"
	LadoVerifyBaseBranch     LadoVerifyKind = "base_branch"
	LadoVerifyProtection     LadoVerifyKind = "protection"
	LadoVerifyReview         LadoVerifyKind = "review"
	LadoVerifyEvidence       LadoVerifyKind = "evidence"
)

// LadoVerifyDBChanges is the optional item of a head in a repository with
// production database change settings turned on (#97). It comes after every
// item of LadoVerifyKinds, and a record without it keeps the eight items and
// the hash it had before.
const LadoVerifyDBChanges LadoVerifyKind = "db_changes"

// LadoVerifyChangeKinds is the optional item of a head that changes a path
// the plan review patterns tie to a change kind (#96): the files a person
// reads, by kind. It comes after db_changes, and a record without it keeps
// the items and the hash it had before.
const LadoVerifyChangeKinds LadoVerifyKind = "change_kinds"

// LadoVerifyKinds returns the verification items every record has, in record
// order. The optional items follow them: db_changes (LadoVerifyDBChanges),
// then change_kinds (LadoVerifyChangeKinds).
func LadoVerifyKinds() []LadoVerifyKind {
	return []LadoVerifyKind{
		LadoVerifyRequiredChecks, LadoVerifyCommands, LadoVerifyCommitMessages, LadoVerifyPaths,
		LadoVerifyBaseBranch, LadoVerifyProtection, LadoVerifyReview, LadoVerifyEvidence,
	}
}

// LadoVerifyOutcome is what one item, or a whole record, says about a head.
type LadoVerifyOutcome string

// Outcomes. A record fails when any item fails, else waits when any waits,
// else needs confirming when any does, and passes otherwise; info never
// counts.
const (
	LadoVerifyPass    LadoVerifyOutcome = "pass"
	LadoVerifyWait    LadoVerifyOutcome = "wait"
	LadoVerifyFail    LadoVerifyOutcome = "fail"
	LadoVerifyConfirm LadoVerifyOutcome = "confirm"
	LadoVerifyInfo    LadoVerifyOutcome = "info"
)

// Item codes. They are stable strings, sent to the renderer, which shows them
// in the developer's language. A plain pass has none; a waiting or failing
// item's code is also the Validating task's reason.
const (
	// LadoCodeNotRequired means the item does not apply to the execution
	// (info), for any kind.
	LadoCodeNotRequired = "not_required"

	// required_checks
	LadoCodeChecksPending = "checks_pending" // wait
	LadoCodeChecksFailed  = "checks_failed"  // fail
	LadoCodeNoneReported  = "none_reported"  // pass: no check was required or recorded, and the repository runs no CI
	// LadoCodeCINotReported means the rules name no check and the head has
	// none, but the repository runs CI: the head has CI configuration files
	// or the host reports CI runs of it, none of them running or failed.
	// The developer confirms that the head goes in without CI results.
	LadoCodeCINotReported = "ci_not_reported" // confirm
	// LadoCodeCINotStarted means the rules name no check, the head has none,
	// and a CI run of the head ended failing, as GitHub's startup_failure:
	// CI did not start.
	LadoCodeCINotStarted = "ci_not_started" // fail

	// commands
	LadoCodeCommandsRunning   = "commands_running"     // wait
	LadoCodeWorktreeNotAtHead = "worktree_not_at_head" // wait
	// LadoCodeWorktreeChanged means the worktree changed since LADO's last
	// check command on the head ended, as with an edit the worker did not
	// commit: the next command waits rather than test it.
	LadoCodeWorktreeChanged = "worktree_changed" // wait
	// LadoCodeWorktreeDirty means the worktree is at the head but has
	// changes or untracked files before the head's first check command, as
	// hooks a tool wrote there: the commands wait for a clean worktree
	// (LADO #22).
	LadoCodeWorktreeDirty   = "worktree_dirty"    // wait
	LadoCodeCommandsFailed  = "commands_failed"   // fail
	LadoCodeCommandTimedOut = "command_timed_out" // fail
	LadoCodeWorktreeMissing = "worktree_missing"  // fail
	LadoCodeNoTests         = "no_tests"          // confirm: no command and no required check
	LadoCodeNoneConfigured  = "none_configured"   // pass: no command, but required checks

	// commit_messages, paths and evidence: LadoCodeHeadUnavailable means the
	// head is not in the local repository and LADO could not fetch it from
	// the PR's host, so the items git reads wait.
	LadoCodeHeadUnavailable = "head_unavailable" // wait

	// commit_messages
	LadoCodeCommitMessagesFailed  = "commit_messages_failed"  // fail
	LadoCodeCommitMessagesUnclear = "commit_messages_unclear" // confirm

	// paths
	LadoCodeProtectedPath = "protected_path" // fail
	LadoCodeOutsidePlan   = "outside_plan"   // confirm

	// base_branch
	LadoCodeBaseMoved = "base_moved" // confirm
	// LadoCodeBaseDeleted means the local base branch, which existed when
	// the execution was dispatched, is gone, with its reflog.
	LadoCodeBaseDeleted   = "base_deleted"    // confirm
	LadoCodeReflogOff     = "reflog_off"      // confirm
	LadoCodeAlreadyOnBase = "already_on_base" // confirm
	LadoCodeNoLocalBranch = "no_local_branch" // pass
	// LadoCodeBaseAdvanced means the remote base branch moved past the
	// PR head's merge base, and none of the files changed on it since is
	// one the head changed or the plan names.
	LadoCodeBaseAdvanced = "base_advanced" // confirm
	// LadoCodeBaseOverlap means the remote base branch moved past the PR
	// head's merge base with a change to a file the head changed or the plan
	// names: the head must take in the base and be verified again.
	LadoCodeBaseOverlap = "base_overlap" // fail
	// LadoCodePRRepoNotInWorkspace means the PR is in a repository that is
	// none of the workspace project's child repositories, so LADO has no
	// repository to verify it in (#59). The other items wait.
	LadoCodePRRepoNotInWorkspace = "pr_repo_not_in_workspace" // fail
	// LadoCodeBaseNotDefault means the PR is in another repository than the
	// task's issue, and the branch it merges into, or the base branch the
	// dispatcher started its worker from, is not that repository's default
	// branch (#59).
	LadoCodeBaseNotDefault = "base_not_default" // confirm

	// protection. unprotected_gitlab is a GitLab host whose client reads no
	// protection (ErrLadoUnsupported), as every GitLab project was before
	// #21; GitLab now reads as unprotected, protection_unknown or a pass.
	LadoCodeUnprotected       = "unprotected"        // confirm
	LadoCodeProtectionUnknown = "protection_unknown" // confirm
	LadoCodeUnprotectedGitLab = "unprotected_gitlab" // confirm

	// review
	LadoCodeReviewPending      = "review_pending"      // wait
	LadoCodeChangesRequested   = "changes_requested"   // fail
	LadoCodeReviewInconclusive = "review_inconclusive" // confirm

	// db_changes (#97). no_db_changes: the head adds or changes no SQL file
	// the settings name. db_change_secrets_missing: a secret the settings
	// name has no stored value, so no SQL could run. applied_modified: the
	// head changes or deletes a file LADO applied, which LADO never runs
	// again. unplanned: the head has SQL files and the plan's change_kinds
	// lacks db_schema.
	LadoCodeNoDBChanges             = "no_db_changes"              // pass
	LadoCodeDBChangeSecretsMissing  = "db_change_secrets_missing"  // fail
	LadoCodeDBChangeAppliedModified = "db_change_applied_modified" // confirm
	LadoCodeDBChangeUnplanned       = "db_change_unplanned"        // confirm

	// change_kinds (#96). change_kind_unplanned: the head changes a path of
	// a change kind the plan's change_kinds lacks, other than a db_schema
	// the db_changes item already asks about (db_change_unplanned).
	LadoCodeChangeKindUnplanned = "change_kind_unplanned" // confirm
)

// LadoVerifyItem is one item of a verification record. Details is the JSON
// of the kind's details struct, such as LadoCommandsDetails.
type LadoVerifyItem struct {
	Kind    LadoVerifyKind    `json:"kind"`
	Outcome LadoVerifyOutcome `json:"outcome"`
	Code    string            `json:"code"`
	Details json.RawMessage   `json:"details"`
}

// NewLadoVerifyItem builds an item from the kind's details struct, nil for
// none. It refuses an unknown kind or outcome, a waiting, failing or
// confirming item without a code, and details of another kind. Lists in the
// details encode as [] when nil.
func NewLadoVerifyItem(kind LadoVerifyKind, outcome LadoVerifyOutcome, code string, details any) (LadoVerifyItem, error) {
	if !slices.Contains(LadoVerifyKinds(), kind) && kind != LadoVerifyDBChanges && kind != LadoVerifyChangeKinds {
		return LadoVerifyItem{}, fmt.Errorf("unknown verification item %q", kind)
	}
	switch outcome {
	case LadoVerifyPass, LadoVerifyInfo:
	case LadoVerifyWait, LadoVerifyFail, LadoVerifyConfirm:
		if code == "" {
			return LadoVerifyItem{}, fmt.Errorf("verification item %s: a %s outcome needs a code", kind, outcome)
		}
	default:
		return LadoVerifyItem{}, fmt.Errorf("verification item %s: unknown outcome %q", kind, outcome)
	}
	item := LadoVerifyItem{Kind: kind, Outcome: outcome, Code: code, Details: json.RawMessage("{}")}
	if details == nil {
		return item, nil
	}
	detailsKind, normalized := normalizeLadoVerifyDetails(details)
	if detailsKind != kind {
		return LadoVerifyItem{}, fmt.Errorf("verification item %s: details of type %T", kind, details)
	}
	data, err := ladoCanonicalJSON(normalized)
	if err != nil {
		return LadoVerifyItem{}, fmt.Errorf("verification item %s: %w", kind, err)
	}
	item.Details = data
	return item, nil
}

// normalizeLadoVerifyDetails returns the kind a details struct belongs to and
// the struct with every nil list made empty. Another type has no kind.
func normalizeLadoVerifyDetails(details any) (LadoVerifyKind, any) {
	switch d := details.(type) {
	case LadoRequiredChecksDetails:
		d.Required, d.Checks = ladoOrEmpty(d.Required), ladoOrEmpty(d.Checks)
		return LadoVerifyRequiredChecks, d
	case LadoCommandsDetails:
		d.Runs = ladoOrEmpty(d.Runs)
		return LadoVerifyCommands, d
	case LadoCommitMessagesDetails:
		d.Commits = ladoOrEmpty(d.Commits)
		if d.Upstream != nil {
			// LADO fork (#62): copy the sync and its lists, so the caller's
			// stay as they were.
			upstream := *d.Upstream
			upstream.Merges = ladoOrEmpty(slices.Clone(upstream.Merges))
			upstream.OwnMerges = ladoOrEmpty(slices.Clone(upstream.OwnMerges))
			d.Upstream = &upstream
		}
		return LadoVerifyCommitMessages, d
	case LadoPathsDetails:
		d.Protected, d.OutsidePlan = ladoOrEmpty(d.Protected), ladoOrEmpty(d.OutsidePlan)
		return LadoVerifyPaths, d
	case LadoBaseBranchDetails:
		d.Moved = ladoOrEmpty(d.Moved)
		return LadoVerifyBaseBranch, d
	case LadoProtectionDetails:
		d.Missing, d.RequiredChecks = ladoOrEmpty(d.Missing), ladoOrEmpty(d.RequiredChecks)
		return LadoVerifyProtection, d
	case LadoReviewDetails:
		return LadoVerifyReview, d
	case LadoEvidenceDetails:
		// Copy the criteria: the caller's slice stays as it was.
		criteria := make([]LadoEvidenceCriterion, len(d.Criteria))
		for i, criterion := range d.Criteria {
			criterion.Refs = ladoOrEmpty(criterion.Refs)
			criteria[i] = criterion
		}
		d.Criteria = criteria
		return LadoVerifyEvidence, d
	case LadoDBChangesDetails:
		d.Files, d.Modified = ladoOrEmpty(d.Files), ladoOrEmpty(d.Modified)
		return LadoVerifyDBChanges, d
	case LadoChangeKindsDetails:
		// Copy the kinds: the caller's slice stays as it was.
		kinds := make([]LadoChangeKindFiles, len(d.Kinds))
		for i, kind := range d.Kinds {
			kind.Files = ladoOrEmpty(kind.Files)
			kinds[i] = kind
		}
		d.Kinds, d.Unplanned = kinds, ladoOrEmpty(d.Unplanned)
		return LadoVerifyChangeKinds, d
	default:
		return "", nil
	}
}

// ladoOrEmpty returns an empty slice for nil, so the list encodes as [].
func ladoOrEmpty[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

// ladoCanonicalJSON encodes v the way LADO's hashed forms are: fields in
// declaration order, compact, with HTML characters left as they are.
func ladoCanonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// The details of each kind. Field order is the format: a field added, moved
// or renamed changes every record hash.

// LadoRequiredChecksDetails are the details of required_checks: the check
// names the base branch's ruleset requires, whether the ruleset was read, and
// every check recorded for the head.
type LadoRequiredChecksDetails struct {
	Required    []string          `json:"required"`
	RulesetRead bool              `json:"rulesetRead"`
	Checks      []LadoVerifyCheck `json:"checks"`
	// CIConfig and CIRuns are what says the repository runs CI on a head
	// with no check while the rules name none (agent-orchestrator-fork#22): the
	// CI configuration files at the head, the first LadoCIListMax in path
	// order, and the host's runs of the head, the first LadoCIListMax by
	// name. Both stay out of the JSON otherwise, so older records keep
	// their hash.
	CIConfig []string    `json:"ciConfig,omitempty"`
	CIRuns   []LadoCIRun `json:"ciRuns,omitempty"`
}

// LadoCIListMax caps the CI configuration files and the CI runs a
// required_checks item lists.
const LadoCIListMax = 10

// LadoCIRun is one CI run a host reports for a commit: a GitHub Actions
// workflow run or a GitLab pipeline. State is how LADO reads it
// (LadoCIRunRunning, LadoCIRunFailed or LadoCIRunEnded), Status the host's
// own word for it: GitHub's conclusion, or its status while it runs, and
// GitLab's status.
type LadoCIRun struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Status string `json:"status"`
}

// CI run states.
const (
	// LadoCIRunRunning is a run that has not ended: queued, waiting or in
	// progress.
	LadoCIRunRunning = "running"
	// LadoCIRunFailed is a run that ended failing: on GitHub
	// startup_failure, failure or timed_out, on GitLab failed. Without any
	// check recorded for the head, it ended before CI reported anything.
	LadoCIRunFailed = "failed"
	// LadoCIRunEnded is a run that ended any other way, such as success,
	// cancelled or skipped.
	LadoCIRunEnded = "ended"
)

// LadoVerifyCheck is one CI check recorded for the head.
type LadoVerifyCheck struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Required bool   `json:"required"`
}

// OptionalChecks names the checks the item did not count as required that
// did not pass (#120): failed are those that failed or were cancelled,
// running those that have not ended, each in name order. Neither stops
// LADO's merge of an approved head.
func (d LadoRequiredChecksDetails) OptionalChecks() (failed, running []string) {
	for _, check := range d.Checks {
		if check.Required {
			continue
		}
		switch PRCheckStatus(check.Status) {
		case PRCheckPassed, PRCheckSkipped:
		case PRCheckFailed, PRCheckCancelled:
			failed = append(failed, check.Name)
		default:
			running = append(running, check.Name)
		}
	}
	slices.Sort(failed)
	slices.Sort(running)
	return failed, running
}

// LadoCommandsDetails are the details of commands: the newest run of each
// project check command for the head.
type LadoCommandsDetails struct {
	Runs []LadoVerifyCommandRun `json:"runs"`
	// Dirty are the first LadoDirtyFilesMax paths that keep the worktree
	// from being clean while the item waits as worktree_dirty, and
	// DirtyCount how many there are (LADO #22). Both stay out of the JSON
	// otherwise, so older records keep their hash.
	Dirty      []string `json:"dirty,omitempty"`
	DirtyCount int      `json:"dirtyCount,omitempty"`
}

// LadoDirtyFilesMax caps the paths a worktree_dirty commands item lists.
const LadoDirtyFilesMax = 5

// LadoVerifyCommandRun is one check command's run for the head. CommandSHA256
// is the hash of the command's text (LadoCheckCommandSHA256): a run counts
// for a command only with the same name and text, so a changed command
// changes the record. CheckRunID is empty and ExitCode nil while the command
// has not run or not exited.
type LadoVerifyCommandRun struct {
	Name          string `json:"name"`
	CommandSHA256 string `json:"commandSha256"`
	CheckRunID    string `json:"checkRunId"`
	Status        string `json:"status"`
	ExitCode      *int   `json:"exitCode"`
	DurationMS    int64  `json:"durationMs"`
}

// LadoCheckCommandSHA256 is the hex sha256 of a check command's text.
func LadoCheckCommandSHA256(command string) string {
	sum := sha256.Sum256([]byte(command))
	return hex.EncodeToString(sum[:])
}

// LadoCommitMessagesDetails are the details of commit_messages: the verdict
// on each commit after the merge-base and on the PR's title, which becomes a
// squash commit's subject.
//
// LADO fork (#62): Upstream says the head takes in upstream releases
// (LadoUpstreamSync); Commits then holds only the commits of ours. It comes
// last and is left out while nil, so the records before it keep their
// hashes.
type LadoCommitMessagesDetails struct {
	Commits  []LadoVerifyCommit `json:"commits"`
	PRTitle  LadoVerifyText     `json:"prTitle"`
	Upstream *LadoUpstreamSync  `json:"upstream,omitempty"`
}

// LadoVerifyCommit is one commit with the validator's result.
type LadoVerifyCommit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	Result  string `json:"result"`
}

// LadoVerifyText is a text with the validator's result.
type LadoVerifyText struct {
	Text   string `json:"text"`
	Result string `json:"result"`
}

// LadoPathsDetails are the details of paths: the changed paths a protected
// glob matches and the plan does not name, and the changed paths outside the
// plan's affected_paths, the first of them and how many there are.
type LadoPathsDetails struct {
	Protected    []string `json:"protected"`
	OutsidePlan  []string `json:"outsidePlan"`
	OutsideCount int      `json:"outsideCount"`
}

// LadoBaseBranchDetails are the details of base_branch: the base branch and
// remote, the local reflog entries since the execution started that the
// remote branch does not hold, whether the head was on the remote base
// already (docs/LJY-PRD/TDD.md §7.3), the local branch's commit when the
// execution was dispatched (empty when it had none or LADO did not record
// it) and whether that branch is gone now. Advanced says the remote base
// branch moved past the head's merge base, AdvancedTip is that branch's
// commit then, and Overlap lists the files changed on it since that the head
// changed or the plan names, at most a page of OverlapCount. These four come
// last and are left out while empty, so a record whose base did not move
// keeps the hash it had before them.
//
// #59: PRRepo is the PR's repository (LadoRepoRef) when it is none of the
// workspace's child repositories; DefaultBranch and DispatchBranch are the
// PR repository's default branch and the dispatcher's base branch when the
// PR is in another repository than the issue and either the target or that
// base branch is not the default. They come after the others and are left
// out while empty too, so the records before them keep their hashes.
type LadoBaseBranchDetails struct {
	Branch         string            `json:"branch"`
	Remote         string            `json:"remote"`
	Moved          []LadoReflogEntry `json:"moved"`
	AlreadyOnBase  bool              `json:"alreadyOnBase"`
	DispatchCommit string            `json:"dispatchCommit"`
	Deleted        bool              `json:"deleted"`
	Advanced       bool              `json:"advanced,omitempty"`
	AdvancedTip    string            `json:"advancedTip,omitempty"`
	Overlap        []string          `json:"overlap,omitempty"`
	OverlapCount   int               `json:"overlapCount,omitempty"`
	PRRepo         string            `json:"prRepo,omitempty"`
	DefaultBranch  string            `json:"defaultBranch,omitempty"`
	DispatchBranch string            `json:"dispatchBranch,omitempty"`
}

// LadoReflogEntry is one reflog entry of the local base branch.
type LadoReflogEntry struct {
	Selector string `json:"selector"`
	Commit   string `json:"commit"`
	Subject  string `json:"subject"`
}

// LadoProtectionDetails are the details of protection: what the base
// branch's remote rules lack (docs/LJY-PRD/TDD.md §7.1), the checks they
// require, and the class of a read that failed (LadoProtectionError*). The
// class is stable from one read to the next, so the record's hash is; the
// failed read's message stays outside it (LadoVerification.ProtectionError).
type LadoProtectionDetails struct {
	Provider       string   `json:"provider"`
	Repo           string   `json:"repo"`
	Branch         string   `json:"branch"`
	Missing        []string `json:"missing"`
	RequiredChecks []string `json:"requiredChecks"`
	ErrorClass     string   `json:"errorClass"`
	// CodeOwnerApproval says a GitLab branch requires code owner approval
	// (a paid tier). LADO shows it and does not judge by it.
	CodeOwnerApproval bool `json:"codeOwnerApproval,omitempty"`
}

// What a GitLab base branch lacks for LADO to count it as protected
// (docs/LJY-PRD/TDD.md §7.1, #21), in the order the protection item lists
// them: the branch is a protected branch, no one may push to it (no role,
// user, group or deploy key), force push is off, the project's "Pipelines
// must succeed" is on and "Skipped pipelines are considered successful" is
// off, and LADO can post the lado/integration status on the project. GitLab
// stops a merge only while LADO's pending status keeps the pipeline from
// succeeding, so a status LADO cannot post leaves the branch unprotected.
const (
	LadoGitLabMissingProtectedBranch   = "protected_branch"
	LadoGitLabMissingPushAccess        = "push_access"
	LadoGitLabMissingForcePush         = "force_push"
	LadoGitLabMissingPipelineMustPass  = "pipeline_must_succeed"
	LadoGitLabMissingSkippedPipeline   = "skipped_pipeline"
	LadoGitLabMissingIntegrationStatus = "integration_status"
)

// Classes of a failed read of a branch's rules: the host's HTTP status, as
// "http_404", a rate limit, a request that did not reach the host or got no
// answer, and anything else.
const (
	LadoProtectionErrorHTTPPrefix  = "http_"
	LadoProtectionErrorRateLimited = "rate_limited"
	LadoProtectionErrorTransport   = "transport"
	LadoProtectionErrorOther       = "other"
)

// LadoReviewDetails are the details of review: the rounds LADO started, the
// run that decides and its verdict, the reviewer used, and a note such as a
// reviewer the plan named that AO does not know.
type LadoReviewDetails struct {
	Rounds  int    `json:"rounds"`
	RunID   string `json:"runId"`
	Verdict string `json:"verdict"`
	Harness string `json:"harness"`
	Note    string `json:"note"`
}

// LadoEvidenceDetails are the details of evidence: the pinned evidence file's
// version, sha256 and the head it describes, and what each acceptance
// criterion links to.
type LadoEvidenceDetails struct {
	FileVersion int                     `json:"fileVersion"`
	FileSHA256  string                  `json:"fileSha256"`
	FileHead    string                  `json:"fileHead"`
	Criteria    []LadoEvidenceCriterion `json:"criteria"`
}

// LadoEvidenceCriterion is one acceptance criterion, by its 1-based index in
// the plan, with its evidence state and the records its entries resolved to.
type LadoEvidenceCriterion struct {
	Index int               `json:"index"`
	State LadoEvidenceState `json:"state"`
	Refs  []LadoEvidenceRef `json:"refs"`
}

// LadoEvidenceRef is one record an evidence entry names.
type LadoEvidenceRef struct {
	Kind LadoEvidenceRefKind `json:"kind"`
	Key  string              `json:"key"`
	SHA  string              `json:"sha"`
}

// LadoDBChangesDetails are the details of db_changes (#97): the repository,
// the SQL files the head adds or changes that the settings' paths match, in
// byte order of their paths, with each file's blob and phase; the applied
// files it changes or deletes; and whether the plan's change_kinds names
// db_schema. Whether a file is applied by now changes over time, so it is not
// here: the record's hash stays the same while LADO applies the files.
type LadoDBChangesDetails struct {
	Repo     string                 `json:"repo"`
	Files    []LadoDBChangeFileRef  `json:"files"`
	Modified []LadoDBChangeModified `json:"modified"`
	Planned  bool                   `json:"planned"`
}

// PreMerge returns the files of the pre_merge phase, in their order.
func (d LadoDBChangesDetails) PreMerge() []LadoDBChangeFileRef {
	return d.phase(LadoDBChangePreMerge)
}

// AfterDeploy returns the files of the after_deploy phase, in their order.
func (d LadoDBChangesDetails) AfterDeploy() []LadoDBChangeFileRef {
	return d.phase(LadoDBChangeAfterDeploy)
}

func (d LadoDBChangesDetails) phase(phase LadoDBChangePhase) []LadoDBChangeFileRef {
	var files []LadoDBChangeFileRef
	for _, file := range d.Files {
		if file.Phase == phase {
			files = append(files, file)
		}
	}
	return files
}

// LadoChangeKindFilesMax is how many paths of one change kind a change_kinds
// item keeps; Count holds how many matched.
const LadoChangeKindFilesMax = 50

// LadoChangeKindFiles are the changed paths of one change kind (#96): the
// first LadoChangeKindFilesMax in byte order, how many matched in all, and
// whether the plan's change_kinds declares the kind.
type LadoChangeKindFiles struct {
	Kind    string   `json:"kind"`
	Files   []string `json:"files"`
	Count   int      `json:"count"`
	Planned bool     `json:"planned"`
}

// LadoChangeKindsDetails are the details of change_kinds (#96): the kinds a
// changed path matches, in LadoChangeKinds order, and the kinds that make the
// item confirm, in the same order. A db_schema the db_changes item asks about
// is in Kinds, not planned, and not in Unplanned.
type LadoChangeKindsDetails struct {
	Kinds     []LadoChangeKindFiles `json:"kinds"`
	Unplanned []string              `json:"unplanned"`
}

// LadoVerification is what LADO verified about one head of an execution's PR
// (docs/LJY-PRD/TDD.md §8). It is evidence about that head, like a check
// run: a new head needs a new record. Items follow LadoVerifyKinds, then the
// optional db_changes item (LadoVerifyDBChanges), then the optional
// change_kinds item (LadoVerifyChangeKinds).
type LadoVerification struct {
	ExecutionSessionID SessionID
	HeadSHA            string
	PRURL              string
	Items              []LadoVerifyItem
	// Notified lists the items whose failure the worker was told about once,
	// and LadoNotifiedWorktreeBehind once the worker was asked to pull a
	// head made on the host. It, ProtectionError and ComputedAt stay out of
	// the content and its hash.
	Notified []string
	// ProtectionError is the message of a failed read of the base branch's
	// rules, without secrets; the protection item holds only its class.
	ProtectionError string
	ComputedAt      time.Time
}

// LadoNotifiedWorktreeBehind is the Notified entry of the one message that
// asks a worker whose worktree is behind a head made on the host to pull it.
const LadoNotifiedWorktreeBehind = "worktree_behind"

// LadoNotifiedWorktreeDirty is the Notified entry of the one message that
// asks a worker whose worktree stayed worktree_dirty to clean it (LADO #22).
const LadoNotifiedWorktreeDirty = "worktree_dirty"

// LadoNotifiedReviewThreads is the Notified entry of the one message that
// asks a resting worker to resolve the review threads it addressed with
// `ao pr resolve-comments` once they outlived a push (LADO #85).
const LadoNotifiedReviewThreads = "review_threads"

// Overall returns the record's outcome: fail if any item fails, else wait if
// any waits, else confirm if any needs confirming, else pass. The reason is
// the code of the first failing item, else of the first waiting one, else
// empty. Info items do not count.
func (v LadoVerification) Overall() (LadoVerifyOutcome, string) {
	waiting, confirming := false, false
	var waitCode string
	for _, item := range v.Items {
		switch item.Outcome {
		case LadoVerifyFail:
			return LadoVerifyFail, item.Code
		case LadoVerifyWait:
			if !waiting {
				waiting, waitCode = true, item.Code
			}
		case LadoVerifyConfirm:
			confirming = true
		}
	}
	switch {
	case waiting:
		return LadoVerifyWait, waitCode
	case confirming:
		return LadoVerifyConfirm, ""
	default:
		return LadoVerifyPass, ""
	}
}

// Content is the record's canonical JSON, the format LadoVerifyFormat names:
// the format, the PR, the head and the items, never times or Notified.
func (v LadoVerification) Content() ([]byte, error) {
	items := make([]LadoVerifyItem, len(v.Items))
	for i, item := range v.Items {
		if len(item.Details) == 0 {
			item.Details = json.RawMessage("{}")
		}
		items[i] = item
	}
	return ladoCanonicalJSON(struct {
		Format  string           `json:"format"`
		PRURL   string           `json:"prUrl"`
		HeadSHA string           `json:"headSha"`
		Items   []LadoVerifyItem `json:"items"`
	}{LadoVerifyFormat, v.PRURL, v.HeadSHA, items})
}

// SHA256 returns the hex sha256 of the content, which an integration
// approval signs.
func (v LadoVerification) SHA256() (string, error) {
	content, err := v.Content()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:]), nil
}

// RequiredChecks returns the details of the record's required_checks item,
// false when it has none.
func (v LadoVerification) RequiredChecks() (LadoRequiredChecksDetails, bool, error) {
	return ladoItemDetails[LadoRequiredChecksDetails](v, LadoVerifyRequiredChecks)
}

// DBChanges returns the details of the record's db_changes item, false when
// it has none, as a record of a repository without database change settings.
func (v LadoVerification) DBChanges() (LadoDBChangesDetails, bool, error) {
	return ladoItemDetails[LadoDBChangesDetails](v, LadoVerifyDBChanges)
}

// ChangeKinds returns the details of the record's change_kinds item, false
// when it has none, as a head that changes no path of a change kind.
func (v LadoVerification) ChangeKinds() (LadoChangeKindsDetails, bool, error) {
	return ladoItemDetails[LadoChangeKindsDetails](v, LadoVerifyChangeKinds)
}

// ladoItemDetails reads the details of the record's first item of kind,
// false when it has none.
func ladoItemDetails[T any](v LadoVerification, kind LadoVerifyKind) (T, bool, error) {
	var details T
	for _, item := range v.Items {
		if item.Kind != kind {
			continue
		}
		if len(item.Details) > 0 {
			if err := json.Unmarshal(item.Details, &details); err != nil {
				var zero T
				return zero, false, fmt.Errorf("read the %s details: %w", kind, err)
			}
		}
		return details, true, nil
	}
	return details, false, nil
}

// ConfirmCodes returns the codes of the items that need confirming, sorted
// and without duplicates: what an integration approval must acknowledge.
func (v LadoVerification) ConfirmCodes() []string {
	codes := []string{}
	for _, item := range v.Items {
		if item.Outcome == LadoVerifyConfirm {
			codes = append(codes, item.Code)
		}
	}
	slices.Sort(codes)
	return slices.Compact(codes)
}

// LadoCheckRunStatus is the state of one run of a project check command.
type LadoCheckRunStatus string

// Check run states. Every state but running is final.
const (
	LadoCheckRunRunning   LadoCheckRunStatus = "running"
	LadoCheckRunPassed    LadoCheckRunStatus = "passed"
	LadoCheckRunFailed    LadoCheckRunStatus = "failed"
	LadoCheckRunTimedOut  LadoCheckRunStatus = "timed_out"
	LadoCheckRunCancelled LadoCheckRunStatus = "cancelled"
	LadoCheckRunError     LadoCheckRunStatus = "error"
)

// LadoCheckRun is one run of a project check command on an execution's head
// in its worktree (docs/LJY-PRD/TDD.md §8.2). ExitCode is nil until the
// command exited; LogSHA256 names the blob with the end of its output.
// WorktreeSHA256 is the hash of the worktree's git status after the run
// ended (LadoWorktreeStatusSHA256), empty when LADO could not read it: the
// next command on the head runs only while the status is still that.
type LadoCheckRun struct {
	ID                 string
	ExecutionSessionID SessionID
	HeadSHA            string
	Name               string
	Command            string
	Status             LadoCheckRunStatus
	ExitCode           *int
	LogSHA256          string
	ErrorMessage       string
	WorktreeSHA256     string
	StartedAt          time.Time
	FinishedAt         time.Time
}

// LadoWorktreeStatusSHA256 is the hex sha256 of a worktree's
// git status --porcelain output, as LADO compares it between check runs.
func LadoWorktreeStatusSHA256(status string) string {
	sum := sha256.Sum256([]byte(status))
	return hex.EncodeToString(sum[:])
}

// ErrLadoCheckRunFinished means a check run already reached a final state,
// which stays as first recorded.
var ErrLadoCheckRunFinished = errors.New("the check run already finished")

// LadoCheckCommand is one of a project's check commands. The daemon runs it
// outside any agent sandbox, so changing the list needs the desktop app's
// confirmation (LadoPresenceCheckCommands).
type LadoCheckCommand struct {
	Name    string `json:"name"`
	Command string `json:"command"`
}

// Limits of a project's check commands and their time limit, in minutes.
const (
	LadoCheckCommandsMax     = 10
	LadoCheckNameMaxChars    = 40
	LadoCheckCommandMaxChars = 2000
	LadoCheckTimeoutMin      = 5
	LadoCheckTimeoutMax      = 120
	LadoCheckTimeoutDefault  = 30
)

// Reasons a check command list is refused (LadoCheckCommandProblem). A
// command with a control character (Unicode Cc, as a line break or a tab, or
// a line or paragraph separator)
// or a bidirectional control character is refused: the desktop app shows a
// command as one line of text, and either would make what the developer
// confirms differ from what the shell runs (S2 of #15).
const (
	LadoCheckCommandTooMany   = "too_many"
	LadoCheckCommandRequired  = "required"
	LadoCheckCommandTooLong   = "too_long"
	LadoCheckCommandInvalid   = "invalid"
	LadoCheckCommandDuplicate = "duplicate"
	LadoCheckCommandControl   = "control_character"
	LadoCheckCommandBidi      = "bidi_control"
)

// LadoCheckCommandProblem is the first thing wrong with a check command list:
// the command's index, the field ("name" or "command", empty for the list)
// and the reason (LadoCheckCommand*). For a control character, Position is
// its 1-based place among the command's characters and Character the
// character as U+XXXX.
type LadoCheckCommandProblem struct {
	Index     int
	Field     string
	Reason    string
	Position  int
	Character string
}

// ladoBidiControls are the bidirectional formatting characters: they reorder
// how text shows without changing what it says.
var ladoBidiControls = []rune{'\u061c', '\u200e', '\u200f', '\u202a', '\u202b', '\u202c', '\u202d', '\u202e', '\u2066', '\u2067', '\u2068', '\u2069'}

// ladoCommandControl finds the first control or bidirectional control
// character of a command: its reason, its 1-based place among the command's
// characters and the character.
func ladoCommandControl(command string) (string, int, rune, bool) {
	position := 0
	for _, r := range command {
		position++
		switch {
		case unicode.Is(unicode.Cc, r) || r == '\u2028' || r == '\u2029':
			// The line and paragraph separators break a line as well.
			return LadoCheckCommandControl, position, r, true
		case slices.Contains(ladoBidiControls, r):
			return LadoCheckCommandBidi, position, r, true
		}
	}
	return "", 0, 0, false
}

// LadoCheckCommandsSHA256 is the hex sha256 of a check command list as its
// canonical JSON (an empty list for nil): a change of the list sends the hash
// of the list it started from, and LADO refuses it once the list moved on.
func LadoCheckCommandsSHA256(commands []LadoCheckCommand) string {
	data, err := ladoCanonicalJSON(ladoOrEmpty(commands))
	if err != nil {
		// Strings cannot fail to encode.
		panic(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ErrLadoCheckCommandsChanged means a project's check commands are no longer
// the list a change started from. The services report it as
// LADO_CHECK_COMMANDS_CHANGED.
var ErrLadoCheckCommandsChanged = errors.New("the project's check commands changed")

var ladoCheckNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]*$`)

// ValidateLadoCheckCommands returns the first problem of a check command
// list, nil when it has none: at most LadoCheckCommandsMax commands, each
// named with 1 to 40 letters, digits, spaces, dots, underscores or dashes
// starting with a letter or digit, names unique without case, and each
// command 1 to 2000 characters without a control character (NUL, a line
// break, a tab) or a bidirectional control character. Too many commands name
// the first one over the limit.
func ValidateLadoCheckCommands(commands []LadoCheckCommand) *LadoCheckCommandProblem {
	if len(commands) > LadoCheckCommandsMax {
		return &LadoCheckCommandProblem{Index: LadoCheckCommandsMax, Reason: LadoCheckCommandTooMany}
	}
	for i, command := range commands {
		problem := func(field, reason string) *LadoCheckCommandProblem {
			return &LadoCheckCommandProblem{Index: i, Field: field, Reason: reason}
		}
		switch {
		case command.Name == "":
			return problem("name", LadoCheckCommandRequired)
		case utf8.RuneCountInString(command.Name) > LadoCheckNameMaxChars:
			return problem("name", LadoCheckCommandTooLong)
		case !ladoCheckNamePattern.MatchString(command.Name):
			return problem("name", LadoCheckCommandInvalid)
		case slices.ContainsFunc(commands[:i], func(c LadoCheckCommand) bool { return strings.EqualFold(c.Name, command.Name) }):
			return problem("name", LadoCheckCommandDuplicate)
		case strings.TrimSpace(command.Command) == "":
			return problem("command", LadoCheckCommandRequired)
		case utf8.RuneCountInString(command.Command) > LadoCheckCommandMaxChars:
			return problem("command", LadoCheckCommandTooLong)
		}
		if reason, position, r, found := ladoCommandControl(command.Command); found {
			p := problem("command", reason)
			p.Position, p.Character = position, fmt.Sprintf("U+%04X", r)
			return p
		}
	}
	return nil
}

// LadoIntegrationStatusState is how posting the integration commit status of
// an approved head went (docs/LJY-PRD/TDD.md §7.1).
type LadoIntegrationStatusState string

// Status states. not_applicable is left only on GitLab approvals given
// before LADO posted statuses there (#21); LADO does not post them again.
const (
	LadoIntegrationStatusPending       LadoIntegrationStatusState = "pending"
	LadoIntegrationStatusPosted        LadoIntegrationStatusState = "posted"
	LadoIntegrationStatusFailed        LadoIntegrationStatusState = "failed"
	LadoIntegrationStatusNotApplicable LadoIntegrationStatusState = "not_applicable"
)

// LadoIntegrationStatusContext is the commit status context LADO posts on an
// approved head; a ruleset that requires it lets only approved heads merge.
const LadoIntegrationStatusContext = "lado/integration"

// LadoIntegrationStatusMaxAttempts caps the attempts to post the status.
const LadoIntegrationStatusMaxAttempts = 12

// LadoIntegrationApproval is the developer's approval, with human presence,
// to integrate one head of an execution's PR into one target branch
// (docs/LJY-PRD/TDD.md §7.1). It signs the verification record's sha256 and
// acknowledges its confirm codes. Approvals are per PR, head and target
// branch (S5, S6 of #15) and never deleted.
type LadoIntegrationApproval struct {
	ID                 string
	ExecutionSessionID SessionID
	PRURL              string
	HeadSHA            string
	TargetBranch       string
	VerificationSHA256 string
	Acknowledged       []string
	ProofNonce         string
	Actor              string
	ApprovedAt         time.Time
	StatusState        LadoIntegrationStatusState
	StatusAttempts     int
	StatusPostedAt     time.Time
	// StatusError is the last failed post's error, without secrets.
	StatusError string
	// BaseTipSHA is the remote target branch's commit when the head was
	// approved, empty when LADO did not read it. The merge gate verifies the
	// head again once the target moved past it.
	BaseTipSHA string
	// RevokedAt is when LADO withdrew the approval, zero while it holds, and
	// RevokedReason why: the record's code (LadoCodeBaseOverlap) when the
	// base moved under the head with a change to the same paths, or
	// LadoIntegrationSiblingRevoked when that happened to another PR of the
	// same execution (#64). A revoked approval no longer counts. The same
	// head and target cannot be approved again after a base overlap, only a
	// new head can; after a sibling's revocation they can (Renewable).
	RevokedAt     time.Time
	RevokedReason string
	// Merge is what LADO does with the approved head (#31): the mode the
	// developer chose, the recommendation and where the merge stands; nil
	// for an approval recorded before #31 or read without it.
	Merge *LadoIntegrationMerge
}

// LadoIntegrationSiblingRevoked is the RevokedReason of an approval LADO
// withdrew because the approval of another, unmerged PR of the same
// execution was revoked for a base overlap (#64): the task's PRs are
// approved together, so they are approved again together.
const LadoIntegrationSiblingRevoked = "sibling_revoked"

// LadoAuditIntegrationRevoked is the audit action of a revoked integration
// approval.
const LadoAuditIntegrationRevoked = "integration.revoked"

// Revoked reports whether LADO withdrew the approval.
func (a LadoIntegrationApproval) Revoked() bool { return !a.RevokedAt.IsZero() }

// Renewable reports whether the same head and target may be approved again
// although LADO withdrew the approval: it was withdrawn for a sibling PR's
// base overlap (LadoIntegrationSiblingRevoked), not for its own. A new
// approval then renews the row in place.
func (a LadoIntegrationApproval) Renewable() bool {
	return a.Revoked() && a.RevokedReason == LadoIntegrationSiblingRevoked
}

// ErrLadoIntegrationRevoked means the PR's head had an integration approval
// for the target branch that LADO withdrew: only a new head can be approved.
// The services report it as LADO_INTEGRATION_REVOKED.
var ErrLadoIntegrationRevoked = errors.New("the head's integration approval was revoked")

// ErrLadoIntegrationAlreadyApproved means the PR's head already has an
// integration approval for the target branch. The services report it as
// LADO_INTEGRATION_ALREADY_APPROVED.
var ErrLadoIntegrationAlreadyApproved = errors.New("the head already has an integration approval")

// ErrLadoVerificationChanged means the head's stored verification record no
// longer has the sha256 an integration approval signs. The services report it
// as LADO_VERIFICATION_CHANGED.
var ErrLadoVerificationChanged = errors.New("the head's verification record changed")

// LadoApprovalFor returns the approval of approvals that holds for target,
// the branch the PR merges into now: the one approved for that branch,
// compared without case as hosts compare branch names. An approval
// recorded without a target holds for any. A revoked approval holds for
// none.
func LadoApprovalFor(approvals []LadoIntegrationApproval, target string) (LadoIntegrationApproval, bool) {
	for _, approval := range approvals {
		if approval.Revoked() {
			continue
		}
		if approval.TargetBranch == "" || strings.EqualFold(approval.TargetBranch, target) {
			return approval, true
		}
	}
	return LadoIntegrationApproval{}, false
}

// LadoEvidencePath is where a worker writes its evidence file, relative to
// its session's artifact directory (docs/LJY-PRD/TDD.md §8.6).
const LadoEvidencePath = "lado/evidence.md"

// LadoEvidenceState is what an acceptance criterion's evidence amounts to
// (docs/LJY-PRD/TDD.md §8.6).
type LadoEvidenceState string

// Evidence states. Linked: an entry resolved to a record of the head. Stale:
// the evidence file describes another head. Claimed: entries, none resolved.
// Inferred: the file does not list the criterion. File marks the pinned
// evidence file itself, criterion 0.
const (
	LadoEvidenceLinked   LadoEvidenceState = "linked"
	LadoEvidenceStale    LadoEvidenceState = "stale"
	LadoEvidenceClaimed  LadoEvidenceState = "claimed"
	LadoEvidenceInferred LadoEvidenceState = "inferred"
	LadoEvidenceFile     LadoEvidenceState = "file"
)

// LadoEvidenceRefKind is the kind of record an evidence link points to.
type LadoEvidenceRefKind string

// Evidence record kinds. Claim is an entry that matched no record; none is a
// criterion without entries.
const (
	LadoEvidenceRefPRCheck         LadoEvidenceRefKind = "pr_check"
	LadoEvidenceRefReviewRun       LadoEvidenceRefKind = "review_run"
	LadoEvidenceRefArtifactVersion LadoEvidenceRefKind = "artifact_version"
	LadoEvidenceRefCheckRun        LadoEvidenceRefKind = "lado_check_run"
	LadoEvidenceRefCommit          LadoEvidenceRefKind = "commit"
	LadoEvidenceRefClaim           LadoEvidenceRefKind = "claim"
	LadoEvidenceRefNone            LadoEvidenceRefKind = "none"
)

// LadoEvidenceLink ties one acceptance criterion of an execution's head to a
// record (docs/LJY-PRD/TDD.md §8.6). Criterion is the 1-based index into the
// plan's acceptance_criteria; criterion 0 with state file records the pinned
// evidence file, its ref "<session>/<path>@<version>" and its sha256.
type LadoEvidenceLink struct {
	ID                 string
	ExecutionSessionID SessionID
	HeadSHA            string
	Criterion          int
	State              LadoEvidenceState
	RefKind            LadoEvidenceRefKind
	RefKey             string
	SHA                string
	CreatedAt          time.Time
}

// LadoExecutionReview is one review round LADO started for an execution's
// head through AO's review service (docs/LJY-PRD/TDD.md §8.5). CancelledAt
// is when LADO cancelled a run that stalled.
type LadoExecutionReview struct {
	ReviewRunID        string
	ExecutionSessionID SessionID
	HeadSHA            string
	Round              int
	CreatedAt          time.Time
	CancelledAt        time.Time
}

// LadoReviewRoundCap is how many review rounds LADO starts for one execution.
const LadoReviewRoundCap = 3

// LadoReviewStallAfter is how long a LADO review run may run before LADO
// cancels it; the round still counts.
const LadoReviewStallAfter = 30 * time.Minute
