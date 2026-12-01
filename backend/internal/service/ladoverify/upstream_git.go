package ladoverify

// LADO fork (#62): the git reads that tell an upstream sync (upstream.go).
// They are an optional interface beside Git, so the fakes of the other tests
// need none of them: a Git without them never has an upstream sync.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// upstreamGit reads what judging an upstream sync needs. Commit arguments
// are commit ids.
type upstreamGit interface {
	// FirstParentMerges returns the merges on to's first-parent chain that
	// from does not have, oldest first, each with its parents.
	FirstParentMerges(ctx context.Context, dir, from, to string) ([]upstreamMergeCommit, error)
	// RemoteURL returns the URL git reads remote at, url.<base>.insteadOf
	// applied, without credentials; false when the repository has no such
	// remote. A URL with white space, a backtick or a character that does
	// not print is an error (errUpstreamURLUnsafe): it ends up in the
	// reviewer's task.
	RemoteURL(ctx context.Context, dir, remote string) (string, bool, error)
	// RemoteReleaseTags reads the release tags (domain.LadoUpstreamReleaseTag)
	// of remote on its host and the commit each points to. url is what
	// RemoteURL answered before: when the remote's URL is another after the
	// read, LADO cannot tell where it read the tags, and it is an error.
	RemoteReleaseTags(ctx context.Context, dir, remote, url string) (map[string]string, error)
	// CommitsExcluding returns the commits head has and none of exclude has,
	// merges left out, oldest first, each with its full message.
	CommitsExcluding(ctx context.Context, dir, head string, exclude []string) ([]Commit, error)
	// MergesExcluding returns the merge commits head has and none of exclude
	// has, oldest first.
	MergesExcluding(ctx context.Context, dir, head string, exclude []string) ([]string, error)
}

// upstreamMergeCommit is a merge commit and its parents, the first first.
type upstreamMergeCommit struct {
	commit  string
	parents []string
}

var _ upstreamGit = ExecGit{}

// FirstParentMerges runs git rev-list --first-parent --merges --parents
// --reverse from..to.
func (ExecGit) FirstParentMerges(ctx context.Context, dir, from, to string) ([]upstreamMergeCommit, error) {
	if !commitID.MatchString(from) || !commitID.MatchString(to) {
		return nil, fmt.Errorf("list the first-parent merges from %q to %q: not commit ids", from, to)
	}
	out, err := runGit(ctx, dir, gitTimeout, "rev-list", "--first-parent", "--merges", "--parents", "--reverse",
		"--end-of-options", from+".."+to, "--")
	if err != nil {
		return nil, fmt.Errorf("list the first-parent merges from %s to %s in %s: %w", from, to, dir, err)
	}
	var merges []upstreamMergeCommit
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		for _, id := range fields {
			if !commitID.MatchString(id) {
				return nil, fmt.Errorf("list the first-parent merges from %s to %s in %s: git printed an unexpected line", from, to, dir)
			}
		}
		if len(fields) < 3 {
			return nil, fmt.Errorf("list the first-parent merges from %s to %s in %s: merge %s has fewer than two parents", from, to, dir, fields[0])
		}
		merges = append(merges, upstreamMergeCommit{commit: fields[0], parents: fields[1:]})
	}
	return merges, nil
}

// errUpstreamURLUnsafe is why LADO cannot tell with a remote URL that has
// white space, a backtick or a character that does not print: the URL goes
// into the reviewer's task, as code, and the app, and git reads such a path
// as it is (#62 review).
var errUpstreamURLUnsafe = errors.New("the URL has white space, a backtick or a character that does not print")

// RemoteURL runs git config --get remote.<remote>.url, so a remote without
// a URL counts as none, then git ls-remote --get-url, the URL git ls-remote
// reads the remote at, every url.<base>.insteadOf of the repository's, the
// user's and the system's configuration applied (#62 review).
func (ExecGit) RemoteURL(ctx context.Context, dir, remote string) (string, bool, error) {
	if !refName(remote) {
		return "", false, fmt.Errorf("read the URL of remote %q: not a remote name", remote)
	}
	_, err := runGit(ctx, dir, gitTimeout, "config", "--get", "remote."+remote+".url")
	var gitErr *gitError
	switch {
	case errors.As(err, &gitErr) && gitErr.code == 1:
		// The key is not set.
		return "", false, nil
	case err != nil:
		return "", false, fmt.Errorf("read the URL of remote %s in %s: %w", remote, dir, err)
	}
	out, err := runGit(ctx, dir, gitTimeout, "ls-remote", "--get-url", "--end-of-options", remote)
	if err != nil {
		return "", false, fmt.Errorf("read the URL of remote %s in %s: %w", remote, dir, err)
	}
	url := strings.TrimSuffix(string(out), "\n")
	if url == "" {
		return "", false, nil
	}
	if strings.IndexFunc(url, upstreamUnsafeURLRune) >= 0 {
		return "", false, fmt.Errorf("read the URL of remote %s in %s: %w", remote, dir, errUpstreamURLUnsafe)
	}
	return redact(url), true, nil
}

