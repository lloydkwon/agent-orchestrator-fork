package daemon

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type ladoFailingWriter struct{}

func (ladoFailingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func ladoTestLogger(writer io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(writer, nil))
}

// TestLadoCrashModeKeepsSlogOffStderrOnceTheFileIsAttached catches the app's
// persistent daemon copying every log line into its stderr file, which grew
// without a cap (LADO fork, #116, LJY 224). Before the file is attached, when it
// cannot be opened and when a file write fails, lines still reach stderr.
func TestLadoCrashModeKeepsSlogOffStderrOnceTheFileIsAttached(t *testing.T) {
	var stderr, file bytes.Buffer
	truncates := 0
	writer, attach := ladoNewDaemonLogWriter(ladoStderrLogCrash, &stderr, func() { truncates++ })
	log := ladoTestLogger(writer)

	log.Info("before attach")
	attach(&file)
	log.Info("after attach")

	if !strings.Contains(stderr.String(), "before attach") || strings.Contains(stderr.String(), "after attach") {
		t.Fatalf("stderr = %q, want only the line logged before the file was attached", stderr.String())
	}
	if strings.Contains(file.String(), "before attach") || !strings.Contains(file.String(), "after attach") {
		t.Fatalf("file = %q, want only the line logged after it was attached", file.String())
	}
	if truncates != 1 {
		t.Fatalf("stderr size checks = %d, want one per stderr write", truncates)
	}

	attach(ladoFailingWriter{})
	log.Info("file write failed")
	if !strings.Contains(stderr.String(), "file write failed") {
		t.Fatalf("stderr = %q, want the line the file could not take", stderr.String())
	}
}

func TestLadoCrashModeWithoutFileLogsToStderr(t *testing.T) {
	var stderr bytes.Buffer
	writer, _ := ladoNewDaemonLogWriter(ladoStderrLogCrash, &stderr, func() {})
	ladoTestLogger(writer).Warn("daemon log file unavailable")
	if !strings.Contains(stderr.String(), "daemon log file unavailable") {
		t.Fatalf("stderr = %q, want the line when no file was attached", stderr.String())
	}
}

// TestLadoDefaultModeTeesToStderrAndFile keeps the behaviour of every daemon
// that is not the app's persistent one.
func TestLadoDefaultModeTeesToStderrAndFile(t *testing.T) {
	for _, mode := range []string{"", "other"} {
		var stderr, file bytes.Buffer
		writer, attach := ladoNewDaemonLogWriter(mode, &stderr, func() { t.Fatal("default mode checked stderr size") })
		attach(&file)
		ladoTestLogger(writer).Info("both")
		if !strings.Contains(stderr.String(), "both") || !strings.Contains(file.String(), "both") {
			t.Fatalf("mode %q: stderr=%q file=%q, want the line in both", mode, stderr.String(), file.String())
		}
	}
}

// TestLadoDaemonLogWriterClearsTheModeVariable catches sessions inheriting the
// mode, which changed how a daemon started inside one logs.
func TestLadoDaemonLogWriterClearsTheModeVariable(t *testing.T) {
	t.Setenv(ladoStderrLogEnv, ladoStderrLogCrash)
	_, _ = ladoDaemonLogWriter(os.Stderr)
	if value, ok := os.LookupEnv(ladoStderrLogEnv); ok {
		t.Fatalf("%s = %q after reading it, want unset", ladoStderrLogEnv, value)
	}
}

func TestLadoTruncateLargeStderrClearsOnlyARegularFileOverTheCap(t *testing.T) {
	dir := t.TempDir()
	large := filepath.Join(dir, "large.log")
	small := filepath.Join(dir, "small.log")
	mustWrite := func(path string, size int) *os.File {
		t.Helper()
		if err := os.WriteFile(path, bytes.Repeat([]byte("x"), size), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	largeFile := mustWrite(large, 33)
	smallFile := mustWrite(small, 32)
	ladoTruncateLargeStderr(largeFile, 32)
	ladoTruncateLargeStderr(smallFile, 32)
	if _, err := largeFile.WriteString("next\n"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(large); string(got) != "next\n" {
		t.Fatalf("large stderr file = %q, want it cleared before the next line", got)
	}
	if info, _ := os.Stat(small); info.Size() != 32 {
		t.Fatalf("small stderr file size = %d, want 32", info.Size())
	}
	// A pipe or terminal is never truncated; the call must not fail.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close(); _ = w.Close() }()
	ladoTruncateLargeStderr(w, 0)
}

// TestLadoNewDaemonLoggerCrashModeKeepsSlogOffStderr catches an upstream sync
// dropping the hook in newDaemonLogger: the tests above pass without it.
func TestLadoNewDaemonLoggerCrashModeKeepsSlogOffStderr(t *testing.T) {
	t.Setenv(ladoStderrLogEnv, ladoStderrLogCrash)
	t.Setenv("AO_LOG_LEVEL", "")
	stderrPath := filepath.Join(t.TempDir(), "stderr.log")
	stderrFile, err := os.OpenFile(stderrPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	realStderr := os.Stderr
	os.Stderr = stderrFile
	t.Cleanup(func() {
		os.Stderr = realStderr
		_ = stderrFile.Close()
	})

	dataDir := t.TempDir()
	log, openLogFile := newDaemonLogger()
	log.Info("before the log file is attached")
	openLogFile(dataDir)
	log.Info("after the log file is attached")

	stderrLog := readLog(t, stderrPath)
	if !strings.Contains(stderrLog, "before the log file is attached") || strings.Contains(stderrLog, "after the log file is attached") {
		t.Fatalf("stderr = %q, want only the line logged before the log file was attached", stderrLog)
	}
	fileLog := readLog(t, filepath.Join(dataDir, daemonLogName))
	if !strings.Contains(fileLog, "after the log file is attached") {
		t.Fatalf("daemon.log = %q, want the line logged after it was attached", fileLog)
	}
}
