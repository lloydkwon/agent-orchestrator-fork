package ladoknowledge

import (
	"context"
	"fmt"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

// ConfirmInput is a note a session checked against the code and found still
// right.
type ConfirmInput struct {
	SessionID domain.SessionID
	Slug      string
	// BaseRevision is the revision the session read.
	BaseRevision int
}

// Confirm writes a note's next revision with each source's blob set to the
// project's base ref's (the one freshness compares with) and the base tip
// as its commit, so the note is fresh again; the text stays. It follows the
// rules of Write. A source the base ref does not hold refuses the note
// (LADO_KNOWLEDGE_INVALID_NOTE): it is updated or archived instead. A note
// without sources, or one that does not parse, has nothing to confirm. In a
// workspace project, or when git cannot read the base ref, LADO cannot
// compare and refuses with LADO_KNOWLEDGE_UNCHECKABLE.
func (s *Service) Confirm(ctx context.Context, in ConfirmInput) (domain.LadoKnowledgeEntry, error) {
	if !domain.ValidLadoKnowledgeSlug(in.Slug) {
		return domain.LadoKnowledgeEntry{}, apierr.Invalid(CodeInvalidNote,
			"A note's slug is 1 to 64 of a-z, 0-9 and '-', starting with a letter or digit.", map[string]any{"field": "slug"})
	}
	if in.BaseRevision < 1 {
		return domain.LadoKnowledgeEntry{}, apierr.Invalid(CodeInvalidNote, "baseRevision is the note's revision, 1 or more.", map[string]any{"field": "baseRevision"})
	}
	rec, p, err := s.writer(ctx, in.SessionID)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, err
	}
	if p.Kind.WithDefault() == domain.ProjectKindWorkspace || p.Path == "" {
		return domain.LadoKnowledgeEntry{}, uncheckableError()
	}
	cur := s.identity(ctx, p)
	projectID := domain.ProjectID(p.ID)
	f := s.folder(projectID)

	// Read the note, then ask git with the lock released.
	unlock := s.lock(projectID)
	snap, events, err := s.openLocked(f, cur)
	var note domain.LadoKnowledgeNote
	if err == nil {
		note, err = confirmTarget(&snap, in)
	}
	unlock()
	s.audit(ctx, events...)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, err
	}
	paths := make([]string, 0, len(note.Sources))
	for _, src := range note.Sources {
		paths = append(paths, src.Path)
	}
	gctx, cancel := context.WithTimeout(ctx, freshnessTimeout)
	tip, blobs, err := s.baseBlobs(gctx, p, paths)
	cancel()
	if err != nil {
		s.log.Debug("LADO could not read the base branch to confirm a note", "project", projectID, "note", in.Slug, "err", err)
		return domain.LadoKnowledgeEntry{}, uncheckableError()
	}

	unlock = s.lock(projectID)
	entry, events, err := gardenGuarded(s, f, gardenerOf(rec), 1,
		func() (domain.LadoKnowledgeEntry, []domain.LadoAuditEvent, error) {
			return s.confirmLocked(f, cur, in, blobs, tip)
		},
		func(domain.LadoKnowledgeEntry) []GardenChange { return one(in.Slug, domain.LadoGardenConfirm) })
	unlock()
	s.audit(ctx, events...)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, err
	}
	s.audit(ctx, s.event(projectID, "session:"+string(in.SessionID), AuditConfirmed, map[string]any{
		"slug": in.Slug, "revision": entry.Revision, "commit": tip, "sessionId": string(in.SessionID),
	}))
	entry.State = domain.LadoKnowledgeFresh
	return entry, nil
}

func (s *Service) confirmLocked(f folder, cur Owner, in ConfirmInput, blobs map[string]string, tip string) (domain.LadoKnowledgeEntry, []domain.LadoAuditEvent, error) {
	snap, events, err := s.openLocked(f, cur)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, events, err
	}
	// The revision is the one read before git ran, so the note is too.
	note, err := confirmTarget(&snap, in)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, events, err
	}
	var missing []string
	for i, src := range note.Sources {
		blob, ok := blobs[src.Path]
		if !ok {
			missing = append(missing, src.Path)
		}
		note.Sources[i].Blob = blob
	}
	if len(missing) > 0 {
		return domain.LadoKnowledgeEntry{}, events, apierr.Invalid(CodeInvalidNote,
			fmt.Sprintf("The base branch no longer has %s. Fix the note's sources with a write, or archive the note.", strings.Join(missing, ", ")),
			map[string]any{"field": "sources", "missing": missing, "slug": in.Slug})
	}
	entry, _, err := s.putLocked(f, &snap, note, snap.records[in.Slug], true, string(in.SessionID), tip)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, events, err
	}
	if err := s.saveLocked(f, snap); err != nil {
		s.log.Warn("LADO confirmed a note but could not save its record", "project", cur.ProjectID, "note", in.Slug, "err", err)
		return domain.LadoKnowledgeEntry{}, events, apierr.Internal(CodeFailed, "LADO could not record the note")
	}
	return entry, events, nil
}

// confirmTarget checks the note to confirm is at the base revision, can be
// read and has sources.
func confirmTarget(snap *snapshot, in ConfirmInput) (domain.LadoKnowledgeNote, error) {
	if why, ok := snap.unreadable[in.Slug]; ok {
		return domain.LadoKnowledgeNote{}, unreadableError(in.Slug, why)
	}
	rec, ok := snap.records[in.Slug]
	if !ok || rec.Revision != in.BaseRevision {
		return domain.LadoKnowledgeNote{}, changedError(in.Slug, rec.Revision)
	}
	note, err := domain.ParseLadoKnowledgeNote(in.Slug, snap.files[in.Slug])
	if err != nil {
		return domain.LadoKnowledgeNote{}, apierr.Invalid(CodeInvalidNote,
			"The note is not valid ("+err.Error()+"). Fix it with a write instead of confirming it.", map[string]any{"slug": in.Slug})
	}
	if len(note.Sources) == 0 {
		return domain.LadoKnowledgeNote{}, apierr.Invalid(CodeInvalidNote,
			"The note has no sources, so there is nothing to confirm.", map[string]any{"field": "sources", "slug": in.Slug})
	}
	return note, nil
}

func uncheckableError() error {
	return apierr.Conflict(CodeUncheckable,
		"LADO cannot compare this project's knowledge with its base branch (a workspace project, or git could not read the base branch), so a note cannot be confirmed. Update it with a write, or archive it.",
		nil)
}
