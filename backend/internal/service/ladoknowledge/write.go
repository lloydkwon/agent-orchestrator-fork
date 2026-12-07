package ladoknowledge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

// WriteInput is one note a session writes.
type WriteInput struct {
	SessionID domain.SessionID
	Slug      string
	// BaseRevision is the revision the writer read; nil writes a new note.
	BaseRevision *int
	// Content is the whole note: front matter (title, kind, sources) and
	// body. LADO renders commit, revision, updated, author and the sources'
	// blobs itself.
	Content []byte
}

// Write stores a note for a session of a LADO mode project, in that
// session's project. The project comes from the session, never from the
// request.
//
// A new note (no base) must not exist yet (LADO_KNOWLEDGE_EXISTS); an
// update's base must be the note's revision after edits made outside LADO
// were taken (LADO_KNOWLEDGE_CHANGED with currentRevision). A note file LADO
// cannot read is never written over (LADO_KNOWLEDGE_EXISTS with
// details.unreadable): the owner fixes or removes it first. A plan critic
// only reads knowledge (LADO_KNOWLEDGE_READ_ONLY). Each source's blob is
// what git hash-object gives for the file in the session's folder, changes
// not yet committed included; a missing file refuses the note. A knowledge
// gardener's sources take the base ref's blobs instead (baseSources), and
// each of its changes counts on its run (garden.go).
func (s *Service) Write(ctx context.Context, in WriteInput) (domain.LadoKnowledgeEntry, error) {
	if !domain.ValidLadoKnowledgeSlug(in.Slug) {
		return domain.LadoKnowledgeEntry{}, apierr.Invalid(CodeInvalidNote,
			"A note's slug is 1 to 64 of a-z, 0-9 and '-', starting with a letter or digit.", map[string]any{"field": "slug"})
	}
	if in.BaseRevision != nil && *in.BaseRevision < 1 {
		return domain.LadoKnowledgeEntry{}, apierr.Invalid(CodeInvalidNote, "baseRevision is a revision, 1 or more; leave it out for a new note.", map[string]any{"field": "baseRevision"})
	}
	if len(in.Content) > domain.LadoKnowledgeNoteMaxBytes {
		return domain.LadoKnowledgeEntry{}, apierr.Invalid(CodeInvalidNote, "A note is at most 64 KiB.", map[string]any{"field": "content"})
	}
	rec, p, err := s.writer(ctx, in.SessionID)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, err
	}
	note, commit, err := s.prepareNote(ctx, rec, p, in.Slug, in.Content)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, err
	}
	cur := s.identity(ctx, p)
	projectID := domain.ProjectID(p.ID)

	f := s.folder(projectID)
	unlock := s.lock(projectID)
	entry, events, err := gardenGuarded(s, f, gardenerOf(rec), 1,
		func() (domain.LadoKnowledgeEntry, []domain.LadoAuditEvent, error) {
			return s.writeLocked(f, cur, note, in, commit)
		},
		func(domain.LadoKnowledgeEntry) []GardenChange { return one(in.Slug, domain.LadoGardenUpdate) })
	unlock()
	s.audit(ctx, events...)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, err
	}
	s.audit(ctx, s.event(projectID, "session:"+string(in.SessionID), AuditNoteWritten, map[string]any{
		"slug": in.Slug, "revision": entry.Revision, "sessionId": string(in.SessionID), "kind": string(note.Kind),
	}))
	if states, ok := s.states(ctx, p, map[string][]domain.LadoKnowledgeSource{in.Slug: note.Sources}); ok {
		entry.State = states[in.Slug]
	}
	return entry, nil
}

func (s *Service) writeLocked(f folder, cur Owner, note domain.LadoKnowledgeNote, in WriteInput, commit string) (domain.LadoKnowledgeEntry, []domain.LadoAuditEvent, error) {
	snap, events, err := s.openLocked(f, cur)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, events, err
	}
	prev, exists, err := s.targetLocked(f, &snap, in.Slug, in.BaseRevision, 0)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, events, err
	}
	entry, _, err := s.putLocked(f, &snap, note, prev, exists, string(in.SessionID), commit)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, events, err
	}
	if err := s.saveLocked(f, snap); err != nil {
		s.log.Warn("LADO wrote a note but could not save its record", "project", cur.ProjectID, "note", in.Slug, "err", err)
		return domain.LadoKnowledgeEntry{}, events, apierr.Internal(CodeFailed, "LADO could not record the note")
	}
	return entry, events, nil
}

