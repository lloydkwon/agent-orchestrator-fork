package domain

// LADO fork: archiving, merging and the knowledge gardener (issue #113,
// docs/LJY-PRD/adr/0017-knowledge-archive-and-gardener.md). A note is not
// deleted: it moves to the folder's archive with a reason and, when another
// note replaces it, that note's slug. A merge writes one note and archives the
// others in one step. The gardener is a read-only session LADO starts when a
// project's knowledge needs tidying; it may only run the knowledge commands
// below and ends with a report.
//
// The command grammar lives here once: the gardener's hook, the instructions
// sessions read and the CLI's flags all take it from
// LadoKnowledgeCommandHeads, LadoKnowledgeCommandUsage and
// LadoKnowledgeCommandExample.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Limits of archiving and merging.
const (
	// LadoKnowledgeArchiveReasonMaxRunes caps the reason a note is archived for.
	LadoKnowledgeArchiveReasonMaxRunes = 500
	// LadoKnowledgeMergeMaxFrom caps the notes one merge archives.
	LadoKnowledgeMergeMaxFrom = 20
)

// LadoKnowledgeArchived is one archived note as the folder's archive records
// it. The note's last content is kept as archive/<slug>.r<revision>.md.
type LadoKnowledgeArchived struct {
	Slug string `json:"slug"`
	// Title and Kind are the note's when it was archived, for the list.
	Title    string            `json:"title,omitempty"`
	Kind     LadoKnowledgeKind `json:"kind,omitempty"`
	Revision int               `json:"revision"`
	// ArchivedAt is when, ArchivedBy the session (or LADO author such as
	// "api") that archived it.
	ArchivedAt time.Time `json:"archivedAt"`
	ArchivedBy string    `json:"archivedBy"`
	Reason     string    `json:"reason"`
	// SupersededBy names the note that replaces it, empty when none does.
	SupersededBy string `json:"supersededBy,omitempty"`
}

// LadoKnowledgeArchiveFile is the file name of an archived note's content
// under the folder's archive directory: <slug>.r<revision>.md.
func LadoKnowledgeArchiveFile(slug string, revision int) string {
	return slug + ".r" + strconv.Itoa(revision) + ".md"
}

// ValidateLadoKnowledgeArchiveReason checks the reason a note is archived for
// and returns it trimmed: 1 to LadoKnowledgeArchiveReasonMaxRunes characters,
// one paragraph (no blank line, no control character but a line break or a
// tab) and no common credential form. A refusal is a *LadoKnowledgeNoteError
// for the field "reason".
func ValidateLadoKnowledgeArchiveReason(reason string) (string, error) {
	reason = strings.TrimSpace(strings.ReplaceAll(reason, "\r\n", "\n"))
	switch {
	case !utf8.ValidString(reason):
		return "", noteError("reason", "a reason is UTF-8 text")
	case reason == "":
		return "", noteError("reason", "a reason is needed")
	case utf8.RuneCountInString(reason) > LadoKnowledgeArchiveReasonMaxRunes:
		return "", noteError("reason", "a reason is at most %d characters", LadoKnowledgeArchiveReasonMaxRunes)
	case strings.IndexFunc(reason, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) >= 0:
		return "", noteError("reason", "a reason cannot hold control characters")
	}
	for _, line := range strings.Split(reason, "\n") {
		if strings.TrimSpace(line) == "" {
			return "", noteError("reason", "a reason is one paragraph")
		}
	}
	if name := LadoKnowledgeSecret([]byte(reason)); name != "" {
		return "", noteError("reason", "the reason looks like it holds a credential (%s)", name)
	}
	return reason, nil
}

// LadoKnowledgeRevisionRef names one revision of a note: a merge's from
// notes, written "<slug>@<revision>".
type LadoKnowledgeRevisionRef struct {
	Slug     string `json:"slug"`
	Revision int    `json:"revision"`
}

func (r LadoKnowledgeRevisionRef) String() string { return r.Slug + "@" + strconv.Itoa(r.Revision) }

