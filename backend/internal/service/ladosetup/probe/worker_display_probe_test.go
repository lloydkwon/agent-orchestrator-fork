//go:build linux

package probe

// LADO fork (#72): LADO 워커 화면(Xvfb)에서 실제 cua-driver 를 몰아, 사람이 쓰는
// 화면의 입력 장치(`xinput list --short` 전체)가 바뀌지 않음을 잰다.
// AO_LADO_SETUP_PROBE=1 이고 사람 DISPLAY 와 Xvfb·xinput·zenity·cua-driver 가 있을
// 때만 돈다. 사람 화면에서 도는 시험이라 스스로를 지킨다: 입력 전에 list_windows 가
// 이 시험이 띄운 창만 돌려주는지 보고, 단계마다 사람 화면 목록을 맞대며, 끝에 사람
// 화면에 새로 생긴 «CUA» 마스터가 있으면 지우고 실패로 남긴다.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladodisplay"
)

// probeElectronEnv 가 Electron 실행 파일을 가리키면 워커 화면에 작은 Electron 창도
// 띄운다(선택).
const probeElectronEnv = "AO_LADO_PROBE_ELECTRON"

func TestLadoWorkerDisplayProbe(t *testing.T) {
	requireProbe(t)
	requireHumanDisplayTools(t, "Xvfb", "xinput", "zenity")
	cua := findCUADriver(t)

	human := watchHumanInput(t) // (a) 가장 먼저 걸어 가장 늦게 돈다
	display, xauthority := startWorkerDisplay(t)
	workerEnv := withWorkerDisplay(os.Environ(), display, xauthority)
	t.Logf("worker display %s, XAUTHORITY %s", display, xauthority)

	// (c) 워커 화면에 시험 앱을 띄운다.
	base := "lado-probe-" + randomHex(t, 4)
	bgTitle, fgTitle := base+"-bg", base+"-fg"
	apps := map[string]*workerApp{
		bgTitle: startZenityEntry(t, workerEnv, bgTitle),
		fgTitle: startZenityEntry(t, workerEnv, fgTitle),
	}
	if electron := os.Getenv(probeElectronEnv); electron != "" {
		apps[base+"-electron"] = startElectronWindow(t, workerEnv, electron, base+"-electron")
	}

	// (d) 워커 화면 env 의 cua-driver MCP 를 띄우고 창을 확인한다.
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	peer := startPeer(t, t.TempDir(), cua.env(workerEnv), true, cua.path, cua.args...)
	var initResult map[string]any
	peer.call(ctx, "initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "lado-worker-display-probe", "version": "1"},
	}, &initResult)
	peer.notify("notifications/initialized", nil)
	windows := waitForProbeWindows(ctx, t, peer, apps)
	human.check("after list_windows on the worker display")

	// (e) 배경 입력: 요소 토큰으로 글을 넣고 OK 를 누른다.
	driveBackgroundEntry(ctx, t, peer, windows[bgTitle], apps[bgTitle], human)
	// 포그라운드 클릭은 마지막에 시도하고 결과만 남긴다.
	tryForegroundClick(ctx, t, peer, windows[fgTitle], apps[fgTitle])
	human.check("after the foreground click attempt")
	logWorkerDisplayInput(t, workerEnv)

	// (f) cua-driver 를 끝낸 뒤 다시 맞댄다.
	stopCUADriverPeer(ctx, t, peer, cua.path)
	human.check("after cua-driver mcp exited")

	// (g) 도구를 부르지 않는 status 로만 공유 데몬을 본다.
	logCUADriverDaemon(t, cua, workerEnv)
}

// requireHumanDisplayTools 는 사람 DISPLAY 와 필요한 실행 파일이 없으면 건너뛴다.
func requireHumanDisplayTools(t *testing.T, binaries ...string) {
	t.Helper()
	if os.Getenv("DISPLAY") == "" {
		t.Skip("DISPLAY is empty: the probe compares the human X display before and after")
	}
	for _, name := range binaries {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s is not installed: %v", name, err)
		}
	}
}

// ---- (a) 사람 화면 입력 장치 ----

// humanInput 은 사람 화면의 `xinput list --short` 전체를 시험 전 값과 맞댄다.
type humanInput struct {
	t      *testing.T
	before string
}

