//go:build linux

package ladodisplay

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// cookieFamilyWild 는 Xauthority 항목의 FamilyWild 다. 주소와 상관없이
	// 번호만 맞으면 쓰이므로 xauth 실행 파일 없이 항목 하나로 된다.
	cookieFamilyWild = 0xFFFF
	cookieName       = "MIT-MAGIC-COOKIE-1"
	cookieLen        = 16
	// logTailBytes 는 오류에 담는 xvfb.log 끝부분의 길이다.
	logTailBytes = 2048
)

func (s *Service) statePath() string  { return filepath.Join(s.dir, "state.json") }
func (s *Service) cookiePath() string { return filepath.Join(s.dir, "xauthority") }
func (s *Service) logPath() string    { return filepath.Join(s.dir, "xvfb.log") }

// xauthorityEntry 는 화면 번호 display 의 MIT-MAGIC-COOKIE-1 항목 하나를
// Xauthority 파일 꼴로 만든다. 각 칸은 2바이트 빅엔디언 길이 뒤에 값이 온다.
func xauthorityEntry(display int, cookie []byte) []byte {
	var buf bytes.Buffer
	writeField := func(value []byte) {
		_ = binary.Write(&buf, binary.BigEndian, uint16(len(value))) //nolint:gosec // 값은 모두 수십 바이트라 넘치지 않는다.
		buf.Write(value)
	}
	_ = binary.Write(&buf, binary.BigEndian, uint16(cookieFamilyWild))
	writeField(nil) // 주소: FamilyWild 라 비운다.
	writeField([]byte(strconv.Itoa(display)))
	writeField([]byte(cookieName))
	writeField(cookie)
	return buf.Bytes()
}

// writeNewCookie 는 화면 번호 display 의 새 쿠키를 만들어 0600 파일로 쓴다.
func (s *Service) writeNewCookie(display int) error {
	cookie := make([]byte, cookieLen)
	if _, err := rand.Read(cookie); err != nil {
		return fmt.Errorf("lado worker display: make cookie: %w", err)
	}
	return replaceFile(s.cookiePath(), xauthorityEntry(display, cookie))
}

// readState 는 state.json 을 읽는다. 없거나 깨졌으면 ok 가 false 다.
func (s *Service) readState() (workerXvfb, bool) {
	data, err := os.ReadFile(s.statePath())
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.log.Warn("lado worker display: read state", "path", s.statePath(), "err", err)
		}
		return workerXvfb{}, false
	}
	var st workerXvfb
	if err := json.Unmarshal(data, &st); err != nil || st.Display <= 0 {
		s.log.Warn("lado worker display: ignore malformed state", "path", s.statePath(), "err", err)
		return workerXvfb{}, false
	}
	return st, true
}

// writeState 는 떠 있는 Xvfb 를 state.json 에 남겨 다음 데몬이 되찾게 한다.
func (s *Service) writeState(st workerXvfb) error {
	data, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("lado worker display: encode state: %w", err)
	}
	return replaceFile(s.statePath(), data)
}

// replaceFile 은 같은 폴더의 임시 파일(0600)에 쓴 뒤 이름을 바꿔, 읽는 쪽이
// 반쯤 쓴 파일을 보지 않게 한다.
func replaceFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return fmt.Errorf("lado worker display: create %s: %w", filepath.Base(path), err)
	}
	_, writeErr := tmp.Write(data)
	closeErr := tmp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("lado worker display: write %s: %w", filepath.Base(path), err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("lado worker display: replace %s: %w", filepath.Base(path), err)
	}
	return nil
}

// logTail 은 xvfb.log 의 끝부분을 돌려준다. 읽지 못하면 빈 문자열이다.
func (s *Service) logTail() string {
	f, err := os.Open(s.logPath())
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err == nil && info.Size() > logTailBytes {
		if _, err := f.Seek(-logTailBytes, io.SeekEnd); err != nil {
			return ""
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, logTailBytes))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// pidAlive 는 ProcRoot 의 <pid>/stat 으로 프로세스가 살아 있는지 본다. 없거나
// 좀비(Z)·죽음(X)이면 false 다. 거둬지기 전의 좀비를 살아 있다고 보면 죽은
// Xvfb 의 번호를 버리게 된다. 다른 까닭으로 읽지 못하면 살아 있다고 본다.
func (s *Service) pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	data, err := os.ReadFile(filepath.Join(s.procRoot, strconv.Itoa(pid), "stat"))
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	// stat 은 "pid (comm) state ..." 꼴이고 comm 에 괄호가 들 수 있어 마지막
	// ')' 뒤를 본다.
	rest := string(data)
	if i := strings.LastIndexByte(rest, ')'); i >= 0 {
		rest = rest[i+1:]
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return true
	}
	return fields[0] != "Z" && fields[0] != "X"
}

// cmdline 은 ProcRoot 의 <pid>/cmdline 을 인자 목록으로 읽는다.
func (s *Service) cmdline(pid int) []string {
	data, err := os.ReadFile(filepath.Join(s.procRoot, strconv.Itoa(pid), "cmdline"))
	if err != nil || len(data) == 0 {
		return nil
	}
	return strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
}

// isOurXvfb 는 pid 가 살아 있고 이 Service 의 쿠키로 화면 display 를 연
// Xvfb 인지 본다.
func (s *Service) isOurXvfb(pid, display int) bool {
	if !s.pidAlive(pid) {
		return false
	}
	return xvfbCmdlineMatches(s.cmdline(pid), display, s.cookiePath())
}

// xvfbCmdlineMatches 는 인자 목록이 Xvfb 이고 :display 와 -auth cookiePath 를
// 담는지 본다.
func xvfbCmdlineMatches(args []string, display int, cookiePath string) bool {
	if len(args) == 0 || filepath.Base(args[0]) != "Xvfb" {
		return false
	}
	wantDisplay := ":" + strconv.Itoa(display)
	hasDisplay, hasAuth := false, false
	for i, arg := range args[1:] {
		switch {
		case arg == wantDisplay:
			hasDisplay = true
		case arg == "-auth" && i+2 < len(args) && args[i+2] == cookiePath:
			hasAuth = true
		}
	}
	return hasDisplay && hasAuth
}

// lockHeld 는 /tmp/.X<N>-lock 이 살아 있는 프로세스의 잠금인지 본다. 잠금이
// 없거나 그 pid 가 죽었으면 false 다(Xvfb 가 낡은 잠금을 지우고 뜬다). 읽지
// 못하거나 pid 를 알아볼 수 없으면 쓰는 중으로 본다.
func (s *Service) lockHeld(display int) bool {
	data, err := os.ReadFile(filepath.Join(s.x11TmpDir, ".X"+strconv.Itoa(display)+"-lock"))
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return true
	}
	return s.pidAlive(pid)
}

// socketExists 는 /tmp/.X11-unix/X<N> 가 있는지 본다. 알 수 없으면 있다고 본다.
func (s *Service) socketExists(display int) bool {
	_, err := os.Lstat(filepath.Join(s.x11TmpDir, ".X11-unix", "X"+strconv.Itoa(display)))
	return !errors.Is(err, fs.ErrNotExist)
}
