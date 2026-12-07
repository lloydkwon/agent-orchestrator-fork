package ladoknowledge

// The knowledge gardener's work list (issue #113): the notes a run looks at,
// in four groups, within gardenWorklistMaxBytes. Where LADO compares the
// notes with the base branch it lists the notes needing checking and those
// whose sources the base branch no longer has; everywhere it lists notes on
// the same sources and notes of the same slug prefix (a part's area map
// notes). An empty list means there is nothing to do and no session starts.

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

const (
	// gardenWorklistMaxBytes caps the work list a gardener's first message
	// carries.
	gardenWorklistMaxBytes = 24 << 10
	// gardenPrefixGroupMin is the fewest notes of one slug prefix listed
	// together.
	gardenPrefixGroupMin = 3
	// gardenGroupMaxNotes caps the notes one group lists.
	gardenGroupMaxNotes = 30
)

// gardenSurvey is a project's notes as the gardener looks at them.
type gardenSurvey struct {
	foreign bool
	owner   *Owner
	// notes are sorted by slug, with their states.
	notes   []domain.LadoKnowledgeEntry
	sources map[string][]domain.LadoKnowledgeSource
	// fresh is each note's comparison with the base branch, nil when none
	// was made; compared is false where LADO cannot compare (a workspace
	// project, a git failure).
	fresh    map[string]noteFreshness
	compared bool
	// count is every note, readable or not, as the note cap counts them.
	count     int
	truncated bool
}

// stale counts the notes needing checking.
func (sv gardenSurvey) stale() int {
	n := 0
	for _, e := range sv.notes {
		if e.State == domain.LadoKnowledgeStale {
			n++
		}
	}
	return n
}

// survey reads a project's notes, compares them with the base branch and
// renders the session index to see whether it is cut.
func (s *Service) survey(ctx context.Context, p domain.ProjectRecord) (gardenSurvey, error) {
	projectID := domain.ProjectID(p.ID)
	f := s.folder(projectID)
	owner, err := readOwner(f)
	if err != nil {
		return gardenSurvey{}, apierr.Internal(CodeFailed, "LADO could not read the knowledge folder's owner")
	}
	if owner != nil && foreign(owner, s.identity(ctx, p)) {
		return gardenSurvey{foreign: true, owner: owner}, nil
	}
	unlock := s.lock(projectID)
	snap, events, err := s.syncLocked(projectID, f)
	unlock()
	s.audit(ctx, events...)
	if err != nil {
		return gardenSurvey{}, apierr.Internal(CodeFailed, "LADO could not read the knowledge folder")
	}
	sv := gardenSurvey{owner: owner, sources: map[string][]domain.LadoKnowledgeSource{}, count: snap.count()}
	for slug, data := range snap.files {
		n := readNote(slug, data)
		sv.notes = append(sv.notes, entryOf(n, snap.records[slug]))
		sv.sources[slug] = n.Sources
	}
	slices.SortFunc(sv.notes, func(a, b domain.LadoKnowledgeEntry) int { return strings.Compare(a.Slug, b.Slug) })
	sv.fresh, sv.compared = s.freshness(ctx, p, sv.sources)
	if !sv.compared && p.Kind.WithDefault() != domain.ProjectKindWorkspace && p.Path != "" &&
		!slices.ContainsFunc(sv.notes, func(e domain.LadoKnowledgeEntry) bool { return checkable(sv.sources[e.Slug]) }) {
		// Nothing to compare is not a failure to compare.
		sv.compared = true
	}
	if sv.fresh != nil {
		for i := range sv.notes {
			sv.notes[i].State = sv.fresh[sv.notes[i].Slug].State
		}
	}
	_, sv.truncated = domain.RenderLadoKnowledgePromptIndex(sv.notes)
	return sv, nil
}

// GardenWorklist is the work list of a project's gardener: the notes needing
// checking with the sources the base branch changed, the notes whose
// sources the base branch does not hold, groups of notes whose sources
// overlap by half or more, and groups of gardenPrefixGroupMin or more notes
// whose slugs start with the same two words; at most gardenWorklistMaxBytes.
// Where LADO cannot compare with the base branch (a workspace project, a git
// failure) only the last two groups are listed. Empty means nothing to do.
// A folder of another repository has none.
func (s *Service) GardenWorklist(ctx context.Context, projectID domain.ProjectID) (string, error) {
	p, err := s.project(ctx, projectID)
	if err != nil {
		return "", err
	}
	sv, err := s.survey(ctx, p)
	if err != nil {
		return "", err
	}
	if sv.foreign {
		return "", nil
	}
	return renderGardenWorklist(sv), nil
}

