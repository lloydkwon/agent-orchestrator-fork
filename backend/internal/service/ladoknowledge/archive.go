package ladoknowledge

// Archiving and restoring notes (issue #113,
// docs/LJY-PRD/adr/0017-knowledge-archive-and-gardener.md). A note is never
// deleted by a session: Archive moves notes/<slug>.md to
// archive/<slug>.r<revision>.md and records why in .lado/archive.json, which
// takes it out of the index and the note cap. Restore brings it back as the
// next revision. Archived copies older than archiveRetention, and the oldest
// beyond archiveMaxNotes, are deleted when a change archives notes.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

const (
	// archiveMaxReadBytes caps .lado/archive.json: archiveMaxNotes records
	// with a reason of domain.LadoKnowledgeArchiveReasonMaxRunes characters
	// are about 2 MB.
	archiveMaxReadBytes = 8 << 20
	// archiveRetention is how long an archived copy is kept.
	archiveRetention = 180 * 24 * time.Hour
	// archiveMaxNotes caps the archived copies of a project.
	archiveMaxNotes = 1000
	// actorLADO is the audit actor of what LADO does by itself.
	actorLADO = "lado"
)

// archiveLog is .lado/archive.json.
type archiveLog struct {
	Notes []domain.LadoKnowledgeArchived `json:"notes"`
}

// loadArchive reads the archive log once per snapshot. On an error it
// returns an empty log with the error: the index and a new note's revision
// make do without it, a change to the archive refuses.
func (snap *snapshot) loadArchive(f folder) (*archiveLog, error) {
	if snap.archive != nil {
		return snap.archive, nil
	}
	log := &archiveLog{}
	if _, err := readJSONLimit(f.archiveLogPath(), log, archiveMaxReadBytes); err != nil {
		return &archiveLog{}, err
	}
	snap.archive = log
	return log, nil
}

// archiveLocked is loadArchive for a change to the archive, which an
// unreadable log refuses so that it is never written over.
func (s *Service) archiveLocked(f folder, snap *snapshot) (*archiveLog, error) {
	log, err := snap.loadArchive(f)
	if err != nil {
		s.log.Warn("LADO could not read the knowledge archive", "dir", string(f), "err", err)
		return nil, apierr.Internal(CodeFailed, "LADO could not read the knowledge archive (.lado/archive.json). Ask the owner to fix or remove that file.")
	}
	return log, nil
}

// find is the index of the archived copy of slug at revision, or -1.
func (l *archiveLog) find(slug string, revision int) int {
	if l == nil {
		return -1
	}
	return slices.IndexFunc(l.Notes, func(a domain.LadoKnowledgeArchived) bool { return a.Slug == slug && a.Revision == revision })
}

// lastRevision is the highest revision an archived copy of slug has, 0
// when there is none.
func (l *archiveLog) lastRevision(slug string) int {
	if l == nil {
		return 0
	}
	n := 0
	for _, a := range l.Notes {
		if a.Slug == slug && a.Revision > n {
			n = a.Revision
		}
	}
	return n
}

// freeLocked checks no archived copy of slug at revision exists yet, in the
// log or as a file.
func freeLocked(f folder, log *archiveLog, slug string, revision int) error {
	_, err := os.Lstat(f.archivePath(slug, revision))
	if log.find(slug, revision) >= 0 || err == nil || !errors.Is(err, fs.ErrNotExist) {
		return apierr.Conflict(CodeExists,
			fmt.Sprintf("archive/%s already holds note %s at revision %d. Update the note first (a write makes a new revision), then archive that one.",
				domain.LadoKnowledgeArchiveFile(slug, revision), slug, revision),
			map[string]any{"slug": slug, "archived": true, "currentRevision": revision})
	}
	return nil
}