// watchHumanInput 은 지금 목록을 적고, 끝에 사람 화면에 새로 생긴 «CUA» 마스터를
// 지우는 Cleanup 을 건다.
func watchHumanInput(t *testing.T) *humanInput {
	t.Helper()
	before, err := runHumanXinput("list", "--short")
	if err != nil {
		t.Fatalf("xinput list --short on the human display %s: %v\n%s", os.Getenv("DISPLAY"), err, before)
	}
	t.Logf("human display %s, xinput list --short before the probe:\n%s", os.Getenv("DISPLAY"), before)
	h := &humanInput{t: t, before: before}
	t.Cleanup(h.removeNewCUAMasters)
	return h
}

func (h *humanInput) check(stage string) {
	h.t.Helper()
	now, err := runHumanXinput("list", "--short")
	if err != nil {
		h.t.Errorf("xinput list --short on the human display %s: %v", stage, err)
		return
	}
	if now != h.before {
		h.t.Errorf("human display input devices changed %s\nbefore:\n%s\nnow:\n%s", stage, h.before, now)
		return
	}
	h.t.Logf("human display xinput list --short unchanged %s", stage)
}

// removeNewCUAMasters 는 시험 중 사람 화면에 생긴 «CUA» 마스터 포인터를
// remove-master 로 지우고(짝 키보드도 함께 지워진다) 시험을 실패로 표시한다.
func (h *humanInput) removeNewCUAMasters() {
	now, err := runHumanXinput("list", "--short")
	if err != nil {
		h.t.Errorf("final xinput list --short on the human display: %v", err)
		return
	}
	old := parseXinputMasters(h.before)
	for _, master := range parseXinputMasters(now) {
		if master.Kind != "pointer" || !strings.HasPrefix(master.Name, "CUA ") || slices.Contains(old, master) {
			continue
		}
		out, err := runHumanXinput("remove-master", strconv.Itoa(master.ID))
		h.t.Logf("removed the new MPX master %q id=%d (keyboard id=%d) from the human display: err=%v %s",
			master.Name, master.ID, master.Pair, err, strings.TrimSpace(out))
		h.t.Errorf("the probe left an MPX master %q id=%d on the human display", master.Name, master.ID)
	}
}

// runHumanXinput 은 이 시험 프로세스의 env, 곧 사람 화면으로 xinput 을 돌린다.
func runHumanXinput(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "xinput", args...)
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// xinputMaster 는 `xinput list --short` 의 마스터 장치 한 줄이다.
type xinputMaster struct {
	Name string
	ID   int
	Kind string // pointer 또는 keyboard
	Pair int
}

var xinputMasterLine = regexp.MustCompile(`^(.*?)\s+id=(\d+)\s+\[master (pointer|keyboard)\s+\((\d+)\)\]`)

func parseXinputMasters(list string) []xinputMaster {
	var masters []xinputMaster
	for _, line := range strings.Split(list, "\n") {
		match := xinputMasterLine.FindStringSubmatch(strings.TrimLeft(line, "⎡⎜⎣↳ \t"))
		if match == nil {
			continue
		}
		id, _ := strconv.Atoi(match[2])
		pair, _ := strconv.Atoi(match[4])
		masters = append(masters, xinputMaster{Name: match[1], ID: id, Kind: match[3], Pair: pair})
	}
	return masters
}

// ---- (b) 워커 화면 ----

// startWorkerDisplay 는 임시 DataDir 의 ladodisplay 로 워커 화면을 띄우고, 끝에
// 그 Xvfb 를 끈다(Service 에는 끄는 메서드가 없다).
func startWorkerDisplay(t *testing.T) (display, xauthority string) {
	t.Helper()
	dataDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	display, xauthority, err := ladodisplay.New(ladodisplay.Options{DataDir: dataDir}).WorkerDisplay(ctx)
	if err != nil {
		t.Fatalf("ladodisplay WorkerDisplay: %v", err)
	}
	pid := workerDisplayPID(t, dataDir)
	t.Cleanup(func() { stopWorkerXvfb(t, pid) })
	if display == os.Getenv("DISPLAY") {
		t.Fatalf("the worker display %s is the human display", display)
	}
	return display, xauthority
}