// openLocked readies the folder for a change: it creates it, checks the
// project owns it and takes the edits made outside LADO. The caller holds
// the lock and appends the returned events once it is released.
func (s *Service) openLocked(f folder, cur Owner) (snapshot, []domain.LadoAuditEvent, error) {
	if err := f.ensure(); err != nil {
		return snapshot{}, nil, apierr.Internal(CodeFailed, "LADO could not create the knowledge folder")
	}
	if err := s.ownLocked(f, cur); err != nil {
		return snapshot{}, nil, err
	}
	snap, events, err := s.syncLocked(cur.ProjectID, f)
	if err != nil {
		return snapshot{}, events, apierr.Internal(CodeFailed, "LADO could not read the knowledge folder")
	}
	return snap, events, nil
}

// unreadableError refuses a change to a note file LADO cannot read.
func unreadableError(slug, why string) error {
	return apierr.Conflict(CodeExists,
		fmt.Sprintf("notes/%s.md is in the knowledge folder, but LADO cannot read it: %s. Ask the owner to fix or remove that file, or use another slug.", slug, why),
		map[string]any{"unreadable": true, "slug": slug})
}

// changedError is LADO_KNOWLEDGE_CHANGED for a note at revision current.
func changedError(slug string, current int) error {
	return apierr.Conflict(CodeChanged,
		fmt.Sprintf("Note %s is at revision %d now. Read it again, merge, and send it with revision %d as the base.", slug, current, current),
		map[string]any{"currentRevision": current, "slug": slug})
}

// targetLocked checks the note a write or a merge goes to: a new note (no
// base) must not exist, an update's base must be its revision, a note LADO
// cannot read is never written over, and a new note must fit under
// domain.LadoKnowledgeMaxNotes once freed notes the same change archives
// are gone. A new note's revision follows the highest revision an archived
// note of the slug had, so archiving it again never meets an archived copy
// of the same name; prev holds that revision.
func (s *Service) targetLocked(f folder, snap *snapshot, slug string, base *int, freed int) (noteRecord, bool, error) {
	prev, exists := snap.records[slug]
	if why, ok := snap.unreadable[slug]; ok {
		return noteRecord{}, false, unreadableError(slug, why)
	}
	switch {
	case base == nil && exists:
		return noteRecord{}, false, apierr.Conflict(CodeExists,
			fmt.Sprintf("The note exists at revision %d. Read it, then update it with that revision as the base.", prev.Revision),
			map[string]any{"currentRevision": prev.Revision, "slug": slug})
	case base != nil && (!exists || *base != prev.Revision):
		return noteRecord{}, false, changedError(slug, prev.Revision)
	case !exists && snap.count()-freed >= domain.LadoKnowledgeMaxNotes:
		return noteRecord{}, false, apierr.Invalid(CodeInvalidNote,
			"The project has the most notes LADO keeps. Update, merge or archive existing notes instead.", map[string]any{"limit": domain.LadoKnowledgeMaxNotes})
	}
	if !exists {
		log, err := snap.loadArchive(f)
		if err != nil {
			s.log.Warn("LADO could not read the knowledge archive; a new note starts at revision 1", "dir", string(f), "err", err)
		}
		prev = noteRecord{Revision: log.lastRevision(slug)}
	}
	return prev, exists, nil
}

