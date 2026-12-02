package ladompx

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// cuaDriverBinary 는 cua-driver 실행 파일 이름이다.
const cuaDriverBinary = "cua-driver"

// cuaDriverProc 는 ProcRoot 에서 찾은 cua-driver 프로세스 하나다.
type cuaDriverProc struct {
	pid        int
	display    string // environ 의 DISPLAY 값(없으면 빈 값)
	environErr error  // environ 을 읽지 못했으면 그 오류
}

// scanCUADrivers 는 procRoot 를 훑어 uid 가 같은 cua-driver 프로세스를 모은다.
// 훑는 사이에 끝난 프로세스(status 를 읽지 못함)는 건너뛴다.
func scanCUADrivers(procRoot string, uid int) ([]cuaDriverProc, error) {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", procRoot, err)
	}
	var found []cuaDriverProc
	for _, entry := range entries {
		pid, convErr := strconv.Atoi(entry.Name())
		if convErr != nil || pid <= 0 {
			continue
		}
		dir := filepath.Join(procRoot, entry.Name())
		if owner, uidErr := processUID(dir); uidErr != nil || owner != uid {
			continue
		}
		if !isCUADriver(dir) {
			continue
		}
		display, envErr := environDisplay(dir)
		found = append(found, cuaDriverProc{pid: pid, display: display, environErr: envErr})
	}
	return found, nil
}

// processUID 는 <dir>/status 의 «Uid:» 줄에서 실제 uid(첫 값)를 읽는다.
func processUID(dir string) (int, error) {
	f, err := os.Open(filepath.Join(dir, "status"))
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		rest, ok := strings.CutPrefix(sc.Text(), "Uid:")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			break
		}
		return strconv.Atoi(fields[0])
	}
	if err := sc.Err(); err != nil {
		return 0, err
	}
	return 0, errors.New("no Uid line in status")
}

// isCUADriver 는 <dir>/exe 링크의 basename 이 cua-driver 인지 본다. 링크를 읽지 못하면
// cmdline 첫 인자의 basename 으로 본다.
func isCUADriver(dir string) bool {
	if exe, err := os.Readlink(filepath.Join(dir, "exe")); err == nil {
		return path.Base(strings.TrimSuffix(exe, " (deleted)")) == cuaDriverBinary
	}
	cmdline, err := os.ReadFile(filepath.Join(dir, "cmdline"))
	if err != nil {
		return false
	}
	argv0, _, _ := bytes.Cut(cmdline, []byte{0})
	return len(argv0) > 0 && path.Base(string(argv0)) == cuaDriverBinary
}

// environDisplay 는 <dir>/environ 의 첫 DISPLAY 값을 돌려준다. 없으면 빈 값이다.
func environDisplay(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "environ"))
	if err != nil {
		return "", err
	}
	for _, kv := range bytes.Split(data, []byte{0}) {
		if v, ok := bytes.CutPrefix(kv, []byte("DISPLAY=")); ok {
			return string(v), nil
		}
	}
	return "", nil
}

// canUseDisplay 는 이 프로세스가 human 화면을 쓸 수 있는지 본다. environ 을 읽지
// 못했거나, DISPLAY 가 비었거나, 읽을 수 없는 값이면 쓸 수 있는 쪽으로 센다
// (확신이 없으면 남긴다).
func (p cuaDriverProc) canUseDisplay(human string) bool {
	if p.environErr != nil || strings.TrimSpace(p.display) == "" {
		return true
	}
	own, ok := parseDisplay(p.display)
	if !ok {
		return true
	}
	target, ok := parseDisplay(human)
	if !ok {
		return true
	}
	return own == target
}

// describe 는 로그에 남길 한 조각이다(«pid 1650 DISPLAY=:1»).
func (p cuaDriverProc) describe() string {
	switch {
	case p.environErr != nil:
		return fmt.Sprintf("pid %d environ unreadable", p.pid)
	case strings.TrimSpace(p.display) == "":
		return fmt.Sprintf("pid %d DISPLAY empty", p.pid)
	default:
		return fmt.Sprintf("pid %d DISPLAY=%s", p.pid, p.display)
	}
}

// describeAll 은 프로세스 목록을 로그 한 값으로 잇는다. 없으면 "none" 이다.
func describeAll(procs []cuaDriverProc) string {
	if len(procs) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(procs))
	for _, p := range procs {
		parts = append(parts, p.describe())
	}
	return strings.Join(parts, "; ")
}
