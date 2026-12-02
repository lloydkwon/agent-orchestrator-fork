// Package ladodisplay 는 LADO 워커가 쓰는 가상 X 화면(Xvfb)을 데몬마다
// 하나 띄우고 되찾는다(#72).
//
// LADO 가 시작한 워커의 셸과 그 셸이 띄우는 시험 앱, 워커의 cua-driver MCP 가
// 사람이 쓰는 X 화면 대신 이 화면에서 돌게 해, cua-driver 가 사람 화면에 MPX
// 입력 장치를 남기지 않게 한다. Xvfb 는 Setsid 로 띄워 데몬이 다시 떠도 남고
// (터미널 워커의 pty-host 와 같은 까닭), 다음 데몬은
// <DataDir>/lado/worker-display/state.json 으로 그 프로세스를 되찾는다. 데몬이
// Xvfb 를 끄는 길은 두지 않는다.
//
// Xvfb 를 띄우는 코드는 Linux 에만 있다. 다른 OS 의 WorkerDisplay 는
// ErrXvfbUnavailable 을 돌려준다.
package ladodisplay

import (
	"errors"
	"log/slog"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// ErrXvfbUnavailable 는 이 기계에서 워커 화면을 띄울 수 없다는 뜻이다. Linux
// 가 아니거나 Xvfb 실행 파일을 찾지 못했을 때 이 오류(또는 이것을 감싼 오류)가
// 돌아온다.
var ErrXvfbUnavailable = errors.New("lado worker display: Xvfb is not available")

const (
	// stateDirName 은 DataDir 아래에서 상태·쿠키·로그를 두는 폴더다.
	stateDirName = "lado/worker-display"
	// defaultReadyTimeout 은 Xvfb 가 -displayfd 로 번호를 알릴 때까지 기다리는
	// 시간이다.
	defaultReadyTimeout = 10 * time.Second
	// firstDisplay·lastDisplay 는 워커 화면 번호의 범위다. 사람의 X 세션
	// 번호(:0·:1)와 멀리 둔다.
	firstDisplay = 90
	lastDisplay  = 129
)

// Options 는 Service 를 만든다. DataDir 와 Log 말고는 시험용 갈아끼우개다.
type Options struct {
	// DataDir 는 AO 의 데이터 폴더다. 상태·쿠키·로그는
	// <DataDir>/lado/worker-display/ 에 둔다.
	DataDir string
	Log     *slog.Logger

	// XvfbPath 는 Xvfb 실행 파일이다. 비면 "Xvfb" 를 LookPath 로 찾는다.
	XvfbPath string
	// LookPath 는 실행 파일을 찾는다. nil 이면 exec.LookPath 다.
	LookPath func(file string) (string, error)
	// StartCommand 는 준비된 Xvfb 명령을 시작한다. nil 이면 (*exec.Cmd).Start 다.
	StartCommand func(cmd *exec.Cmd) error
	// ProcRoot 는 프로세스 정보를 읽는 폴더다. 비면 /proc 이다.
	ProcRoot string
	// X11TmpDir 는 X 서버의 잠금(.X<N>-lock)과 소켓(.X11-unix/X<N>)이 있는
	// 폴더다. 비면 /tmp 다. Xvfb 자신은 늘 /tmp 를 쓰므로 시험에서만 바꾼다.
	X11TmpDir string
	// ReadyTimeout 은 Xvfb 가 준비될 때까지 기다리는 시간이다. 0 이면 10초다.
	ReadyTimeout time.Duration
}

// Service 는 데몬의 워커 화면 하나를 띄우고 되찾는다. 동시에 불러도 된다.
type Service struct {
	// dir 는 <DataDir>/lado/worker-display 의 절대 경로다. DataDir 가 비면
	// 빈 문자열이다.
	dir          string
	log          *slog.Logger
	xvfbPath     string
	lookPath     func(string) (string, error)
	startCommand func(*exec.Cmd) error
	procRoot     string
	x11TmpDir    string
	readyTimeout time.Duration

	// mu 는 WorkerDisplay 를 한 번에 하나만 돌게 해, 동시 호출에도 Xvfb 를
	// 한 번만 띄운다.
	mu sync.Mutex
	// current 는 마지막으로 띄웠거나 되찾은 Xvfb 다. nil 이면 아직 없다.
	current *workerXvfb
}

// workerXvfb 는 떠 있는 워커 화면의 번호와 Xvfb 프로세스다. state.json 의
// 꼴이기도 하다.
type workerXvfb struct {
	Display int `json:"display"`
	PID     int `json:"pid"`
}

// New 는 Service 를 만든다. Xvfb 는 WorkerDisplay 를 처음 부를 때 띄운다.
func New(opts Options) *Service {
	s := &Service{
		log:          opts.Log,
		xvfbPath:     opts.XvfbPath,
		lookPath:     opts.LookPath,
		startCommand: opts.StartCommand,
		procRoot:     opts.ProcRoot,
		x11TmpDir:    opts.X11TmpDir,
		readyTimeout: opts.ReadyTimeout,
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.xvfbPath == "" {
		s.xvfbPath = "Xvfb"
	}
	if s.lookPath == nil {
		s.lookPath = exec.LookPath
	}
	if s.startCommand == nil {
		s.startCommand = (*exec.Cmd).Start
	}
	if s.procRoot == "" {
		s.procRoot = "/proc"
	}
	if s.x11TmpDir == "" {
		s.x11TmpDir = "/tmp"
	}
	if s.readyTimeout <= 0 {
		s.readyTimeout = defaultReadyTimeout
	}
	if opts.DataDir != "" {
		// 워커는 다른 작업 폴더에서 XAUTHORITY 를 읽으므로 쿠키 경로는 절대
		// 경로여야 한다.
		dir := filepath.Join(opts.DataDir, filepath.FromSlash(stateDirName))
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		s.dir = dir
	}
	return s
}
