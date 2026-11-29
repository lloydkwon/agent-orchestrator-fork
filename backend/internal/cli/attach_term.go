package cli

// LADO fork: ao attach 의 로컬 터미널 쪽 처리 — 떨어지기 키, 세션 출력과 로컬 터미널
// 사이의 처리(replay 안의 터미널 질의 빼기, 세션이 켠 모드 따라가기와 되돌리기), 사람에게
// 보이는 알림 문구.

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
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

// The replay a newly opened terminal gets (the pty-host's ring of recent
// output, sent raw) is not marked off from the live output after it. Like the
// desktop pane (useTerminalSession's REPLAY_QUIET_MS and REPLAY_CAP_MS), ao
// attach takes the first burst for the replay: data that starts soon after
// the open and keeps coming without a pause, up to a cap.
const (
	attachReplayFirstByte = 500 * time.Millisecond
	attachReplayQuiet     = 150 * time.Millisecond
	attachReplayCap       = time.Second
)

// attachReplayClock tells whether a data frame is still part of the replay.
// It counts only the time spent waiting on the socket: ao attach reads the
// next frame once the last one is written, and on a slow terminal (one behind
// ssh) the replay's next frames wait on the socket meanwhile. A pause is the
// wait from the end of the last write to the next frame, and the cap adds up
// those waits.
type attachReplayClock struct {
	idleSince time.Time     // the open, or the end of the last write
	waited    time.Duration // time spent waiting on the socket since the open
	opened    bool
	seen      bool
	over      bool
}

func (c *attachReplayClock) open(now time.Time) {
	*c = attachReplayClock{idleSince: now, opened: true}
}

// replaying reports whether a data frame read at now belongs to the replay.
// Once a frame is not, no later frame is.
func (c *attachReplayClock) replaying(now time.Time) bool {
	if c.over || !c.opened {
		return false
	}
	limit := attachReplayQuiet
	if !c.seen {
		limit = attachReplayFirstByte
	}
	gap := now.Sub(c.idleSince)
	c.waited += gap
	if gap > limit || c.waited > attachReplayCap {
		c.over = true
		return false
	}
	c.seen = true
	return true
}

// written marks the end of writing a frame: the wait for the next one starts.
func (c *attachReplayClock) written(now time.Time) {
	c.idleSince = now
}

// attachCarryMax bounds the bytes of an unfinished escape sequence kept for
// the next frame. A real sequence that long (an image, a clipboard write) is
// no query; past the bound it is written as it is and no longer followed.
const attachCarryMax = 64 << 10

// attachScreen sits between the session's output and the local terminal. It
// follows the modes the output switches on, so a detach can switch them off,
// and while the replay is written it leaves out the terminal queries in it.
// A local terminal answers a query on standard input, and a TUI's query from
// long ago answered now would reach the live agent as typed keys. The desktop
// pane does not answer replayed queries either (XtermTerminal.tsx: "Never send
// capability replies for replayed queries to the live agent"). Live output is
// written as it came, so a query the session sends while attached is answered.
type attachScreen struct {
	mu    sync.Mutex
	carry []byte // an escape sequence not finished at the end of the last frame
	held  bool   // carry came with the replay and has not been written yet
	modes attachModes
}

// write returns the bytes of data to write to the local terminal. While
// dropQueries, the sequence the frame ends inside is held for the next frame,
// so a query split between two frames is still left out.
func (s *attachScreen) write(data []byte, dropQueries bool) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	buf := data
	if len(s.carry) > 0 {
		buf = append(append([]byte(nil), s.carry...), data...)
	}
	var out []byte
	if !dropQueries && s.held {
		out = append(out, s.carry...)
	}
	if !dropQueries {
		out = append(out, data...)
	}
	s.carry, s.held = nil, false
	for len(buf) > 0 {
		n, seq, complete := attachNextToken(buf)
		token := buf[:n]
		buf = buf[n:]
		switch {
		case !complete && len(token) <= attachCarryMax:
			s.carry, s.held = append([]byte(nil), token...), dropQueries
		case !complete:
			if dropQueries {
				out = append(out, token...)
			}
		case !seq:
			if dropQueries {
				// ENQ asks for the terminal's answerback.
				out = append(out, bytes.ReplaceAll(token, []byte{0x05}, nil)...)
			}
		case dropQueries && attachIsQuery(token):
		default:
			s.modes.observe(token)
			if dropQueries {
				out = append(out, token...)
			}
		}
	}
	return out
}

