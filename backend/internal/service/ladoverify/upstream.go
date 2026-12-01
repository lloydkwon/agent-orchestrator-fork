package ladoverify

// LADO fork (#62): whether a PR head is an upstream sync, a PR that takes in
// a release of the upstream repository (docs/LJY-PRD/upstream-sync.ko.md).
// It is one when a merge on the head's first-parent chain has, as a parent
// other than the first, the commit a release tag of the remote
// domain.LadoUpstreamRemote points to on its host. The commit decides, not
// the name the merge used: an rc name of a release's commit takes in that
// release. The merges inside the upstream history are off the first-parent
// chain and never count. Such a PR merges with a merge commit, and its
// commit_messages item judges and counts only the commits of ours.
//
// The tags are read from the remote's host, never from the local
// refs/remotes/inc/tags, which any worktree can write; and only for a head
// with a candidate, a first-parent merge that takes in commits the target
// lacks, in a repository with the remote. A PR without such a merge reads no
// network; a LADO integration PR whose parts were merged with merge commits
// has candidates and reads the tags (and, when no list of that URL was ever
// read, its commit_messages item waits until one is). The URL is the one git
// reads the remote at, url.<base>.insteadOf applied, so the record, the app
// and the reviewer's note show where the tags came from; the read is kept by
// it for upstreamTagsTTL.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

const (
	// upstreamTagsTTL is how long a read of a remote's release tags is kept.
	upstreamTagsTTL = 10 * time.Minute
	// upstreamTagsRetry is how long after a failed read LADO reads the
	// remote again, unless forced, so a remote that cannot be reached does
	// not hold up every pass.
	upstreamTagsRetry = time.Minute
)

// upstreamCandidate is a merge on a head's first-parent chain that takes in
// commits the target branch lacks: the merge commit and its parents, other
// than the first, that the target lacks.
type upstreamCandidate struct {
	commit  string
	parents []string
}

// upstreamJudgement is what LADO judged about a head: whether it is an
// upstream sync (ok) and how, and the commits of ours after the base,
// merges left out, oldest first, which the commit_messages item then
// judges.
type upstreamJudgement struct {
	sync domain.LadoUpstreamSync
	ok   bool
	ours []Commit
}

// upstreamTagRead is the last read of one remote's release tags: the commit
// of each tag and when it was read, nil before a read succeeded, and when a
// read last failed.
type upstreamTagRead struct {
	tags     map[string]string
	readAt   time.Time
	failedAt time.Time
}

// upstreamCandidates returns the merges on head's first-parent chain after
// base whose parents other than the first include one the target branch
// lacks, oldest first. A parent counts as the target's when it is an
// ancestor of base, the merge-base of the head and the target, or of
// targetRef (refs/remotes/<baseRemote>/<target>), when the repository has
// it. It reads no network. A Git without the upstream reads has none.
func (s *Service) upstreamCandidates(ctx context.Context, dir, base, head, targetRef string) ([]upstreamCandidate, error) {
	ug, ok := s.deps.Git.(upstreamGit)
	if !ok {
		return nil, nil
	}
	merges, err := ug.FirstParentMerges(ctx, dir, base, head)
	if err != nil || len(merges) == 0 {
		return nil, err
	}
	tip, err := s.deps.Git.RevParse(ctx, dir, targetRef)
	switch {
	case errors.Is(err, ErrRefNotFound):
		tip = ""
	case err != nil:
		return nil, err
	}
	var candidates []upstreamCandidate
	for _, merge := range merges {
		var outside []string
		for _, parent := range merge.parents[1:] {
			inTarget, err := s.upstreamInTarget(ctx, dir, parent, base, tip)
			if err != nil {
				return nil, err
			}
			if !inTarget {
				outside = append(outside, parent)
			}
		}
		if len(outside) > 0 {
			candidates = append(candidates, upstreamCandidate{commit: merge.commit, parents: outside})
		}
	}
	return candidates, nil
}

// upstreamInTarget reports whether commit is an ancestor of base or of the
// target's tip, when there is one.
func (s *Service) upstreamInTarget(ctx context.Context, dir, commit, base, tip string) (bool, error) {
	in, err := s.deps.Git.IsAncestor(ctx, dir, commit, base)
	if err != nil || in || tip == "" {
		return in, err
	}
	return s.deps.Git.IsAncestor(ctx, dir, commit, tip)
}

