package ladoverify

// LADO fork (#62): LADO's note at the end of the task of AO's reviewer for
// a PR head that takes in an upstream release (docs/LJY-PRD/upstream-sync.ko.md,
// the review package's LadoTaskNote). The reviewer then reviews the changes
// of ours, not the upstream code in the whole diff with the base: every
// commit of ours, how each merge of ours resolved its conflicts, and what
// changed after the last sync merge. The app shows the same commands under
// the commit_messages item.
//
// The note judges the head when the review starts and does not read the
// stored record: a worker triggers its first review as soon as it opens the
// PR, and the loop's review item triggers one before it stores the head's
// record.

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// ReviewTaskNote returns LADO's note for the review of the PR at prURL at
// headSHA that worker's reviewer does, "" when the PR is no LADO
// execution's or the head no upstream sync. The execution is worker when it
// is one, else one whose record or approval names the PR, so a review that a
// resolve worker triggers gets the note too. The head is judged as a record
// judges it (judgeUpstream), with the release tags LADO keeps. An error
// means LADO cannot tell; the launcher then starts the review without a
// note. It takes no lock a record's computation holds (verifyMu): the loop
// triggers reviews while it computes a record.
func (s *Service) ReviewTaskNote(ctx context.Context, worker domain.SessionID, prURL, headSHA string) (string, error) {
	prURL, head := strings.TrimSpace(prURL), strings.ToLower(strings.TrimSpace(headSHA))
	if prURL == "" || head == "" {
		return "", nil
	}
	exec, ok, err := s.reviewNoteExecution(ctx, worker, prURL)
	if err != nil || !ok {
		return "", err
	}
	if exec, err = s.reviewNotePR(ctx, exec, prURL, head); err != nil {
		return "", err
	}
	in, err := s.headInputs(ctx, exec, false)
	if err != nil {
		return "", fmt.Errorf("read the inputs of %s at %s: %w", prURL, head, err)
	}
	if !s.ensureHead(ctx, in, false) {
		return "", errHeadUnavailable
	}
	base, err := s.mergeBase(ctx, in)
	if err != nil {
		return "", fmt.Errorf("find where %s left its target %s: %w", prURL, in.target, err)
	}
	judgement, err := s.judgeUpstream(ctx, in, base, false)
	if err != nil || !judgement.ok {
		return "", err
	}
	return reviewNoteText(prURL, in.head, judgement.sync), nil
}

// reviewNoteExecution finds the execution a review of the PR is for:
// worker when it is an execution, else one whose verification record or
// integration approval names the PR, one that tracks the PR first. False
// when there is none: the PR is no LADO PR.
func (s *Service) reviewNoteExecution(ctx context.Context, worker domain.SessionID, prURL string) (domain.LadoExecution, bool, error) {
	exec, ok, err := s.deps.Store.LadoExecution(ctx, worker)
	if err != nil {
		return domain.LadoExecution{}, false, fmt.Errorf("read execution %s: %w", worker, err)
	}
	if ok {
		return exec, true, nil
	}
	naming, err := s.deps.Store.LadoSessionsNamingPR(ctx, prURL)
	if err != nil {
		return domain.LadoExecution{}, false, err
	}
	var found []domain.LadoExecution
	for _, session := range naming {
		exec, ok, err := s.deps.Store.LadoExecution(ctx, session)
		if err != nil {
			return domain.LadoExecution{}, false, fmt.Errorf("read execution %s: %w", session, err)
		}
		if ok {
			found = append(found, exec)
		}
	}
	if len(found) == 0 {
		return domain.LadoExecution{}, false, nil
	}
	tracks := slices.IndexFunc(found, func(exec domain.LadoExecution) bool { return reviewNoteTracked(exec, prURL) >= 0 })
	return found[max(tracks, 0)], true, nil
}

// reviewNoteTracked returns the index of the PR at prURL among the
// execution's tracked PRs, -1 when it tracks no such PR.
func reviewNoteTracked(exec domain.LadoExecution, prURL string) int {
	return slices.IndexFunc(exec.TrackedPRs(), func(pr domain.LadoExecutionTrackedPR) bool { return pr.PR.URL == prURL })
}