// ParseLadoKnowledgeRevisionRef reads "<slug>@<revision>".
func ParseLadoKnowledgeRevisionRef(s string) (LadoKnowledgeRevisionRef, error) {
	slug, number, ok := strings.Cut(s, "@")
	if !ok || !ValidLadoKnowledgeSlug(slug) || !ladoKnowledgeRevisionNumber.MatchString(number) {
		return LadoKnowledgeRevisionRef{}, noteError("from", "%q is not <slug>@<revision>", s)
	}
	n, _ := strconv.Atoi(number)
	return LadoKnowledgeRevisionRef{Slug: slug, Revision: n}, nil
}

var ladoKnowledgeRevisionNumber = regexp.MustCompile(`^` + ladoKnowledgeRevisionPattern + `$`)

// ValidateLadoKnowledgeMerge checks what a merge names: into is a slug, from
// holds 1 to LadoKnowledgeMergeMaxFrom notes, each a slug with a revision of
// at least 1, none twice and none into.
func ValidateLadoKnowledgeMerge(into string, from []LadoKnowledgeRevisionRef) error {
	if !ValidLadoKnowledgeSlug(into) {
		return noteError("into", "a slug is 1 to 64 of a-z, 0-9 and '-', starting with a letter or digit")
	}
	switch {
	case len(from) == 0:
		return noteError("from", "a merge archives at least one note")
	case len(from) > LadoKnowledgeMergeMaxFrom:
		return noteError("from", "a merge archives at most %d notes", LadoKnowledgeMergeMaxFrom)
	}
	seen := make(map[string]bool, len(from))
	for i, f := range from {
		field := "from[" + strconv.Itoa(i) + "]"
		switch {
		case !ValidLadoKnowledgeSlug(f.Slug):
			return noteError(field, "a slug is 1 to 64 of a-z, 0-9 and '-', starting with a letter or digit")
		case f.Revision < 1:
			return noteError(field, "a revision is at least 1")
		case f.Slug == into:
			return noteError(field, "%s is the note merged into", f.Slug)
		case seen[f.Slug]:
			return noteError(field, "%s is listed twice", f.Slug)
		}
		seen[f.Slug] = true
	}
	return nil
}

// LadoKnowledgeGardenSettings is how a project's gardener runs.
type LadoKnowledgeGardenSettings struct {
	// Enabled turns the gardener on.
	Enabled bool `json:"enabled"`
	// NoteRatio starts it when the notes reach this percentage of
	// LadoKnowledgeMaxNotes.
	NoteRatio int `json:"noteRatio"`
	// StaleCount starts it when this many notes need checking.
	StaleCount int `json:"staleCount"`
	// IndexOverflow starts it when the session index is cut.
	IndexOverflow bool `json:"indexOverflow"`
	// MaxChanges caps the notes one run changes.
	MaxChanges int `json:"maxChanges"`
	// MinIntervalHours keeps runs of one project apart.
	MinIntervalHours int `json:"minIntervalHours"`
}

// Bounds and defaults of the gardener settings.
const (
	LadoGardenNoteRatioDefault        = 80
	LadoGardenNoteRatioMin            = 50
	LadoGardenNoteRatioMax            = 100
	LadoGardenStaleCountDefault       = 30
	LadoGardenStaleCountMin           = 1
	LadoGardenStaleCountMax           = 500
	LadoGardenMaxChangesDefault       = 50
	LadoGardenMaxChangesMin           = 10
	LadoGardenMaxChangesMax           = 200
	LadoGardenMinIntervalHoursDefault = 24
	LadoGardenMinIntervalHoursMin     = 1
	LadoGardenMinIntervalHoursMax     = 168
)

// DefaultLadoKnowledgeGardenSettings are a project's settings until the owner
// changes them: on, at 80% of the note cap, 30 notes needing checking or a cut
// index, 50 changes a run, a run a day at most.
func DefaultLadoKnowledgeGardenSettings() LadoKnowledgeGardenSettings {
	return LadoKnowledgeGardenSettings{
		Enabled:          true,
		NoteRatio:        LadoGardenNoteRatioDefault,
		StaleCount:       LadoGardenStaleCountDefault,
		IndexOverflow:    true,
		MaxChanges:       LadoGardenMaxChangesDefault,
		MinIntervalHours: LadoGardenMinIntervalHoursDefault,
	}
}

