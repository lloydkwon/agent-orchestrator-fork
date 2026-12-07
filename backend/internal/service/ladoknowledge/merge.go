package ladoknowledge

import (
	"context"
	"os"
	"slices"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

// MergeInput is a merge a session makes: it writes one note and archives
// the notes it replaces.
type MergeInput struct {
	SessionID domain.SessionID
	// Into is the note written; BaseRevision is its revision as the session
	// read it, nil when Into is a new note.
	Into         string
	BaseRevision *int
	// From are the notes archived, each at the revision the session read.
	From []domain.LadoKnowledgeRevisionRef
	// Content is Into's whole note, as for Write.
	Content []byte
}

// MergeResult is what a merge wrote and archived.
type MergeResult struct {
	Note     domain.LadoKnowledgeEntry
	Archived []domain.LadoKnowledgeArchived
}

// Merge writes Into and archives every From note, superseded by Into, in
// one step under the project's lock, with the rules of Write. Every check
// comes first, so a From note at another revision
// (LADO_KNOWLEDGE_CHANGED with its slug and currentRevision) leaves Into
// and every file as they were. A new Into must fit under
// domain.LadoKnowledgeMaxNotes once the From notes are gone. When a file
// cannot be moved or the archive cannot be saved, the files moved and Into
// are put back.
func (s *Service) Merge(ctx context.Context, in MergeInput) (MergeResult, error) {
	if err := domain.ValidateLadoKnowledgeMerge(in.Into, in.From); err != nil {
		return MergeResult{}, noteInvalid(err)
	}
	if in.BaseRevision != nil && *in.BaseRevision < 1 {
		return MergeResult{}, apierr.Invalid(CodeInvalidNote, "baseRevision is a revision, 1 or more; leave it out for a new note.", map[string]any{"field": "baseRevision"})
	}
	if len(in.Content) > domain.LadoKnowledgeNoteMaxBytes {
		return MergeResult{}, apierr.Invalid(CodeInvalidNote, "A note is at most 64 KiB.", map[string]any{"field": "content"})
	}
	rec, p, err := s.writer(ctx, in.SessionID)
	if err != nil {
		return MergeResult{}, err
	}
	note, commit, err := s.prepareNote(ctx, rec, p, in.Into, in.Content)
	if err != nil {
		return MergeResult{}, err
	}
	cur := s.identity(ctx, p)
	projectID := domain.ProjectID(p.ID)
	f := s.folder(projectID)
	unlock := s.lock(projectID)
	res, events, err := gardenGuarded(s, f, gardenerOf(rec), 1+len(in.From),
		func() (MergeResult, []domain.LadoAuditEvent, error) { return s.mergeLocked(f, cur, note, in, commit) },
		func(MergeResult) []GardenChange {
			changes := one(in.Into, domain.LadoGardenUpdate)
			for _, ref := range in.From {
				changes = append(changes, GardenChange{Slug: ref.Slug, Action: domain.LadoGardenMerge, Into: in.Into})
			}
			return changes
		})
	unlock()
	s.audit(ctx, events...)
	if err != nil {
		return MergeResult{}, err
	}
	from := make([]string, 0, len(res.Archived))
	for _, a := range res.Archived {
		from = append(from, domain.LadoKnowledgeRevisionRef{Slug: a.Slug, Revision: a.Revision}.String())
	}
	s.audit(ctx, s.event(projectID, "session:"+string(in.SessionID), AuditMerged, map[string]any{
		"into": in.Into, "revision": res.Note.Revision, "from": from, "sessionId": string(in.SessionID), "kind": string(note.Kind),
	}))
	if states, ok := s.states(ctx, p, map[string][]domain.LadoKnowledgeSource{in.Into: note.Sources}); ok {
		res.Note.State = states[in.Into]
	}
	return res, nil
}

func (s *Service) mergeLocked(f folder, cur Owner, note domain.LadoKnowledgeNote, in MergeInput, commit string) (MergeResult, []domain.LadoAuditEvent, error) {
	snap, events, err := s.openLocked(f, cur)
	if err != nil {
		return MergeResult{}, events, err
	}
	for _, ref := range in.From {
		if why, ok := snap.unreadable[ref.Slug]; ok {
			return MergeResult{}, events, unreadableError(ref.Slug, why)
		}
		if rec, ok := snap.records[ref.Slug]; !ok || rec.Revision != ref.Revision {
			return MergeResult{}, events, changedError(ref.Slug, rec.Revision)
		}
	}
	prev, exists, err := s.targetLocked(f, &snap, in.Into, in.BaseRevision, len(in.From))
	if err != nil {
		return MergeResult{}, events, err
	}
	log, err := s.archiveLocked(f, &snap)
	if err != nil {
		return MergeResult{}, events, err
	}
	session := string(in.SessionID)
	reason := in.Into + " 에 합쳤다."
	items := make([]domain.LadoKnowledgeArchived, 0, len(in.From))
	for _, ref := range in.From {
		if err := freeLocked(f, log, ref.Slug, ref.Revision); err != nil {
			return MergeResult{}, events, err
		}
		items = append(items, s.archivedOf(&snap, ref.Slug, session, reason, in.Into))
	}

	entry, before, err := s.putLocked(f, &snap, note, prev, exists, session, commit)
	if err != nil {
		return MergeResult{}, events, err
	}
	undo := func() {
		var err error
		if before == nil {
			err = os.Remove(f.notePath(in.Into))
		} else {
			err = writeAtomic(f.notePath(in.Into), before)
		}
		if err != nil {
			s.log.Warn("LADO could not undo a merged note", "project", cur.ProjectID, "note", in.Into, "err", err)
		}
	}
	purged, err := s.archiveAndSaveLocked(f, &snap, log, items, undo)
	events = append(events, s.purgeEvent(cur.ProjectID, purged)...)
	if err != nil {
		return MergeResult{}, events, err
	}
	return MergeResult{Note: entry, Archived: items}, events, nil
}

// NotesCreatedByRun lists the notes in notes/ that sessions of one queue
// entry's run created: a note whose createdBy session has a client request
// id ParseLadoRunClientRequestID reads as that entry (a part's every
// attempt, its merge workers, the integration worker, a resolve worker).
// A note such a session only updated is not one of them. Sorted by slug;
// a folder of another repository lists none.
func (s *Service) NotesCreatedByRun(ctx context.Context, projectID domain.ProjectID, entry domain.LadoQueueEntryID) ([]domain.LadoKnowledgeEntry, error) {
	p, err := s.project(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if entry == "" {
		return nil, nil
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
	snap, events, err := s.syncLocked(projectID, f)
	unlock()
	s.audit(ctx, events...)
	if err != nil {
		return nil, apierr.Internal(CodeFailed, "LADO could not read the knowledge folder")
	}
	ofRun := map[string]bool{}
	var out []domain.LadoKnowledgeEntry
	for slug, data := range snap.files {
		rec := snap.records[slug]
		if rec.CreatedBy == "" {
			continue
		}
		mine, seen := ofRun[rec.CreatedBy]
		if !seen {
			sess, ok, err := s.store.GetSession(ctx, domain.SessionID(rec.CreatedBy))
			if err != nil {
				return nil, apierr.Internal(CodeFailed, "LADO could not read the session")
			}
			if ok {
				req, isRun := domain.ParseLadoRunClientRequestID(sess.ClientRequestID)
				mine = isRun && req.Entry == entry
			}
			ofRun[rec.CreatedBy] = mine
		}
		if mine {
			out = append(out, entryOf(readNote(slug, data), rec))
		}
	}
	slices.SortFunc(out, func(a, b domain.LadoKnowledgeEntry) int { return strings.Compare(a.Slug, b.Slug) })
	return out, nil
}