func workerDisplayPID(t *testing.T, dataDir string) int {
	t.Helper()
	var state struct {
		PID int `json:"pid"`
	}
	readJSON(t, filepath.Join(dataDir, "lado", "worker-display", "state.json"), &state)
	if state.PID <= 0 {
		t.Fatalf("worker display state has no pid")
	}
	return state.PID
}

// stopWorkerXvfb 는 SIGTERM 으로 Xvfb 가 잠금·소켓을 지우게 하고, 끝나지 않으면
// SIGKILL 한다.
func stopWorkerXvfb(t *testing.T, pid int) {
	_ = syscall.Kill(pid, syscall.SIGTERM)
	deadline := time.Now().Add(5 * time.Second)
	for probeProcessAlive(pid) {
		if time.Now().After(deadline) {
			t.Errorf("worker Xvfb pid %d did not exit on SIGTERM; killing it", pid)
			_ = syscall.Kill(pid, syscall.SIGKILL)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// probeProcessAlive 는 /proc/<pid> 가 있고 좀비가 아닌지다.
func probeProcessAlive(pid int) bool {
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	return len(fields) > 0 && fields[0] != "Z" && fields[0] != "X"
}

// withWorkerDisplay 는 env 에서 DISPLAY·XAUTHORITY 만 워커 화면 값으로 바꾼다.
func withWorkerDisplay(env []string, display, xauthority string) []string {
	out := slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		return strings.HasPrefix(entry, "DISPLAY=") || strings.HasPrefix(entry, "XAUTHORITY=")
	})
	return append(out, "DISPLAY="+display, "XAUTHORITY="+xauthority)
}

// ---- (c) 워커 화면의 시험 앱 ----

// workerApp 은 워커 화면에 띄운 시험 앱 프로세스다.
type workerApp struct {
	cmd    *exec.Cmd
	stdout *tailBuffer
	done   chan struct{}
}

func startWorkerApp(t *testing.T, env []string, name string, args ...string) *workerApp {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := aoprocess.CommandContext(ctx, name, args...)
	aoprocess.ConfigureTreeCancellation(cmd)
	cmd.Env = env
	app := &workerApp{cmd: cmd, stdout: &tailBuffer{limit: 4 << 10}, done: make(chan struct{})}
	cmd.Stdout = app.stdout
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatalf("start %s on the worker display: %v", name, err)
	}
	go func() {
		_ = cmd.Wait()
		close(app.done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-app.done:
		case <-time.After(10 * time.Second):
			t.Errorf("%s pid %d did not exit", name, cmd.Process.Pid)
		}
	})
	return app
}

func (a *workerApp) pid() int { return a.cmd.Process.Pid }

