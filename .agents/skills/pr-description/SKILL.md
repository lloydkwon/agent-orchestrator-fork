---
name: pr-description
description: Write or update a pull request description so a reviewer can decide whether to merge, ask a question or inspect the diff.
---

# Write for the merge decision

Picture a teammate scanning a long queue of PRs. They know the product,
but they missed the conversation that led to this change. They haven't
read the issue or opened the diff.

**Their first decision is whether this deserves attention now.** Lead with
the impact in one line. Give them enough context to tell what happens
today and what would change if they merged. Either can come first.

**Assume they stop after the first few lines.** Could they explain to a
teammate who’s affected, why the change matters and what might give them
pause? Use the rest to back it up and help them decide whether to merge.
The [examples](examples.md) show different ways to do this.

- **Would you merge now?** Give your honest confidence and the strongest
  reason against. Separate the judgment call from regression risk. Even an
  obvious fix can be risky. What could break, for whom, and why? If you'd
  wait, name the question or check that would settle it.
- **Why this much code?** Explain the size in a line. What drives the diff,
  why does the fix reach that far, and where does behavior actually change?
  Flag extra scope, even when most lines are mechanical. For a small fix,
  “removing one override reuses the existing default” can be enough.
- **What proves it?** Give the decisive check and result in plain words,
  including failures and important gaps. Distinguish what you observed
  from what you expect. Missing proof means an incomplete draft.

Use counts when they explain review effort. Verify additions plus deletions
with `git diff --numstat <base>...HEAD` or the final PR file list.

Choose your own form. A table, image or measurement can replace paragraphs.
Anticipate the follow-up. What still works? What bounds disk growth?
Will older clients break? Keep blockers, rollout order and irreversible costs up front.

For someone with two minutes, add whatever helps them go deeper, such as
design choices, omissions, a diagram or where to start reading. Collapse
long notes with `<details>`.

## Evidence and privacy

- Every change needs proof. UI changes need before and after images for each
  changed state. Match viewport, theme and data on base and head. Caption
  where to look, zoom subtle differences and add video for motion. Label
  simulations. Attach sanitized media to the PR, never commit it.
- Keep permanent tests only for a realistic gap in existing checks where a
  regression would warrant a hotfix or have serious consequences. Say what
  they protect and why, or “Tests kept: none”.
- Public PRs use only public context. Describe security fixes as hardening
  without exploit steps. Omit private links, session IDs and personal data.
  In private repos, link an existing restricted session only if safe for
  that audience. Never change sharing to get a link.
- Check the published claims and attachments against the final diff. Preserve
  others' additions when updating.

## Upstream sync PRs

An upstream sync PR merges a release tag of `OrchestratorInc/agent-orchestrator`
(`refs/remotes/inc/tags/vX.Y.Z`) into this fork with `git merge --no-ff`, and LADO
merges it with a merge commit (`docs/LJY-PRD/upstream-sync.ko.md`). Its diff against
the base holds thousands of upstream files. The three lines count only this fork's
changes: never count a change that came from upstream.

A PR is a sync PR when a merge on the head's first-parent chain
(`git rev-list --first-parent --merges --parents <merge-base>..<head>`) has a
non-first parent that is the commit of an upstream release tag. Do not use GitHub's
per-file counts or `git diff --numstat <base>...<head>` for it: both include upstream.

Walk the head's first-parent merges, oldest first. Count our commits between the
merges, and each merge's conflict resolution:

```bash
head=HEAD target=origin/main
base=$(git merge-base "$target" "$head")
first=$(git rev-list --first-parent --merges --reverse "$base..$head" | head -n 1)
prev=$(git merge-base "$target" "$first^1")
for m in $(git rev-list --first-parent --merges --reverse "$base..$head"); do
  git diff --numstat "$prev" "$m^1"                  # our commits before this merge
  git show --remerge-diff --numstat --format= "$m"   # how this merge's conflicts were resolved
  prev=$m
done
git diff --numstat "$prev" "$head"                   # our commits after the last merge
```

With one sync merge `M` and no other merge, this is three parts:

- before the sync merge: `git diff --numstat <merge-base> <M^1>`, empty when `M^1`
  is the merge-base;
- after it: `git diff --numstat <M> <head>`;
- the conflict resolution: `git show --remerge-diff --numstat <M>`.

Use the loop when the branch also merged `origin/main` (as after another PR landed
and base_overlap asked for it). Measured from the merge-base, the before part would
then show main's new changes reversed, and the after part would include them. The
loop measures each merge of main by its own resolution, so main's changes are not
counted either.

Add every part's lines to the category of its file; a file that appears in several
parts counts in each. Regenerated files (`npm run sqlc && npm run api`) belong in
**Others** as usual. `git show --remerge-diff --numstat` compares git's automatic
merge, conflict markers included, with the result, so a resolved conflict also counts
its removed `<<<<<<<`, `=======` and `>>>>>>>` lines; say so in the qualifier when it
matters. If `--remerge-diff` is not available (it needs git 2.36 or later), write only
the number of files the merge changed against both parents
(`git diff-tree --cc --name-only --no-commit-id <M>`), which includes files both
sides changed even when they merged cleanly.

Add a fourth line naming the tag and saying that upstream's changes are not in the
counts:

```text
Code changes: +<added> -<deleted>
Tests: +<added> -<deleted>
Others: +<added> -<deleted>
Upstream: v0.15.8 (5e44c43ff), upstream changes not counted above
```

After every push, recompute with the loop and check the published lines against it,
not against GitHub's diff counts.
