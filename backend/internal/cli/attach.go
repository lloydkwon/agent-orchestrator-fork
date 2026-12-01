package cli

// LADO fork: ao attach 는 터미널에서 떠 있는 터미널 모드 세션의 화면에 하나 더 붙는다.
// 프로세스는 계속 AO 의 pty-host 가 돌리고, 이 명령은 데스크톱 앱처럼 데몬의 /mux
// 웹소켓으로 그 세션의 터미널을 연다. 세션을 시작하거나 끝내지 않는다.

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/spf13/cobra"
)

// attachReadLimit bounds one server frame. The daemon merges queued PTY output
// into data frames of up to 256 KiB, which base64 and the JSON envelope grow;
// coder/websocket's 32 KiB default would drop the connection on a repaint.
const attachReadLimit = 4 << 20

// attachDialTimeout bounds the WebSocket handshake with the loopback daemon.
const attachDialTimeout = 10 * time.Second

// attachCloseTimeout bounds handing the terminal back on a detach.
const attachCloseTimeout = 2 * time.Second

// attachRoleDriver mirrors internal/terminal's roleDriver: while this client
// is attached its grid is the PTY's grid, because terminal text cannot scale.
const attachRoleDriver = "driver"

type attachOptions struct {
	readOnly bool
}

// attachSessionDTO mirrors the session read-model fields ao attach needs.
type attachSessionDTO struct {
	ID               string `json:"id"`
	ProjectID        string `json:"projectId"`
	Kind             string `json:"kind"`
	Mode             string `json:"mode"`
	IsTerminated     bool   `json:"isTerminated"`
	TerminalHandleID string `json:"terminalHandleId"`
}

type attachSessionResponse struct {
	Session attachSessionDTO `json:"session"`
}

// attachLadoSettingsResponse mirrors the one LADO project setting ao attach
// reads from GET /api/v1/lado/projects/{projectId}/settings.
type attachLadoSettingsResponse struct {
	LadoMode bool `json:"ladoMode"`
}

// attachClientFrame and attachServerFrame mirror internal/terminal's wire
// frames (protocol.go) for the "terminal" channel.
type attachClientFrame struct {
	Ch   string `json:"ch"`
	ID   string `json:"id,omitempty"`
	Type string `json:"type"`
	Data string `json:"data,omitempty"`
	Cols uint16 `json:"cols,omitempty"`
	Rows uint16 `json:"rows,omitempty"`
	Role string `json:"role,omitempty"`
}