// putLocked writes a note's next revision after prev, by author, and keeps
// it in the snapshot; the caller saves the records. A new note records
// author as the session that created it. It returns the entry and the
// file's content before, nil when there was none, to undo with.
func (s *Service) putLocked(f folder, snap *snapshot, note domain.LadoKnowledgeNote, prev noteRecord, exists bool, author, commit string) (domain.LadoKnowledgeEntry, []byte, error) {
	note.Revision = prev.Revision + 1
	note.Updated = s.now().UTC()
	note.Author = author
	note.Commit = commit
	data := domain.RenderLadoKnowledgeNote(note)
	if len(data) > domain.LadoKnowledgeNoteMaxBytes {
		return domain.LadoKnowledgeEntry{}, nil, apierr.Invalid(CodeInvalidNote, "The note with LADO's front matter is larger than 64 KiB.", map[string]any{"field": "content"})
	}
	before := snap.files[note.Slug]
	if err := writeAtomic(f.notePath(note.Slug), data); err != nil {
		return domain.LadoKnowledgeEntry{}, nil, apierr.Internal(CodeFailed, "LADO could not write the note")
	}
	createdBy := author
	if exists {
		createdBy = prev.CreatedBy
	}
	r := noteRecord{Revision: note.Revision, SHA256: sha256Hex(data), Author: author, Updated: note.Updated, CreatedBy: createdBy}
	snap.records[note.Slug], snap.files[note.Slug] = r, data
	return entryOf(note, r), before, nil
}

