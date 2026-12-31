# LADO 15. The integration approval chooses between merging now and approving only, and LADO merges

Date: 2026-11-30
Status: Accepted. Decided in issue #31, which the developer ran without plan review on 2026-11-30 (the plan is the issue text). Design in TDD §7.1, §7.2 and §7.7. Amends [adr/0002](0002-human-presence-approval-channel.md), [adr/0003](0003-enforcement-points.md) and [adr/0013](0013-db-changes-with-integration-approval.md): LADO merges an approved head itself when the developer chooses so, and the Merge button of a LADO PR is LADO's. Amended 2026-12-31 by issue #120 (end of this record): the check before the merge judges CI by the required checks.

## Context

An integration approval posted `lado/integration` and stopped there ("LADO never merges"), with one exception: a head with pre-merge production database SQL, which LADO applies and then merges ([adr/0013](0013-db-changes-with-integration-approval.md)). Everything else waited for someone to press Merge or for the orchestrator to run `gh pr merge`.

- 2026-11-29: #20 (PR #21) was approved on the phone at 13:11 and stayed open until the orchestrator merged it by hand at 13:59. The developer thought it was done.
- 2026-11-30: after approving #28 (PR #29), the developer asked whether they also had to press Merge.
- 2026-11-30: the developer wanted #26, #27 and #28 merged in that order, but #28 was ready first. They approved it and merged it after the other two. Had approving and merging been one act, that order could not have held.

So approving should usually merge, and the developer still needs to say "not yet" when tasks must go in an order, when a merge into the base branch deploys, or when they want to test several approved PRs together.

Facts checked before deciding:

- The database change job (`service/ladodbchange/job.go`) already checks a head before it merges (`PreflightMerge`: approval, base, PR order; `LadoMergeReadiness` with `domain.LadoDBChangeMergeStoppers`), merges through AO's merge path (`service/pr/action_service.go` `Merge`, squash) and tries a refusal again for 15 minutes while only what LADO's own status explains stops the host.
- The rule that withdraws an approval when the base moves (`base_overlap`, `ladoverify.OverlapPaths`) already compares what two heads change.
- The PR card's Merge button (`SessionInspector.tsx` `mergeAction`, `pr-display.ts` `prCanMerge`) showed for LADO PRs too; LADO's merge gate let it merge only an approved head.
- The phone approval summary said "LADO는 직접 병합하지 않습니다. 적힌 순서대로 병합하세요."

## Decision

- **Two choices in every integration approval.** The desktop window and the phone offer "Approve and merge now" (`merge_now`) and "Approve only, merge later" (`approve_only`). The window opens with LADO's recommendation selected and one line beside the choices with the reason that decides. The developer may choose the other one; the approval is recorded either way.
- **The choice is signed.** The approval's body carries `mergeMode`, and the presence subject of `integration.approve` is `<session>@<head>[,<head>…]#<mode>` (`domain.LadoIntegrationApproveSubject`), so a proof for one choice cannot record the other. The Merge button has its own action, `integration.merge`, subject `<session>@<head>`: no approval's proof, approve-only or not, can merge.
- **The recommendation.** The approval's dry run computes it (`service/ladoverify/recommend.go`) and answers `recommendation {mode, fixed, reasons}`. Approve only when one of these holds, else merge now:
  - The project marks a merge into its base branch as a deploy (`merge_deploys`).
  - Another approved PR of the project waits to be merged, approve-only or stopped (`approved_waiting`), so this one does not go in before it.
  - A LADO task of the project created before this one has an open PR that changes a path this approval's heads change or their plan names, by the `base_overlap` rule (`earlier_overlap`, with up to five of the paths).
  - LADO cannot read what it needs (`unknown`), and logs why.

  A head with pre-merge production database SQL LADO has not applied recommends merge now as the only choice (`db_change`, `fixed`), and the daemon refuses approve only for it (409 `LADO_INTEGRATION_MERGE_MODE_FIXED`): the flow of [adr/0013](0013-db-changes-with-integration-approval.md) stays as it is. When LADO cannot read whether a head has such SQL, the dry run recommends approve only as `unknown`, and the approval itself records nothing (503 `LADO_INTEGRATION_DB_CHANGE_UNREADABLE`), whichever the choice: the SQL decides who merges, and the merge gate refuses such a head too. "Created before" is the task's creation time, which for an imported issue is when it was imported.