// upstreamUnsafeURLRune reports whether r may not stand in a remote URL LADO
// shows: white space, a backtick, a control or format character, or any
// other that does not print.
func upstreamUnsafeURLRune(r rune) bool {
	return r == ' ' || r == '`' || !unicode.IsPrint(r)
}

// RemoteReleaseTags runs git ls-remote --tags on remote, prompts off, within
// fetchTimeout, then RemoteURL again: the read and the URL LADO records name
// one remote only while the remote's URL stayed url. The remote's name, not
// its URL, goes to git, so no credential in the URL shows in a process list.
// An annotated tag counts by the commit its peeled line (^{}) names; a name
// that is no release tag is left out.
func (g ExecGit) RemoteReleaseTags(ctx context.Context, dir, remote, url string) (map[string]string, error) {
	if !refName(remote) {
		return nil, fmt.Errorf("read the tags of remote %q: not a remote name", remote)
	}
	out, err := runGit(ctx, dir, fetchTimeout, "ls-remote", "--tags", "--end-of-options", remote)
	if err != nil {
		return nil, fmt.Errorf("read the tags of remote %s in %s: %w", remote, dir, err)
	}
	tags, err := parseReleaseTags(string(out))
	if err != nil {
		return nil, fmt.Errorf("read the tags of remote %s in %s: %w", remote, dir, err)
	}
	after, ok, err := g.RemoteURL(ctx, dir, remote)
	switch {
	case err != nil:
		return nil, err
	case !ok || after != url:
		return nil, fmt.Errorf("read the tags of remote %s in %s: its URL changed from %s to %s while LADO read them", remote, dir, url, after)
	}
	return tags, nil
}

// parseReleaseTags reads git ls-remote --tags output, "<object>\trefs/tags/<name>"
// lines with "<commit>\trefs/tags/<name>^{}" after an annotated tag, into
// the commit of each release tag. The result is never nil.
func parseReleaseTags(out string) (map[string]string, error) {
	direct, peeled := map[string]string{}, map[string]string{}
	for line := range strings.SplitSeq(out, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		object, ref, ok := strings.Cut(line, "\t")
		if !ok || !commitID.MatchString(object) {
			return nil, errors.New("git ls-remote printed an unexpected line")
		}
		name, ok := strings.CutPrefix(ref, "refs/tags/")
		if !ok {
			continue
		}
		if base, ok := strings.CutSuffix(name, "^{}"); ok {
			peeled[base] = object
			continue
		}
		direct[name] = object
	}
	tags := map[string]string{}
	for name, object := range direct {
		if !domain.LadoUpstreamReleaseTag(name) {
			continue
		}
		if commit, ok := peeled[name]; ok {
			object = commit
		}
		tags[name] = object
	}
	return tags, nil
}

// CommitsExcluding runs git rev-list --no-merges --reverse with each full
// message on head and ^<commit> of each of exclude.
func (ExecGit) CommitsExcluding(ctx context.Context, dir, head string, exclude []string) ([]Commit, error) {
	args, err := upstreamRevArgs(head, exclude)
	if err != nil {
		return nil, fmt.Errorf("list the commits of %q: %w", head, err)
	}
	out, err := runGit(ctx, dir, gitTimeout, append([]string{"rev-list", "--no-merges", "--reverse", "--format=%H%x00%B%x00", "--end-of-options"}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("list the commits of %s in %s: %w", head, dir, err)
	}
	commits, err := parseCommits(string(out))
	if err != nil {
		return nil, fmt.Errorf("list the commits of %s in %s: %w", head, dir, err)
	}
	return commits, nil
}

// MergesExcluding runs git rev-list --merges --reverse on head and
// ^<commit> of each of exclude.
func (ExecGit) MergesExcluding(ctx context.Context, dir, head string, exclude []string) ([]string, error) {
	args, err := upstreamRevArgs(head, exclude)
	if err != nil {
		return nil, fmt.Errorf("list the merges of %q: %w", head, err)
	}
	out, err := runGit(ctx, dir, gitTimeout, append([]string{"rev-list", "--merges", "--reverse", "--end-of-options"}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("list the merges of %s in %s: %w", head, dir, err)
	}
	var merges []string
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		if !commitID.MatchString(line) {
			return nil, fmt.Errorf("list the merges of %s in %s: git printed an unexpected line", head, dir)
		}
		merges = append(merges, line)
	}
	return merges, nil
}

// upstreamRevArgs are the revisions of a rev-list of head without what
// exclude has: head, ^<commit> of each, then "--". --not cannot stand after
// --end-of-options, which reads it as a revision, so each excluded commit
// carries its own caret.
func upstreamRevArgs(head string, exclude []string) ([]string, error) {
	if !commitID.MatchString(head) {
		return nil, errors.New("not a commit id")
	}
	args := []string{head}
	for _, commit := range exclude {
		if !commitID.MatchString(commit) {
			return nil, fmt.Errorf("%q to leave out is not a commit id", commit)
		}
		args = append(args, "^"+commit)
	}
	return append(args, "--"), nil
}