// judgeUpstream judges whether the head of in (headInputs.head) is an
// upstream sync, base being its merge-base with the target. Without a
// candidate (upstreamCandidates), or without the remote
// domain.LadoUpstreamRemote, it is none and no network is read. Else a
// candidate whose parent other than the first is the commit of a release
// tag on the remote's host is a sync merge, named by the highest release tag
// of that commit. The commits of ours are those of the head that neither
// base nor a sync merge's tag commit has, and the merges of ours likewise.
// force reads the tags past what LADO keeps, as an integration approval and
// its dry run do (verifyOptions.fetchBase). An error means LADO cannot tell.
// It takes no lock a record's computation holds (verifyMu), so the review
// note can call it while a pass computes a record.
func (s *Service) judgeUpstream(ctx context.Context, in headInputs, base string, force bool) (upstreamJudgement, error) {
	head, targetRef := in.head, "refs/remotes/"+in.baseRemote+"/"+in.target
	candidates, err := s.upstreamCandidates(ctx, in.dir, base, head, targetRef)
	if err != nil || len(candidates) == 0 {
		return upstreamJudgement{}, err
	}
	// upstreamCandidates found some, so Git has the upstream reads.
	ug, ok := s.deps.Git.(upstreamGit)
	if !ok {
		return upstreamJudgement{}, nil
	}
	url, ok, err := ug.RemoteURL(ctx, in.dir, domain.LadoUpstreamRemote)
	if err != nil || !ok {
		return upstreamJudgement{}, err
	}
	tags, err := s.upstreamReleaseTags(ctx, ug, in.dir, url, force)
	if err != nil {
		return upstreamJudgement{}, err
	}
	merges := upstreamSyncMerges(candidates, tags)
	if len(merges) == 0 {
		return upstreamJudgement{}, nil
	}
	exclude := []string{base}
	for _, merge := range merges {
		if !slices.Contains(exclude, merge.TagCommit) {
			exclude = append(exclude, merge.TagCommit)
		}
	}
	ours, err := ug.CommitsExcluding(ctx, in.dir, head, exclude)
	if err != nil {
		return upstreamJudgement{}, err
	}
	own, err := ug.MergesExcluding(ctx, in.dir, head, exclude)
	if err != nil {
		return upstreamJudgement{}, err
	}
	all, err := s.deps.Git.Commits(ctx, in.dir, base, head)
	if err != nil {
		return upstreamJudgement{}, err
	}
	return upstreamJudgement{ok: true, ours: ours, sync: domain.LadoUpstreamSync{
		Remote:    domain.LadoUpstreamRemote,
		URL:       url,
		Base:      base,
		Merges:    merges,
		OwnMerges: own,
		Commits:   max(len(all)-len(ours), 0),
	}}, nil
}

// upstreamOfBranch judges the head of a record once (judgeUpstream), from
// the branch facts the record read: LADO cannot tell when they could not be
// read.
func (s *Service) upstreamOfBranch(ctx context.Context, in headInputs, branch branchFacts, force bool) (upstreamJudgement, error) {
	if branch.err != nil {
		return upstreamJudgement{}, branch.err
	}
	return s.judgeUpstream(ctx, in, branch.base, force)
}

// upstreamSyncMerges returns the sync merges among the candidates, oldest
// first: one for each parent that is the commit of a release tag, named by
// the highest release tag of that commit.
func upstreamSyncMerges(candidates []upstreamCandidate, tags map[string]string) []domain.LadoUpstreamMerge {
	names := map[string][]string{}
	for name, commit := range tags {
		names[commit] = append(names[commit], name)
	}
	var merges []domain.LadoUpstreamMerge
	for _, candidate := range candidates {
		for _, parent := range candidate.parents {
			if tag, ok := domain.LadoUpstreamLatestTag(names[parent]); ok {
				merges = append(merges, domain.LadoUpstreamMerge{Commit: candidate.commit, Tag: tag, TagCommit: parent})
			}
		}
	}
	return merges
}

// upstreamReleaseTags returns the release tags of the remote at url, as
// kept for upstreamTagsTTL unless force. A read that fails falls back on
// the last list read from the same URL, with a warning; without one LADO
// cannot tell. After a failure, reads that are not forced wait
// upstreamTagsRetry. No lock is held while git reads the remote.
func (s *Service) upstreamReleaseTags(ctx context.Context, ug upstreamGit, dir, url string, force bool) (map[string]string, error) {
	now := s.now()
	s.upstreamMu.Lock()
	kept := s.upstreamTags[url]
	s.upstreamMu.Unlock()
	if !force {
		switch {
		case kept.tags != nil && now.Sub(kept.readAt) < upstreamTagsTTL:
			return kept.tags, nil
		case !kept.failedAt.IsZero() && now.Sub(kept.failedAt) < upstreamTagsRetry:
			if kept.tags != nil {
				return kept.tags, nil
			}
			return nil, fmt.Errorf("LADO could not read the release tags of %s at %s and reads them again after %s",
				url, kept.failedAt.Format(time.RFC3339), upstreamTagsRetry)
		}
	}
	tags, err := ug.RemoteReleaseTags(ctx, dir, domain.LadoUpstreamRemote, url)
	if err != nil && ctx.Err() != nil {
		return nil, err
	}
	s.upstreamMu.Lock()
	defer s.upstreamMu.Unlock()
	if err == nil {
		s.upstreamTags[url] = upstreamTagRead{tags: tags, readAt: now}
		return tags, nil
	}
	// Another read may have stored a list in the meantime.
	kept = s.upstreamTags[url]
	kept.failedAt = now
	s.upstreamTags[url] = kept
	if kept.tags == nil {
		return nil, fmt.Errorf("read the release tags of %s: %w", url, err)
	}
	s.deps.Log.Warn("LADO could not read the upstream release tags; it judges with the list it read before",
		"remote", domain.LadoUpstreamRemote, "url", url, "read_at", kept.readAt.Format(time.RFC3339), "err", redactedErrorLine(err))
	return kept.tags, nil
}