// UnmarshalJSON reads settings over the defaults, so a field a stored file
// does not have keeps its default.
func (s *LadoKnowledgeGardenSettings) UnmarshalJSON(data []byte) error {
	type plain LadoKnowledgeGardenSettings
	v := plain(DefaultLadoKnowledgeGardenSettings())
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*s = LadoKnowledgeGardenSettings(v)
	return nil
}

// Validate checks each number against its bounds.
func (s LadoKnowledgeGardenSettings) Validate() error {
	for _, f := range []struct {
		field         string
		value, lo, hi int
	}{
		{"noteRatio", s.NoteRatio, LadoGardenNoteRatioMin, LadoGardenNoteRatioMax},
		{"staleCount", s.StaleCount, LadoGardenStaleCountMin, LadoGardenStaleCountMax},
		{"maxChanges", s.MaxChanges, LadoGardenMaxChangesMin, LadoGardenMaxChangesMax},
		{"minIntervalHours", s.MinIntervalHours, LadoGardenMinIntervalHoursMin, LadoGardenMinIntervalHoursMax},
	} {
		if f.value < f.lo || f.value > f.hi {
			return noteError(f.field, "%s is %d to %d", f.field, f.lo, f.hi)
		}
	}
	return nil
}

// NoteThreshold is the note count that starts a run:
// LadoKnowledgeMaxNotes × NoteRatio%, rounded up.
func (s LadoKnowledgeGardenSettings) NoteThreshold() int {
	return (LadoKnowledgeMaxNotes*s.NoteRatio + 99) / 100
}

// MinInterval is MinIntervalHours as a duration.
func (s LadoKnowledgeGardenSettings) MinInterval() time.Duration {
	return time.Duration(s.MinIntervalHours) * time.Hour
}

// LadoKnowledgeGardenAction is what the gardener did with one note.
type LadoKnowledgeGardenAction string

// Gardener actions.
const (
	LadoGardenConfirm LadoKnowledgeGardenAction = "confirm"
	LadoGardenUpdate  LadoKnowledgeGardenAction = "update"
	LadoGardenMerge   LadoKnowledgeGardenAction = "merge"
	LadoGardenArchive LadoKnowledgeGardenAction = "archive"
	LadoGardenRestore LadoKnowledgeGardenAction = "restore"
	LadoGardenKeep    LadoKnowledgeGardenAction = "keep"
)

// LadoKnowledgeGardenActions are the actions in the order the app lists them.
var LadoKnowledgeGardenActions = []LadoKnowledgeGardenAction{
	LadoGardenConfirm, LadoGardenUpdate, LadoGardenMerge, LadoGardenArchive, LadoGardenRestore, LadoGardenKeep,
}

// Valid reports whether a is one of the gardener actions.
func (a LadoKnowledgeGardenAction) Valid() bool {
	return slices.Contains(LadoKnowledgeGardenActions, a)
}

// Limits of a gardener report.
const (
	LadoGardenReportMaxBytes        = 64 << 10
	LadoGardenReportSummaryMaxRunes = 300
	LadoGardenReportReasonMaxRunes  = 300
	LadoGardenReportMaxChanges      = 200
)

// LadoKnowledgeGardenReportChange is one note in a gardener report. Into
// names the note a merged note went into and is set for merge only.
type LadoKnowledgeGardenReportChange struct {
	Note   string                    `yaml:"note" json:"note"`
	Action LadoKnowledgeGardenAction `yaml:"action" json:"action"`
	Into   string                    `yaml:"into,omitempty" json:"into,omitempty"`
	Reason string                    `yaml:"reason,omitempty" json:"reason,omitempty"`
}

// LadoKnowledgeGardenReport is what the gardener reports at its end. The
// counts the app shows come from the changes LADO recorded; the report gives
// the reasons.
type LadoKnowledgeGardenReport struct {
	Summary string                            `yaml:"summary" json:"summary"`
	Changes []LadoKnowledgeGardenReportChange `yaml:"changes" json:"changes"`
}

