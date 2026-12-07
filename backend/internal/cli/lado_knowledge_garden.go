package cli

// LADO fork: `ao lado knowledge archive|merge|restore|confirm|garden-report`
// (#113, docs/LJY-PRD/adr/0017-knowledge-archive-and-gardener.md). Like
// write, each runs as the session in AO_SESSION_ID: the daemon picks the
// project from the session and checks --base against the note's revision.
// The flags are the grammar domain.LadoKnowledgeCommandUsage gives, which the
// knowledge gardener's hook also matches. A refusal shows the daemon's
// envelope as it is.

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// archiveLadoKnowledgeNoteRequest mirrors controllers.ArchiveLadoKnowledgeNoteRequest.
type archiveLadoKnowledgeNoteRequest struct {
	SessionID    string `json:"sessionId"`
	BaseRevision int    `json:"baseRevision"`
	Reason       string `json:"reason"`
	SupersededBy string `json:"supersededBy,omitempty"`
}

// ladoKnowledgeRevisionRequest mirrors controllers.LadoKnowledgeRevisionRequest.
type ladoKnowledgeRevisionRequest struct {
	SessionID    string `json:"sessionId"`
	BaseRevision int    `json:"baseRevision"`
}

// ladoKnowledgeRevisionRef mirrors controllers.LadoKnowledgeRevisionRefBody.
type ladoKnowledgeRevisionRef struct {
	Slug     string `json:"slug"`
	Revision int    `json:"revision"`
}

// mergeLadoKnowledgeNotesRequest mirrors controllers.MergeLadoKnowledgeNotesRequest.
type mergeLadoKnowledgeNotesRequest struct {
	SessionID    string                     `json:"sessionId"`
	Into         string                     `json:"into"`
	BaseRevision *int                       `json:"baseRevision,omitempty"`
	From         []ladoKnowledgeRevisionRef `json:"from"`
	Content      string                     `json:"content"`
}

// submitLadoKnowledgeGardenReportRequest mirrors controllers.SubmitLadoKnowledgeGardenReportRequest.
type submitLadoKnowledgeGardenReportRequest struct {
	SessionID string `json:"sessionId"`
	Content   string `json:"content"`
}

// ladoKnowledgeArchivedResponse is the part of the daemon's archived note the
// CLI prints.
type ladoKnowledgeArchivedResponse struct {
	Slug         string `json:"slug"`
	Revision     int    `json:"revision"`
	SupersededBy string `json:"supersededBy"`
}

// ladoKnowledgeMergeResponse is the part of the daemon's merge result the CLI
// prints.
type ladoKnowledgeMergeResponse struct {
	Note     ladoKnowledgeNoteResponse       `json:"note"`
	Archived []ladoKnowledgeArchivedResponse `json:"archived"`
}

// ladoKnowledgeGardenRunResponse is the part of the daemon's gardener run the
// CLI prints.
type ladoKnowledgeGardenRunResponse struct {
	ID     string `json:"id"`
	Counts struct {
		Confirm int `json:"confirm"`
		Update  int `json:"update"`
		Merge   int `json:"merge"`
		Archive int `json:"archive"`
		Restore int `json:"restore"`
	} `json:"counts"`
}

// ladoKnowledgeSession is the session a knowledge command runs as.
func ladoKnowledgeSession() (string, error) {
	session := strings.TrimSpace(os.Getenv("AO_SESSION_ID"))
	if !sessionIDPattern.MatchString(session) {
		return "", usageError{errors.New("usage: run this inside a LADO session (AO_SESSION_ID is not set)")}
	}
	return session, nil
}

// ladoKnowledgeSlugFlag checks a slug flag's value.
func ladoKnowledgeSlugFlag(flag, value string) (string, error) {
	value = strings.TrimSpace(value)
	if !ladoKnowledgeSlugPattern.MatchString(value) {
		return "", usageError{fmt.Errorf("usage: --%s must be a slug of lowercase letters, digits and hyphens, at most 64, starting with a letter or digit (got %q)", flag, value)}
	}
	return value, nil
}

// ladoKnowledgeRequiredBase checks a --base the command needs.
func ladoKnowledgeRequiredBase(cmd *cobra.Command, base int, what string) error {
	if !cmd.Flags().Changed("base") {
		return usageError{fmt.Errorf("usage: --base is required: %s", what)}
	}
	if base < 1 {
		return usageError{fmt.Errorf("usage: --base must be a revision of 1 or more (got %d)", base)}
	}
	return nil
}

func ladoKnowledgeNotePath(slug, action string) string {
	return "lado/knowledge/notes/" + url.PathEscape(slug) + "/" + action
}

func ladoKnowledgeLong(intro string, cmd domain.LadoKnowledgeCommand) string {
	return intro + "\n\nForm:\n  " + domain.LadoKnowledgeCommandUsage(cmd)
}