// reviewNotePR is the execution with the PR the review is for at its head,
// whatever PR the execution's session has now, merging into the branch AO
// last saw it target.
func (s *Service) reviewNotePR(ctx context.Context, exec domain.LadoExecution, prURL, head string) (domain.LadoExecution, error) {
	if tracked, at := exec.TrackedPRs(), reviewNoteTracked(exec, prURL); at >= 0 {
		exec = withTrackedPR(exec, tracked[at])
	}
	pr, found, err := s.deps.Store.GetPR(ctx, prURL)
	if err != nil {
		return exec, fmt.Errorf("read PR %s: %w", prURL, err)
	}
	if found {
		exec.PR.TargetBranch = cmp.Or(pr.TargetBranch, exec.PR.TargetBranch)
		if pr.Number != 0 {
			exec.PR.Number = pr.Number
		}
	}
	exec.PR.URL, exec.PR.HeadSHA, exec.PR.Merged, exec.PR.Closed = prURL, head, false, false
	return exec, nil
}

// reviewNoteUpstreamRepo is the official upstream repository on its host.
// A remote URL that names another is no proof the release is upstream's code
// (LADO does not pin the URL, plan question 4), so the note then does not ask
// the reviewer to leave the upstream changes out.
const reviewNoteUpstreamRepo = "github.com/OrchestratorInc/agent-orchestrator"

// reviewNoteOfficialURL reports whether url, without credentials, reads the
// official upstream repository over HTTPS or SSH, with or without ".git".
func reviewNoteOfficialURL(url string) bool {
	path := strings.TrimSuffix(strings.TrimSuffix(url, "/"), ".git")
	for _, official := range []string{"https://" + reviewNoteUpstreamRepo, "ssh://git@" + reviewNoteUpstreamRepo,
		"git@" + strings.Replace(reviewNoteUpstreamRepo, "/", ":", 1)} {
		if strings.EqualFold(path, official) {
			return true
		}
	}
	return false
}

// reviewNoteText is the note for the reviewer of an upstream sync head:
// the release it takes in, and the commands that show the changes of ours,
// the same ones the app shows (LadoVerificationSection.tsx). The remote's
// URL, which any worktree can set, stands as code (RemoteURL refuses one
// with white space or a backtick). When it is not the official upstream
// repository the note warns first and asks for the whole diff.
func reviewNoteText(prURL, head string, sync domain.LadoUpstreamSync) string {
	var b strings.Builder
	last := sync.Last()
	official := reviewNoteOfficialURL(sync.URL)
	fmt.Fprintf(&b, "## LADO: upstream sync (%s)\n\n", prURL)
	if !official {
		fmt.Fprintf(&b, "**Warning:** LADO read the release tags of the remote %s at `%s`, which is not the official upstream repository (https://%s). ", sync.Remote, sync.URL, reviewNoteUpstreamRepo)
		b.WriteString("LADO cannot vouch that the merged release is upstream's code: review the pull request's whole diff with its base branch as changes of ours. The commands below only help you find your way.\n\n")
	}
	fmt.Fprintf(&b, "This pull request, at head commit %s, takes in the upstream release %s from the remote %s (`%s`). ", head, last.Tag, sync.Remote, sync.URL)
	b.WriteString("LADO merges it with a merge commit after the developer's integration approval, so the upstream commits stay as they are.\n\n")
	b.WriteString("Sync merges, oldest first:\n")
	for _, merge := range sync.Merges {
		fmt.Fprintf(&b, "* %s takes in %s (%s)\n", merge.Commit, merge.Tag, merge.TagCommit)
	}
	if official {
		b.WriteString("\nDo not review the upstream changes in the pull request's whole diff with its base branch: they are the upstream repository's released code. ")
		b.WriteString("Review the changes of ours instead, with these read-only commands:\n\n")
	} else {
		b.WriteString("\nThe changes of ours, with these read-only commands:\n\n")
	}
	b.WriteString("1. Every commit of ours, before and after the sync merges:\n\n")
	fmt.Fprintf(&b, "    %s\n\n", reviewNoteLogCommand(head, sync))
	b.WriteString("2. How each merge of ours, the sync merges included, resolved its conflicts:\n\n")
	for _, merge := range sync.OwnMerges {
		fmt.Fprintf(&b, "    git show --remerge-diff %s\n", merge)
	}
	b.WriteString("\n3. What changed after the last sync merge:\n\n")
	fmt.Fprintf(&b, "    git diff %s %s\n", last.Commit, head)
	return b.String()
}

// reviewNoteLogCommand is the command that shows every commit of ours: the
// head's commits that neither the base nor a sync merge's release commit
// has, merges left out. Each release commit is named once.
func reviewNoteLogCommand(head string, sync domain.LadoUpstreamSync) string {
	excluded := []string{sync.Base}
	for _, merge := range sync.Merges {
		if !slices.Contains(excluded[1:], merge.TagCommit) {
			excluded = append(excluded, merge.TagCommit)
		}
	}
	return "git log -p --no-merges " + head + " --not " + strings.Join(excluded, " ")
}