// resetSequence switches off what the session left on and resets colors, so
// the shell gets back an ordinary terminal on a fresh line.
func (s *attachScreen) resetSequence() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.modes.resetSequence()
}

// attachNextToken measures the token buf starts with: a run of text up to the
// next ESC, or one escape sequence. complete is false when buf ends inside the
// sequence. Like a terminal, a C0 control inside a CSI is part of it, CAN or
// SUB cancels a sequence, and an ESC that does not end a string starts a new
// one.
func attachNextToken(buf []byte) (n int, seq, complete bool) {
	if buf[0] != 0x1b {
		if i := bytes.IndexByte(buf, 0x1b); i >= 0 {
			return i, false, true
		}
		return len(buf), false, true
	}
	if len(buf) < 2 {
		return len(buf), true, false
	}
	switch kind := buf[1]; kind {
	case '[':
		for i := 2; i < len(buf); i++ {
			switch b := buf[i]; {
			case b >= 0x40 && b <= 0x7e, b == 0x18, b == 0x1a:
				return i + 1, true, true
			case b == 0x1b, b > 0x7e:
				return i, true, true
			}
		}
		return len(buf), true, false
	case ']', 'P', '_', '^', 'X':
		for i := 2; i < len(buf); i++ {
			switch buf[i] {
			case 0x07:
				if kind == ']' {
					return i + 1, true, true
				}
			case 0x18, 0x1a:
				return i + 1, true, true
			case 0x1b:
				if i+1 == len(buf) {
					return len(buf), true, false
				}
				if buf[i+1] == '\\' {
					return i + 2, true, true
				}
				return i, true, true
			}
		}
		return len(buf), true, false
	default:
		// ESC, intermediate bytes, then one final byte (ESC =, ESC ( B, ESC c).
		for i := 1; i < len(buf); i++ {
			switch b := buf[i]; {
			case b >= 0x20 && b <= 0x2f:
			case b >= 0x30 && b <= 0x7e:
				return i + 1, true, true
			default:
				return i, true, true
			}
		}
		return len(buf), true, false
	}
}

// attachCSI is one parsed control sequence: ESC [ prefix fields inter final.
type attachCSI struct {
	prefix byte // one of < = > ?, or 0
	fields []string
	inter  string
	final  byte
}

// parseAttachCSI parses seq, a complete ESC [ ... sequence. ok is false for a
// cancelled one, which has no final byte.
func parseAttachCSI(seq []byte) (attachCSI, bool) {
	body := seq[2:]
	if len(body) == 0 || body[len(body)-1] < 0x40 || body[len(body)-1] > 0x7e {
		return attachCSI{}, false
	}
	csi := attachCSI{final: body[len(body)-1]}
	body = body[:len(body)-1]
	if len(body) > 0 && bytes.IndexByte([]byte("<=>?"), body[0]) >= 0 {
		csi.prefix, body = body[0], body[1:]
	}
	var params, inter []byte
	for _, b := range body {
		switch {
		case b >= 0x30 && b <= 0x3f:
			params = append(params, b)
		case b >= 0x20 && b <= 0x2f:
			inter = append(inter, b)
		}
	}
	if len(params) > 0 {
		csi.fields = strings.Split(string(params), ";")
	}
	csi.inter = string(inter)
	return csi, true
}

