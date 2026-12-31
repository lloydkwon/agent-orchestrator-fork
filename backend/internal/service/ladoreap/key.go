package ladoreap

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// installIDFile holds the random id this installation made once. It lives in
// <data folder>/lado/ and holds nothing secret: the key derived from it only
// tells this installation's marks from another one's.
const installIDFile = "reap-install-id"

// installIDBytes is the length of the random id before hex encoding.
const installIDBytes = 16

// installKeyLen is the length of the hex key a mark carries.
const installKeyLen = 32

// LoadInstallKey reads this installation's key, making the id file on the
// first call. The key is a hash of that id and the data folder's absolute
// path, so an isolated daemon and a copy of the data folder each get their
// own key, and their workers' marks never match this installation's.
// Only this package reads and writes the file.
func LoadInstallKey(dataDir string) (string, error) {
	if strings.TrimSpace(dataDir) == "" {
		return "", errors.New("LADO reap: no data folder")
	}
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return "", errors.Errorf("LADO reap: data folder path: %w", err)
	}
	dir := filepath.Join(abs, "lado")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", errors.Errorf("LADO reap: make %s: %w", dir, err)
	}
	path := filepath.Join(dir, installIDFile)
	id, err := readInstallID(path)
	if errors.Is(err, os.ErrNotExist) {
		id, err = createInstallID(dir, path)
	}
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(id + "\n" + abs))
	return hex.EncodeToString(sum[:])[:installKeyLen], nil
}

// readInstallID reads and checks the id file.
func readInstallID(path string) (string, error) {
	data, err := os.ReadFile(path) //nolint:gosec // a fixed name under AO's own data folder.
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		return "", errors.Errorf("LADO reap: read %s: %w", path, err)
	}
	id := strings.TrimSpace(string(data))
	if !validInstallID(id) {
		return "", errors.Errorf("LADO reap: %s does not hold an installation id; remove it to make a new one", path)
	}
	return id, nil
}

// createInstallID writes a new random id to a temporary file and links it to
// path, so a reader never sees a half-written file. When another daemon won
// the race, its id is read instead.
func createInstallID(dir, path string) (string, error) {
	buf := make([]byte, installIDBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", errors.Errorf("LADO reap: random installation id: %w", err)
	}
	id := hex.EncodeToString(buf)
	tmp, err := os.CreateTemp(dir, installIDFile+".*")
	if err != nil {
		return "", errors.Errorf("LADO reap: write installation id: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.WriteString(id + "\n"); err != nil {
		_ = tmp.Close()
		return "", errors.Errorf("LADO reap: write installation id: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", errors.Errorf("LADO reap: write installation id: %w", err)
	}
	if err := os.Link(tmpName, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return readInstallID(path)
		}
		return "", errors.Errorf("LADO reap: save installation id: %w", err)
	}
	return id, nil
}

// validInstallID reports whether id is the hex id createInstallID writes.
func validInstallID(id string) bool {
	if len(id) != 2*installIDBytes {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}
