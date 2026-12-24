package cli

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// Upstream's `ao update` runs the installer of upstream's main branch. The
// layout below is the one that made it run, so this fails if that code returns.
func TestLadoUpdateNeverRunsAProgram(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	release := filepath.Join(home, ".ao", "host", "releases", "20261211000000-1")
	exe := filepath.Join(release, "resources", "daemon", "ao")
	if err := os.MkdirAll(filepath.Dir(exe), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(release, filepath.Join(home, ".ao", "host", "current")); err != nil {
			t.Fatal(err)
		}
	}
	service := filepath.Join(home, ".config", "systemd", "user", "ao-self-hosted.service")
	if err := os.MkdirAll(filepath.Dir(service), 0o750); err != nil {
		t.Fatal(err)
	}
	for _, selfHosted := range []bool{false, true} {
		if selfHosted {
			if err := os.WriteFile(service, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		err := executeWithDeps(Deps{
			Out:        io.Discard,
			Err:        io.Discard,
			Executable: func() (string, error) { return exe, nil },
			CommandOutput: func(_ context.Context, name string, args ...string) ([]byte, error) {
				t.Errorf("ran %s %v", name, args)
				return []byte("0.16.2"), nil
			},
			RunInteractiveCommand: func(_ context.Context, name, _ string, args []string, _ io.Reader, _, _ io.Writer) error {
				t.Errorf("ran %s %v", name, args)
				return nil
			},
		}, []string{"update"})
		if err == nil || !strings.Contains(err.Error(), "AGENTS.md") {
			t.Fatalf("self-hosted=%v: err = %v, want the fork's own instructions", selfHosted, err)
		}
	}
}

// upstreamEndpoint matches the addresses a build downloads itself from and the
// keys it reports to. A link to a page of upstream's repository is not one.
var upstreamEndpoint = regexp.MustCompile(`OrchestratorInc/agent-orchestrator/(?:releases|main/scripts|main/desktop)|repos/OrchestratorInc/agent-orchestrator|phc_[A-Za-z0-9]{8}|ingest\.us\.sentry\.io`)

func TestLadoShipsNoUpstreamUpdateOrTelemetryAddress(t *testing.T) {
	scanned := 0
	for _, root := range []string{filepath.Join("..", "..", "internal"), filepath.Join("..", "..", "pkg"), filepath.Join("..", "..", "cmd")} {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			scanned++
			for n, line := range strings.Split(string(body), "\n") {
				if upstreamEndpoint.MatchString(line) {
					t.Errorf("%s:%d points at upstream: %s", path, n+1, strings.TrimSpace(line))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if scanned < 1000 {
		t.Fatalf("scanned %d Go files; the walk no longer covers the product code", scanned)
	}
	if releaseRepo != "LJY981008/agent-orchestrator-fork" || triageRepo != "LJY981008/agent-orchestrator-fork" {
		t.Fatalf("releaseRepo = %q, triageRepo = %q, want the fork", releaseRepo, triageRepo)
	}
}
