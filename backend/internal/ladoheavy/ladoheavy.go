// Package ladoheavy runs the heavy builds and tests of LADO's execution
// workers one turn at a time across the whole computer (docs/LJY-PRD/TDD.md
// §5.13; issue #257 in the LJY981008 fork, #118 here).
//
// `ao lado heavy -- <command>` calls Run, which waits for a turn and then runs
// the command with its standard input, output, signals and exit code passed
// through. At most Policy.MaxRuns turns are held at once. The turns are OS file
// locks under <data dir>/lado/heavy, the same locks datadirlock takes for the
// daemon, so a holder that dies in any way frees its turn, and the daemon may
// stop or restart without losing or wedging one:
//
//	policy.json            {"maxRuns":2}; 0 or a missing file turns waiting off
//	slots/slot-N           the N-th turn's lock file, never removed
//	slots/slot-N.json      who holds slot N: session, command name, pid, start
//	tickets/<time>-<pid>   a waiter's lock file; <time> is 20 digits of Unix ns
//	tickets/<time>-<pid>.json  who waits: session, command name, pid, start
//	waited/<session id>    one "<start ns> <end ns>" line per finished wait
//	errors.log             failures of the turn itself, capped at 1 MiB
//
// Waiters line up by ticket name, so by the time they arrived. Only the oldest
// live ticket may take a free slot; a ticket nobody holds locked is dead once
// it is deadTicketAge old and is removed by whoever meets it first.
//
// The turn never stops a command: when the folder cannot be written or a lock
// fails, Run logs the failure to errors.log (or the command's stderr when even
// that fails) and runs the command without a turn.
//
// Heavy decides which commands need a turn. Board lets the daemon see how
// long each session waited.
package ladoheavy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

const (
	policyFile    = "policy.json"
	slotsDir      = "slots"
	ticketsDir    = "tickets"
	waitedDir     = "waited"
	errorsLogFile = "errors.log"

	// errorsLogMax caps errors.log; a write that would pass it starts the
	// file over.
	errorsLogMax = 1 << 20
	// maxSlots bounds the slot files Run looks at, whatever policy.json says.
	maxSlots = 64
)

// Dir is the folder that holds the turns of the daemon whose data dir is
// dataDir.
func Dir(dataDir string) string {
	return filepath.Join(dataDir, "lado", "heavy")
}

// Policy is the computer-wide limit the daemon writes for Run to read.
type Policy struct {
	// MaxRuns is how many heavy runs may hold a turn at once; 0 turns the
	// waiting off and commands run at once.
	MaxRuns int `json:"maxRuns"`
}

// ReadPolicy reads policy.json. A missing file returns an error wrapping
// fs.ErrNotExist, which callers treat as "off".
func ReadPolicy(dataDir string) (Policy, error) {
	path := filepath.Join(Dir(dataDir), policyFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return Policy{}, errors.Errorf("lado heavy: read policy: %w", err)
	}
	var p Policy
	if err := json.Unmarshal(data, &p); err != nil {
		return Policy{}, errors.Errorf("lado heavy: parse policy %s: %w", path, err)
	}
	if p.MaxRuns < 0 {
		return Policy{}, errors.Errorf("lado heavy: policy %s: maxRuns %d is negative", path, p.MaxRuns)
	}
	return p, nil
}

// WritePolicy writes policy.json through a temporary file and a rename, so a
// reader never sees half a file. It writes nothing when the file already
// holds the same policy, so the daemon may call it every watch round.
func WritePolicy(dataDir string, p Policy) error {
	if p.MaxRuns < 0 {
		return errors.Errorf("lado heavy: maxRuns %d is negative", p.MaxRuns)
	}
	data, err := json.Marshal(p)
	if err != nil {
		return errors.Errorf("lado heavy: encode policy: %w", err)
	}
	dir := Dir(dataDir)
	path := filepath.Join(dir, policyFile)
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return errors.Errorf("lado heavy: create %s: %w", dir, err)
	}
	return writeFileAtomic(path, data)
}

// writeFileAtomic replaces path with data through a temporary file in the
// same folder.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return errors.Errorf("lado heavy: write %s: %w", path, err)
	}
	name := tmp.Name()
	_, writeErr := tmp.Write(data)
	closeErr := tmp.Close()
	if writeErr == nil {
		writeErr = closeErr
	}
	if writeErr == nil {
		writeErr = os.Rename(name, path)
	}
	if writeErr != nil {
		_ = os.Remove(name)
		return errors.Errorf("lado heavy: write %s: %w", path, writeErr)
	}
	return nil
}

// holder is the content of a ticket's or a slot's .json file. It names the
// command by commandName only: arguments may carry secrets.
type holder struct {
	Session string    `json:"session,omitempty"`
	Command string    `json:"command"`
	PID     int       `json:"pid"`
	Since   time.Time `json:"since"`
}

func readHolder(path string) (holder, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return holder{}, err
	}
	var h holder
	if err := json.Unmarshal(data, &h); err != nil {
		return holder{}, errors.Errorf("lado heavy: parse %s: %w", path, err)
	}
	return h, nil
}

func writeHolder(path string, h holder) error {
	data, err := json.Marshal(h)
	if err != nil {
		return errors.Errorf("lado heavy: encode %s: %w", path, err)
	}
	return writeFileAtomic(path, data)
}

// commandName keeps at most three words of argv for others to read: the
// program's base name and the words before its first option. It stops at an
// option, since the word after one may be its value, and at a word with "=",
// whitespace or a quote, since an assignment or a script may hold a secret.
func commandName(argv []string) string {
	words := make([]string, 0, 3)
	for i, word := range argv {
		if len(words) == 3 {
			break
		}
		if i == 0 {
			word = baseName(word)
		}
		if word == "" || strings.HasPrefix(word, "-") || strings.ContainsAny(word, "= \t\r\n'\"`") {
			break
		}
		if len(word) > 40 {
			word = word[:40]
		}
		words = append(words, word)
	}
	return strings.Join(words, " ")
}

// baseName is a program's file name, cutting both / and \ so a Windows path
// reads the same on every OS.
func baseName(program string) string {
	if i := strings.LastIndexAny(program, `/\`); i >= 0 {
		return program[i+1:]
	}
	return program
}

// logFailure appends one line to errors.log, starting the file over when it
// would pass errorsLogMax. It reports whether the line was written, so the
// caller can fall back to stderr.
func logFailure(dataDir, session string, failure error) bool {
	dir := Dir(dataDir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return false
	}
	line := fmt.Sprintf("%s pid=%d session=%s %s\n",
		time.Now().UTC().Format(time.RFC3339), os.Getpid(), session, oneLine(failure.Error()))
	path := filepath.Join(dir, errorsLogFile)
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
	if info, err := os.Stat(path); err == nil && info.Size()+int64(len(line)) > errorsLogMax {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return false
	}
	_, writeErr := file.WriteString(line)
	closeErr := file.Close()
	return writeErr == nil && closeErr == nil
}

func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// isNotExist reports a missing file or folder.
func isNotExist(err error) bool {
	return errors.Is(err, fs.ErrNotExist)
}
