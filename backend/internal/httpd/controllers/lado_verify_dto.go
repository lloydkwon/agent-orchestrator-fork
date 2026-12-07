package controllers

// LADO fork: DTOs for verification, the integration approval, the check
// commands' runs and the protection of a project's base branches (step 8
// plan §15; docs/LJY-PRD/TDD.md §7, §8 and §13).

import "time"

// LadoCheckRunLogParams name one check run of an execution.
type LadoCheckRunLogParams struct {
	SessionID  string `path:"sessionId" description:"AO session id of the worker."`
	CheckRunID string `path:"checkRunId" description:"The check run, as the commands item's details name it."`
}

// LadoProjectProtectionQuery asks for a fresh read of the rules.
type LadoProjectProtectionQuery struct {
	Refresh bool `query:"refresh,omitempty" description:"Read the rules from the host past LADO's ten-minute cache."`
}

// LadoVerifyCheckResponse is one CI check recorded for the head.
type LadoVerifyCheckResponse struct {
	Name     string `json:"name"`
	Status   string `json:"status" description:"AO's status of the check: passed, failed, cancelled, skipped, queued, in_progress or unknown."`
	Required bool   `json:"required" description:"The base branch's rules require the check. When they name none, every check counts as required."`
}

// LadoVerifyCIRunResponse is one CI run the host reports for a head without
// checks.
type LadoVerifyCIRunResponse struct {
	Name   string `json:"name" description:"The workflow's name on GitHub; the pipeline's name, else pipeline <id>, on GitLab."`
	State  string `json:"state" enum:"running,failed,ended" description:"running: not ended yet; failed: ended failing (GitHub's startup_failure, failure or timed_out, GitLab's failed); ended: ended any other way."`
	Status string `json:"status" description:"The host's word for it: GitHub's conclusion, or its status while it runs; GitLab's status."`
}

// LadoVerifyCommandRunResponse is the newest run of one of the project's
// check commands on the head.
type LadoVerifyCommandRunResponse struct {
	Name       string `json:"name"`
	CheckRunID string `json:"checkRunId,omitempty" description:"The run, for its log; omitted while the command has not run on the head."`
	Status     string `json:"status,omitempty" enum:"running,passed,failed,timed_out,cancelled,error" description:"Omitted while the command has not run on the head. A cancelled run runs again."`
	ExitCode   *int   `json:"exitCode" description:"null until the command exited."`
	DurationMS int64  `json:"durationMs" description:"How long the finished run took; 0 while it runs."`
}

// LadoVerifyCommitResponse is one commit after the merge-base, judged by the
// Korean commit message validator.
type LadoVerifyCommitResponse struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	Result  string `json:"result" enum:"ok,not_korean,unclear,body_unclear" description:"body_unclear: the subject is Korean and the body reads as English."`
}

// LadoVerifyTextResponse is the PR title, judged like a commit subject: it
// becomes the squash commit's subject.
type LadoVerifyTextResponse struct {
	Text   string `json:"text"`
	Result string `json:"result" enum:"ok,not_korean,unclear"`
}

// LadoUpstreamSyncResponse is how a head takes in releases of the upstream
// repository (LADO fork #62, docs/LJY-PRD/upstream-sync.ko.md): such a PR
// merges with a merge commit after its integration approval.
type LadoUpstreamSyncResponse struct {
	Remote    string                      `json:"remote" description:"The git remote LADO read the release tags of."`
	URL       string                      `json:"url" description:"That remote's fetch URL, without credentials."`
	Base      string                      `json:"base" description:"The merge-base of the head and the target branch."`
	Merges    []LadoUpstreamMergeResponse `json:"merges" description:"The sync merges on the head's first-parent chain, oldest first; a sync has at least one."`
	OwnMerges []string                    `json:"ownMerges" description:"Every merge commit of ours between the base and the head, the sync merges included and upstream history left out, oldest first."`
	Commits   int                         `json:"commits" description:"How many upstream commits the commit_messages item left out."`
}