// moveToArchive renames each note's file to its archived name, and puts
// back the ones it moved when one fails. undo puts them all back.
func moveToArchive(f folder, items []domain.LadoKnowledgeArchived) (undo func(), err error) {
	if err := os.MkdirAll(f.archiveDir(), 0o700); err != nil {
		return nil, err
	}
	var moved []domain.LadoKnowledgeArchived
	undo = func() {
		for _, a := range slices.Backward(moved) {
			_ = os.Rename(f.archivePath(a.Slug, a.Revision), f.notePath(a.Slug))
		}
	}
	for _, a := range items {
		if err := os.Rename(f.notePath(a.Slug), f.archivePath(a.Slug, a.Revision)); err != nil {
			undo()
			return nil, err
		}
		moved = append(moved, a)
	}
	return undo, nil
}

// commitArchiveLocked adds the archived notes to the log, drops the copies
// past retention (purgeArchive) and saves the log. The log is unchanged
// when saving fails. It returns the dropped copies, whose files the caller
// removes once the change is through (removeArchived).
func (s *Service) commitArchiveLocked(f folder, log *archiveLog, add []domain.LadoKnowledgeArchived) ([]domain.LadoKnowledgeArchived, error) {
	next := append(slices.Clone(log.Notes), add...)
	kept, purged := purgeArchive(next, s.now().UTC())
	if err := writeJSON(f.archiveLogPath(), archiveLog{Notes: kept}); err != nil {
		return nil, err
	}
	log.Notes = kept
	return purged, nil
}

// purgeArchive splits the archived copies into those kept and those
// dropped: copies archived more than archiveRetention before now, then the
// oldest beyond archiveMaxNotes.
func purgeArchive(notes []domain.LadoKnowledgeArchived, now time.Time) (kept, purged []domain.LadoKnowledgeArchived) {
	cutoff := now.Add(-archiveRetention)
	for _, a := range notes {
		if a.ArchivedAt.Before(cutoff) {
			purged = append(purged, a)
		} else {
			kept = append(kept, a)
		}
	}
	if over := len(kept) - archiveMaxNotes; over > 0 {
		byAge := slices.Clone(kept)
		slices.SortStableFunc(byAge, func(a, b domain.LadoKnowledgeArchived) int { return a.ArchivedAt.Compare(b.ArchivedAt) })
		drop := map[string]bool{}
		for _, a := range byAge[:over] {
			drop[domain.LadoKnowledgeArchiveFile(a.Slug, a.Revision)] = true
			purged = append(purged, a)
		}
		kept = slices.DeleteFunc(kept, func(a domain.LadoKnowledgeArchived) bool {
			return drop[domain.LadoKnowledgeArchiveFile(a.Slug, a.Revision)]
		})
	}
	return kept, purged
}

// removeArchived deletes the files of archived copies the log dropped.
func (s *Service) removeArchived(f folder, purged []domain.LadoKnowledgeArchived) {
	for _, a := range purged {
		if err := os.Remove(f.archivePath(a.Slug, a.Revision)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.log.Warn("LADO could not delete an expired archived note", "dir", string(f), "note", a.Slug, "revision", a.Revision, "err", err)
		}
	}
}

// purgeEvent is the audit event of copies the archive dropped, nil for
// none.
func (s *Service) purgeEvent(projectID domain.ProjectID, purged []domain.LadoKnowledgeArchived) []domain.LadoAuditEvent {
	if len(purged) == 0 {
		return nil
	}
	notes := make([]map[string]any, 0, len(purged))
	for _, a := range purged {
		notes = append(notes, map[string]any{"slug": a.Slug, "revision": a.Revision, "archivedAt": a.ArchivedAt})
	}
	return []domain.LadoAuditEvent{s.event(projectID, actorLADO, AuditArchivePurged, map[string]any{
		"notes": notes, "count": len(purged), "retentionDays": int(archiveRetention / (24 * time.Hour)), "maxNotes": archiveMaxNotes,
	})}
}

// archivedOf is the archive record of a note leaving notes/.
func (s *Service) archivedOf(snap *snapshot, slug, by, reason, supersededBy string) domain.LadoKnowledgeArchived {
	n := readNote(slug, snap.files[slug])
	return domain.LadoKnowledgeArchived{
		Slug: slug, Title: n.Title, Kind: n.Kind, Revision: snap.records[slug].Revision,
		ArchivedAt: s.now().UTC(), ArchivedBy: by, Reason: reason, SupersededBy: supersededBy,
	}
}

