//go:build linux

package ladodisplay

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
)

// readyFD 는 Xvfb 가 준비되면 화면 번호를 쓰는 파이프의 fd 다. exec.Cmd 의
// ExtraFiles 첫 칸이 자식의 fd 3 이 된다.
const readyFD = 3

// WorkerDisplay 는 워커 화면의 DISPLAY 값(":90" 꼴)과 그 쿠키 파일 경로
// (XAUTHORITY 값)를 돌려준다. 처음 부를 때나, 띄웠거나 되찾은 Xvfb 가 죽었을
// 때 Xvfb 를 띄운다. 띄운 Xvfb 는 요청 ctx 와 상관없이 남는다.
func (s *Service) WorkerDisplay(ctx context.Context) (display, xauthority string, err error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	if s.dir == "" {
		return "", "", errors.New("lado worker display: data dir is empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	running, err := s.ensureRunning(ctx)
	if err != nil {
		return "", "", err
	}
	return ":" + strconv.Itoa(running.Display), s.cookiePath(), nil
}

// ensureRunning 은 살아 있는 워커 Xvfb 를 돌려준다. 이 Service 가 이미 쓰던
// 것이 살아 있으면 그것을, 아니면 state.json 의 것을 되찾고, 둘 다 아니면
// 새로 띄운다. s.mu 를 잡고 부른다.
func (s *Service) ensureRunning(ctx context.Context) (workerXvfb, error) {
	preferred := 0
	if cur := s.current; cur != nil {
		if s.isOurXvfb(cur.PID, cur.Display) {
			return *cur, nil
		}
		s.log.Warn("lado worker display: Xvfb exited; starting it again on the same display",
			"display", cur.Display, "pid", cur.PID)
		preferred = cur.Display
		s.current = nil
	} else if st, ok := s.readState(); ok {
		if s.isOurXvfb(st.PID, st.Display) {
			// 되찾을 때는 쿠키를 다시 쓰지 않는다. 떠 있는 서버는 처음 읽은
			// 쿠키만 안다.
			s.current = &st
			s.log.Info("lado worker display: adopted running Xvfb", "display", st.Display, "pid", st.PID)
			return st, nil
		}
		preferred = st.Display
	}

	display, err := s.pickDisplay(preferred)
	if err != nil {
		return workerXvfb{}, err
	}
	started, err := s.startXvfb(ctx, display)
	if err != nil {
		return workerXvfb{}, err
	}
	s.current = &started
	if err := s.writeState(started); err != nil {
		s.log.Warn("lado worker display: Xvfb started but the state file was not written; the next daemon starts its own",
			"display", started.Display, "pid", started.PID, "err", err)
	}
	s.log.Info("lado worker display: started Xvfb",
		"display", started.Display, "pid", started.PID, "xauthority", s.cookiePath())
	return started, nil
}

// pickDisplay 는 띄울 화면 번호를 고른다. preferred(앞서 쓴 번호)의 잠금이
// 없거나 그 pid 가 죽었으면 같은 번호를 다시 써, 데몬이 다시 떠도 살아남은
// 워커의 DISPLAY 가 맞게 한다. 아니면 범위에서 살아 있는 잠금도 소켓도 없는
// 첫 번호다.
func (s *Service) pickDisplay(preferred int) (int, error) {
	if preferred >= firstDisplay && preferred <= lastDisplay && !s.lockHeld(preferred) {
		return preferred, nil
	}
	for n := firstDisplay; n <= lastDisplay; n++ {
		if !s.lockHeld(n) && !s.socketExists(n) {
			return n, nil
		}
	}
	return 0, fmt.Errorf("lado worker display: no free X display in :%d-:%d", firstDisplay, lastDisplay)
}

// xvfbArgs 는 화면 display 를 쿠키 인증으로 여는 Xvfb 인자다.
func xvfbArgs(display int, cookiePath string) []string {
	return []string{
		":" + strconv.Itoa(display),
		"-displayfd", strconv.Itoa(readyFD),
		"-auth", cookiePath,
		"-nolisten", "tcp",
		"-noreset",
		"-screen", "0", "1920x1080x24",
	}
}

// startXvfb 는 새 쿠키를 쓰고 Xvfb 를 Setsid 로 띄운 뒤, -displayfd 로 번호를
// 알릴 때까지 기다린다. 준비되지 않으면 띄운 프로세스를 죽이고 xvfb.log 끝부분을
// 담은 오류를 낸다.
func (s *Service) startXvfb(ctx context.Context, display int) (workerXvfb, error) {
	path, err := s.lookPath(s.xvfbPath)
	if err != nil {
		return workerXvfb{}, fmt.Errorf("%w: %w", ErrXvfbUnavailable, err)
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return workerXvfb{}, fmt.Errorf("lado worker display: create %s: %w", s.dir, err)
	}
	if err := s.writeNewCookie(display); err != nil {
		return workerXvfb{}, err
	}
	logFile, err := os.OpenFile(s.logPath(), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return workerXvfb{}, fmt.Errorf("lado worker display: open xvfb.log: %w", err)
	}
	// 자식은 자기 사본을 가지므로 부모 쪽은 시작 뒤 닫는다.
	defer func() { _ = logFile.Close() }()
	readyR, readyW, err := os.Pipe()
	if err != nil {
		return workerXvfb{}, fmt.Errorf("lado worker display: ready pipe: %w", err)
	}
	defer func() { _ = readyR.Close() }()

	// 요청 ctx 를 쓰지 않는다. 워커 화면은 요청이 끝나도, 데몬이 다시 떠도
	// 남아야 한다.
	cmd := aoprocess.Command(path, xvfbArgs(display, s.cookiePath())...)
	cmd.Stderr = logFile
	cmd.ExtraFiles = []*os.File{readyW}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	startErr := s.startCommand(cmd)
	_ = readyW.Close()
	if startErr != nil {
		return workerXvfb{}, fmt.Errorf("lado worker display: start Xvfb :%d: %w", display, startErr)
	}

	got, err := s.waitReady(ctx, readyR)
	if err == nil && got != display {
		err = fmt.Errorf("reported display :%d instead of :%d", got, display)
	}
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		err = fmt.Errorf("lado worker display: Xvfb :%d did not start: %w", display, err)
		if tail := s.logTail(); tail != "" {
			err = fmt.Errorf("%w; xvfb.log: %s", err, tail)
		}
		return workerXvfb{}, err
	}
	// 데몬이 떠 있는 동안 Xvfb 가 끝나면 거둔다. Setsid 라 데몬이 먼저 끝나도
	// Xvfb 는 남는다.
	go func() { _ = cmd.Wait() }()
	return workerXvfb{Display: display, PID: cmd.Process.Pid}, nil
}

// waitReady 는 Xvfb 가 ready 파이프에 쓴 화면 번호를 기다린다.
func (s *Service) waitReady(ctx context.Context, ready *os.File) (int, error) {
	type result struct {
		display int
		err     error
	}
	done := make(chan result, 1)
	go func() {
		line, err := bufio.NewReader(ready).ReadString('\n')
		if err != nil {
			done <- result{err: fmt.Errorf("exited before reporting its display: %w", err)}
			return
		}
		n, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil {
			done <- result{err: fmt.Errorf("reported an unreadable display %q", strings.TrimSpace(line))}
			return
		}
		done <- result{display: n}
	}()

	timer := time.NewTimer(s.readyTimeout)
	defer timer.Stop()
	select {
	case res := <-done:
		return res.display, res.err
	case <-timer.C:
		return 0, fmt.Errorf("no display reported within %s", s.readyTimeout)
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}