// LadoUpstreamMergeResponse is one sync merge of a head.
type LadoUpstreamMergeResponse struct {
	Commit    string `json:"commit" description:"The merge commit of ours."`
	Tag       string `json:"tag" description:"The release tag whose commit the merge takes in; the release name even when the merge named another tag of the same commit, as an rc."`
	TagCommit string `json:"tagCommit" description:"The commit that tag points to."`
}

// LadoReflogEntryResponse is one entry of the local base branch's reflog
// that the remote base branch does not hold.
type LadoReflogEntryResponse struct {
	Selector string `json:"selector" description:"The entry's reflog selector."`
	Commit   string `json:"commit"`
	Subject  string `json:"subject" description:"The reflog entry's message."`
}

// LadoEvidenceRefResponse is one record an evidence entry names.
type LadoEvidenceRefResponse struct {
	Kind string `json:"kind" enum:"pr_check,review_run,artifact_version,lado_check_run,commit,claim,none" description:"claim: the entry matched no record of the head."`
	Key  string `json:"key" description:"pr_check: the check's name; lado_check_run: the check run id; commit: the commit; claim: what the entry named."`
	SHA  string `json:"sha" description:"The head for a check or a check run, the commit for a commit; empty for a claim."`
}

// LadoEvidenceCriterionResponse is the evidence of one acceptance criterion
// of the approved plan.
type LadoEvidenceCriterionResponse struct {
	Index int                       `json:"index" description:"The criterion's 1-based position in the plan's acceptanceCriteria."`
	State string                    `json:"state" enum:"linked,stale,claimed,inferred" description:"linked: an entry names a record of the head; stale: the evidence file describes another head; claimed: entries, none of them a record; inferred: the file does not list the criterion."`
	Refs  []LadoEvidenceRefResponse `json:"refs"`
}