// ArchiveInput is one note a session archives.
type ArchiveInput struct {
	SessionID domain.SessionID
	Slug      string
	// BaseRevision is the revision the session read.
	BaseRevision int
	// Reason says why, one paragraph (domain.ValidateLadoKnowledgeArchiveReason).
	Reason string
	// SupersededBy names the note in notes/ that replaces it, if any.
	SupersededBy string
}

// Archive moves a note to the archive for a session, under the rules of
// Write: the session's identity (a plan critic gets
// LADO_KNOWLEDGE_READ_ONLY), the base revision (LADO_KNOWLEDGE_CHANGED with
// currentRevision) and no change to a file LADO cannot read. The note
// leaves notes/, notes.json, the index and the note count; its last content
// stays in archive/<slug>.r<revision>.md.
func (s *Service) Archive(ctx context.Context, in ArchiveInput) (domain.LadoKnowledgeArchived, error) {
	if !domain.ValidLadoKnowledgeSlug(in.Slug) {
		return domain.LadoKnowledgeArchived{}, apierr.Invalid(CodeInvalidNote,
			"A note's slug is 1 to 64 of a-z, 0-9 and '-', starting with a letter or digit.", map[string]any{"field": "slug"})
	}
	if in.BaseRevision < 1 {
		return domain.LadoKnowledgeArchived{}, apierr.Invalid(CodeInvalidNote, "baseRevision is the note's revision, 1 or more.", map[string]any{"field": "baseRevision"})
	}
	if in.SupersededBy != "" && (!domain.ValidLadoKnowledgeSlug(in.SupersededBy) || in.SupersededBy == in.Slug) {
		return domain.LadoKnowledgeArchived{}, apierr.Invalid(CodeInvalidNote,
			"supersededBy is the slug of another note.", map[string]any{"field": "supersededBy"})
	}
	reason, err := domain.ValidateLadoKnowledgeArchiveReason(in.Reason)
	if err != nil {
		return domain.LadoKnowledgeArchived{}, noteInvalid(err)
	}
	rec, p, err := s.writer(ctx, in.SessionID)
	if err != nil {
		return domain.LadoKnowledgeArchived{}, err
	}
	cur := s.identity(ctx, p)
	projectID := domain.ProjectID(p.ID)
	f := s.folder(projectID)
	unlock := s.lock(projectID)
	archived, events, err := gardenGuarded(s, f, gardenerOf(rec), 1,
		func() (domain.LadoKnowledgeArchived, []domain.LadoAuditEvent, error) {
			return s.archiveNoteLocked(f, cur, in, reason)
		},
		func(domain.LadoKnowledgeArchived) []GardenChange { return one(in.Slug, domain.LadoGardenArchive) })
	unlock()
	s.audit(ctx, events...)
	if err != nil {
		return domain.LadoKnowledgeArchived{}, err
	}
	s.audit(ctx, s.event(projectID, "session:"+string(in.SessionID), AuditArchived, map[string]any{
		"slug": archived.Slug, "revision": archived.Revision, "sessionId": string(in.SessionID),
		"reason": archived.Reason, "supersededBy": archived.SupersededBy,
	}))
	return archived, nil
}