- **"A merge deploys" is a project setting.** `lado_project_settings.merge_deploys`, off by default and for existing projects, a switch on the project's LADO settings page. It needs no presence, since it changes only a recommendation.
- **What is recorded.** One row per approval in `lado_integration_merges`, written in the approval's transaction: the mode, the recommended mode, the reasons, and where LADO's merge stands. The audit event `integration.approved` adds `mergeMode`, `recommendedMode` and `recommendation`.
- **LADO's merge loop** (`service/ladomerge`, a service of its own beside the database change job, sharing its check through `ladodbchange`'s stoppers and `PreflightMerge`). A merge-now head is `queued`. The loop takes it once the PRs before it in the plan's `repos` order merged and its `lado/integration` is posted (or not applicable), and checks, as the database change job does: the host still has the approved head, the merge gate holds (approval, base, order), and no merge blocker stands that LADO's status does not explain. A check that fails stops the merge as `blocked`, with the reason on the card and one orchestrator notice ("#N 병합 보류 — <reasons>. LADO가 병합하지 않았습니다, 앱에서 확인"). Then it merges through AO's merge path, whose gate checks the approval again. A refusal while only what the status explains stands is tried again for 15 minutes (`domain.LadoMergeRetryFor`, now shared with the database change job); after that the merge is `failed` with one notice ("#N 병합 실패 — <reason>, 앱에서 확인"). A check that cannot read the host stops after 15 minutes too, counted from the first check that could not read, not from the approval: a head that waited for its status or its turn did not check yet.
- **Approve only** posts the status and leaves the merge `waiting`; the card reads "승인됨 · 병합 대기".
- **The Merge button is LADO's for LADO PRs.** On the desktop (the PR card, the run's verification section, the task dialog) and on the phone, it shows only for a head whose merge is `waiting`, `blocked` or `failed`, and only for the next PR in the plan's order. It takes presence (`integration.merge`), sends LADO's check as a dry run first and does not ask when it fails, and then queues the merge, which the loop checks once more. A head approved to merge now, or one not approved yet, has no Merge button. A PR LADO does not track keeps AO's button, which waits until LADO said whether it tracks the session's run.
- **Retrying a stopped merge** is the same Merge button: `blocked` and `failed` take it again. A new head needs a new approval, as before.
- **A daemon that stopped** leaves `queued` and `merging` rows, which the next start takes up again from the check.
- **Approvals from before this change** that still hold become approve only: `waiting`, or `db_change` when the database change job has a pre-merge run for the head. LADO never merged them, so it does not start now.
- **Wording.** The approval window, the phone summary and the orchestrator's instructions say who merges for each choice. Workers keep "never merge your pull request" (`ladopolicy/builtins.go`).

## Alternatives

- **Merging on every approval.** Simplest, but it loses the ordering the third case above needed, and a project that deploys on merge would deploy on approval.
- **A new approval to retry a stopped merge.** The approval is about the head and its record, which did not change; asking for it again would sign the same thing twice. The Merge button with presence is enough.
- **Folding the loop into the database change job.** That job applies SQL and has its own run states and holds; sharing its check and retry window keeps the two consistent without mixing their states.

## Consequences

- "LADO never merges" ([adr/0002](0002-human-presence-approval-channel.md), [adr/0003](0003-enforcement-points.md), [adr/0013](0013-db-changes-with-integration-approval.md), PRD MERGE-001, TDD §7.1 and §7.2) no longer holds: LADO merges a head approved to merge now, and a head approved only once the developer presses Merge. Every merge still goes through AO's merge path and its gate, so only an approved head merges.
- The host's own merge button still merges an approved head, as before; LADO then settles it like any merge.
- LADO recommends; it does not enforce an order between tasks. The developer's choice and the Merge button decide it.
- Not built: a merge queue across tasks, and the recommendation for a project whose tasks run in another tool.

## Amended 2026-12-31 (#120)