// LadoVerifyItemDetailsResponse is an item's details. Which fields appear
// depends on the item's kind; an omitted field is empty, false or 0.
type LadoVerifyItemDetailsResponse struct {
	// required_checks
	Required    []string                  `json:"required,omitempty" description:"required_checks: the check names the base branch's rules require."`
	RulesetRead bool                      `json:"rulesetRead,omitempty" description:"required_checks: LADO read the rules, now or before."`
	Checks      []LadoVerifyCheckResponse `json:"checks,omitempty" description:"required_checks: every check recorded for the head, lado/integration left out."`
	CIConfig    []string                  `json:"ciConfig,omitempty" description:"required_checks: for a head without checks while the rules name none, the CI configuration files at the head the host reads (GitHub's .github/workflows/*.yml and *.yaml, GitLab's .gitlab-ci.yml), the first 10 in path order."`
	CIRuns      []LadoVerifyCIRunResponse `json:"ciRuns,omitempty" description:"required_checks: for a head without checks while the rules name none, the CI runs the host reports for the head (GitHub Actions workflow runs, GitLab pipelines that are not external), the first 10 by name."`
	// commands
	Runs       []LadoVerifyCommandRunResponse `json:"runs,omitempty" description:"commands: each check command's newest run on the head."`
	Dirty      []string                       `json:"dirty,omitempty" description:"commands: for worktree_dirty, the first 5 changed or untracked paths of the worktree, relative to its root (the new name of a rename)."`
	DirtyCount int                            `json:"dirtyCount,omitempty" description:"commands: for worktree_dirty, how many paths keep the worktree from being clean."`
	// commit_messages
	Commits []LadoVerifyCommitResponse `json:"commits,omitempty" description:"commit_messages: the commits after the merge-base."`
	PRTitle *LadoVerifyTextResponse    `json:"prTitle,omitempty" description:"commit_messages: the PR title."`
	// LADO fork (#62)
	Upstream *LadoUpstreamSyncResponse `json:"upstream,omitempty" description:"commit_messages: present when the head takes in upstream releases; commits then holds only the commits of ours. Kept while the item is not_required."`
	// paths
	Protected    []string `json:"protected,omitempty" description:"paths: changed paths a protected glob matches that the plan does not name."`
	OutsidePlan  []string `json:"outsidePlan,omitempty" description:"paths: the first 50 changed paths no affected_paths entry matches."`
	OutsideCount int      `json:"outsideCount,omitempty" description:"paths: how many changed paths are outside the plan."`
	// base_branch and protection
	Branch         string                    `json:"branch,omitempty" description:"base_branch and protection: the base branch."`
	Remote         string                    `json:"remote,omitempty" description:"base_branch: the base branch's remote."`
	Moved          []LadoReflogEntryResponse `json:"moved,omitempty" description:"base_branch: local moves of the base branch since the run started that the remote does not hold."`
	AlreadyOnBase  bool                      `json:"alreadyOnBase,omitempty" description:"base_branch: the remote base held the head before any approval."`
	DispatchCommit string                    `json:"dispatchCommit,omitempty" description:"base_branch: the local base branch's commit when the run was dispatched; omitted when it had none or LADO did not record it."`
	Deleted        bool                      `json:"deleted,omitempty" description:"base_branch: the local base branch existed at dispatch and is gone."`
	Advanced       bool                      `json:"advanced,omitempty" description:"base_branch: the remote base branch moved past the head's merge base."`
	AdvancedTip    string                    `json:"advancedTip,omitempty" description:"base_branch: the remote base branch's commit LADO compared the head with."`
	Overlap        []string                  `json:"overlap,omitempty" description:"base_branch: the first files changed on the remote base branch since the head's merge base that the head changed or the plan names."`
	OverlapCount   int                       `json:"overlapCount,omitempty" description:"base_branch: how many files changed on the remote base branch overlap the head or the plan."`
	PRRepo         string                    `json:"prRepo,omitempty" description:"base_branch: for pr_repo_not_in_workspace, the PR's repository, as provider:[host/]owner/name."`
	DefaultBranch  string                    `json:"defaultBranch,omitempty" description:"base_branch: for base_not_default, the default branch of the PR's repository."`
	DispatchBranch string                    `json:"dispatchBranch,omitempty" description:"base_branch: for base_not_default, the base branch the dispatcher chose in the issue's repository."`
	// protection
	Provider       string   `json:"provider,omitempty" enum:"github,gitlab" description:"protection: the repository's host."`
	Repo           string   `json:"repo,omitempty" description:"protection: the repository, as owner/name. db_changes: the child repository's folder in a workspace project; omitted in a single-repository project."`
	Missing        []string `json:"missing,omitempty" description:"protection: what the base branch's rules lack. GitHub: pull_request, required_status_checks:lado/integration (or required_status_checks:lado/integration:any_source when the rules take the check from one app only, which LADO's status cannot satisfy), non_fast_forward, deletion. GitLab: protected_branch, push_access (someone may push), force_push, pipeline_must_succeed (Pipelines must succeed is off), skipped_pipeline (skipped pipelines count as successful), integration_status (LADO cannot post its status: the token is below Developer, lacks the api scope, or LADO's last post failed)."`
	RequiredChecks []string `json:"requiredChecks,omitempty" description:"protection: the checks the rules require."`
	ErrorClass     string   `json:"errorClass,omitempty" description:"protection: the class of a failed read of the rules, which the record's hash covers: http_<status>, rate_limited, transport or other."`
	Error          string   `json:"error,omitempty" description:"protection: why the rules could not be read, without secrets; outside the record's hash."`
	// review
	Rounds  int    `json:"rounds,omitempty" description:"review: the review rounds LADO started for the execution, at most 3."`
	RunID   string `json:"runId,omitempty" description:"review: the review run that decides."`
	Verdict string `json:"verdict,omitempty" description:"review: that run's verdict, approved or changes_requested."`
	Harness string `json:"harness,omitempty" description:"review: the reviewer harness."`
	Note    string `json:"note,omitempty" description:"review: what LADO noted, such as AO choosing the reviewer."`
	// evidence
	FileVersion int                             `json:"fileVersion,omitempty" description:"evidence: the pinned version of lado/evidence.md; omitted without one."`
	FileSHA256  string                          `json:"fileSha256,omitempty"`
	FileHead    string                          `json:"fileHead,omitempty" description:"evidence: the head the file says it describes."`
	Criteria    []LadoEvidenceCriterionResponse `json:"criteria,omitempty" description:"evidence: each acceptance criterion's evidence."`
	// db_changes
	Files    []LadoDBChangeFileRefBody      `json:"files,omitempty" description:"db_changes: the SQL files the head adds or changes that the settings' paths match, in byte order of their paths, each with its blob and phase. The approval signs these blobs; whether a file is applied by now is in the execution's database changes, outside the record."`
	Modified []LadoDBChangeModifiedResponse `json:"modified,omitempty" description:"db_changes: for db_change_applied_modified, the applied files the head changes or deletes; LADO never runs them again."`
	Planned  bool                           `json:"planned,omitempty" description:"db_changes: the plan's change_kinds names db_schema."`
	// change_kinds (LADO fork #96)
	Kinds     []LadoChangeKindFilesResponse `json:"kinds,omitempty" description:"change_kinds: each change kind whose plan review patterns match a changed path of the head, in the order db_schema, external_api, auth, with the matching paths."`
	Unplanned []string                      `json:"unplanned,omitempty" description:"change_kinds: the kinds that make the item confirm change_kind_unplanned, in the same order: matched, not in the plan's change_kinds, and db_schema only when the record's db_changes item is not db_change_unplanned."`
}

