package pr

// LADO fork (#63): upstream v0.15.8 lands a stack of PRs with one provider
// merge (MergeStack), outside Merge and so outside LADO's merge gate
// (lado_merge_gate.go). Each layer asks the gate as a plain merge does, once
// it was read from its host: a layer of a LADO execution lands only at a head
// the developer approved, into the branch it was approved into, and the PR of
// another session of a project in LADO mode does not land through AO. The
// stack then merges with the method the gate names for its layers.

import (
	"context"
	"fmt"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// ladoStackLayer asks the gate whether the layer fresh, read from its host at
// headSHA, may land, and returns the method the gate names for it, "" when
// the gate has no say. AO's record of the layer is asked about when AO tracks
// it; otherwise the layer as its host reports it.
func (s *ActionService) ladoStackLayer(ctx context.Context, repo ports.SCMRepo, fresh ports.SCMObservation, headSHA string) (ports.SCMMergeMethod, error) {
	if s.ladoMerge.gate.Load() == nil {
		return "", nil
	}
	layer, err := s.ladoStackLayerPR(ctx, repo, fresh, headSHA)
	if err != nil {
		return "", err
	}
	if err := s.ladoMerge.authorize(ctx, layer, headSHA); err != nil {
		return "", err
	}
	if err := s.ladoMerge.authorizeFresh(ctx, layer, fresh.PR, headSHA); err != nil {
		return "", err
	}
	return s.ladoMerge.method(ctx, layer, fresh.PR, headSHA, "")
}

// ladoStackLayerPR is AO's record of the layer fresh when AO tracks it, and
// otherwise the layer as its host reports it.
func (s *ActionService) ladoStackLayerPR(ctx context.Context, repo ports.SCMRepo, fresh ports.SCMObservation, headSHA string) (domain.PullRequest, error) {
	if url := strings.TrimSpace(fresh.PR.URL); url != "" {
		tracked, ok, err := s.store.GetPR(ctx, url)
		if err != nil {
			return domain.PullRequest{}, fmt.Errorf("load pull request: %w", err)
		}
		if ok && tracked.URL == url {
			return tracked, nil
		}
	}
	return domain.PullRequest{
		URL: fresh.PR.URL, Number: fresh.PR.Number, HeadSHA: headSHA, TargetBranch: fresh.PR.TargetBranch,
		Provider: repo.Provider, Host: repo.Host, Repo: repo.Repo,
	}, nil
}

// ladoStackMethod is the method the stack merges with: the one the gate named
// for its layers, else the requested one. Layers the gate names different
// methods for cannot land in one merge.
func ladoStackMethod(requested ports.SCMMergeMethod, named []ports.SCMMergeMethod) (ports.SCMMergeMethod, error) {
	method := ports.SCMMergeMethod("")
	for _, m := range named {
		switch {
		case m == "":
		case method == "":
			method = m
		case m != method:
			return "", fmt.Errorf("%w: LADO merges the layers of this stack with different methods (%s, %s); merge them one at a time", ErrInvalidAction, method, m)
		}
	}
	if method == "" {
		return requested, nil
	}
	return method, nil
}
