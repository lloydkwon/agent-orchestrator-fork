---
name: pr-description
description: Write and maintain pull request descriptions in this repository, including the required change-count header, the before-and-after section, and screenshots or recordings for visible changes.
---

# PR description

Use the section order in `.github/pull_request_template.md`: change-count header,
What, Why, Before / After, How, Testing, Checklist. Preserve the rest of an existing
PR description when updating it.

## Change-count header

Begin every PR description with these three lines, using Markdown hard line breaks
so each renders separately:

```text
Code changes: +<added> -<deleted>
Tests: +<added> -<deleted>
Others: +<added> -<deleted>
```

Calculate the numbers from the net diff against the PR's actual base. For a local
branch, use `git diff --numstat <base>...<head>`. After pushing, prefer GitHub's
per-file additions and deletions. Recalculate after the final push rather than
summing commit churn or estimating counts.

Count every changed file exactly once:

- **Code changes:** handwritten implementation, including SQL, migrations, styles,
  and executable scripts.
- **Tests:** test code, fixtures, snapshots, and test-only helpers.
- **Others:** generated or vendored files, lockfiles, documentation, configuration,
  and assets. Generated output belongs here even when it contains source code.

Show `+0 -0` for empty categories. Binary files have no line count; mention their
count separately when present. Add a brief qualifier when useful, such as
`Others: +11 -0 (generated sqlc)`.

## Before / After

Every PR has a `## Before / After` section with a two-column table, one row per
behavior that changed:

```markdown
| Before | After |
| --- | --- |
| ![Before: empty model list](before.png) | ![After: list filtered to six models](after.png) |
| `ao session ls` exits 1 when a project has no sessions | Prints `No sessions` and exits 0 |
```

- **UI changes** need a screenshot of each changed state, before and after. Use a
  short recording for flows, animations, focus or keyboard behavior, and timing.
- **Non-visual changes** compare observable behavior: command output, API
  responses, errors, logs, or measured numbers with their units.
- **No user-visible change:** write `No user-visible change` and one line saying why,
  such as an internal refactor or a test-only change.

Capture both sides from the real app with the same screen, window size, and data,
so they compare directly. Take the before capture from the PR's base branch. The
`ao-desktop-dev` skill launches the desktop app from a checkout.

Screenshots and GIFs go in the table. GitHub renders a video player only for a
bare attachment URL on its own line, so put MP4 or MOV recordings on their own
line below the table, with one line saying what they show.

Never commit screenshots or recordings to the repository. Attach them in the PR
description, or in a PR comment when the description gets long. If you cannot
upload, give the capture file paths to the person who will attach them. Remove
secrets, tokens, and personal data from every capture.

## Verify

After creating or updating the PR, read the published description and verify that:

- its opening lines match the current GitHub diff counts and required order;
- every image and recording in Before / After, or in a PR comment, loads.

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