// LadoChangeKindFilesResponse is the changed paths of the head that one
// change kind's plan review patterns match (LADO fork #96): the files a
// person reads before approving the integration.
type LadoChangeKindFilesResponse struct {
	Kind    string   `json:"kind" enum:"db_schema,external_api,auth"`
	Files   []string `json:"files" description:"The first 50 matching paths in byte order, from the project root as the paths item reads them."`
	Count   int      `json:"count" description:"How many changed paths match, which may exceed the paths listed."`
	Planned bool     `json:"planned" description:"The plan's change_kinds names the kind. A kind that is neither planned nor in unplanned is db_schema the db_changes item already asks to confirm."`
}

// LadoVerifyItemResponse is one item of a verification record, in the
// record's fixed order.
type LadoVerifyItemResponse struct {
	Kind    string                        `json:"kind" enum:"required_checks,commands,commit_messages,paths,base_branch,protection,review,evidence,db_changes,change_kinds" description:"db_changes is optional: only a head in a repository whose production database change settings are on has it, after evidence. change_kinds is optional too: only a head that changes a path the plan review patterns of db_schema, external_api or auth match has it, last."`
	Outcome string                        `json:"outcome" enum:"pass,wait,fail,confirm,info" description:"info never decides; evidence is always info."`
	Code    string                        `json:"code,omitempty" enum:"not_required,verifying,checks_pending,checks_failed,ci_not_started,none_reported,ci_not_reported,commands_running,worktree_not_at_head,worktree_dirty,worktree_changed,commands_failed,command_timed_out,worktree_missing,no_tests,none_configured,head_unavailable,commit_messages_failed,commit_messages_unclear,protected_path,outside_plan,base_moved,base_deleted,reflog_off,already_on_base,no_local_branch,base_advanced,base_overlap,pr_repo_not_in_workspace,base_not_default,unprotected,protection_unknown,unprotected_gitlab,review_pending,changes_requested,review_inconclusive,no_db_changes,db_change_secrets_missing,db_change_applied_modified,db_change_unplanned,change_kind_unplanned" description:"Omitted for a plain pass. not_required: the item does not apply to the execution; verifying: LADO could not compute the item yet; none_reported: the rules name no check, the head has none and its repository runs no CI LADO can see; ci_not_reported: the rules name no check and the head has none, but its repository runs CI (CI configuration files at the head or the host's CI runs of it, details.ciConfig and details.ciRuns), so the developer confirms the head goes in without CI results; ci_not_started: the head has no check and a CI run of it ended failing, as GitHub's startup_failure; worktree_dirty: the worktree is at the head but has uncommitted changes or untracked files before the head's first check command, so the commands wait (details.dirty lists them); worktree_changed: the worktree changed since LADO's last check command on the head; head_unavailable: the head is not in the local repository and LADO could not fetch it; base_deleted: the local base branch that existed at dispatch is gone; base_advanced: the remote base branch moved past the head's merge base without touching its files; base_overlap: it moved with a change to files the head changed or the plan names, so the head must take in the base; pr_repo_not_in_workspace: the PR is open in a repository that is none of the workspace's child repositories, so LADO cannot verify it; base_not_default: the PR's repository is not the issue's and the PR's target or the dispatch's base branch is not that repository's default branch; no_db_changes: the head adds or changes no SQL file the database change settings name; db_change_secrets_missing: a secret the settings name has no stored value, so no SQL could run; db_change_applied_modified: the head changes or deletes a SQL file LADO applied, which LADO never runs again (details.modified lists them); db_change_unplanned: the head has SQL files and the plan's change_kinds lacks db_schema; change_kind_unplanned: the head changes paths of a change kind the plan's change_kinds lacks (details.unplanned names them)."`
	Details LadoVerifyItemDetailsResponse `json:"details"`
}