// ParseLadoKnowledgeGardenReport reads a report the gardener sends as YAML:
//
//	summary: <one paragraph, at most 300 characters>
//	changes:
//	  - note: <slug>
//	    action: confirm | update | merge | archive | restore | keep
//	    into: <slug, for merge only>
//	    reason: <at most 300 characters>
//
// It refuses a report over LadoGardenReportMaxBytes, unknown fields, more than
// LadoGardenReportMaxChanges changes and a common credential form. A refusal
// is a *LadoKnowledgeNoteError naming the field.
func ParseLadoKnowledgeGardenReport(content []byte) (LadoKnowledgeGardenReport, error) {
	switch {
	case len(content) > LadoGardenReportMaxBytes:
		return LadoKnowledgeGardenReport{}, noteError("", "a report is at most %d bytes", LadoGardenReportMaxBytes)
	case !utf8.Valid(content):
		return LadoKnowledgeGardenReport{}, noteError("", "a report is UTF-8 text")
	}
	if name := LadoKnowledgeSecret(content); name != "" {
		return LadoKnowledgeGardenReport{}, noteError("", "the report looks like it holds a credential (%s)", name)
	}
	var r LadoKnowledgeGardenReport
	dec := yaml.NewDecoder(bytes.NewReader(content))
	dec.KnownFields(true)
	if err := dec.Decode(&r); err != nil {
		return LadoKnowledgeGardenReport{}, noteError("", "the report is not YAML of summary and changes: %v", err)
	}
	r.Summary = strings.TrimSpace(r.Summary)
	if err := r.Validate(); err != nil {
		return LadoKnowledgeGardenReport{}, err
	}
	return r, nil
}

// Validate checks a report's summary and changes.
func (r LadoKnowledgeGardenReport) Validate() error {
	switch {
	case r.Summary == "":
		return noteError("summary", "a report needs a summary")
	case utf8.RuneCountInString(r.Summary) > LadoGardenReportSummaryMaxRunes:
		return noteError("summary", "a summary is at most %d characters", LadoGardenReportSummaryMaxRunes)
	case len(r.Changes) > LadoGardenReportMaxChanges:
		return noteError("changes", "a report lists at most %d changes", LadoGardenReportMaxChanges)
	}
	for i, c := range r.Changes {
		field := "changes[" + strconv.Itoa(i) + "]"
		switch {
		case !ValidLadoKnowledgeSlug(c.Note):
			return noteError(field+".note", "a slug is 1 to 64 of a-z, 0-9 and '-', starting with a letter or digit")
		case !c.Action.Valid():
			return noteError(field+".action", "action is one of confirm, update, merge, archive, restore, keep")
		case c.Action == LadoGardenMerge && !ValidLadoKnowledgeSlug(c.Into):
			return noteError(field+".into", "a merge names the note it went into")
		case c.Action == LadoGardenMerge && c.Into == c.Note:
			return noteError(field+".into", "a note is not merged into itself")
		case c.Action != LadoGardenMerge && c.Into != "":
			return noteError(field+".into", "into is for merge only")
		case utf8.RuneCountInString(c.Reason) > LadoGardenReportReasonMaxRunes:
			return noteError(field+".reason", "a reason is at most %d characters", LadoGardenReportReasonMaxRunes)
		}
	}
	return nil
}

// ladoGardenClientRequestPrefix starts the client request id of every
// gardener session.
const ladoGardenClientRequestPrefix = "lado:garden/"

// ladoGardenIDPart is a project id or a run id inside a gardener's client
// request id: no slash, so the id splits back.
var ladoGardenIDPart = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// LadoKnowledgeGardenerEnv marks a gardener's launch environment, beside
// LadoPlanWorkerEnv: AO's hook command then answers its tool calls with the
// gardener's decision, which allows the knowledge commands below.
const LadoKnowledgeGardenerEnv = "AO_LADO_KNOWLEDGE_GARDENER"