Decided in issue #120, plan revision 1. Design in TDD §7.2.

**What went wrong.** The verification that lets a head be approved counts only the checks the base branch's rules require (`RequiredContexts`, `EvaluateRequiredChecksCI`). The check before the merge above, and AO's merge behind it, judged CI by the host's summary of every check of the head. On 2026-12-30 PR 119 was approved with `build-test`, `ci-ok` and `lado/integration` passed, and LADO then held its merge back as `ci_failing`: two checks no rule requires had failed (an external release feed that returned 404, and a new security advisory), and GitHub called the PR mergeable but `UNSTABLE`, which AO reads as `not_mergeable`. The Merge button stopped the same way, and a person merged the PR on GitHub.

**Decision.**

- **One question to the merge gate, asked in both places.** Before they list what stops a PR, the check before the merge (`LadoMergeReadiness`) and AO's merge (`Merge`) ask the gate whether every required check passed (`ports.LadoRequiredChecks`, `RequiredChecksPassed`), through one function (`ladoMergeGate.requiredCI`). So one PR gets one answer, and a task with pre-merge SQL ([adr/0013](0013-db-changes-with-integration-approval.md)) cannot have its SQL applied by the first place and its merge refused for CI by the second.
- **The verification's own rule.** The gate judges with the functions the verification uses, over the checks the host reports at that moment. It says yes only for a GitHub PR of LADO with an approval of that head, into the branch it merges into, that LADO has not revoked, whose rules name required checks that all passed or were skipped.
- **Only a yes changes anything.** Then a failing or pending summary and GitHub's `unstable` no longer stop the merge. A required check that failed, still runs or is missing keeps the blockers as they were, and so does everything else: a conflict, a draft, requested changes, unresolved comments, a changed head, a revoked approval.
- **LADO does not wait for a check that is not required.** Once the required checks passed, such a check's result cannot change the answer, so waiting would only delay the merge and end in the same merge.
- **Rules that name no check, and rules LADO cannot read, change nothing.** With no names the summary already counts every check, as the verification does. Unread rules leave the merge stopped as `ci_failing`, and the verification section's protection item says the rules could not be read.
- **The rules come from the verification's 10-minute cache.** A cached failure is read once more.
- **The reasons a merge is held back keep their names.** `ci_failing` for an approved GitHub head now means that a required check failed, that a required check is not done while another check failed, or that LADO could not use the rules (no names, or unread). `ci_pending` means a required check is not done and none failed. `not_mergeable` no longer comes from `unstable` once the required checks passed.
- **The developer sees the checks LADO passes by.** The integration approval (the desktop window and the phone summary) and the verification section name the checks that are not required and failed, and those still running with "LADO merges without waiting for them". It is a notice, not a confirm code: the verification record does not change.

**Alternatives.**

- **Replacing the summary with the gate's verdict.** A head whose optional check failed while a required check runs again would turn from `ci_failing` to `ci_pending`, which the check before the merge lets through, so pre-merge SQL would apply before the required check ended. A yes-or-no answer opens no such case.
- **An admin merge or a branch protection bypass.** Not used: GitHub's rules still check the required checks once more at the merge.
- **An error when the rules cannot be read.** The loop would report it as "could not check the approval" after 15 minutes of retries and the Merge button as a 503. Leaving the blockers shows `ci_failing` as before, and the reason is already on the verification section's protection item.
- **A forced read of the rules at every question.** One pass of the loop asks twice (`Merge`, then `LadoMergeReadiness` after a refusal), so a PR it keeps looking at would send about 120 reads in 15 minutes, and a failed read would stay in the cache and turn other heads' records `protection_unknown`.
- **Waiting for running checks that are not required.** Same merge, later, with a held merge whenever such a check is slow.

**Consequences.**