// LadoVerificationResponse is what LADO verified about one head of the
// execution's PR (docs/LJY-PRD/TDD.md §8).
type LadoVerificationResponse struct {
	HeadSHA string `json:"headSha"`
	PRURL   string `json:"prUrl"`
	Outcome string `json:"outcome" enum:"pass,wait,fail,confirm" description:"fail if any item fails, else wait if any waits, else confirm if any needs confirming, else pass."`
	Reason  string `json:"reason,omitempty" enum:"verifying,checks_pending,checks_failed,ci_not_started,commands_running,worktree_not_at_head,worktree_dirty,worktree_changed,head_unavailable,commands_failed,command_timed_out,worktree_missing,commit_messages_failed,protected_path,base_overlap,pr_repo_not_in_workspace,review_pending,changes_requested,db_change_secrets_missing" description:"The code of the first item that fails, else of the first that waits; omitted otherwise."`
	SHA256  string `json:"sha256" description:"The record's hash, which an integration approval signs as verificationSha256."`
	// Items follow the record's order: required_checks, commands,
	// commit_messages, paths, base_branch, protection, review, evidence,
	// then db_changes when the head's repository has database change
	// settings on.
	Items      []LadoVerifyItemResponse        `json:"items"`
	Evidence   []LadoEvidenceCriterionResponse `json:"evidence" description:"Each acceptance criterion's evidence, from the evidence item."`
	ComputedAt time.Time                       `json:"computedAt"`
	// UnresolvedReviewThreads is read for the execution view only, outside
	// the record and its hash (LADO #85).
	UnresolvedReviewThreads int `json:"unresolvedReviewThreads,omitempty" description:"How many review threads of the PR are unresolved now and keep it from being ready to merge. Only the execution view fills it; it is outside the record and its hash, and omitted when there are none."`
}