func (s *Service) archiveNoteLocked(f folder, cur Owner, in ArchiveInput, reason string) (domain.LadoKnowledgeArchived, []domain.LadoAuditEvent, error) {
	snap, events, err := s.openLocked(f, cur)
	if err != nil {
		return domain.LadoKnowledgeArchived{}, events, err
	}
	if why, ok := snap.unreadable[in.Slug]; ok {
		return domain.LadoKnowledgeArchived{}, events, unreadableError(in.Slug, why)
	}
	prev, ok := snap.records[in.Slug]
	if !ok || prev.Revision != in.BaseRevision {
		return domain.LadoKnowledgeArchived{}, events, changedError(in.Slug, prev.Revision)
	}
	if in.SupersededBy != "" {
		if _, ok := snap.files[in.SupersededBy]; !ok {
			return domain.LadoKnowledgeArchived{}, events, apierr.Invalid(CodeInvalidNote,
				"supersededBy names no note LADO can read in notes/.", map[string]any{"field": "supersededBy", "slug": in.SupersededBy})
		}
	}
	log, err := s.archiveLocked(f, &snap)
	if err != nil {
		return domain.LadoKnowledgeArchived{}, events, err
	}
	if err := freeLocked(f, log, in.Slug, prev.Revision); err != nil {
		return domain.LadoKnowledgeArchived{}, events, err
	}
	archived := s.archivedOf(&snap, in.Slug, string(in.SessionID), reason, in.SupersededBy)
	purged, err := s.archiveAndSaveLocked(f, &snap, log, []domain.LadoKnowledgeArchived{archived}, nil)
	events = append(events, s.purgeEvent(cur.ProjectID, purged)...)
	if err != nil {
		return domain.LadoKnowledgeArchived{}, events, err
	}
	return archived, events, nil
}

// archiveAndSaveLocked moves the notes to the archive, records them and
// saves the folder. Until the archive log is saved, a failure puts every
// moved file back and runs undo, which reverses what the caller already
// wrote; after it, the folder's next read settles the records.
func (s *Service) archiveAndSaveLocked(f folder, snap *snapshot, log *archiveLog, items []domain.LadoKnowledgeArchived, undo func()) ([]domain.LadoKnowledgeArchived, error) {
	if undo == nil {
		undo = func() {}
	}
	putBack, err := moveToArchive(f, items)
	if err != nil {
		undo()
		s.log.Warn("LADO could not move a note to the archive", "dir", string(f), "err", err)
		return nil, apierr.Internal(CodeFailed, "LADO could not move the note to the archive")
	}
	purged, err := s.commitArchiveLocked(f, log, items)
	if err != nil {
		putBack()
		undo()
		s.log.Warn("LADO could not save the knowledge archive", "dir", string(f), "err", err)
		return nil, apierr.Internal(CodeFailed, "LADO could not record the archive")
	}
	s.removeArchived(f, purged)
	for _, a := range items {
		delete(snap.records, a.Slug)
		delete(snap.files, a.Slug)
	}
	if err := s.saveLocked(f, *snap); err != nil {
		s.log.Warn("LADO archived notes but could not save the records", "dir", string(f), "err", err)
		return purged, apierr.Internal(CodeFailed, "LADO could not record the change")
	}
	return purged, nil
}

// RestoreInput is an archived note a session brings back.
type RestoreInput struct {
	SessionID domain.SessionID
	Slug      string
	// BaseRevision is the revision the note was archived at.
	BaseRevision int
}

// Restore brings an archived note back to notes/ for a session, under the
// rules of Write. BaseRevision names the archived copy; one the archive
// does not hold is LADO_KNOWLEDGE_CHANGED with the latest archived
// revision. A slug notes/ holds is LADO_KNOWLEDGE_EXISTS, a project at
// domain.LadoKnowledgeMaxNotes is refused. The note comes back as the
// revision after the archived one (after the latest archived copy of the
// slug, when there are several), by the session.
func (s *Service) Restore(ctx context.Context, in RestoreInput) (domain.LadoKnowledgeEntry, error) {
	if err := checkRestore(in.Slug, in.BaseRevision); err != nil {
		return domain.LadoKnowledgeEntry{}, err
	}
	rec, p, err := s.writer(ctx, in.SessionID)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, err
	}
	return s.restore(ctx, p, gardenerOf(rec), in.Slug, in.BaseRevision, string(in.SessionID), "session:"+string(in.SessionID))
}