// worklistLine is one line of the work list; note marks a line that names a
// note, which the cut counts.
type worklistLine struct {
	text string
	note bool
}

func renderGardenWorklist(sv gardenSurvey) string {
	byslug := make(map[string]domain.LadoKnowledgeEntry, len(sv.notes))
	for _, e := range sv.notes {
		byslug[e.Slug] = e
	}
	noteLine := func(indent, slug, tail string) worklistLine {
		e := byslug[slug]
		text := indent + "- [[" + slug + "]] (rev " + strconv.Itoa(e.Revision) + ") — " + worklistTitle(e)
		if tail != "" {
			text += ". " + tail
		}
		return worklistLine{text: text, note: true}
	}

	var sections [][]worklistLine
	if sv.compared {
		var stale, missing []worklistLine
		for _, e := range sv.notes {
			f := sv.fresh[e.Slug]
			if f.State != domain.LadoKnowledgeStale {
				continue
			}
			if len(f.Missing) > 0 {
				tail := "Not on the base branch: " + strings.Join(f.Missing, ", ")
				if len(f.Changed) > 0 {
					tail += "; changed: " + strings.Join(f.Changed, ", ")
				}
				missing = append(missing, noteLine("", e.Slug, tail))
			} else {
				stale = append(stale, noteLine("", e.Slug, "Changed on the base branch: "+strings.Join(f.Changed, ", ")))
			}
		}
		if len(stale) > 0 {
			sections = append(sections, append([]worklistLine{{text: "### Notes needing checking (their sources changed on the base branch)"}}, stale...))
		}
		if len(missing) > 0 {
			sections = append(sections, append([]worklistLine{{text: "### Notes whose sources the base branch no longer has"}}, missing...))
		}
	}

	if groups := overlapGroups(sv); len(groups) > 0 {
		lines := make([]worklistLine, 0, 1+len(groups)*(gardenGroupMaxNotes+2))
		lines = append(lines, worklistLine{text: "### Notes on the same sources (each group's notes share half or more of their sources)"})
		for i, g := range groups {
			lines = append(lines, worklistLine{text: fmt.Sprintf("- Group %d, sharing %s:", i+1, strings.Join(g.shared, ", "))})
			lines = append(lines, groupLines(g.slugs, func(slug string) worklistLine { return noteLine("  ", slug, "") })...)
		}
		sections = append(sections, lines)
	}

	if groups := prefixGroups(sv.notes); len(groups) > 0 {
		lines := make([]worklistLine, 0, 1+len(groups)*(gardenGroupMaxNotes+2))
		lines = append(lines, worklistLine{text: fmt.Sprintf("### Notes of one area (%d or more slugs starting with the same two words)", gardenPrefixGroupMin)})
		for _, g := range groups {
			lines = append(lines, worklistLine{text: "- " + g.prefix + "-*:"})
			lines = append(lines, groupLines(g.slugs, func(slug string) worklistLine { return noteLine("  ", slug, "") })...)
		}
		sections = append(sections, lines)
	}

	if len(sections) == 0 {
		return ""
	}
	var all []worklistLine
	if !sv.compared {
		all = append(all, worklistLine{text: "LADO does not compare this project's notes with its base branch (a workspace project, or git could not read it), " +
			"so `confirm` is refused here and only overlapping notes are listed."}, worklistLine{})
	}
	for i, sec := range sections {
		if i > 0 {
			all = append(all, worklistLine{})
		}
		all = append(all, sec...)
	}
	return cutWorklist(all)
}

// groupLines lists a group's notes, at most gardenGroupMaxNotes.
func groupLines(slugs []string, line func(string) worklistLine) []worklistLine {
	var out []worklistLine
	for i, slug := range slugs {
		if i == gardenGroupMaxNotes {
			out = append(out, worklistLine{text: fmt.Sprintf("  - … and %d more", len(slugs)-i)})
			break
		}
		out = append(out, line(slug))
	}
	return out
}