func newLadoKnowledgeArchiveCommand(ctx *commandContext) *cobra.Command {
	var slug, supersededBy string
	var base int
	cmd := &cobra.Command{
		Use:   "archive",
		Short: "Archive a knowledge note, with the reason read from stdin, as this session",
		Long: ladoKnowledgeLong("Move a note out of this project's notes into the knowledge archive. It leaves the index "+
			"and the note count, and can be restored. Pipe in one paragraph on why; name the note that replaces it with "+
			"--superseded-by. --base is the revision you read: if the note changed since, LADO refuses with "+
			"LADO_KNOWLEDGE_CHANGED and its current revision.", domain.LadoKnowledgeCommandArchive),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			note, err := ladoKnowledgeSlugFlag("note", slug)
			if err != nil {
				return err
			}
			if err := ladoKnowledgeRequiredBase(cmd, base, "the revision of the note you read"); err != nil {
				return err
			}
			by := ""
			if cmd.Flags().Changed("superseded-by") {
				if by, err = ladoKnowledgeSlugFlag("superseded-by", supersededBy); err != nil {
					return err
				}
				if by == note {
					return usageError{errors.New("usage: --superseded-by names another note")}
				}
			}
			session, err := ladoKnowledgeSession()
			if err != nil {
				return err
			}
			raw, err := readLadoSubmission(cmd)
			if err != nil {
				return err
			}
			reason, err := domain.ValidateLadoKnowledgeArchiveReason(string(raw))
			if err != nil {
				return usageError{fmt.Errorf("usage: %w", err)}
			}
			var res ladoKnowledgeArchivedResponse
			body := archiveLadoKnowledgeNoteRequest{SessionID: session, BaseRevision: base, Reason: reason, SupersededBy: by}
			if err := ctx.postJSON(cmd.Context(), ladoKnowledgeNotePath(note, "archive"), body, &res); err != nil {
				return err
			}
			if res.Slug == "" {
				res.Slug, res.Revision, res.SupersededBy = note, base, by
			}
			msg := fmt.Sprintf("LADO archived %s at revision %d", res.Slug, res.Revision)
			if res.SupersededBy != "" {
				msg += ", superseded by " + res.SupersededBy
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s. Restore it with: ao lado knowledge restore --note %s --base %d\n", msg, res.Slug, res.Revision)
			return err
		},
	}
	cmd.Flags().StringVar(&slug, "note", "", "The note's slug (required)")
	cmd.Flags().IntVar(&base, "base", 0, "The revision of the note you read (required)")
	cmd.Flags().StringVar(&supersededBy, "superseded-by", "", "The slug of the note that replaces it")
	return cmd
}

func newLadoKnowledgeMergeCommand(ctx *commandContext) *cobra.Command {
	var into string
	var base int
	var from []string
	cmd := &cobra.Command{
		Use:   "merge",
		Short: "Write one note from stdin and archive the notes merged into it, in one step, as this session",
		Long: ladoKnowledgeLong("Merge notes: pipe in the whole merged note (front matter and body) for --into, and name each "+
			"note it replaces with --from <slug>@<revision read>, 1 to 20 times. LADO writes --into and archives every --from "+
			"note, superseded by --into, all or nothing. Leave --base out when --into is a new note; otherwise pass the "+
			"revision of --into you read.", domain.LadoKnowledgeCommandMerge),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			target, err := ladoKnowledgeSlugFlag("into", into)
			if err != nil {
				return err
			}
			var baseRevision *int
			if cmd.Flags().Changed("base") {
				if base < 1 {
					return usageError{fmt.Errorf("usage: --base must be a revision of 1 or more (got %d)", base)}
				}
				baseRevision = &base
			}
			refs := make([]domain.LadoKnowledgeRevisionRef, 0, len(from))
			for _, f := range from {
				ref, err := domain.ParseLadoKnowledgeRevisionRef(strings.TrimSpace(f))
				if err != nil {
					return usageError{fmt.Errorf("usage: --from is <slug>@<revision> (got %q)", f)}
				}
				refs = append(refs, ref)
			}
			if err := domain.ValidateLadoKnowledgeMerge(target, refs); err != nil {
				return usageError{fmt.Errorf("usage: %w", err)}
			}
			session, err := ladoKnowledgeSession()
			if err != nil {
				return err
			}
			content, err := readLadoSubmission(cmd)
			if err != nil {
				return err
			}
			body := mergeLadoKnowledgeNotesRequest{SessionID: session, Into: target, BaseRevision: baseRevision, Content: string(content)}
			for _, ref := range refs {
				body.From = append(body.From, ladoKnowledgeRevisionRef{Slug: ref.Slug, Revision: ref.Revision})
			}
			var res ladoKnowledgeMergeResponse
			if err := ctx.postJSON(cmd.Context(), "lado/knowledge/merges", body, &res); err != nil {
				return err
			}
			if res.Note.Slug == "" {
				res.Note.Slug = target
			}
			archived := make([]string, 0, len(res.Archived))
			for _, a := range res.Archived {
				archived = append(archived, fmt.Sprintf("%s@%d", a.Slug, a.Revision))
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "LADO saved %s as revision %d and archived %s.\n",
				res.Note.Slug, res.Note.Revision, strings.Join(archived, ", "))
			return err
		},
	}
	cmd.Flags().StringVar(&into, "into", "", "The slug of the merged note (required)")
	cmd.Flags().IntVar(&base, "base", 0, "The revision of --into you read; leave it out for a new note")
	cmd.Flags().StringArrayVar(&from, "from", nil, "A note merged and archived, as <slug>@<revision read>; repeat 1 to 20 times")
	return cmd
}

