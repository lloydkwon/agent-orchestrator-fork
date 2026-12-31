package daemon

import (
	"io"
	"os"
	"sync"
)

// LADO fork (#116, LJY 224): the desktop app starts its persistent daemon with
// stderr appended to ~/.ao/daemon.log, and the daemon also writes every slog
// line to its own capped $AO_DATA_DIR/daemon.log. The stderr copy had no cap
// and grew to gigabytes. With AO_LADO_STDERR_LOG=crash, set only by the app's
// persistent launch, slog stops writing to stderr once the capped file is
// attached. What still reaches stderr is what the capped file does not hold:
// lines from before it is attached, lines it fails to write, lines logged
// through the default slog logger (the daemon does not install its own as the
// default), and Go panics and fatal signals, which the runtime writes to
// stderr directly.
const (
	ladoStderrLogEnv   = "AO_LADO_STDERR_LOG"
	ladoStderrLogCrash = "crash"
	// ladoMaxStderrLogBytes caps a stderr that is a regular file: a write that
	// falls back to stderr clears it first once it holds more than this.
	ladoMaxStderrLogBytes int64 = 16 << 20
)

// ladoDaemonLogWriter returns the daemon's slog writer and the function that
// attaches the capped log file to it. It reads AO_LADO_STDERR_LOG and removes
// it from the environment, so sessions and the daemons started inside them do
// not inherit the app's choice.
func ladoDaemonLogWriter(stderr *os.File) (io.Writer, func(io.Writer)) {
	mode := os.Getenv(ladoStderrLogEnv)
	_ = os.Unsetenv(ladoStderrLogEnv)
	return ladoNewDaemonLogWriter(mode, stderr, func() {
		ladoTruncateLargeStderr(stderr, ladoMaxStderrLogBytes)
	})
}

// ladoNewDaemonLogWriter builds the writer for mode. Any mode other than crash
// keeps upstream's tee to stderr and the file.
func ladoNewDaemonLogWriter(mode string, stderr io.Writer, truncateStderr func()) (io.Writer, func(io.Writer)) {
	if mode != ladoStderrLogCrash {
		file := &deferredLogFile{}
		return teeLogWriter{stderr: stderr, file: file}, file.attach
	}
	writer := &ladoCrashLogWriter{stderr: stderr, truncateStderr: truncateStderr}
	return writer, writer.attach
}

// ladoCrashLogWriter writes to the attached file only, and to stderr while no
// file is attached or when the file write fails.
type ladoCrashLogWriter struct {
	stderr         io.Writer
	truncateStderr func()
	mu             sync.Mutex
	file           io.Writer
}

func (w *ladoCrashLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	file := w.file
	w.mu.Unlock()
	if file != nil {
		if _, err := file.Write(p); err == nil {
			return len(p), nil
		}
	}
	w.truncateStderr()
	return w.stderr.Write(p)
}

func (w *ladoCrashLogWriter) attach(file io.Writer) {
	w.mu.Lock()
	w.file = file
	w.mu.Unlock()
}

// ladoTruncateLargeStderr clears stderr when it is a regular file larger than
// maxBytes. The app opens that file for appending, so the next write lands at
// the start. Any failure is ignored: logging must not stop over it.
func ladoTruncateLargeStderr(stderr *os.File, maxBytes int64) {
	info, err := stderr.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= maxBytes {
		return
	}
	_ = stderr.Truncate(0)
}