// field is the i-th parameter, or "" when there is none.
func (c attachCSI) field(i int) string {
	if i < len(c.fields) {
		return c.fields[i]
	}
	return ""
}

// attachWindowReports are the XTWINOPS operations that answer with a report.
var attachWindowReports = map[string]bool{"11": true, "13": true, "14": true, "15": true, "16": true, "18": true, "19": true, "20": true, "21": true}

// attachIsQuery reports whether seq, one complete escape sequence, asks the
// terminal for an answer on its input: device status and cursor position,
// device attributes, terminal version, keyboard protocol, mode, setting and
// window reports, color, palette and clipboard reads, termcap and graphics
// queries.
func attachIsQuery(seq []byte) bool {
	if len(seq) < 2 {
		return false
	}
	switch seq[1] {
	case 'Z': // DECID
		return len(seq) == 2
	case '[':
		csi, ok := parseAttachCSI(seq)
		return ok && csi.isQuery()
	case ']', 'P', '_':
		body, ok := attachStringBody(seq)
		if !ok {
			return false
		}
		switch seq[1] {
		case ']':
			return attachIsOSCQuery(body)
		case 'P': // DECRQSS, XTGETTCAP
			return bytes.HasPrefix(body, []byte("$q")) || bytes.HasPrefix(body, []byte("+q"))
		default: // kitty graphics: a=q asks whether an image would load
			control, _, _ := bytes.Cut(body, []byte(";"))
			if !bytes.HasPrefix(control, []byte("G")) {
				return false
			}
			for _, kv := range bytes.Split(control[1:], []byte(",")) {
				if string(kv) == "a=q" {
					return true
				}
			}
		}
	}
	return false
}

func (c attachCSI) isQuery() bool {
	switch {
	case c.inter == "$" && (c.final == 'p' || c.final == 'w'): // DECRQM, DECRQPSR
		return c.prefix == 0 || c.prefix == '?'
	case c.inter == "*" && c.final == 'y': // DECRQCRA
		return c.prefix == 0
	case c.inter != "":
		return false
	}
	switch c.final {
	case 'n': // DSR, CPR, DECXCPR, color scheme
		return c.prefix == 0 || c.prefix == '?'
	case 'c': // DA1, DA2, DA3
		return c.prefix == 0 || c.prefix == '>' || c.prefix == '='
	case 'q': // XTVERSION (CSI Ps SP q is the cursor style)
		return c.prefix == '>'
	case 'u': // kitty keyboard flags (CSI > u pushes, CSI < u pops)
		return c.prefix == '?' && len(c.fields) == 0
	case 'm': // XTQMODKEYS
		return c.prefix == '?'
	case 'S': // XTSMGRAPHICS
		return c.prefix == '?'
	case 't': // XTWINOPS reports
		return c.prefix == 0 && attachWindowReports[c.field(0)]
	case 'x': // DECREQTPARM
		return c.prefix == 0 && (c.field(0) == "" || c.field(0) == "0" || c.field(0) == "1")
	}
	return false
}

// attachStringBody is the payload of a string sequence ended by ST, or by BEL
// for an OSC; ok is false for a cancelled one.
func attachStringBody(seq []byte) (body []byte, ok bool) {
	switch {
	case seq[1] == ']' && seq[len(seq)-1] == 0x07:
		return seq[2 : len(seq)-1], true
	case len(seq) >= 4 && seq[len(seq)-2] == 0x1b && seq[len(seq)-1] == '\\':
		return seq[2 : len(seq)-2], true
	}
	return nil, false
}

// attachIsOSCQuery reports whether an OSC asks for a value: a "?" in place of
// the value (colors 4, 10-19, clipboard 52, font 50), or an iTerm2 report.
func attachIsOSCQuery(body []byte) bool {
	if bytes.HasPrefix(body, []byte("1337;Report")) {
		return true
	}
	fields := bytes.Split(body, []byte(";"))
	for _, f := range fields[1:] {
		if string(f) == "?" {
			return true
		}
	}
	return false
}

