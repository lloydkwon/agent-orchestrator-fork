package ladoverify

// LADO fork, agent-orchestrator-fork#22: the CI evidence of a head without
// checks. A head no CI check was recorded for passed required_checks as
// none_reported whenever the base branch's rules named no check, even when
// the repository runs CI and its runs ended with GitHub's startup_failure
// before any check. LADO now looks whether the repository runs CI: the CI
// configuration files at the head, and the CI runs the host reports for it.

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

const (
	// ciRunsTTL is how long LADO keeps a read of a head's CI runs, and how
	// long it leaves a head before asking its host again after a failed
	// read. ciRunsKeep is how long the runs of a read that worked stand
	// through failed reads, and how long an entry LADO no longer asks about
	// stays.
	ciRunsTTL  = time.Minute
	ciRunsKeep = 10 * time.Minute
	// ciRunsTimeout bounds one read of a head's CI runs.
	ciRunsTimeout = 20 * time.Second
)

// GitHub Actions reads the workflows of a commit from this folder, not from
// its subfolders; GitLab reads its pipeline from this file at the root.
const (
	githubWorkflowsDir = ".github/workflows/"
	gitlabCIFile       = ".gitlab-ci.yml"
)

// ciRuns keeps the reads of heads' CI runs, by repository and head.
type ciRuns struct {
	mu      sync.Mutex
	entries map[string]ciRunsEntry
}

// ciRunsEntry is the last read of one head's CI runs: the runs of the last
// read that worked and when it did, nil before one did, and when LADO last
// asked.
type ciRunsEntry struct {
	runs   []domain.LadoCIRun
	goodAt time.Time
	readAt time.Time
}

// ciEvidence reads what says the head's repository runs CI. Without the
// head, it is errHeadUnavailable.
func (s *Service) ciEvidence(ctx context.Context, in headInputs) (CIEvidence, error) {
	if in.headMissing {
		return CIEvidence{}, errHeadUnavailable
	}
	config, err := CIConfigFiles(ctx, s.deps.Git, in.dir, in.head, in.repo.Provider)
	if err != nil {
		return CIEvidence{}, fmt.Errorf("read the head's CI configuration: %w", err)
	}
	return CIEvidence{Config: config, Runs: s.headCIRuns(ctx, in.repo, in.head)}, nil
}

// CIConfigFiles returns the CI configuration files at head that the
// repository's host reads: on GitHub the .yml and .yaml files of
// .github/workflows, on GitLab .gitlab-ci.yml. Another host reads none.
func CIConfigFiles(ctx context.Context, git Git, dir, head string, provider domain.TrackerProvider) ([]string, error) {
	switch provider {
	case domain.TrackerProviderGitHub:
		files, err := git.TreeFiles(ctx, dir, head, githubWorkflowsDir)
		if err != nil {
			return nil, err
		}
		var workflows []string
		for _, file := range files {
			if ext := strings.ToLower(path.Ext(file)); path.Dir(file)+"/" == githubWorkflowsDir && (ext == ".yml" || ext == ".yaml") {
				workflows = append(workflows, file)
			}
		}
		return workflows, nil
	case domain.TrackerProviderGitLab:
		files, err := git.TreeFiles(ctx, dir, head, gitlabCIFile)
		if err != nil {
			return nil, err
		}
		var config []string
		for _, file := range files {
			if file == gitlabCIFile {
				config = append(config, file)
			}
		}
		return config, nil
	default:
		return nil, nil
	}
}

// headCIRuns returns the CI runs the host reports for head on repo: the
// last read while it is younger than ciRunsTTL, else a new one. When a read
// fails, the runs of the last read that worked stand for ciRunsKeep, nil
// without one, and LADO asks again after ciRunsTTL.
func (s *Service) headCIRuns(ctx context.Context, repo domain.TrackerRepo, head string) []domain.LadoCIRun {
	key := statusRepoKey(repo) + "@" + strings.ToLower(head)
	now := s.now()
	s.ci.mu.Lock()
	entry, ok := s.ci.entries[key]
	s.ci.mu.Unlock()
	if ok && now.Sub(entry.readAt) < ciRunsTTL {
		return entry.runs
	}
	runs, err := s.readCIRuns(ctx, repo, head)
	switch {
	case err == nil:
		entry = ciRunsEntry{runs: runs, goodAt: now}
	case errors.Is(err, ports.ErrLadoUnsupported):
		s.deps.Log.Debug("LADO cannot read the CI runs of this host", "repo", domain.LadoRepoRef(repo), "head", head)
	default:
		s.deps.Log.Warn("LADO could not read a head's CI runs; it keeps its last read, if recent", "repo", domain.LadoRepoRef(repo), "head", head, "err", err)
	}
	if err != nil && now.Sub(entry.goodAt) >= ciRunsKeep {
		entry.runs = nil
	}
	entry.readAt = now
	s.ci.mu.Lock()
	defer s.ci.mu.Unlock()
	if s.ci.entries == nil {
		s.ci.entries = map[string]ciRunsEntry{}
	}
	for other, old := range s.ci.entries {
		if now.Sub(old.readAt) >= ciRunsKeep {
			delete(s.ci.entries, other)
		}
	}
	s.ci.entries[key] = entry
	return entry.runs
}

// readCIRuns asks repo's host for the CI runs of head.
func (s *Service) readCIRuns(ctx context.Context, repo domain.TrackerRepo, head string) ([]domain.LadoCIRun, error) {
	ctx, cancel := context.WithTimeout(ctx, ciRunsTimeout)
	defer cancel()
	client, err := s.deps.Clients.ForRepo(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("reach the host: %w", err)
	}
	return client.HeadCIRuns(ctx, repo, head)
}
