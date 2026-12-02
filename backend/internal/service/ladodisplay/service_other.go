//go:build !linux

package ladodisplay

import "context"

// WorkerDisplay 는 Linux 가 아닌 OS 에서 늘 ErrXvfbUnavailable 을 돌려준다.
// macOS·Windows 의 워커 화면은 바꾸지 않는다(#72).
func (s *Service) WorkerDisplay(_ context.Context) (display, xauthority string, err error) {
	return "", "", ErrXvfbUnavailable
}
