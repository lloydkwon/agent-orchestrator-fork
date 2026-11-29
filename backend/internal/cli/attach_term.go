package cli

// LADO fork: ao attach 의 로컬 터미널 쪽 처리 — 떨어지기 키, 세션이 켠 터미널 모드의
// 되돌리기, 사람에게 보이는 알림 문구.

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// attachDetachSequences are the ways a terminal sends Ctrl-]: the plain byte,
// and the escape codes it sends instead once the attached TUI turns on the
// kitty keyboard protocol or xterm's modifyOtherKeys.
var attachDetachSequences = [][]byte{
	{0x1d},
	[]byte("\x1b[93;5u"),
	[]byte("\x1b[93;5:1u"),
	[]byte("\x1b[27;5;93~"),
}

// attachDetachIndex is where the first detach key starts in chunk, or -1.
func attachDetachIndex(chunk []byte) int {
	at := -1
	for _, seq := range attachDetachSequences {
		if i := bytes.Index(chunk, seq); i >= 0 && (at < 0 || i < at) {
			at = i
		}
	}
	return at
}

// attachTrackedModes are the DEC private modes a TUI turns on that would leave
// the local terminal unusable after a detach: the alternate screen, mouse
// reporting, focus reporting and bracketed paste. Mode 25 (cursor visible) is
// tracked the other way round.
var attachTrackedModes = []int{1049, 1047, 47, 1000, 1002, 1003, 1006, 1015, 1004, 2004}

var (
	attachDECModePattern   = regexp.MustCompile(`\x1b\[\?([0-9;]+)([hl])`)
	attachKittyKeysPattern = regexp.MustCompile(`\x1b\[([<>])[0-9;]*u`)
)

// attachTerminalModes follows the modes the session's output sets on the
// local terminal, so a detach can switch off what the session left on. The
// last few bytes of each chunk are scanned again with the next one, so an
// escape sequence split between two frames is still seen; every update is
// idempotent, so seeing one twice changes nothing.
type attachTerminalModes struct {
	tail         []byte
	enabled      map[int]bool
	cursorHidden bool
	kittyPushed  bool
}

const attachModeTail = 24

func (m *attachTerminalModes) observe(data []byte) {
	scan := append(append([]byte(nil), m.tail...), data...)
	for _, match := range attachDECModePattern.FindAllSubmatch(scan, -1) {
		on := string(match[2]) == "h"
		for _, field := range strings.Split(string(match[1]), ";") {
			mode, err := strconv.Atoi(field)
			if err != nil {
				continue
			}
			if mode == 25 {
				m.cursorHidden = !on
				continue
			}
			if m.enabled == nil {
				m.enabled = map[int]bool{}
			}
			m.enabled[mode] = on
		}
	}
	for _, match := range attachKittyKeysPattern.FindAllSubmatch(scan, -1) {
		m.kittyPushed = string(match[1]) == ">"
	}
	if len(scan) > attachModeTail {
		scan = scan[len(scan)-attachModeTail:]
	}
	m.tail = scan
}

// resetSequence switches off what the session left on and resets colors, so
// the shell gets back an ordinary terminal on a fresh line.
func (m *attachTerminalModes) resetSequence() []byte {
	var b strings.Builder
	for _, mode := range attachTrackedModes {
		if m.enabled[mode] {
			fmt.Fprintf(&b, "\x1b[?%dl", mode)
		}
	}
	if m.kittyPushed {
		b.WriteString("\x1b[<u")
	}
	if m.cursorHidden {
		b.WriteString("\x1b[?25h")
	}
	b.WriteString("\x1b[0m\r\n")
	return []byte(b.String())
}

// attachNotices are the lines ao attach prints around the session screen. Like
// ao board, it speaks Korean under a ko locale and English otherwise.
type attachNotices struct {
	korean bool
}

func attachNoticesFor(locale string) attachNotices {
	return attachNotices{korean: strings.HasPrefix(strings.ToLower(locale), "ko")}
}

func (n attachNotices) attached(id string) string {
	if n.korean {
		return fmt.Sprintf("세션 %s 에 붙었습니다. 떨어지려면 Ctrl-] 를 누르세요.", id)
	}
	return fmt.Sprintf("Attached to session %s. Press Ctrl-] to detach.", id)
}

func (n attachNotices) readOnly(reason attachReadOnlyReason) string {
	switch {
	case reason == attachReadOnlyFlag && n.korean:
		return "보기 전용: --read-only 로 붙어서 키 입력을 보내지 않습니다."
	case reason == attachReadOnlyFlag:
		return "Read-only: attached with --read-only, so keystrokes are not sent."
	case reason == attachReadOnlyLadoWorker && n.korean:
		return "보기 전용: LADO 모드 프로젝트의 워커라 키 입력을 보내지 않습니다."
	case reason == attachReadOnlyLadoWorker:
		return "Read-only: this is a worker of a LADO-mode project, so keystrokes are not sent."
	}
	return ""
}

func (n attachNotices) detached(id string) string {
	if n.korean {
		return fmt.Sprintf("세션 %s 에서 떨어졌습니다. 세션은 그대로 돕니다.", id)
	}
	return fmt.Sprintf("Detached from session %s; it keeps running.", id)
}

func (n attachNotices) ended(id string) string {
	if n.korean {
		return fmt.Sprintf("세션 %s 의 터미널이 끝났습니다.", id)
	}
	return fmt.Sprintf("The terminal of session %s has ended.", id)
}