// newLadoKnowledgeRevisionCommand builds restore and confirm: a note and a
// revision, no standard input.
func newLadoKnowledgeRevisionCommand(ctx *commandContext, use, short, long, baseHelp, verb string, grammar domain.LadoKnowledgeCommand) *cobra.Command {
	var slug string
	var base int
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Long:  ladoKnowledgeLong(long, grammar),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			note, err := ladoKnowledgeSlugFlag("note", slug)
			if err != nil {
				return err
			}
			if err := ladoKnowledgeRequiredBase(cmd, base, baseHelp); err != nil {
				return err
			}
			session, err := ladoKnowledgeSession()
			if err != nil {
				return err
			}
			var res ladoKnowledgeNoteResponse
			body := ladoKnowledgeRevisionRequest{SessionID: session, BaseRevision: base}
			if err := ctx.postJSON(cmd.Context(), ladoKnowledgeNotePath(note, use), body, &res); err != nil {
				return err
			}
			if res.Slug == "" {
				res.Slug = note
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "LADO %s %s as revision %d.\n", verb, res.Slug, res.Revision)
			return err
		},
	}
	cmd.Flags().StringVar(&slug, "note", "", "The note's slug (required)")
	cmd.Flags().IntVar(&base, "base", 0, baseHelp+" (required)")
	return cmd
}

func newLadoKnowledgeRestoreCommand(ctx *commandContext) *cobra.Command {
	return newLadoKnowledgeRevisionCommand(ctx, "restore",
		"Bring an archived knowledge note back, as this session",
		"Bring an archived note back to this project's notes as the revision after the archived one. --base is the "+
			"revision it was archived at; a note of that slug in the notes is refused with LADO_KNOWLEDGE_EXISTS.",
		"the revision the note was archived at", "restored", domain.LadoKnowledgeCommandRestore)
}

func newLadoKnowledgeConfirmCommand(ctx *commandContext) *cobra.Command {
	return newLadoKnowledgeRevisionCommand(ctx, "confirm",
		"Mark a knowledge note checked against the code, as this session",
		"Confirm a note you checked against the code and found still right: LADO records its sources at the base "+
			"branch, so it no longer needs checking. A source the base branch lacks is refused: update or archive the "+
			"note instead. In a project LADO cannot compare (a workspace) it is LADO_KNOWLEDGE_UNCHECKABLE.",
		"the revision of the note you read", "confirmed", domain.LadoKnowledgeCommandConfirm)
}

func newLadoKnowledgeGardenReportCommand(ctx *commandContext) *cobra.Command {
	return &cobra.Command{
		Use:   "garden-report",
		Short: "End this knowledge gardener session's run with its report, read from stdin",
		Long: ladoKnowledgeLong("Only for the knowledge gardener: pipe in the report YAML, a summary and one entry per note "+
			"(note, action, into for a merge, reason), and LADO ends the run. The counts are the changes LADO recorded.",
			domain.LadoKnowledgeCommandGardenReport),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			session, err := ladoKnowledgeSession()
			if err != nil {
				return err
			}
			content, err := readLadoSubmission(cmd)
			if err != nil {
				return err
			}
			if len(content) > domain.LadoGardenReportMaxBytes {
				return usageError{fmt.Errorf("usage: a garden report is at most %d bytes", domain.LadoGardenReportMaxBytes)}
			}
			var res ladoKnowledgeGardenRunResponse
			body := submitLadoKnowledgeGardenReportRequest{SessionID: session, Content: string(content)}
			if err := ctx.postJSON(cmd.Context(), "lado/knowledge/garden/report", body, &res); err != nil {
				return err
			}
			c := res.Counts
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "LADO ended gardener run %s: %d confirmed, %d updated, %d merged, %d archived, %d restored.\n",
				res.ID, c.Confirm, c.Update, c.Merge, c.Archive, c.Restore)
			return err
		},
	}
}