// exited 는 timeout 안에 앱이 끝났는지다.
func (a *workerApp) exited(timeout time.Duration) bool {
	select {
	case <-a.done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// startZenityEntry 는 GTK3 입력 창을 띄운다. 단추 이름이 OK·Cancel 이 되게
// 로캘을 C 로 둔다.
func startZenityEntry(t *testing.T, env []string, title string) *workerApp {
	t.Helper()
	env = append(slices.Clone(env), "LC_ALL=C.UTF-8", "LANG=C.UTF-8", "LANGUAGE=")
	return startWorkerApp(t, env, "zenity", "--entry", "--title", title, "--text", "LADO worker display probe")
}

const probeElectronMain = `const { app, BrowserWindow } = require("electron");
app.setPath("userData", process.env.LADO_PROBE_USER_DATA);
app.whenReady().then(() => {
  const title = process.env.LADO_PROBE_TITLE;
  const win = new BrowserWindow({ width: 480, height: 320, title });
  win.on("page-title-updated", (event) => event.preventDefault());
  win.loadURL("data:text/html;charset=utf-8," + encodeURIComponent("<title>" + title + "</title><input aria-label=probe>"));
});
app.on("window-all-closed", () => app.quit());
`

// startElectronWindow 는 작은 페이지 하나의 Electron 창을 띄운다. 사용자 데이터는
// 임시 폴더에 둔다.
func startElectronWindow(t *testing.T, env []string, electron, title string) *workerApp {
	t.Helper()
	if info, err := os.Stat(electron); err != nil || info.IsDir() {
		t.Fatalf("%s=%s is not an Electron executable: %v", probeElectronEnv, electron, err)
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "package.json"), `{"name":"lado-worker-display-probe","main":"main.js"}`, 0o600)
	writeFile(t, filepath.Join(dir, "main.js"), probeElectronMain, 0o600)
	env = append(slices.Clone(env), "LADO_PROBE_TITLE="+title, "LADO_PROBE_USER_DATA="+t.TempDir())
	return startWorkerApp(t, env, electron, "--no-sandbox", "--disable-gpu", dir)
}

// ---- (d) cua-driver MCP ----

// cuaDriverCommand 는 cua-driver MCP 를 띄우는 명령이다.
type cuaDriverCommand struct {
	path  string
	args  []string
	extra map[string]string // 사용자 설정에서 온 서버 env
}

// env 는 base 에 설정의 서버 env 를 더한다.
func (c cuaDriverCommand) env(base []string) []string {
	out := slices.Clone(base)
	for _, key := range sortedKeys(c.extra) {
		out = append(out, key+"="+c.extra[key])
	}
	return out
}

// findCUADriver 는 PATH 의 cua-driver 를, 없으면 ~/.claude.json 의
// mcpServers.cua-driver 를 쓴다. 둘 다 없으면 건너뛴다.
func findCUADriver(t *testing.T) cuaDriverCommand {
	t.Helper()
	if path, err := exec.LookPath("cua-driver"); err == nil {
		return cuaDriverCommand{path: path, args: []string{"mcp"}}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("cua-driver is not on PATH and the home folder is unknown: %v", err)
	}
	var root struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	data, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err == nil {
		err = json.Unmarshal(data, &root)
	}
	server, ok := root.MCPServers["cua-driver"]
	if err != nil || !ok || server.Command == "" {
		t.Skipf("cua-driver is neither on PATH nor in ~/.claude.json mcpServers (%v)", err)
	}
	return cuaDriverCommand{path: server.Command, args: server.Args, extra: server.Env}
}

// probeWindow 는 list_windows 의 창 하나다.
type probeWindow struct {
	PID      *int   `json:"pid"`
	WindowID int64  `json:"window_id"`
	Title    string `json:"title"`
	AppName  string `json:"app_name"`
}

// waitForProbeWindows 는 띄운 앱의 창이 모두 보일 때까지 list_windows 를 부르고,
// 돌려받은 창의 pid 가 모두 띄운 프로세스나 그 자손일 때만 창을 돌려준다. 아니면
// 입력 동작 없이 바로 실패한다.
func waitForProbeWindows(ctx context.Context, t *testing.T, peer *rpcPeer, apps map[string]*workerApp) map[string]probeWindow {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		var listed struct {
			Windows []probeWindow `json:"windows"`
		}
		decodeStructured(t, callTool(ctx, t, peer, "list_windows", map[string]any{}), &listed)
		found := map[string]probeWindow{}
		for _, window := range listed.Windows {
			if _, ok := apps[window.Title]; ok {
				found[window.Title] = window
			}
		}
		if len(found) == len(apps) {
			requireOnlyProbeWindows(t, listed.Windows, apps)
			return found
		}
		if time.Now().After(deadline) {
			t.Fatalf("list_windows did not show every probe window within 30s: got %+v, want titles %v", listed.Windows, sortedKeys(apps))
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func requireOnlyProbeWindows(t *testing.T, windows []probeWindow, apps map[string]*workerApp) {
	t.Helper()
	var roots []int
	for _, app := range apps {
		roots = append(roots, app.pid())
	}
	allowed := append(probeDescendants(roots), roots...)
	for _, window := range windows {
		if window.PID == nil || !slices.Contains(allowed, *window.PID) {
			t.Fatalf("list_windows returned a window the probe did not launch, so no input was sent: %+v (probe pids %v)", window, allowed)
		}
		t.Logf("worker display window %d pid %d %q app=%s", window.WindowID, *window.PID, window.Title, window.AppName)
	}
}

// probeDescendants 는 /proc 의 부모 pid 로 roots 의 자손을 모은다.
func probeDescendants(roots []int) []int {
	children := map[int][]int{}
	entries, _ := os.ReadDir("/proc")
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		if ppid, ok := probeParentPID(pid); ok {
			children[ppid] = append(children[ppid], pid)
		}
	}
	var out []int
	queue := slices.Clone(roots)
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		out = append(out, children[pid]...)
		queue = append(queue, children[pid]...)
	}
	return out
}

func probeParentPID(pid int) (int, bool) {
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, false
	}
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	if len(fields) < 2 {
		return 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	return ppid, err == nil
}

// mcpToolResult 는 MCP tools/call 결과다.
type mcpToolResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent"`
	IsError           bool            `json:"isError"`
}