// cutWorklist joins the lines within gardenWorklistMaxBytes, ending with how
// many note lines it left out.
func cutWorklist(lines []worklistLine) string {
	const reserve = 200
	var b strings.Builder
	left := 0
	cut := false
	for _, l := range lines {
		if !cut && b.Len()+len(l.text) >= gardenWorklistMaxBytes-reserve {
			cut = true
		}
		if cut {
			if l.note {
				left++
			}
			continue
		}
		b.WriteString(l.text + "\n")
	}
	if cut {
		fmt.Fprintf(&b, "\n… %d more note lines are left out (the list stops at %d KiB). The folder's index.md lists every note.\n", left, gardenWorklistMaxBytes>>10)
	}
	return b.String()
}

// worklistTitle is a note's title on one line, at most 120 characters.
func worklistTitle(e domain.LadoKnowledgeEntry) string {
	t := strings.Join(strings.Fields(e.Title), " ")
	if t == "" {
		t = e.Slug
	}
	if utf8.RuneCountInString(t) > 120 {
		t = string([]rune(t)[:119]) + "…"
	}
	return t
}

// sourceGroup is notes whose sources overlap and the paths two or more of
// them share.
type sourceGroup struct {
	slugs  []string
	shared []string
}

// overlapGroups joins notes two of which share at least half of the larger
// one's source paths, and returns the groups of two or more, by first slug.
func overlapGroups(sv gardenSurvey) []sourceGroup {
	type item struct {
		slug  string
		paths map[string]bool
	}
	var items []item
	for _, e := range sv.notes {
		paths := map[string]bool{}
		for _, src := range sv.sources[e.Slug] {
			paths[src.Path] = true
		}
		if len(paths) > 0 {
			items = append(items, item{e.Slug, paths})
		}
	}
	parent := make([]int, len(items))
	for i := range parent {
		parent[i] = i
	}
	find := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	for i := range items {
		for j := i + 1; j < len(items); j++ {
			a, b := items[i].paths, items[j].paths
			if len(a) > len(b) {
				a, b = b, a
			}
			shared := 0
			for p := range a {
				if b[p] {
					shared++
				}
			}
			if shared > 0 && 2*shared >= len(b) {
				parent[find(i)] = find(j)
			}
		}
	}
	members := map[int][]int{}
	for i := range items {
		r := find(i)
		members[r] = append(members[r], i)
	}
	var out []sourceGroup
	for _, idx := range members {
		if len(idx) < 2 {
			continue
		}
		var g sourceGroup
		uses := map[string]int{}
		for _, i := range idx {
			g.slugs = append(g.slugs, items[i].slug)
			for p := range items[i].paths {
				uses[p]++
			}
		}
		for p, n := range uses {
			if n >= 2 {
				g.shared = append(g.shared, p)
			}
		}
		slices.Sort(g.slugs)
		slices.Sort(g.shared)
		if len(g.shared) > 5 {
			g.shared = append(g.shared[:5], fmt.Sprintf("and %d more", len(g.shared)-5))
		}
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b sourceGroup) int { return strings.Compare(a.slugs[0], b.slugs[0]) })
	return out
}

// prefixGroup is gardenPrefixGroupMin or more notes whose slugs start with
// the same two words.
type prefixGroup struct {
	prefix string
	slugs  []string
}

// prefixGroups groups the notes by the first two '-' words of their slugs.
// The notes are sorted by slug, and so is each group.
func prefixGroups(notes []domain.LadoKnowledgeEntry) []prefixGroup {
	by := map[string][]string{}
	for _, e := range notes {
		words := strings.SplitN(e.Slug, "-", 3)
		if len(words) < 2 || words[0] == "" || words[1] == "" {
			continue
		}
		prefix := words[0] + "-" + words[1]
		by[prefix] = append(by[prefix], e.Slug)
	}
	var out []prefixGroup
	for prefix, slugs := range by {
		if len(slugs) >= gardenPrefixGroupMin {
			out = append(out, prefixGroup{prefix: prefix, slugs: slugs})
		}
	}
	slices.SortFunc(out, func(a, b prefixGroup) int { return strings.Compare(a.prefix, b.prefix) })
	return out
}