// OwnerRestore brings an archived note back for the owner in the app, the
// same way as Restore, with author and audit actor "api". The project need
// not be in LADO mode.
func (s *Service) OwnerRestore(ctx context.Context, projectID domain.ProjectID, slug string, revision int) (domain.LadoKnowledgeEntry, error) {
	if err := checkRestore(slug, revision); err != nil {
		return domain.LadoKnowledgeEntry{}, err
	}
	p, err := s.project(ctx, projectID)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, err
	}
	return s.restore(ctx, p, nil, slug, revision, "api", "api")
}

func checkRestore(slug string, revision int) error {
	if !domain.ValidLadoKnowledgeSlug(slug) {
		return apierr.Invalid(CodeInvalidNote,
			"A note's slug is 1 to 64 of a-z, 0-9 and '-', starting with a letter or digit.", map[string]any{"field": "slug"})
	}
	if revision < 1 {
		return apierr.Invalid(CodeInvalidNote, "baseRevision is the revision the note was archived at, 1 or more.", map[string]any{"field": "baseRevision"})
	}
	return nil
}

func (s *Service) restore(ctx context.Context, p domain.ProjectRecord, g *gardenerRef, slug string, revision int, author, actor string) (domain.LadoKnowledgeEntry, error) {
	cur := s.identity(ctx, p)
	projectID := domain.ProjectID(p.ID)
	f := s.folder(projectID)
	unlock := s.lock(projectID)
	entry, events, err := gardenGuarded(s, f, g, 1,
		func() (domain.LadoKnowledgeEntry, []domain.LadoAuditEvent, error) {
			return s.restoreLocked(f, cur, slug, revision, author)
		},
		func(domain.LadoKnowledgeEntry) []GardenChange { return one(slug, domain.LadoGardenRestore) })
	unlock()
	s.audit(ctx, events...)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, err
	}
	payload := map[string]any{"slug": slug, "fromRevision": revision, "revision": entry.Revision}
	if strings.HasPrefix(actor, "session:") {
		payload["sessionId"] = author
	}
	s.audit(ctx, s.event(projectID, actor, AuditRestored, payload))
	if note, ok := s.readNoteFile(projectID, slug); ok {
		if states, ok := s.states(ctx, p, map[string][]domain.LadoKnowledgeSource{slug: note.Sources}); ok {
			entry.State = states[slug]
		}
	}
	return entry, nil
}

