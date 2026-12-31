//go:build linux

package ladoreap

import (
	"bytes"
	"context"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// environLimit bounds how much of one process's environment a scan reads.
// A mark past it is not seen and the process counts as unread.
const environLimit = 256 << 10

// markPrefix is the owner mark's entry in /proc/<pid>/environ.
var markPrefix = []byte(domain.LadoOwnerEnv + "=")

// DefaultProcesses is this system's process source: /proc and pidfd.
func DefaultProcesses() ProcessSource { return linuxProcs{uid: uint32(os.Getuid())} } //nolint:gosec // uids fit in uint32.

// linuxProcs reads /proc and signals through pidfds.
type linuxProcs struct {
	uid uint32
}

func (linuxProcs) Supported() bool { return true }

// Scan reads every process's stat once, and the environment of those that
// run as the daemon's user, keeping only the owner mark. The environment
// holds tokens: it is read into one buffer, cleared after the scan, and
// never kept, logged or returned.
func (p linuxProcs) Scan(ctx context.Context) ([]Proc, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, errors.Errorf("LADO reap: list /proc: %w", err)
	}
	buf := make([]byte, environLimit+1)
	defer clear(buf)
	out := make([]Proc, 0, len(entries))
	for i, e := range entries {
		if i%256 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		st, err := readStat(pid)
		if err != nil || st.state == 'Z' || st.state == 'X' {
			continue
		}
		proc := Proc{PID: pid, PPID: st.ppid, Start: st.start, TTY: st.tty}
		if p.owns(pid) {
			proc.Owned = true
			mark, read := readMark(pid, buf)
			proc.Mark, proc.EnvRead = mark, read
		}
		out = append(out, proc)
	}
	return out, nil
}

// owns reports whether pid runs as the daemon's user.
func (p linuxProcs) owns(pid int) bool {
	info, err := os.Stat("/proc/" + strconv.Itoa(pid))
	if err != nil {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == p.uid
}

// Signal opens a pidfd on t's pid, then checks through /proc that the pid
// still names the same process (start time), that it still carries the same
// mark and has no controlling terminal, and signals through the pidfd, so a
// reused pid is never hit.
func (p linuxProcs) Signal(t Target, sig Signal) error {
	fd, err := unix.PidfdOpen(t.PID, 0)
	if err != nil {
		switch {
		case errors.Is(err, unix.ESRCH):
			return ErrGone
		case errors.Is(err, unix.ENOSYS):
			return ErrUnsupported
		}
		return errors.Errorf("LADO reap: open pid %d: %w", t.PID, err)
	}
	defer func() { _ = unix.Close(fd) }()
	st, err := readStat(t.PID)
	if err != nil || st.state == 'Z' || st.state == 'X' {
		return ErrGone
	}
	if st.start != t.Start || st.tty != 0 || !p.owns(t.PID) {
		return ErrChanged
	}
	buf := make([]byte, environLimit+1)
	defer clear(buf)
	mark, read := readMark(t.PID, buf)
	if !read || mark != t.Mark {
		return ErrChanged
	}
	s := unix.SIGTERM
	if sig == SigKill {
		s = unix.SIGKILL
	}
	if err := unix.PidfdSendSignal(fd, s, nil, 0); err != nil {
		switch {
		case errors.Is(err, unix.ESRCH):
			return ErrGone
		case errors.Is(err, unix.ENOSYS):
			return ErrUnsupported
		}
		return errors.Errorf("LADO reap: signal pid %d: %w", t.PID, err)
	}
	return nil
}

// procStat is what the reaper uses from /proc/<pid>/stat.
type procStat struct {
	state byte
	ppid  int
	tty   int
	start uint64
}

// readStat reads /proc/<pid>/stat. The command name in parentheses may hold
// spaces and parentheses, so the fields are read after the last ')'.
func readStat(pid int) (procStat, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return procStat{}, err
	}
	return parseStat(string(data))
}

// parseStat parses one /proc/<pid>/stat line.
func parseStat(line string) (procStat, error) {
	end := strings.LastIndexByte(line, ')')
	if end < 0 {
		return procStat{}, errors.New("LADO reap: malformed stat")
	}
	// After ')': state(3) ppid(4) pgrp(5) session(6) tty_nr(7) ... starttime(22).
	fields := strings.Fields(line[end+1:])
	if len(fields) < 20 || len(fields[0]) != 1 {
		return procStat{}, errors.New("LADO reap: short stat")
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return procStat{}, errors.Errorf("LADO reap: stat ppid: %w", err)
	}
	tty, err := strconv.Atoi(fields[4])
	if err != nil {
		return procStat{}, errors.Errorf("LADO reap: stat tty: %w", err)
	}
	start, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return procStat{}, errors.Errorf("LADO reap: stat start: %w", err)
	}
	return procStat{state: fields[0][0], ppid: ppid, tty: tty, start: start}, nil
}

// readMark reads at most len(buf)-1 bytes of pid's environment into buf and
// returns the owner mark's value. read is false when the environment could
// not be read, or was cut at the limit before any mark.
func readMark(pid int, buf []byte) (mark string, read bool) {
	f, err := os.Open("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return "", false
	}
	whole := n < len(buf)
	data := buf[:n]
	if !whole {
		data = buf[:len(buf)-1]
	}
	if v, ok := markIn(data); ok {
		return v, true
	}
	return "", whole
}

// markIn finds the first owner mark entry in a NUL-separated environment.
// An entry cut at the end of data does not count.
func markIn(data []byte) (string, bool) {
	for len(data) > 0 {
		entry, rest, found := bytes.Cut(data, []byte{0})
		if !found {
			return "", false
		}
		if v, ok := bytes.CutPrefix(entry, markPrefix); ok {
			return string(v), true
		}
		data = rest
	}
	return "", false
}
