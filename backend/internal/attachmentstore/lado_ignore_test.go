package attachmentstore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The directory a long batch lands in ignores itself, and a .gitignore the
// repository keeps there is left alone.
func TestFitAgentTextIgnoresItsDirectory(t *testing.T) {
	long := strings.Repeat("a", AgentTextLimit+1)
	for _, own := range []string{"", "!keep.md\n"} {
		s, workspace := New(t.TempDir()), t.TempDir()
		ignore := filepath.Join(workspace, filepath.FromSlash(WorkspaceDir), ".gitignore")
		want := "*\n"
		if own != "" {
			want = own
			if err := os.MkdirAll(filepath.Dir(ignore), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(ignore, []byte(own), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.FitAgentText(context.Background(), "s1", workspace, long, []string{long}, AgentTextLimit); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(ignore); err != nil || string(got) != want {
			t.Fatalf(".gitignore = %q, %v; want %q", got, err, want)
		}
	}
	// Text that fits writes nothing.
	workspace := t.TempDir()
	if _, err := New(t.TempDir()).FitAgentText(context.Background(), "s1", workspace, "short", []string{"short"}, AgentTextLimit); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(workspace, ".ao")); !os.IsNotExist(err) {
		t.Fatalf("a short text made .ao: %v", err)
	}
}