// LadoIntegrationApprovalResponse is the developer's integration approval of
// one head.
type LadoIntegrationApprovalResponse struct {
	ID                 string     `json:"id"`
	HeadSHA            string     `json:"headSha"`
	TargetBranch       string     `json:"targetBranch" description:"The branch the PR merged into when the head was approved; the approval holds for that branch only."`
	VerificationSHA256 string     `json:"verificationSha256" description:"The record hash the approval signed."`
	Acknowledged       []string   `json:"acknowledged" description:"The confirm codes the developer acknowledged, sorted."`
	Actor              string     `json:"actor" description:"human, or human:dev-presence for a proof made without the desktop app's key."`
	ApprovedAt         time.Time  `json:"approvedAt"`
	StatusState        string     `json:"statusState" enum:"pending,posted,failed,not_applicable" description:"How posting the lado/integration commit status went; not_applicable on GitLab approvals given before LADO posted statuses there."`
	StatusAttempts     int        `json:"statusAttempts" description:"Attempts to post the status so far; LADO stops after 12."`
	StatusPostedAt     *time.Time `json:"statusPostedAt,omitempty"`
	StatusError        string     `json:"statusError,omitempty" description:"Why the last post failed, without secrets."`
	// Merge is what LADO does with the approved head (#31).
	Merge *LadoIntegrationMergeResponse `json:"merge,omitempty" description:"What the developer chose for the approved head, LADO's recommendation and where LADO's merge of it stands; omitted for an approval LADO keeps no merge for."`
}

// LadoMergeReasonResponse is one reason of LADO's merge recommendation
// (#31).
type LadoMergeReasonResponse struct {
	Code     string   `json:"code" enum:"db_change,earlier_overlap,approved_waiting,merge_deploys,unknown" description:"db_change: a head has pre-merge production database SQL LADO applies and then merges, so only merging now is possible; earlier_overlap: a task of the project imported before this one has not merged and its open PR changes the same paths; approved_waiting: another approved PR of the project waits to be merged; merge_deploys: the project marks a merge into its base branch as a deploy; unknown: LADO could not read what it needs."`
	TaskID   string   `json:"taskId,omitempty" description:"The other task, for earlier_overlap and approved_waiting."`
	Issue    int      `json:"issue,omitempty" description:"The other task's issue number; omitted without one."`
	PRURL    string   `json:"prUrl,omitempty" description:"The other task's PR."`
	PRNumber int      `json:"prNumber,omitempty" description:"The other task's PR number."`
	Paths    []string `json:"paths,omitempty" description:"For earlier_overlap, up to 5 of the paths both change, sorted."`
}

// LadoMergeRecommendationResponse is what LADO recommends for an
// integration approval (#31): merge now, or approve only, and why.
type LadoMergeRecommendationResponse struct {
	Mode    string                    `json:"mode" enum:"merge_now,approve_only" description:"The choice LADO recommends, which the approval window selects first."`
	Reasons []LadoMergeReasonResponse `json:"reasons" description:"Why, the reason that decides first; empty when nothing speaks against merging now."`
	Fixed   bool                      `json:"fixed" description:"Only mode is possible: a head with pre-merge database SQL merges right after LADO applies it."`
}

// LadoIntegrationMergeResponse is what LADO does with an approved head
// (#31).
type LadoIntegrationMergeResponse struct {
	PRURL           string                    `json:"prUrl"`
	HeadSHA         string                    `json:"headSha"`
	Mode            string                    `json:"mode" enum:"merge_now,approve_only" description:"What the developer chose: LADO merges the head once its status is posted, or the developer merges it with the Merge button."`
	RecommendedMode string                    `json:"recommendedMode,omitempty" enum:"merge_now,approve_only" description:"What LADO recommended; omitted for approvals given before LADO recommended."`
	Reasons         []LadoMergeReasonResponse `json:"reasons" description:"Why LADO recommended it."`
	State           string                    `json:"state" enum:"waiting,queued,merging,merged,blocked,failed,db_change" description:"waiting: approved only, for the Merge button; queued: LADO merges it once the PRs before it merged and its status is posted; merging: LADO asked AO to merge and tries a refusal again for 15 minutes; merged; blocked: the check before the merge failed, so LADO did not merge; failed: the host kept refusing the merge; db_change: the database change service applies the head's SQL and merges it. The Merge button queues waiting, blocked and failed."`
	Error           string                    `json:"error,omitempty" description:"Why LADO stopped or tries again, without secrets: a merge blocker, a LADO_ error code or the host's refusal."`
	Attempts        int                       `json:"attempts" description:"Merges the host refused so far."`
	StartedAt       *time.Time                `json:"startedAt,omitempty" description:"When LADO began to merge."`
	UpdatedAt       time.Time                 `json:"updatedAt"`
	RequestedBy     string                    `json:"requestedBy,omitempty" description:"Who pressed the Merge button last: human, human:dev-presence or human:phone."`
}