func (r mcpToolResult) text() string {
	var parts []string
	for _, item := range r.Content {
		if item.Type == "text" {
			parts = append(parts, item.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// tryTool 은 tools/call 을 보내고 응답을 기다린다. JSON-RPC 오류도 돌려준다.
func tryTool(ctx context.Context, peer *rpcPeer, name string, args map[string]any) (mcpToolResult, error) {
	peer.nextID++
	id := strconv.Itoa(peer.nextID)
	peer.write(map[string]any{"id": peer.nextID, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	for {
		frame, ok := peer.next(ctx)
		if !ok {
			if err := ctx.Err(); err != nil {
				return mcpToolResult{}, fmt.Errorf("%s: no response: %w\nstderr: %s", name, err, peer.stderr.String())
			}
			return mcpToolResult{}, fmt.Errorf("%s: %s closed its output\nstderr: %s", name, peer.name, peer.stderr.String())
		}
		if frame.Method != "" {
			peer.dispatch(frame)
			continue
		}
		if string(frame.ID) != id {
			continue
		}
		if frame.Error != nil {
			return mcpToolResult{}, fmt.Errorf("%s: JSON-RPC error %d %s %s", name, frame.Error.Code, frame.Error.Message, frame.Error.Data)
		}
		var result mcpToolResult
		if err := json.Unmarshal(frame.Result, &result); err != nil {
			return mcpToolResult{}, fmt.Errorf("%s: decode %s: %w", name, frame.Result, err)
		}
		return result, nil
	}
}

// callTool 은 tryTool 이 실패하거나 도구가 isError 를 돌려주면 시험을 멈춘다.
func callTool(ctx context.Context, t *testing.T, peer *rpcPeer, name string, args map[string]any) mcpToolResult {
	t.Helper()
	result, err := tryTool(ctx, peer, name, args)
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("%s %v returned an error: %s", name, args, result.text())
	}
	return result
}

func decodeStructured(t *testing.T, result mcpToolResult, out any) {
	t.Helper()
	if err := json.Unmarshal(result.StructuredContent, out); err != nil {
		t.Fatalf("decode structuredContent %s: %v", result.StructuredContent, err)
	}
}

// ---- (e) 입력 ----

// probeElement 는 get_window_state 의 요소 하나다.
type probeElement struct {
	Token string `json:"element_token"`
	Role  string `json:"role"`
	Label string `json:"label"`
}

// probeWindowState 는 get_window_state 결과에서 쓰는 것이다.
type probeWindowState struct {
	Elements           []probeElement `json:"elements"`
	ScreenshotFile     string         `json:"screenshot_file_path"`
	ScreenshotWidth    int            `json:"screenshot_width"`
	ScreenshotHeight   int            `json:"screenshot_height"`
	ScreenshotComposed bool           `json:"screenshot_composited"`
}

// readWindowState 는 요소 목록과 스크린샷 파일을 받고, 스크린샷이 PNG 인지 본다.
func readWindowState(ctx context.Context, t *testing.T, peer *rpcPeer, window probeWindow) probeWindowState {
	t.Helper()
	shot := filepath.Join(t.TempDir(), "window.png")
	result := callTool(ctx, t, peer, "get_window_state", map[string]any{
		"pid": *window.PID, "window_id": window.WindowID, "tree_format": "elements", "screenshot_out_file": shot,
	})
	var state probeWindowState
	decodeStructured(t, result, &state)
	data, err := os.ReadFile(shot)
	if err != nil || !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) || state.ScreenshotWidth <= 0 {
		t.Fatalf("get_window_state of %q gave no PNG screenshot (file %q, %dx%d, read err %v): %s",
			window.Title, state.ScreenshotFile, state.ScreenshotWidth, state.ScreenshotHeight, err, result.text())
	}
	t.Logf("get_window_state %q: %d elements, screenshot %dx%d (%d bytes, composited=%v)",
		window.Title, len(state.Elements), state.ScreenshotWidth, state.ScreenshotHeight, len(data), state.ScreenshotComposed)
	return state
}

func findProbeElement(t *testing.T, state probeWindowState, what string, match func(probeElement) bool) probeElement {
	t.Helper()
	for _, element := range state.Elements {
		if match(element) {
			return element
		}
	}
	t.Fatalf("no %s element in %+v", what, state.Elements)
	return probeElement{}
}

func isProbeTextBox(e probeElement) bool { return strings.Contains(e.Role, "text") }
func isProbeOK(e probeElement) bool      { return e.Role == "button" && e.Label == "OK" }

// driveBackgroundEntry 는 배경 입력(요소 토큰)으로 글을 넣고 OK 를 눌러, zenity 가
// 그 글을 내놓고 끝나는지 본다. 단계마다 사람 화면 목록을 맞댄다.
func driveBackgroundEntry(ctx context.Context, t *testing.T, peer *rpcPeer, window probeWindow, app *workerApp, human *humanInput) {
	t.Helper()
	state := readWindowState(ctx, t, peer, window)
	human.check("after get_window_state on the worker display")
	textBox := findProbeElement(t, state, "text box", isProbeTextBox)
	ok := findProbeElement(t, state, "OK button", isProbeOK)
	secret := "lado-typed-" + randomHex(t, 4)
	typed := callTool(ctx, t, peer, "type_text", map[string]any{"element_token": textBox.Token, "text": secret})
	t.Logf("type_text by element token: %s", compactResult(typed))
	clicked := callTool(ctx, t, peer, "click", map[string]any{"element_token": ok.Token})
	t.Logf("click OK by element token: %s", compactResult(clicked))
	if !app.exited(10 * time.Second) {
		t.Errorf("zenity %q did not close after the OK click", window.Title)
	} else if got := strings.TrimSpace(app.stdout.String()); got != secret {
		t.Errorf("zenity %q returned %q, want the typed %q", window.Title, got, secret)
	} else {
		t.Logf("zenity %q returned the typed text: background input reached the worker display", window.Title)
	}
	human.check("after typing and clicking OK by element token")
}

// tryForegroundClick 는 delivery_mode foreground 클릭을 시도하고 결과만 남긴다.
// 요소 토큰으로 먼저 하고, 창이 남아 있으면 창 가운데 픽셀로 한 번 더 한다.
func tryForegroundClick(ctx context.Context, t *testing.T, peer *rpcPeer, window probeWindow, app *workerApp) {
	t.Helper()
	state := readWindowState(ctx, t, peer, window)
	ok := findProbeElement(t, state, "OK button", isProbeOK)
	result, err := tryTool(ctx, peer, "click", map[string]any{"element_token": ok.Token, "delivery_mode": "foreground"})
	closed := app.exited(5 * time.Second)
	t.Logf("FOREGROUND element click on %q: err=%v isError=%v zenity closed=%v result=%s",
		window.Title, err, result.IsError, closed, compactResult(result))
	if closed {
		return
	}
	result, err = tryTool(ctx, peer, "click", map[string]any{
		"pid": *window.PID, "window_id": window.WindowID, "delivery_mode": "foreground",
		"x": state.ScreenshotWidth / 2, "y": state.ScreenshotHeight / 2,
	})
	t.Logf("FOREGROUND pixel click at the window centre of %q: err=%v isError=%v result=%s",
		window.Title, err, result.IsError, compactResult(result))
}

// compactResult 는 로그용으로 결과의 글과 구조를 줄여 보인다.
func compactResult(result mcpToolResult) string {
	text := strings.Join(strings.Fields(result.text()), " ")
	structured := string(result.StructuredContent)
	if len(structured) > 900 {
		structured = structured[:900] + "…"
	}
	return fmt.Sprintf("text=%q structured=%s", text, structured)
}

// logWorkerDisplayInput 은 워커 화면의 입력 장치를 기록한다(cua-driver 가 그쪽에
// MPX 묶음을 만들었는지).
func logWorkerDisplayInput(t *testing.T, workerEnv []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "xinput", "list", "--short")
	cmd.Env = workerEnv
	out, err := cmd.CombinedOutput()
	t.Logf("worker display xinput list --short (err=%v):\n%s", err, out)
}

// ---- (f)·(g) cua-driver 끝내기와 공유 데몬 ----

// stopCUADriverPeer 는 세션을 끝내고 stdin 을 닫아 cua-driver mcp 가 끝나기를
// 기다린다. 끝나지 않으면 이 시험의 자식 cua-driver 에 SIGTERM 을 보낸다.
func stopCUADriverPeer(ctx context.Context, t *testing.T, peer *rpcPeer, binary string) {
	t.Helper()
	if result, err := tryTool(ctx, peer, "end_session", map[string]any{}); err != nil || result.IsError {
		t.Logf("end_session: err=%v %s", err, result.text())
	}
	_ = peer.stdin.Close()
	if drainPeer(peer, 15*time.Second) {
		return
	}
	for _, pid := range probeDescendants([]int{os.Getpid()}) {
		if exe, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "exe")); err == nil && filepath.Base(exe) == filepath.Base(resolvedPath(binary)) {
			t.Logf("cua-driver mcp pid %d kept running after stdin closed; sending SIGTERM", pid)
			_ = syscall.Kill(pid, syscall.SIGTERM)
		}
	}
	if !drainPeer(peer, 15*time.Second) {
		t.Errorf("cua-driver mcp did not exit")
	}
}

// drainPeer 는 cua-driver 의 stdout 이 닫힐 때까지 남은 프레임을 버린다.
func drainPeer(peer *rpcPeer, timeout time.Duration) bool {
	deadline := time.After(timeout)
	for {
		select {
		case _, ok := <-peer.frames:
			if !ok {
				return true
			}
		case <-deadline:
			return false
		}
	}
}

func resolvedPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

// logCUADriverDaemon 은 워커 env 로 `cua-driver status` 만 부르고(도구를 부르지
// 않아 데몬을 새로 띄우지 않는다), 같은 사용자의 `cua-driver serve` 가 어느
// 화면에 붙었는지 기록한다.
func logCUADriverDaemon(t *testing.T, cua cuaDriverCommand, workerEnv []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cua.path, "status")
	cmd.Env = cua.env(workerEnv)
	out, err := cmd.CombinedOutput()
	t.Logf("STATUS cua-driver status with the worker env (err=%v):\n%s", err, out)
	for _, daemon := range cuaDriverServeProcesses() {
		t.Logf("STATUS shared daemon pid %d (%s): DISPLAY=%q XAUTHORITY=%q", daemon.pid, daemon.argv, daemon.display, daemon.xauthority)
	}
}

