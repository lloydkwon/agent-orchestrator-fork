# LADO 15. The integration approval chooses between merging now and approving only, and LADO merges

Date: 2026-11-30
Status: Accepted. Decided in issue #31, which the developer ran without plan review on 2026-11-30 (the plan is the issue text). Design in TDD §7.1, §7.2 and §7.7. Amends [adr/0002](0002-human-presence-approval-channel.md), [adr/0003](0003-enforcement-points.md) and [adr/0013](0013-db-changes-with-integration-approval.md): LADO merges an approved head itself when the developer chooses so, and the Merge button of a LADO PR is LADO's.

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