// prepareNote parses and checks a note a session sends and runs git for it
// before any lock: each source's blob in the session's folder and the
// session's HEAD as the note's commit.
func (s *Service) prepareNote(ctx context.Context, rec domain.SessionRecord, p domain.ProjectRecord, slug string, content []byte) (domain.LadoKnowledgeNote, string, error) {
	note, err := domain.ParseLadoKnowledgeNote(slug, content)
	if err != nil {
		return domain.LadoKnowledgeNote{}, "", noteInvalid(err)
	}
	if kind := domain.LadoKnowledgeSecret(content); kind != "" {
		return domain.LadoKnowledgeNote{}, "", apierr.Invalid(CodeSecret,
			"The note holds what looks like a credential. Notes go into later sessions' instructions; leave secrets out.", map[string]any{"kind": kind})
	}
	if gardenerOf(rec) != nil {
		if commit, ok, err := s.baseSources(ctx, p, note.Sources); err != nil || ok {
			return note, commit, err
		}
	}
	workdir := rec.Metadata.WorkspacePath
	if workdir == "" {
		workdir = p.Path
	}
	if err := s.hashSources(ctx, workdir, note.Sources); err != nil {
		return domain.LadoKnowledgeNote{}, "", err
	}
	commit := ""
	if out, err := s.git.Run(ctx, workdir, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err == nil {
		commit = strings.TrimSpace(string(out))
	}
	return note, commit, nil
}

// baseSources fills each source's blob from the project's base ref, as a
// knowledge gardener's notes record them: the gardener checks notes against
// the base branch, so what it writes is current there even when its
// worktree is not. It returns the base tip as the note's commit. A source
// the base ref does not hold refuses the note. ok is false where LADO does
// not compare with the base ref (a workspace project, no sources, git could
// not read it): the note then takes the session folder's blobs.
func (s *Service) baseSources(ctx context.Context, p domain.ProjectRecord, sources []domain.LadoKnowledgeSource) (string, bool, error) {
	if len(sources) == 0 || p.Kind.WithDefault() == domain.ProjectKindWorkspace || p.Path == "" {
		return "", false, nil
	}
	paths := make([]string, 0, len(sources))
	for _, src := range sources {
		paths = append(paths, src.Path)
	}
	gctx, cancel := context.WithTimeout(ctx, freshnessTimeout)
	tip, blobs, err := s.baseBlobs(gctx, p, paths)
	cancel()
	if err != nil {
		s.log.Warn("LADO could not read the base branch for a gardener's note; it hashes the session's files", "project", p.ID, "err", err)
		return "", false, nil
	}
	var missing []string
	for i, src := range sources {
		blob, ok := blobs[src.Path]
		if !ok {
			missing = append(missing, src.Path)
		}
		sources[i].Blob = blob
	}
	if len(missing) > 0 {
		return "", false, apierr.Invalid(CodeInvalidNote,
			"The base branch has no "+strings.Join(missing, ", ")+". Name sources as the base branch has them, or archive the note.",
			map[string]any{"field": "sources", "missing": missing})
	}
	return tip, true, nil
}

// writer resolves the session that writes and its project, and refuses a
// session that may not.
func (s *Service) writer(ctx context.Context, id domain.SessionID) (domain.SessionRecord, domain.ProjectRecord, error) {
	if id == "" {
		return domain.SessionRecord{}, domain.ProjectRecord{}, apierr.Invalid(CodeInvalidNote, "sessionId is required.", map[string]any{"field": "sessionId"})
	}
	rec, ok, err := s.store.GetSession(ctx, id)
	if err != nil {
		return domain.SessionRecord{}, domain.ProjectRecord{}, apierr.Internal(CodeFailed, "LADO could not read the session")
	}
	if !ok {
		return domain.SessionRecord{}, domain.ProjectRecord{}, apierr.NotFound(CodeSessionNotFound, "Session not found")
	}
	if rec.IsTerminated {
		return domain.SessionRecord{}, domain.ProjectRecord{}, apierr.Conflict(CodeSessionEnded, "The session has ended; it can no longer write knowledge.", nil)
	}
	if rec.ProjectID == "" {
		return domain.SessionRecord{}, domain.ProjectRecord{}, apierr.Conflict(CodeNotLadoProject, "Only sessions of a LADO mode project write knowledge.", nil)
	}
	p, err := s.project(ctx, rec.ProjectID)
	if err != nil {
		return domain.SessionRecord{}, domain.ProjectRecord{}, err
	}
	settings, err := s.store.LadoProjectSettings(ctx, rec.ProjectID)
	if err != nil {
		return domain.SessionRecord{}, domain.ProjectRecord{}, apierr.Internal(CodeFailed, "LADO could not read the project's settings")
	}
	if !settings.LadoMode {
		return domain.SessionRecord{}, domain.ProjectRecord{}, apierr.Conflict(CodeNotLadoProject, "Only sessions of a LADO mode project write knowledge.", nil)
	}
	if _, role, _, ok := domain.ParseLadoPlanWorkerClientRequestID(rec.ClientRequestID); ok && role == domain.LadoPlanRoleCritic {
		return domain.SessionRecord{}, domain.ProjectRecord{}, apierr.Conflict(CodeReadOnly, "A plan critic only reads project knowledge.", nil)
	}
	return rec, p, nil
}

// hashSources fills each source's blob with git hash-object in the
// session's folder, one call for all. A source that is not a regular file
// there refuses the note; when git cannot hash, the blobs stay empty and
// the note is unchecked.
func (s *Service) hashSources(ctx context.Context, workdir string, sources []domain.LadoKnowledgeSource) error {
	if len(sources) == 0 {
		return nil
	}
	args := []string{"hash-object", "--"}
	for i, src := range sources {
		sources[i].Blob = ""
		info, err := os.Lstat(filepath.Join(workdir, filepath.FromSlash(src.Path)))
		if err != nil || !info.Mode().IsRegular() {
			reason := "is not a file in the session's folder"
			if errors.Is(err, os.ErrNotExist) {
				reason = "does not exist in the session's folder"
			}
			return apierr.Invalid(CodeInvalidNote, "Source "+src.Path+" "+reason+".", map[string]any{"field": "sources", "path": src.Path})
		}
		args = append(args, src.Path)
	}
	out, err := s.git.Run(ctx, workdir, args...)
	if err != nil {
		s.log.Warn("LADO could not hash a note's sources; the note stays unchecked", "dir", workdir, "err", err)
		return nil
	}
	lines := strings.Fields(string(out))
	if len(lines) != len(sources) {
		return nil
	}
	for i := range sources {
		sources[i].Blob = lines[i]
	}
	return nil
}

func noteInvalid(err error) error {
	var ne *domain.LadoKnowledgeNoteError
	details := map[string]any{}
	if errors.As(err, &ne) && ne.Field != "" {
		details["field"] = ne.Field
	}
	return apierr.Invalid(CodeInvalidNote, "The note is not valid: "+err.Error(), details)
}
