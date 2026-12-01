package domain

// LADO fork (#62): what LADO judged about a PR head that takes in a release
// of the upstream repository (docs/LJY-PRD/upstream-sync.ko.md). A head is an
// upstream sync when a merge on its first-parent chain has, as a parent other
// than the first, the commit a release tag of the remote LadoUpstreamRemote
// points to. Such a PR merges with a merge commit after its integration
// approval, and its commit_messages item leaves the upstream commits out.

import (
	"encoding/json"
	"fmt"
	"regexp"
)

// LadoUpstreamRemote is the name of the git remote that fetches the upstream
// repository. A repository without it never has an upstream sync.
const LadoUpstreamRemote = "inc"

// ladoUpstreamReleaseTagPattern is a release tag: vX.Y.Z with no leading
// zeros and nothing after it, so no rc, nightly or other suffix.
var ladoUpstreamReleaseTagPattern = regexp.MustCompile(`^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$`)

// LadoUpstreamReleaseTag reports whether name is a release tag of the
// upstream repository, as v0.15.8. A release candidate, a nightly or a name
// with any other suffix or prefix is not one.
func LadoUpstreamReleaseTag(name string) bool {
	return ladoUpstreamReleaseTagPattern.MatchString(name)
}

// LadoUpstreamLatestTag returns the release tag of names with the highest
// version, as one commit may carry several, and false when names has none.
// Names that are no release tag are skipped. Versions compare number by
// number, so v0.10.0 is above v0.9.0.
func LadoUpstreamLatestTag(names []string) (string, bool) {
	var latest string
	var latestVersion []string
	for _, name := range names {
		parts := ladoUpstreamReleaseTagPattern.FindStringSubmatch(name)
		if parts == nil {
			continue
		}
		version := parts[1:]
		if latestVersion == nil || ladoUpstreamVersionAbove(version, latestVersion) {
			latest, latestVersion = name, version
		}
	}
	return latest, latestVersion != nil
}

// ladoUpstreamVersionAbove reports whether version a is above version b.
// Each is the three numbers of a release tag without leading zeros, so a
// longer number is the larger one, and numbers of one length compare as
// text; no number can overflow.
func ladoUpstreamVersionAbove(a, b []string) bool {
	for i := range a {
		switch {
		case len(a[i]) != len(b[i]):
			return len(a[i]) > len(b[i])
		case a[i] != b[i]:
			return a[i] > b[i]
		}
	}
	return false
}

// LadoUpstreamSync is how a head takes in upstream releases, as the
// commit_messages details record it (LadoCommitMessagesDetails.Upstream).
// Field order is the format: the record's hash covers it.
type LadoUpstreamSync struct {
	// Remote is the remote LADO read the release tags of
	// (LadoUpstreamRemote), and URL its fetch URL without credentials.
	Remote string `json:"remote"`
	URL    string `json:"url"`
	// Base is the merge-base of the head and the target branch.
	Base string `json:"base"`
	// Merges are the sync merges on the head's first-parent chain, oldest
	// first; a sync has at least one.
	Merges []LadoUpstreamMerge `json:"merges"`
	// OwnMerges are every merge commit of ours, the sync merges included:
	// the merges between the base and the head that are not upstream
	// history, oldest first.
	OwnMerges []string `json:"ownMerges"`
	// Commits is how many upstream commits the commit_messages item left
	// out.
	Commits int `json:"commits"`
}

// LadoUpstreamMerge is one sync merge: the merge commit of ours, the release
// tag whose commit it takes in, and that commit. Tag is the release name
// even when the merge named another tag of the same commit, as an rc.
type LadoUpstreamMerge struct {
	Commit    string `json:"commit"`
	Tag       string `json:"tag"`
	TagCommit string `json:"tagCommit"`
}

// Last returns the newest sync merge, the zero merge when there is none.
func (s LadoUpstreamSync) Last() LadoUpstreamMerge {
	if len(s.Merges) == 0 {
		return LadoUpstreamMerge{}
	}
	return s.Merges[len(s.Merges)-1]
}

// UpstreamSync returns the upstream sync the record's commit_messages item
// holds, false when the head is no sync or the record has no such item.
func (v LadoVerification) UpstreamSync() (LadoUpstreamSync, bool, error) {
	for _, item := range v.Items {
		if item.Kind != LadoVerifyCommitMessages {
			continue
		}
		if len(item.Details) == 0 {
			return LadoUpstreamSync{}, false, nil
		}
		var details struct {
			Upstream *LadoUpstreamSync `json:"upstream"`
		}
		if err := json.Unmarshal(item.Details, &details); err != nil {
			return LadoUpstreamSync{}, false, fmt.Errorf("read the commit_messages details: %w", err)
		}
		if details.Upstream == nil {
			return LadoUpstreamSync{}, false, nil
		}
		return *details.Upstream, true, nil
	}
	return LadoUpstreamSync{}, false, nil
}
