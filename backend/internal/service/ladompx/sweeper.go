// Package ladompx 는 사람이 쓰는 X 화면에 남은 cua-driver 의 MPX 마스터 묶음
// («CUA v1… pointer/keyboard»)을 점검하고 정리한다(#72).
//
// cua-driver 는 Linux X11 에서 에이전트 커서용 MPX 마스터 묶음을 만들고, 끝난 뒤
// 묶음을 남길 때가 있다. 마스터 키보드가 둘이 되면 사람의 GTK·Electron 앱이 키
// 입력을 놓친다. LADO 는 워커를 별도 가상 화면으로 격리하고, 격리가 새는 경우를
// 위해 이 정리기를 1분마다 돌린다.
//
// 정리기는 지우지 않는 쪽으로 좁혀 있다. 사람 화면을 쓸 수 있는 cua-driver
// 프로세스가 하나라도 있으면(사람의 cua-driver 가 그 묶음을 쓰고 있을 수 있다)
// 묶음을 모두 남기고, 하나도 없을 때만 xinput remove-master 로 지운다. 이 패키지는
// 모든 OS 에서 컴파일되지만, 배선은 Linux X11 에서만 정리기를 만든다.
package ladompx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/process"
)

const (
	// xinputBinary 는 장치 목록을 읽고 마스터를 지우는 명령이다.
	xinputBinary = "xinput"
	// defaultProcRoot 는 프로세스를 훑는 기본 폴더다.
	defaultProcRoot = "/proc"
	// commandTimeout 은 xinput 한 번의 한도다. 멈춘 X 서버가 루프를 붙잡지 않게 한다.
	commandTimeout = 15 * time.Second

	// reasonInUse 는 묶음을 남기는 까닭이다.
	reasonInUse = "a cua-driver process can use the human display"
	// reasonOrphaned 는 묶음을 지우는 까닭이다.
	reasonOrphaned = "no cua-driver process can use the human display"
)

// RunFunc 는 env 로 name 명령을 돌려 표준 출력을 돌려준다. env 는 명령의 환경 전체다.
type RunFunc func(ctx context.Context, env []string, name string, args ...string) ([]byte, error)

// Options 로 Sweeper 를 만든다.
type Options struct {
	// Display 는 사람이 쓰는 화면의 DISPLAY 값이다(예: ":1").
	Display string
	// XAuthority 는 사람 화면의 쿠키 파일이다. 비면 X 라이브러리 기본(~/.Xauthority)을 쓴다.
	XAuthority string
	Log        *slog.Logger
	// Run 은 xinput 을 돌린다. 비면 internal/process 로 실제 명령을 돌린다.
	Run RunFunc
	// LookPath 는 xinput 을 찾는다. 비면 exec.LookPath 다.
	LookPath func(file string) (string, error)
	// ProcRoot 는 프로세스를 훑는 폴더다. 비면 /proc 이다.
	ProcRoot string
	// UID 는 셀 cua-driver 프로세스의 uid 다. 0 이면 os.Getuid() 다.
	UID int
}

// Sweeper 는 사람 화면에 남은 «CUA» MPX 마스터 묶음을 점검하고 정리한다.
type Sweeper struct {
	display    string
	xauthority string
	log        *slog.Logger
	run        RunFunc
	lookPath   func(string) (string, error)
	procRoot   string
	uid        int

	mu sync.Mutex
	// missingLogged 는 xinput 이 없다는 Info 를 이미 썼는지다.
	missingLogged bool
	// keptLogged 는 이미 «남김» Info 를 쓴 묶음(포인터 id 와 까닭)이다.
	keptLogged map[keptKey]struct{}
}

// keptKey 는 «남김» 로그를 거듭 쓰지 않으려고 기억하는 열쇠다.
type keptKey struct {
	pointerID int
	reason    string
}