// LadoGardenerClientRequestID is the client request id of one gardener
// session: "lado:garden/<project>/<run>/<attempt>". Each attempt has its own,
// because AO keeps a request id that failed unusable.
func LadoGardenerClientRequestID(project ProjectID, run string, attempt int) string {
	return ladoGardenClientRequestPrefix + string(project) + "/" + run + "/" + strconv.Itoa(attempt)
}

// ParseLadoGardenerClientRequestID reads back an id
// LadoGardenerClientRequestID made. It accepts only that exact form.
func ParseLadoGardenerClientRequestID(s string) (ProjectID, string, int, bool) {
	rest, ok := strings.CutPrefix(s, ladoGardenClientRequestPrefix)
	if !ok {
		return "", "", 0, false
	}
	fields := strings.Split(rest, "/")
	if len(fields) != 3 || !ladoGardenIDPart.MatchString(fields[0]) || !ladoGardenIDPart.MatchString(fields[1]) {
		return "", "", 0, false
	}
	attempt, err := strconv.Atoi(fields[2])
	if err != nil || attempt < 1 || strconv.Itoa(attempt) != fields[2] {
		return "", "", 0, false
	}
	return ProjectID(fields[0]), fields[1], attempt, true
}

// IsLadoGardenerClientRequestID reports whether s names a gardener session.
func IsLadoGardenerClientRequestID(s string) bool {
	_, _, _, ok := ParseLadoGardenerClientRequestID(s)
	return ok
}

// IsLadoReadOnlyClientRequestID reports whether s names a read-only LADO
// session: a plan worker or a gardener.
func IsLadoReadOnlyClientRequestID(s string) bool {
	return IsLadoPlanWorkerClientRequestID(s) || IsLadoGardenerClientRequestID(s)
}

// LadoGardenerHash is the client request hash of a gardener spawn: the hex
// sha256 of its client request id under a label of its own, so no plan
// worker's hash is a gardener's. The worker gate grants the spawn only with it.
func LadoGardenerHash(clientRequestID string) string {
	sum := sha256.Sum256([]byte("lado-knowledge-gardener\n" + clientRequestID))
	return hex.EncodeToString(sum[:])
}

// LadoKnowledgeCommand is one `ao lado knowledge` subcommand a session runs.
type LadoKnowledgeCommand string

// Knowledge commands.
const (
	LadoKnowledgeCommandWrite        LadoKnowledgeCommand = "write"
	LadoKnowledgeCommandArchive      LadoKnowledgeCommand = "archive"
	LadoKnowledgeCommandMerge        LadoKnowledgeCommand = "merge"
	LadoKnowledgeCommandRestore      LadoKnowledgeCommand = "restore"
	LadoKnowledgeCommandConfirm      LadoKnowledgeCommand = "confirm"
	LadoKnowledgeCommandGardenReport LadoKnowledgeCommand = "garden-report"
)

// LadoKnowledgeCommands are the knowledge commands, write first.
var LadoKnowledgeCommands = []LadoKnowledgeCommand{
	LadoKnowledgeCommandWrite, LadoKnowledgeCommandArchive, LadoKnowledgeCommandMerge,
	LadoKnowledgeCommandRestore, LadoKnowledgeCommandConfirm, LadoKnowledgeCommandGardenReport,
}

// LadoKnowledgeHeredocDelimiter is the here-document delimiter the
// instructions use. The hook takes any [A-Za-z_][A-Za-z0-9_]*.
const LadoKnowledgeHeredocDelimiter = "LADO_NOTE_EOF"

// Pieces of the command grammar.
const (
	ladoKnowledgeSlugPattern     = `[a-z0-9][a-z0-9-]{0,63}`
	ladoKnowledgeRevisionPattern = `[1-9]\d{0,8}`
	ladoKnowledgeHeredocPattern  = ` <<'([A-Za-z_][A-Za-z0-9_]*)'$`
	// ladoKnowledgeLooseRefPattern is a merge's "<slug>@<revision>" without
	// the length bounds: Go's regexp refuses the bounded form repeated
	// LadoKnowledgeMergeMaxFrom times. It holds the same characters, so no
	// shell syntax gets through; the CLI and the daemon check the lengths
	// (ParseLadoKnowledgeRevisionRef).
	ladoKnowledgeLooseRefPattern = `[a-z0-9][a-z0-9-]*@[1-9]\d*`
)

