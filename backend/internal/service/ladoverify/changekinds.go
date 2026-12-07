package ladoverify

// LADO fork: the files a person reads (#96). The plan review patterns of the
// dispatch settings tie paths to change kinds (domain.LadoChangeKinds); the
// optional change_kinds item lists the head's changed paths of each kind and
// asks the developer to confirm a kind the plan's change_kinds does not
// declare. Deleting data shows in no path, so data_deletion is not read
// here (D4). The patterns are read each time the item is computed, so a
// change of the settings takes effect from the next record (D3).

import (
	"context"
	"fmt"
	"slices"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// ChangeKindsInput is what the change_kinds item reads.
type ChangeKindsInput struct {
	// Changed are the changed paths as the paths item reads them (PathsInput.
	// Changed): relative to the project root, with the repository's folder
	// before them in a workspace project.
	Changed []string
	// Patterns are the plan review patterns (LadoPlanReviewSettings.Patterns),
	// by change kind.
	Patterns map[string][]string
	// Declared are the plan's change_kinds.
	Declared []string
	// DBUnplanned says the record's db_changes item needs confirming as
	// db_change_unplanned: that item asks about db_schema already (D5).
	DBUnplanned bool
}

// EvaluateChangeKinds computes the change_kinds item, false when no changed
// path matches a pattern of a kind. Paths match as the plan review matches
// them (MatchPath, with case), sorted and listed once; each kind keeps its
// first domain.LadoChangeKindFilesMax and counts them all. A kind the plan
// does not declare needs confirming as change_kind_unplanned, but for a
// db_schema the db_changes item asks about.
func EvaluateChangeKinds(in ChangeKindsInput) (domain.LadoVerifyItem, bool, error) {
	changed := slices.Clone(in.Changed)
	slices.Sort(changed)
	changed = slices.Compact(changed)
	var details domain.LadoChangeKindsDetails
	for _, kind := range domain.LadoChangeKinds {
		if kind == domain.LadoChangeDataDeletion {
			continue
		}
		files := matchingPaths(changed, in.Patterns[kind])
		if len(files) == 0 {
			continue
		}
		planned := slices.Contains(in.Declared, kind)
		details.Kinds = append(details.Kinds, domain.LadoChangeKindFiles{
			Kind:    kind,
			Files:   files[:min(len(files), domain.LadoChangeKindFilesMax)],
			Count:   len(files),
			Planned: planned,
		})
		if !planned && (kind != domain.LadoChangeDBSchema || !in.DBUnplanned) {
			details.Unplanned = append(details.Unplanned, kind)
		}
	}
	if len(details.Kinds) == 0 {
		return domain.LadoVerifyItem{}, false, nil
	}
	outcome, code := domain.LadoVerifyPass, ""
	if len(details.Unplanned) > 0 {
		outcome, code = domain.LadoVerifyConfirm, domain.LadoCodeChangeKindUnplanned
	}
	item, err := domain.NewLadoVerifyItem(domain.LadoVerifyChangeKinds, outcome, code, details)
	if err != nil {
		return domain.LadoVerifyItem{}, false, fmt.Errorf("build the change_kinds item: %w", err)
	}
	return item, true, nil
}

// matchingPaths returns the sorted paths any of patterns matches.
func matchingPaths(sorted, patterns []string) []string {
	var files []string
	for _, p := range sorted {
		if slices.ContainsFunc(patterns, func(pattern string) bool { return MatchPath(pattern, p) }) {
			files = append(files, p)
		}
	}
	return files
}

// changeKindsItem computes the head's change_kinds item from the changed
// paths the paths item read and the record's items before it. It is false
// when there are no paths, as when that read failed (the paths item then
// waits, so the record cannot be approved before this item is computed), and
// when no path matches a kind. Patterns LADO cannot read make the item wait
// as verifying, so a head is not approved without it.
func (s *Service) changeKindsItem(ctx context.Context, in headInputs, changed []string, items []domain.LadoVerifyItem) (domain.LadoVerifyItem, bool) {
	if len(changed) == 0 {
		return domain.LadoVerifyItem{}, false
	}
	settings, err := s.deps.Store.LadoDispatchSettings(ctx)
	if err != nil {
		s.deps.Log.Warn("LADO could not read the plan review patterns; the change_kinds item waits", "session", in.exec.SessionID, "head", in.head, "err", err)
		return verifyingItem(domain.LadoVerifyChangeKinds), true
	}
	item, ok, err := EvaluateChangeKinds(ChangeKindsInput{
		Changed:     changed,
		Patterns:    settings.PlanReview.Patterns,
		Declared:    in.plan.ChangeKinds,
		DBUnplanned: dbChangeUnplanned(items),
	})
	if err != nil {
		s.deps.Log.Warn("LADO could not compute the change_kinds item; it waits", "session", in.exec.SessionID, "head", in.head, "err", err)
		return verifyingItem(domain.LadoVerifyChangeKinds), true
	}
	return item, ok
}

// dbChangeUnplanned reports whether items hold a db_changes item that needs
// confirming as db_change_unplanned.
func dbChangeUnplanned(items []domain.LadoVerifyItem) bool {
	return slices.ContainsFunc(items, func(item domain.LadoVerifyItem) bool {
		return item.Kind == domain.LadoVerifyDBChanges && item.Outcome == domain.LadoVerifyConfirm && item.Code == domain.LadoCodeDBChangeUnplanned
	})
}