// MergeLadoIntegrationRequest asks LADO to merge an approved head, from the
// Merge button of a head approved only or of one whose merge LADO stopped
// (#31). A real request needs a human-presence proof in X-LADO-Presence over
// these exact bytes, for <sessionId>@<head>.
type MergeLadoIntegrationRequest struct {
	PRURL   string `json:"prUrl" minLength:"1" description:"The open PR LADO tracks for the execution."`
	HeadSHA string `json:"headSha" minLength:"40" description:"The approved head; another head refuses the request."`
	DryRun  bool   `json:"dryRun,omitempty" description:"Run the check before the merge only, without a presence proof and without queuing the merge."`
}

// ApproveLadoIntegrationPR is one PR head of a task's integration approval.
type ApproveLadoIntegrationPR struct {
	PRURL              string   `json:"prUrl" minLength:"1"`
	HeadSHA            string   `json:"headSha" minLength:"40" description:"The head the developer approves; another live head refuses the approval."`
	VerificationSHA256 string   `json:"verificationSha256,omitempty" description:"The hash of the head's record the developer saw, from the dry run; another record refuses the approval. A dry run needs none."`
	Acknowledge        []string `json:"acknowledge,omitempty" description:"The head record's confirm codes the developer acknowledged, from the dry run's confirm. A dry run needs none."`
}

// ApproveLadoIntegrationRequest approves the integration of the heads of
// the execution's open PRs together, or previews it with dryRun: prs names
// them, or prUrl and headSha name the one PR of an execution LADO tracks one
// open PR for. A real approval needs a human-presence proof in
// X-LADO-Presence over these exact bytes, for <sessionId>@<heads>#<mergeMode>:
// the heads joined by "," in the PRs' merge order (one head for one PR) and
// the developer's choice (#31), which the desktop app adds after the
// developer confirms.
type ApproveLadoIntegrationRequest struct {
	PRs                []ApproveLadoIntegrationPR `json:"prs,omitempty" description:"The PRs approved together: every open PR LADO tracks for the execution (#64), else LADO_INTEGRATION_PRS_CHANGED; a dry run may name any of them. Leave prUrl, headSha, verificationSha256 and acknowledge out when sending it."`
	PRURL              string                     `json:"prUrl,omitempty" minLength:"1" description:"The PR approved, without prs."`
	HeadSHA            string                     `json:"headSha,omitempty" minLength:"40" description:"The head the developer approves, without prs; another live head refuses the approval."`
	VerificationSHA256 string                     `json:"verificationSha256,omitempty" description:"The hash of the record the developer saw, from the dry run; another record refuses the approval. A dry run needs none."`
	Acknowledge        []string                   `json:"acknowledge,omitempty" description:"The confirm codes the developer acknowledged: exactly the record's, from the dry run's confirm. A dry run needs none."`
	DryRun             bool                       `json:"dryRun,omitempty" description:"Read each PR's live head, the base branch and its rules again and answer each head's record, its hash and the codes to confirm, without a presence proof and without approving."`
	MergeMode          string                     `json:"mergeMode,omitempty" enum:"merge_now,approve_only" description:"What the developer chose (#31): merge_now, and LADO merges the heads once their status is posted, or approve_only, and the developer merges them later with the Merge button. A real approval needs it, else LADO_INTEGRATION_MERGE_MODE_REQUIRED; a head with pre-merge database SQL takes merge_now only, else LADO_INTEGRATION_MERGE_MODE_FIXED, and a head LADO cannot tell has such SQL is refused with LADO_INTEGRATION_DB_CHANGE_UNREADABLE (503). A dry run ignores it."`
}