type cuaDaemon struct {
	pid                 int
	argv                string
	display, xauthority string
}

// cuaDriverServeProcesses 는 같은 uid 의 `cua-driver serve` 프로세스와 그 env 의
// 화면을 읽는다.
func cuaDriverServeProcesses() []cuaDaemon {
	var daemons []cuaDaemon
	entries, _ := os.ReadDir("/proc")
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		dir := filepath.Join("/proc", entry.Name())
		info, err := os.Stat(dir)
		if err != nil || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, "cmdline"))
		argv := strings.Split(string(bytes.TrimRight(raw, "\x00")), "\x00")
		if err != nil || len(argv) < 2 || filepath.Base(argv[0]) != "cua-driver" || !slices.Contains(argv[1:], "serve") {
			continue
		}
		daemon := cuaDaemon{pid: pid, argv: strings.Join(argv, " ")}
		environ, err := os.ReadFile(filepath.Join(dir, "environ"))
		if err != nil {
			daemon.display = "<environ unreadable: " + err.Error() + ">"
		}
		for _, entry := range strings.Split(string(environ), "\x00") {
			if value, ok := strings.CutPrefix(entry, "DISPLAY="); ok {
				daemon.display = value
			}
			if value, ok := strings.CutPrefix(entry, "XAUTHORITY="); ok {
				daemon.xauthority = value
			}
		}
		daemons = append(daemons, daemon)
	}
	return daemons
}