type attachServerFrame struct {
	Ch    string `json:"ch"`
	ID    string `json:"id,omitempty"`
	Type  string `json:"type"`
	Data  string `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

// attachReadOnlyReason says why keystrokes are not sent; empty means they are.
type attachReadOnlyReason int

const (
	attachInputAllowed attachReadOnlyReason = iota
	attachReadOnlyFlag
	attachReadOnlyLadoWorker
)

func newAttachCommand(ctx *commandContext) *cobra.Command {
	var opts attachOptions
	cmd := &cobra.Command{
		Use:   "attach <session-id>",
		Short: "Attach this terminal to a running terminal-mode session",
		Long: "Attach this terminal to the screen of a running terminal-mode session, as one more view next to the desktop app. " +
			"Keystrokes go to the session; press Ctrl-] to detach, which leaves the session running. " +
			"A worker of a LADO-mode project is read-only, and --read-only makes any session read-only. " +
			"While attached, this terminal's size is the session terminal's size.",
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			return ctx.attachSession(cmd.Context(), args[0], opts)
		},
	}
	cmd.Flags().BoolVar(&opts.readOnly, "read-only", false, "Watch the session without sending keystrokes")
	return cmd
}

func (c *commandContext) attachSession(ctx context.Context, id string, opts attachOptions) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return usageError{errors.New("usage: ao attach <session-id>")}
	}
	session, err := c.attachTarget(ctx, id)
	if err != nil {
		return err
	}
	reason := attachReadOnlyFlag
	if !opts.readOnly {
		if reason, err = c.attachInputPolicy(ctx, session); err != nil {
			return err
		}
	}
	in, ok := c.deps.In.(*os.File)
	if !ok || !term.IsTerminal(in.Fd()) {
		return errors.New("ao attach needs a terminal: standard input is not a terminal")
	}
	conn, err := c.dialTerminalMux(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.CloseNow() }()

	notices := attachNoticesFor(boardLocale())
	_, _ = fmt.Fprintln(c.deps.Err, notices.attached(id))
	if line := notices.readOnly(reason); line != "" {
		_, _ = fmt.Fprintln(c.deps.Err, line)
	}
	end, err := runAttach(ctx, conn, attachIO{
		in: in, out: c.deps.Out, handle: session.TerminalHandleID, readOnly: reason != attachInputAllowed,
	})
	switch {
	case err != nil:
		return err
	case end == attachEndExited:
		_, _ = fmt.Fprintln(c.deps.Err, notices.ended(id))
	default:
		_, _ = fmt.Fprintln(c.deps.Err, notices.detached(id))
	}
	return nil
}

// attachTarget reads the session and refuses one ao attach cannot show.
func (c *commandContext) attachTarget(ctx context.Context, id string) (attachSessionDTO, error) {
	var res attachSessionResponse
	if err := c.getJSON(ctx, "sessions/"+url.PathEscape(id), &res); err != nil {
		return attachSessionDTO{}, fmt.Errorf("attach to session %s: %w", id, err)
	}
	s := res.Session
	switch {
	case s.Mode == "chat":
		return s, fmt.Errorf("session %s is a chat-mode session: ao attach works only with terminal-mode sessions", id)
	case s.IsTerminated:
		return s, fmt.Errorf("session %s has ended: ao attach works only with a running session", id)
	case s.TerminalHandleID == "":
		return s, fmt.Errorf("session %s has no terminal to attach to yet", id)
	}
	return s, nil
}

// attachInputPolicy keeps LADO's ao send line: other sessions cannot type into
// a worker of a LADO-mode project, so ao attach only watches one. Orchestrators
// and workers of other projects take keystrokes.
func (c *commandContext) attachInputPolicy(ctx context.Context, s attachSessionDTO) (attachReadOnlyReason, error) {
	if s.Kind == "orchestrator" || s.ProjectID == "" {
		return attachInputAllowed, nil
	}
	var res attachLadoSettingsResponse
	if err := c.getJSON(ctx, "lado/projects/"+url.PathEscape(s.ProjectID)+"/settings", &res); err != nil {
		return attachInputAllowed, fmt.Errorf("read the LADO mode of project %s: %w", s.ProjectID, err)
	}
	if res.LadoMode {
		return attachReadOnlyLadoWorker, nil
	}
	return attachInputAllowed, nil
}

// dialTerminalMux opens the daemon's terminal WebSocket, the one the desktop
// app attaches through.
func (c *commandContext) dialTerminalMux(ctx context.Context) (*websocket.Conn, error) {
	httpURL, err := c.daemonURL(ctx, "/mux")
	if err != nil {
		return nil, err
	}
	wsURL := "ws" + strings.TrimPrefix(httpURL, "http")
	// coder/websocket refuses a client with a Timeout: the socket is long-lived.
	client := *c.deps.HTTPClient
	client.Timeout = 0
	dialCtx, cancel := context.WithTimeout(ctx, attachDialTimeout)
	defer cancel()
	conn, resp, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{HTTPClient: &client})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			return nil, fmt.Errorf("open the daemon terminal socket: HTTP %d: %w", resp.StatusCode, err)
		}
		return nil, daemonUnavailableError{message: fmt.Sprintf("open the daemon terminal socket: %v", err), cause: err}
	}
	conn.SetReadLimit(attachReadLimit)
	return conn, nil
}

// attachEnd is how an attach loop finished without an error.
type attachEnd int

const (
	attachEndDetached attachEnd = iota
	attachEndExited
)

type attachIO struct {
	in       *os.File
	out      io.Writer
	handle   string
	readOnly bool
}

type attachResult struct {
	end attachEnd
	err error
}

// runAttach opens the session terminal as a driver, switches the local
// terminal to raw mode and pipes bytes both ways until the user detaches, the
// session terminal ends, or the socket fails. The local terminal is restored on
// every path.
func runAttach(ctx context.Context, conn *websocket.Conn, tio attachIO) (attachEnd, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Catch the stop signals before the terminal goes raw, so no window is left
	// in which one would end the process with the terminal still raw.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, attachStopSignals...)
	defer signal.Stop(stop)

	cols, rows := attachTerminalSize(tio.in)
	open := attachClientFrame{Ch: "terminal", ID: tio.handle, Type: "open", Cols: cols, Rows: rows, Role: attachRoleDriver}
	if err := wsjson.Write(ctx, conn, open); err != nil {
		return 0, fmt.Errorf("open the session terminal: %w", err)
	}

	state, err := term.MakeRaw(tio.in.Fd())
	if err != nil {
		return 0, fmt.Errorf("switch the terminal to raw mode: %w", err)
	}
	screen := &attachScreen{}
	serverDone := make(chan struct{})
	defer func() {
		// No session output may reach the terminal after the reset, or it could
		// switch a mode back on: stop the reader first. Cancelling its context
		// closes the socket, so it returns at once.
		cancel()
		select {
		case <-serverDone:
		case <-time.After(attachCloseTimeout):
		}
		_, _ = tio.out.Write(screen.resetSequence())
		_ = term.Restore(tio.in.Fd(), state)
	}()

	results := make(chan attachResult, 3)
	go func() {
		defer close(serverDone)
		attachReadServer(ctx, conn, tio, screen, results)
	}()
	go attachReadKeys(ctx, conn, tio, results)
	go watchAttachResize(ctx, func() {
		if c, r := attachTerminalSize(tio.in); c != cols || r != rows {
			cols, rows = c, r
			_ = wsjson.Write(ctx, conn, attachClientFrame{Ch: "terminal", ID: tio.handle, Type: "resize", Cols: c, Rows: r})
		}
	})
	var res attachResult
	select {
	case res = <-results:
	case <-stop:
		res = attachResult{end: attachEndDetached}
	case <-ctx.Done():
		res = attachResult{end: attachEndDetached}
	}
	if res.err == nil && res.end == attachEndDetached {
		// Leave the PTY to the other viewers: closing the terminal hands the
		// grid back before the socket goes.
		closeCtx, closeCancel := context.WithTimeout(context.WithoutCancel(ctx), attachCloseTimeout)
		_ = wsjson.Write(closeCtx, conn, attachClientFrame{Ch: "terminal", ID: tio.handle, Type: "close"})
		closeCancel()
		_ = conn.Close(websocket.StatusNormalClosure, "detached")
	}
	return res.end, res.err
}

// attachReadServer copies PTY output to the local terminal and reports the end
// of the session terminal or of the socket. The replay that follows the open
// goes through without its terminal queries (see attachScreen).
func attachReadServer(ctx context.Context, conn *websocket.Conn, tio attachIO, screen *attachScreen, results chan<- attachResult) {
	opened := false
	var replay attachReplayClock
	for {
		var frame attachServerFrame
		if err := wsjson.Read(ctx, conn, &frame); err != nil {
			if ctx.Err() == nil {
				results <- attachResult{err: fmt.Errorf("lost the connection to the AO daemon: %w", err)}
			}
			return
		}
		if frame.Ch != "terminal" || (frame.ID != "" && frame.ID != tio.handle) {
			continue
		}
		switch frame.Type {
		case "opened":
			opened = true
			replay.open(time.Now())
		case "data":
			data, err := base64.StdEncoding.DecodeString(frame.Data)
			if err != nil {
				continue
			}
			out := screen.write(data, replay.replaying(time.Now()))
			if len(out) > 0 {
				if _, err := tio.out.Write(out); err != nil {
					results <- attachResult{err: fmt.Errorf("write the session screen: %w", err)}
					return
				}
			}
			// A slow terminal holds the next frame on the socket while this
			// one is written; that time is no pause in the replay.
			replay.written(time.Now())
		case "exited":
			if !opened {
				results <- attachResult{err: errors.New("the session terminal is not running")}
				return
			}
			results <- attachResult{end: attachEndExited}
			return
		case "error":
			// After the open, the daemon reports refused keystrokes (an exclusive
			// session operation holds input) here; the attach goes on.
			if !opened {
				results <- attachResult{err: fmt.Errorf("open the session terminal: %s", frame.Error)}
				return
			}
		}
	}
}

// attachReadKeys forwards keystrokes until the detach key. A read-only attach
// reads only to see the detach key.
func attachReadKeys(ctx context.Context, conn *websocket.Conn, tio attachIO, results chan<- attachResult) {
	buf := make([]byte, 4096)
	for {
		n, err := tio.in.Read(buf)
		if ctx.Err() != nil {
			return
		}
		if n > 0 {
			chunk := buf[:n]
			at := attachDetachIndex(chunk)
			if at >= 0 {
				chunk = chunk[:at]
			}
			if !tio.readOnly && len(chunk) > 0 {
				frame := attachClientFrame{Ch: "terminal", ID: tio.handle, Type: "data", Data: base64.StdEncoding.EncodeToString(chunk)}
				if err := wsjson.Write(ctx, conn, frame); err != nil {
					results <- attachResult{err: fmt.Errorf("send keystrokes: %w", err)}
					return
				}
			}
			if at >= 0 {
				results <- attachResult{end: attachEndDetached}
				return
			}
		}
		if err != nil {
			results <- attachResult{err: fmt.Errorf("read the terminal: %w", err)}
			return
		}
	}
}

// attachTerminalSize is the local terminal's grid, or 80x24 when it cannot be
// read.
func attachTerminalSize(in *os.File) (cols, rows uint16) {
	w, h, err := term.GetSize(in.Fd())
	if err != nil || w <= 0 || h <= 0 || w > 0xffff || h > 0xffff {
		return 80, 24
	}
	return uint16(w), uint16(h)
}