// LadoKnowledgeCommandHead is the grammar of one command. When HereDocument
// is set, Pattern matches the command's first line: group 1 is the command,
// group 2 the single-quoted delimiter, and the body follows on the next lines
// up to the delimiter line, which comes once, last. Otherwise Pattern matches
// the whole one-line command, group 1 being all of it.
type LadoKnowledgeCommandHead struct {
	Command      LadoKnowledgeCommand
	Pattern      *regexp.Regexp
	HereDocument bool
}

var ladoKnowledgeCommandHeads = []LadoKnowledgeCommandHead{
	{LadoKnowledgeCommandWrite, regexp.MustCompile(`^(ao lado knowledge write --note ` + ladoKnowledgeSlugPattern +
		`(?: --base ` + ladoKnowledgeRevisionPattern + `)?)` + ladoKnowledgeHeredocPattern), true},
	{LadoKnowledgeCommandArchive, regexp.MustCompile(`^(ao lado knowledge archive --note ` + ladoKnowledgeSlugPattern +
		` --base ` + ladoKnowledgeRevisionPattern + `(?: --superseded-by ` + ladoKnowledgeSlugPattern + `)?)` + ladoKnowledgeHeredocPattern), true},
	{LadoKnowledgeCommandMerge, regexp.MustCompile(`^(ao lado knowledge merge --into ` + ladoKnowledgeSlugPattern +
		`(?: --base ` + ladoKnowledgeRevisionPattern + `)?(?: --from ` + ladoKnowledgeLooseRefPattern +
		`){1,` + strconv.Itoa(LadoKnowledgeMergeMaxFrom) + `})` + ladoKnowledgeHeredocPattern), true},
	{LadoKnowledgeCommandRestore, regexp.MustCompile(`^(ao lado knowledge restore --note ` + ladoKnowledgeSlugPattern +
		` --base ` + ladoKnowledgeRevisionPattern + `)$`), false},
	{LadoKnowledgeCommandConfirm, regexp.MustCompile(`^(ao lado knowledge confirm --note ` + ladoKnowledgeSlugPattern +
		` --base ` + ladoKnowledgeRevisionPattern + `)$`), false},
	{LadoKnowledgeCommandGardenReport, regexp.MustCompile(`^(ao lado knowledge garden-report)` + ladoKnowledgeHeredocPattern), true},
}

// LadoKnowledgeCommandHeads returns the grammar of every knowledge command, in
// LadoKnowledgeCommands' order. Flags come in the order shown; a hook refuses
// any other order.
func LadoKnowledgeCommandHeads() []LadoKnowledgeCommandHead {
	return slices.Clone(ladoKnowledgeCommandHeads)
}

// LadoKnowledgeCommandHeadOf returns the grammar of one command.
func LadoKnowledgeCommandHeadOf(cmd LadoKnowledgeCommand) (LadoKnowledgeCommandHead, bool) {
	i := slices.IndexFunc(ladoKnowledgeCommandHeads, func(h LadoKnowledgeCommandHead) bool { return h.Command == cmd })
	if i < 0 {
		return LadoKnowledgeCommandHead{}, false
	}
	return ladoKnowledgeCommandHeads[i], true
}

// LadoKnowledgeCommandUsage is a command's form with placeholders, optional
// parts in brackets and what goes on standard input: the grammar as people
// read it.
func LadoKnowledgeCommandUsage(cmd LadoKnowledgeCommand) string {
	heredoc := " <<'" + LadoKnowledgeHeredocDelimiter + "'"
	switch cmd {
	case LadoKnowledgeCommandWrite:
		return "ao lado knowledge write --note <slug> [--base <revision>]" + heredoc + "   (standard input: the note)"
	case LadoKnowledgeCommandArchive:
		return "ao lado knowledge archive --note <slug> --base <revision> [--superseded-by <slug>]" + heredoc + "   (standard input: the reason)"
	case LadoKnowledgeCommandMerge:
		return "ao lado knowledge merge --into <slug> [--base <revision>] --from <slug>@<revision> [--from <slug>@<revision>]..." + heredoc +
			"   (1 to " + strconv.Itoa(LadoKnowledgeMergeMaxFrom) + " --from; standard input: the merged note)"
	case LadoKnowledgeCommandRestore:
		return "ao lado knowledge restore --note <slug> --base <archived revision>"
	case LadoKnowledgeCommandConfirm:
		return "ao lado knowledge confirm --note <slug> --base <revision>"
	case LadoKnowledgeCommandGardenReport:
		return "ao lado knowledge garden-report" + heredoc + "   (standard input: the report YAML)"
	}
	return ""
}