func (s *Service) restoreLocked(f folder, cur Owner, slug string, revision int, author string) (domain.LadoKnowledgeEntry, []domain.LadoAuditEvent, error) {
	snap, events, err := s.openLocked(f, cur)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, events, err
	}
	log, err := s.archiveLocked(f, &snap)
	if err != nil {
		return domain.LadoKnowledgeEntry{}, events, err
	}
	i := log.find(slug, revision)
	if i < 0 {
		last := log.lastRevision(slug)
		return domain.LadoKnowledgeEntry{}, events, apierr.Conflict(CodeChanged,
			fmt.Sprintf("The archive holds no copy of %s at revision %d; its latest archived revision is %d. List the archive again.", slug, revision, last),
			map[string]any{"currentRevision": last, "slug": slug})
	}
	if why, ok := snap.unreadable[slug]; ok {
		return domain.LadoKnowledgeEntry{}, events, unreadableError(slug, why)
	}
	if rec, ok := snap.records[slug]; ok {
		return domain.LadoKnowledgeEntry{}, events, apierr.Conflict(CodeExists,
			fmt.Sprintf("notes/ holds note %s at revision %d. Merge the archived copy into it, or archive it first.", slug, rec.Revision),
			map[string]any{"currentRevision": rec.Revision, "slug": slug})
	}
	if snap.count() >= domain.LadoKnowledgeMaxNotes {
		return domain.LadoKnowledgeEntry{}, events, apierr.Invalid(CodeInvalidNote,
			"The project has the most notes LADO keeps. Merge or archive notes before restoring one.", map[string]any{"limit": domain.LadoKnowledgeMaxNotes})
	}
	archivedPath := f.archivePath(slug, revision)
	old, err := readRegular(archivedPath, maxReadBytes)
	if err != nil {
		s.log.Warn("LADO could not read an archived note", "dir", string(f), "note", slug, "revision", revision, "err", err)
		return domain.LadoKnowledgeEntry{}, events, apierr.Internal(CodeFailed,
			fmt.Sprintf("LADO could not read archive/%s.", domain.LadoKnowledgeArchiveFile(slug, revision)))
	}
	now := s.now().UTC()
	rec := noteRecord{Revision: log.lastRevision(slug) + 1, Author: author, Updated: now}
	data := old
	note := readNote(slug, old)
	if parsed, err := domain.ParseLadoKnowledgeNote(slug, old); err == nil {
		// A note LADO wrote: its front matter shows the new revision.
		parsed.Revision, parsed.Updated, parsed.Author = rec.Revision, now, author
		data, note = domain.RenderLadoKnowledgeNote(parsed), parsed
	}
	if err := writeAtomic(f.notePath(slug), data); err != nil {
		return domain.LadoKnowledgeEntry{}, events, apierr.Internal(CodeFailed, "LADO could not write the note")
	}
	rec.SHA256 = sha256Hex(data)
	entries := slices.Delete(slices.Clone(log.Notes), i, i+1)
	if err := writeJSON(f.archiveLogPath(), archiveLog{Notes: entries}); err != nil {
		_ = os.Remove(f.notePath(slug))
		s.log.Warn("LADO could not save the knowledge archive", "dir", string(f), "err", err)
		return domain.LadoKnowledgeEntry{}, events, apierr.Internal(CodeFailed, "LADO could not record the restore")
	}
	log.Notes = entries
	if err := os.Remove(archivedPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.log.Warn("LADO restored a note but could not delete its archived copy", "dir", string(f), "note", slug, "err", err)
	}
	snap.records[slug], snap.files[slug] = rec, data
	if err := s.saveLocked(f, snap); err != nil {
		s.log.Warn("LADO restored a note but could not save its record", "dir", string(f), "note", slug, "err", err)
		return domain.LadoKnowledgeEntry{}, events, apierr.Internal(CodeFailed, "LADO could not record the note")
	}
	return entryOf(note, rec), events, nil
}

// readNoteFile reads a note from notes/ without the lock, for its sources
// after a change; ok is false when it does not parse.
func (s *Service) readNoteFile(projectID domain.ProjectID, slug string) (domain.LadoKnowledgeNote, bool) {
	data, err := readRegular(s.folder(projectID).notePath(slug), maxReadBytes)
	if err != nil {
		return domain.LadoKnowledgeNote{}, false
	}
	n, err := domain.ParseLadoKnowledgeNote(slug, data)
	return n, err == nil
}

// Archived lists a project's archived notes, latest first. A folder of
// another repository lists none.
func (s *Service) Archived(ctx context.Context, projectID domain.ProjectID) ([]domain.LadoKnowledgeArchived, error) {
	p, err := s.project(ctx, projectID)
	if err != nil {
		return nil, err
	}
	f := s.folder(projectID)
	owner, err := readOwner(f)
	if err != nil {
		return nil, apierr.Internal(CodeFailed, "LADO could not read the knowledge folder's owner")
	}
	if owner != nil && foreign(owner, s.identity(ctx, p)) {
		return nil, nil
	}
	unlock := s.lock(projectID)
	log := &archiveLog{}
	_, err = readJSONLimit(f.archiveLogPath(), log, archiveMaxReadBytes)
	unlock()
	if err != nil {
		s.log.Warn("LADO could not read the knowledge archive", "project", projectID, "err", err)
		return nil, apierr.Internal(CodeFailed, "LADO could not read the knowledge archive")
	}
	out := slices.Clone(log.Notes)
	slices.SortStableFunc(out, func(a, b domain.LadoKnowledgeArchived) int {
		if c := b.ArchivedAt.Compare(a.ArchivedAt); c != 0 {
			return c
		}
		if c := strings.Compare(a.Slug, b.Slug); c != 0 {
			return c
		}
		return b.Revision - a.Revision
	})
	return out, nil
}