- Within 10 minutes after an approval the rules LADO judges by can be stale. If a required check is added in that time and fails, LADO attempts the merge and GitHub refuses it; for a task with pre-merge SQL the SQL may have applied by then.
- LADO knows the required checks from the branch's rulesets only, as the verification does. A check that only a classic branch protection requires is not required to LADO. When such a check failed and the rulesets' checks passed, the gate says yes while GitHub keeps the PR `blocked`: the merge stops as `not_mergeable`, which does not stop the check before the merge unless it is a conflict. For a task with pre-merge SQL the SQL may have applied by then, where `ci_failing` stopped it before this change.
- The merge needs every check of a required name to pass, while the verification sees the one row stored for that name. The merge is the stricter of the two.
- Not changed: an admin merge, a stacked merge (`MergeStack` judges each layer by the summary), a PR LADO does not track, and GitLab's merge, whose summary already passes when only `allow_failure` jobs failed. GitLab's verification still counts such a job as failed, so that merge request is not approved in the first place; issue #122.

## Amended 2026-12-31 (#115): what a session shows while its merge waits

Decided in issue #115, plan revision 1, ported from LJY 포크 PR 274 (`d1c27f656`) and PR 279 (`9e767a56c`). Design in TDD §3.2 and §3.3.

**What went wrong.** A session read "Mergeable" or "Approved", sat in the ready column and sent `ready_to_merge` from its PR's facts alone. With the merge above, those facts say little about whether a person can act: LADO may be merging the head itself, its merge may have stopped, its pre-merge SQL may not have applied, or the recommendation may say that an earlier task merges first.

**Decision.** A session of a LADO run is ready to merge only while a person acts next. The daemon judges it from the run's state and the state of each open PR's merge (`LadoMergeVerdictOf`), and the session carries the verdict (`ladoMerge`).

| The run | The merge of its head | The session |
|---|---|---|
| `validating` | | on hold, with the run's reason |
| `integration_pending` | | ready: the developer approves the integration |
| `integrating` | waits for the Merge button (`merge_waiting`) | ready: the developer presses Merge |
| `integrating` | LADO merges it (`merging`) | on hold, `merging` |
| `integrating` | stopped (`merge_blocked`, `merge_failed`), or the status is not posted (`status_not_posted`) | on hold, with that reason |
| `integrating` | merges after its SQL (`db_change`) | on hold: `db_change_pending` while SQL is left to apply, `merging` after |
| `integrating` | already merged, the PR still observed open | on hold, `merging` |
| `integrating` | approved before merges were recorded (#31) | ready, or `db_change_pending` while SQL is left |
| a ready row above | an open PR of a task created earlier changes the same paths | on hold, `earlier_overlap`, naming that task and PR |
| any | the LADO state could not be read | on hold as `validating`, `merge_state_unreadable` |

- **On hold only lowers.** The session reads "Merge on hold" in place of "Mergeable" or "Approved", leaves the ready column, and sends no `ready_to_merge` until the verdict turns ready. A session its PR facts do not call ready stays as it is, and so does every session that is not a LADO run's.
- **The gates do not read the verdict.** The integration approval, the merge gate, the check before the merge and the merge loop decide as before. The developer can approve and merge a run that shows on hold.
- **`earlier_overlap` follows the recommendation above.** It is found with the recommendation's own functions, so the two cannot name different tasks. It also holds behind an earlier PR that is approved and waits for the Merge button, where the recommendation says `approved_waiting`; either way the recommendation for a held run is "approve only". One case differs: a head with pre-merge SQL LADO has not applied keeps "merge now" as its only choice (`db_change`, fixed, above), and its session still shows on hold. The overlap is a fact either way, the recommendation lists `earlier_overlap` among its reasons, and the hold's text, "Merge after the earlier task that changes the same files", says when to approve it.
- **Not a hold:** `approved_waiting` without shared paths, and `merge_deploys`. Both advise an order or a time, and merging first redoes nothing. Counting every `approved_waiting` would make two runs approved without merging hold each other.
- **An earlier PR in a repository outside the workspace is skipped**, since it cannot change the same paths. An earlier PR LADO could not read holds the run as `merge_state_unreadable`.

**Consequences.**

- What an earlier PR changes is kept for 10 minutes per PR and head. Within that time a moved merge base can leave the hold as it was.
- LJY 포크 calls the `db_change` and already-merged states ready. Here they are on hold: LADO merges such a head itself or has merged it, so "you can merge now" would be wrong.