// attachTrackedModes are the DEC private modes a TUI turns on that would leave
// the local terminal unusable after a detach, in the order a detach switches
// them off: the alternate screen, mouse reporting and its encodings, focus
// reporting, bracketed paste and application cursor keys. The application
// keypad (66, also ESC =), auto-wrap (7) and the cursor (25) are kept apart:
// the keypad is switched back with ESC >, and wrap and cursor default on.
var attachTrackedModes = []int{1049, 1047, 47, 9, 1000, 1002, 1003, 1006, 1015, 1016, 1004, 2004, 1}

// attachKittyDepthMax bounds the kitty keyboard stack a detach pops.
const attachKittyDepthMax = 64

// attachModes is what the session's output has set on the local terminal.
type attachModes struct {
	on           map[int]bool // tracked DEC private modes, and 66
	wrapOff      bool
	cursorHidden bool
	kittyDepth   int  // kitty keyboard flags pushed and not popped
	otherKeys    bool // xterm modifyOtherKeys
}

func (m *attachModes) observe(seq []byte) {
	if len(seq) < 2 {
		return
	}
	switch {
	case len(seq) == 2 && seq[1] == '=': // DECKPAM
		m.set(66, true)
	case len(seq) == 2 && seq[1] == '>': // DECKPNM
		m.set(66, false)
	case len(seq) == 2 && seq[1] == 'c': // RIS resets the local terminal as well
		*m = attachModes{}
	case seq[1] == '[':
		if csi, ok := parseAttachCSI(seq); ok {
			m.observeCSI(csi)
		}
	}
}

func (m *attachModes) observeCSI(c attachCSI) {
	switch {
	case c.prefix == '?' && c.inter == "" && (c.final == 'h' || c.final == 'l'):
		for _, f := range c.fields {
			if n, err := strconv.Atoi(f); err == nil {
				m.set(n, c.final == 'h')
			}
		}
	case c.prefix == 0 && c.inter == "!" && c.final == 'p': // DECSTR
		for _, n := range []int{1, 66, 1004, 2004} {
			m.set(n, false)
		}
		m.wrapOff, m.cursorHidden = false, false
	case c.inter == "" && c.final == 'u' && c.prefix == '>':
		m.kittyDepth = min(m.kittyDepth+1, attachKittyDepthMax)
	case c.inter == "" && c.final == 'u' && c.prefix == '<':
		pop := 1
		if n, err := strconv.Atoi(c.field(0)); err == nil && n > 0 {
			pop = n
		}
		m.kittyDepth = max(m.kittyDepth-pop, 0)
	case c.inter == "" && c.final == 'm' && c.prefix == '>' && (c.field(0) == "4" || c.field(0) == ""):
		v := c.field(1)
		m.otherKeys = c.field(0) == "4" && v != "" && v != "0"
	case c.inter == "" && c.final == 'n' && c.prefix == '>' && c.field(0) == "4":
		m.otherKeys = false
	}
}

func (m *attachModes) set(n int, on bool) {
	switch n {
	case 7:
		m.wrapOff = !on
	case 25:
		m.cursorHidden = !on
	default:
		if m.on == nil {
			m.on = map[int]bool{}
		}
		m.on[n] = on
	}
}

func (m *attachModes) resetSequence() []byte {
	var b strings.Builder
	for _, mode := range attachTrackedModes {
		if m.on[mode] {
			fmt.Fprintf(&b, "\x1b[?%dl", mode)
		}
	}
	if m.on[66] {
		b.WriteString("\x1b>")
	}
	switch {
	case m.kittyDepth == 1:
		b.WriteString("\x1b[<u")
	case m.kittyDepth > 1:
		fmt.Fprintf(&b, "\x1b[<%du", m.kittyDepth)
	}
	if m.otherKeys {
		b.WriteString("\x1b[>4m")
	}
	if m.wrapOff {
		b.WriteString("\x1b[?7h")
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