// New 는 Sweeper 를 만든다.
func New(opts Options) *Sweeper {
	s := &Sweeper{
		display:    opts.Display,
		xauthority: opts.XAuthority,
		log:        opts.Log,
		run:        opts.Run,
		lookPath:   opts.LookPath,
		procRoot:   opts.ProcRoot,
		uid:        opts.UID,
		keptLogged: map[keptKey]struct{}{},
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.run == nil {
		s.run = runCommand
	}
	if s.lookPath == nil {
		s.lookPath = exec.LookPath
	}
	if s.procRoot == "" {
		s.procRoot = defaultProcRoot
	}
	if s.uid == 0 {
		s.uid = os.Getuid()
	}
	return s
}

// Sweep 은 한 번 점검한다. (1) 사람 화면의 xinput list --short 에서 마스터를 읽고,
// (2) «CUA » 마스터 포인터가 없으면 끝내고, (3) 있으면 그 뒤에 같은 uid 의
// cua-driver 프로세스를 훑는다. 목록을 먼저 읽으므로 훑은 뒤 생긴 묶음은 지우지
// 않는다. (4) 사람 화면을 쓸 수 있는 cua-driver 가 있으면 모두 남기고, 없으면
// xinput remove-master 로 지운다. xinput 이 없으면 아무것도 하지 않는다.
func (s *Sweeper) Sweep(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if strings.TrimSpace(s.display) == "" {
		return errors.New("lado mpx: no human display to sweep")
	}
	xinput, err := s.lookPath(xinputBinary)
	if err != nil {
		if !s.missingLogged {
			s.missingLogged = true
			s.log.Info("lado mpx: xinput not found; cua-driver MPX masters are not checked", "err", err)
		}
		return nil
	}
	env := s.humanEnv()
	groups, err := s.listCUAGroups(ctx, xinput, env)
	if err != nil {
		return err
	}
	s.forgetGone(groups)
	if len(groups) == 0 {
		return nil
	}
	drivers, err := scanCUADrivers(s.procRoot, s.uid)
	if err != nil {
		return fmt.Errorf("lado mpx: scan cua-driver processes: %w", err)
	}
	if users := s.humanDisplayUsers(drivers); len(users) > 0 {
		s.logKept(groups, users)
		return nil
	}
	return s.removeGroups(ctx, xinput, env, groups, drivers)
}

// listCUAGroups 는 사람 화면의 장치 목록에서 «CUA » 묶음을 고른다.
func (s *Sweeper) listCUAGroups(ctx context.Context, xinput string, env []string) ([]cuaGroup, error) {
	cctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	out, err := s.run(cctx, env, xinput, "list", "--short")
	if err != nil {
		return nil, fmt.Errorf("lado mpx: list input devices on %s: %w", s.display, err)
	}
	return cuaGroups(parseMasters(string(out))), nil
}

// humanDisplayUsers 는 사람 화면을 쓸 수 있는 cua-driver 만 고른다.
func (s *Sweeper) humanDisplayUsers(drivers []cuaDriverProc) []cuaDriverProc {
	var users []cuaDriverProc
	for _, d := range drivers {
		if d.canUseDisplay(s.display) {
			users = append(users, d)
		}
	}
	return users
}

// logKept 는 남기는 묶음마다 Info 한 줄을 쓴다. 같은 묶음과 까닭이면 다시 쓰지 않는다.
func (s *Sweeper) logKept(groups []cuaGroup, users []cuaDriverProc) {
	for _, g := range groups {
		key := keptKey{pointerID: g.pointerID, reason: reasonInUse}
		if _, seen := s.keptLogged[key]; seen {
			continue
		}
		s.keptLogged[key] = struct{}{}
		s.log.Info("lado mpx: kept a cua-driver MPX master on the human display",
			"name", g.name, "id", g.pointerID, "keyboardId", g.keyboardID,
			"reason", reasonInUse, "display", s.display, "cuaDrivers", describeAll(users))
	}
}

// removeGroups 는 묶음마다 xinput remove-master 를 부르고 Warn 한 줄을 쓴다.
// 하나가 실패해도 나머지는 지우고, 실패를 모아 돌려준다.
func (s *Sweeper) removeGroups(ctx context.Context, xinput string, env []string, groups []cuaGroup, others []cuaDriverProc) error {
	var errs []error
	for _, g := range groups {
		cctx, cancel := context.WithTimeout(ctx, commandTimeout)
		_, err := s.run(cctx, env, xinput, "remove-master", strconv.Itoa(g.pointerID))
		cancel()
		if err != nil {
			errs = append(errs, fmt.Errorf("lado mpx: remove MPX master %q (id %d) on %s: %w", g.name, g.pointerID, s.display, err))
			continue
		}
		s.forgetKept(g.pointerID)
		s.log.Warn("lado mpx: removed a leftover cua-driver MPX master from the human display",
			"name", g.name, "id", g.pointerID, "keyboardId", g.keyboardID,
			"reason", reasonOrphaned, "display", s.display, "cuaDrivers", describeAll(others))
	}
	return errors.Join(errs...)
}

// forgetGone 은 목록에서 사라진 묶음의 «남김» 기억을 지운다. 같은 id 가 새 묶음에
// 다시 쓰이면 다시 로그를 남긴다.
func (s *Sweeper) forgetGone(groups []cuaGroup) {
	present := make(map[int]bool, len(groups))
	for _, g := range groups {
		present[g.pointerID] = true
	}
	for key := range s.keptLogged {
		if !present[key.pointerID] {
			delete(s.keptLogged, key)
		}
	}
}

func (s *Sweeper) forgetKept(pointerID int) {
	for key := range s.keptLogged {
		if key.pointerID == pointerID {
			delete(s.keptLogged, key)
		}
	}
}

// humanEnv 는 xinput 을 사람 화면에 붙이는 환경이다. 데몬 env 의 DISPLAY·XAUTHORITY
// 는 Options 의 값으로 바꾼다. XAuthority 가 비면 XAUTHORITY 를 두지 않는다(빈 값을
// 두면 X 라이브러리가 쿠키 파일을 찾지 못한다).
func (s *Sweeper) humanEnv() []string {
	base := os.Environ()
	env := make([]string, 0, len(base)+2)
	for _, kv := range base {
		if strings.HasPrefix(kv, "DISPLAY=") || strings.HasPrefix(kv, "XAUTHORITY=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "DISPLAY="+s.display)
	if s.xauthority != "" {
		env = append(env, "XAUTHORITY="+s.xauthority)
	}
	return env
}

// runCommand 는 RunFunc 의 기본값이다. 실패하면 표준 오류를 오류에 담는다.
func runCommand(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	cmd := process.CommandContext(ctx, name, args...)
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
