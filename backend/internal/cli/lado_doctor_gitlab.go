package cli

// LADO fork: ao doctor also checks the GitLab tokens LADO stored.

import (
	"context"
	"fmt"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/githubpat"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoconnect"
)

// ladoStoredLabel is the token source doctor names for a LADO stored token.
const ladoStoredLabel = "LADO stored"

// withLadoGitLabTokens adds LADO's stored GitLab tokens
// (<stateDir>/lado/credentials/gitlab-tokens.json) to upstream's checks, after
// the env and glab tokens as the daemon's token chains do. gitlab.com uses a
// stored token only when env and glab have none; every stored self-managed host
// is probed on its own API. A stored token replaces the "no GitLab token found"
// warning, which upstream's first check carries.
func (c *commandContext) withLadoGitLabTokens(ctx context.Context, cfg config.Config, checks []doctorCheck) []doctorCheck {
	creds := ladoconnect.NewCredentials(githubpat.New(cfg.DataDir), cfg.StateDir)
	hosts, storeErr := creds.GitLabHosts(ctx)
	if _, _, err := c.gitlabToken(ctx); err != nil && len(checks) > 0 {
		if stored, ok, _ := creds.Token(ctx, "gitlab.com"); ok {
			checks[0] = c.checkLadoGitLabToken(ctx, c.deps.DoctorGitLabRESTBase, stored, "gitlab.com")
		} else if len(hosts) > 0 {
			checks = checks[1:]
		}
	}
	for _, host := range hosts {
		token, ok, err := creds.Token(ctx, host)
		switch {
		case err != nil:
			checks = append(checks, doctorCheck{Level: doctorWarn, Section: doctorSectionGitLab, Name: "gitlab-token", Message: fmt.Sprintf("could not read the LADO stored token for %s: %v", host, err)})
		case ok:
			checks = append(checks, c.checkLadoGitLabToken(ctx, c.deps.DoctorGitLabHostRESTBase(host), token, host))
		}
	}
	if storeErr != nil {
		checks = append(checks, doctorCheck{Level: doctorWarn, Section: doctorSectionGitLab, Name: "gitlab-token", Message: fmt.Sprintf("could not read LADO's stored GitLab tokens: %v", storeErr)})
	}
	return checks
}

// checkLadoGitLabToken runs upstream's probe with a stored token and names the
// host the token is for.
func (c *commandContext) checkLadoGitLabToken(ctx context.Context, restBase, token, host string) doctorCheck {
	check := c.checkGitLabToken(ctx, gitlabProbe{name: "gitlab-token", host: host, restBase: restBase}, token, ladoStoredLabel, false)
	check.Message += " on " + host
	return check
}