// LadoIntegrationApprovePRResponse is one PR head's part of an integration
// approval or its dry run.
type LadoIntegrationApprovePRResponse struct {
	PRURL              string                           `json:"prUrl"`
	Verification       LadoVerificationResponse         `json:"verification"`
	VerificationSHA256 string                           `json:"verificationSha256"`
	Confirm            []string                         `json:"confirm" description:"The record's confirm codes, sorted: what an approval sends as this PR's acknowledge."`
	Approval           *LadoIntegrationApprovalResponse `json:"approval,omitempty" description:"The head's approval: recorded now, or recorded before for a head approved already; omitted for a dry run."`
}

// LadoIntegrationApproveResponse is each head's record as the approval or
// its dry run computed it, with what an approval acknowledges and, once
// approved, the approval: the first PR's in merge order in the top fields,
// each PR's in prs.
type LadoIntegrationApproveResponse struct {
	Verification       LadoVerificationResponse           `json:"verification"`
	VerificationSHA256 string                             `json:"verificationSha256"`
	Confirm            []string                           `json:"confirm" description:"The record's confirm codes, sorted: what an approval sends as acknowledge."`
	Approval           *LadoIntegrationApprovalResponse   `json:"approval,omitempty" description:"The recorded approval; omitted for a dry run."`
	PRs                []LadoIntegrationApprovePRResponse `json:"prs,omitempty" description:"Each PR the request named, in merge order; one for a request that named one."`
	Recommendation     LadoMergeRecommendationResponse    `json:"recommendation" description:"What LADO recommends for these heads (#31): the approval window selects it first and shows its first reason."`
}

// LadoIntegrationStatusQuery names the PR whose status is posted again.
type LadoIntegrationStatusQuery struct {
	PRURL string `query:"prUrl,omitempty" description:"The open PR LADO tracks for the execution whose approved head's status is posted again; the first in merge order when omitted."`
}

// LadoRunChecksResponse is what running the check commands again set off.
type LadoRunChecksResponse struct {
	HeadSHA  string   `json:"headSha" description:"The head the commands run on."`
	Commands []string `json:"commands" description:"The commands that run, in order: all of the project's but those still running, which finish first. Empty when the project has none."`
}

// LadoBranchProtectionResponse is the protection of one repository's base
// branch.
type LadoBranchProtectionResponse struct {
	Repository     string     `json:"repository" description:"Canonical id of the repository, such as github:owner/repo."`
	Branch         string     `json:"branch" description:"The base branch workers start from; empty when LADO could not tell it."`
	State          string     `json:"state" enum:"protected,unprotected,unknown,unsupported" description:"protected: on GitHub the rules require a pull request, the lado/integration status, no force pushes and no deletion; on GitLab the branch is protected with push allowed to no one and no force push, the project requires a succeeding pipeline and does not count skipped ones, and LADO can post its status; unknown: they could not be read; unsupported: the GitLab client reads no protection, LADO only detects."`
	Missing        []string   `json:"missing" description:"What the rules lack, for unprotected. GitHub: pull_request, required_status_checks:lado/integration (or required_status_checks:lado/integration:any_source when the rules take the check from one app only, which LADO's status cannot satisfy), non_fast_forward, deletion. GitLab: protected_branch, push_access (someone may push), force_push, pipeline_must_succeed (Pipelines must succeed is off), skipped_pipeline (skipped pipelines count as successful), integration_status (LADO cannot post its status: the token is below Developer, lacks the api scope, or LADO's last post failed)."`
	RequiredChecks []string   `json:"requiredChecks" description:"The checks the rules require, lado/integration left out."`
	CheckedAt      *time.Time `json:"checkedAt,omitempty" description:"When LADO asked the host."`
	Error          string     `json:"error,omitempty" description:"Why the rules could not be read, without secrets."`
}

// LadoProjectProtectionResponse lists the protection of the base branch of
// each of a project's repositories.
type LadoProjectProtectionResponse struct {
	ProjectID    string                         `json:"projectId"`
	Repositories []LadoBranchProtectionResponse `json:"repositories"`
}