// ladoKnowledgeExampleNote is the note body the examples carry.
const ladoKnowledgeExampleNote = "---\n" +
	"title: <one line>\n" +
	"kind: <map, decision, pitfall, research or convention>\n" +
	"sources:\n" +
	"  - path: <a file the note relies on, relative to the repository root>\n" +
	"---\n\n" +
	"<the note in Markdown>\n"

// LadoKnowledgeCommandExample is a whole command as a session runs it, with
// sample slugs and revisions and, for a here-document, a body and the
// delimiter line. Every example matches its own head, so the gardener's hook
// takes it and the CLI parses it. It is empty for an unknown command.
func LadoKnowledgeCommandExample(cmd LadoKnowledgeCommand) string {
	end := LadoKnowledgeHeredocDelimiter
	heredoc := " <<'" + end + "'\n"
	switch cmd {
	case LadoKnowledgeCommandWrite:
		return "ao lado knowledge write --note area-map --base 4" + heredoc + ladoKnowledgeExampleNote + end
	case LadoKnowledgeCommandArchive:
		return "ao lado knowledge archive --note old-part-map --base 2 --superseded-by area-map" + heredoc +
			"<why the note is archived, one paragraph>\n" + end
	case LadoKnowledgeCommandMerge:
		return "ao lado knowledge merge --into area-map --base 4 --from part-a-map@2 --from part-b-map@1" + heredoc +
			ladoKnowledgeExampleNote + end
	case LadoKnowledgeCommandRestore:
		return "ao lado knowledge restore --note old-part-map --base 2"
	case LadoKnowledgeCommandConfirm:
		return "ao lado knowledge confirm --note area-map --base 5"
	case LadoKnowledgeCommandGardenReport:
		return "ao lado knowledge garden-report" + heredoc +
			"summary: <what this run changed and why, at most 300 characters>\n" +
			"changes:\n" +
			"  - note: area-map\n" +
			"    action: update\n" +
			"    reason: <why, at most 300 characters>\n" +
			"  - note: part-a-map\n" +
			"    action: merge\n" +
			"    into: area-map\n" +
			"    reason: <why>\n" +
			end
	}
	return ""
}

// ErrLadoKnowledgeUnknownCommand is returned for a command not in
// LadoKnowledgeCommands.
var ErrLadoKnowledgeUnknownCommand = errors.New("unknown knowledge command")

// LadoKnowledgeCommandMatches reports whether command, as a session's Bash
// tool runs it, is cmd in the grammar: a one-line command matching its
// pattern, or a first line matching its head followed by a body whose
// delimiter line comes once, last. A carriage return is refused: the shell
// would not end a here-document at "EOF\r".
func LadoKnowledgeCommandMatches(cmd LadoKnowledgeCommand, command string) (bool, error) {
	head, ok := LadoKnowledgeCommandHeadOf(cmd)
	if !ok {
		return false, fmt.Errorf("%w: %s", ErrLadoKnowledgeUnknownCommand, cmd)
	}
	if strings.ContainsRune(command, '\r') {
		return false, nil
	}
	if !head.HereDocument {
		return head.Pattern.MatchString(command), nil
	}
	lines := strings.Split(command, "\n")
	if len(lines) < 2 {
		return false, nil
	}
	match := head.Pattern.FindStringSubmatch(lines[0])
	if len(match) < 3 || lines[len(lines)-1] != match[2] {
		return false, nil
	}
	return !slices.Contains(lines[1:len(lines)-1], match[2]), nil
}
