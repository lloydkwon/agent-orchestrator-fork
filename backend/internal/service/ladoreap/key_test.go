package ladoreap

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

func TestLoadInstallKeyIsStableAndMarkable(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadInstallKey(dir)
	if err != nil {
		t.Fatalf("LoadInstallKey: %v", err)
	}
	if len(first) != installKeyLen {
		t.Fatalf("key %q has length %d, want %d", first, len(first), installKeyLen)
	}
	second, err := LoadInstallKey(dir)
	if err != nil || second != first {
		t.Fatalf("second load = %q, %v; want %q", second, err, first)
	}
	// The key must make a mark the parser gives back whole.
	key, id, ok := domain.ParseLadoOwnerMark(domain.LadoOwnerMark(first, "sess-1"))
	if !ok || key != first || id != "sess-1" {
		t.Fatalf("mark round trip = %q, %q, %v", key, id, ok)
	}
	info, err := os.Stat(filepath.Join(dir, "lado", installIDFile))
	if err != nil {
		t.Fatalf("id file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("id file mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestLoadInstallKeyDiffersPerDataFolderAndID(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	ka, err := LoadInstallKey(a)
	if err != nil {
		t.Fatal(err)
	}
	kb, err := LoadInstallKey(b)
	if err != nil {
		t.Fatal(err)
	}
	if ka == kb {
		t.Fatal("two data folders share a key")
	}

	// A copy of a data folder keeps the id but not the path.
	c := t.TempDir()
	if err := os.MkdirAll(filepath.Join(c, "lado"), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(a, "lado", installIDFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c, "lado", installIDFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	kc, err := LoadInstallKey(c)
	if err != nil {
		t.Fatal(err)
	}
	if kc == ka {
		t.Fatal("a copied data folder kept the original key")
	}

	// A new id makes a new key.
	if err := os.Remove(filepath.Join(a, "lado", installIDFile)); err != nil {
		t.Fatal(err)
	}
	ka2, err := LoadInstallKey(a)
	if err != nil {
		t.Fatal(err)
	}
	if ka2 == ka {
		t.Fatal("a new installation id kept the old key")
	}
}

func TestLoadInstallKeyRejectsABrokenFile(t *testing.T) {
	for name, content := range map[string]string{"empty": "", "short": "abc\n", "not hex": "zz" + string(make([]byte, 30))} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, "lado"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "lado", installIDFile), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if key, err := LoadInstallKey(dir); err == nil {
				t.Fatalf("LoadInstallKey = %q, want an error", key)
			}
		})
	}
	if _, err := LoadInstallKey("  "); err == nil {
		t.Fatal("LoadInstallKey without a folder succeeded")
	}
}

func TestLoadInstallKeyRaceAgreesOnOneKey(t *testing.T) {
	dir := t.TempDir()
	const n = 8
	keys := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			keys[i], errs[i] = LoadInstallKey(dir)
		}(i)
	}
	wg.Wait()
	for i := 0; i < n; i++ {
		if errs[i] != nil || keys[i] != keys[0] {
			t.Fatalf("load %d = %q, %v; load 0 = %q", i, keys[i], errs[i], keys[0])
		}
	}
	left, err := filepath.Glob(filepath.Join(dir, "lado", installIDFile+".*"))
	if err != nil || len(left) != 0 {
		t.Fatalf("temporary files left: %v %v", left, err)
	}
}
