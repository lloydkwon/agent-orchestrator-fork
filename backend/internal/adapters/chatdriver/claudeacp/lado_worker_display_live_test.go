//go:build linux

package claudeacp

// LADO fork (#72): LADO 워커의 cua-driver MCP 가 실제 Chat 경로(chat-host →
// claude-agent-acp → claude → cua-driver)에서 워커 화면(Xvfb)으로 도는지 잰다.
// AO_LIVE_CLAUDE_ACP=1 이고 사람 DISPLAY 와 Xvfb·xinput·zenity 가 있을 때만 돌고,
// 사용자의 실제 설정과 로그인을 쓴다.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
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

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/claudecode"
	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/chatdriver/persistenthost"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladodisplay"
)

// liveLadoWorkerDisplayPrompt 는 모델이 cua-driver 의 list_windows 만 한 번 부르고
// 창 제목만 돌려주게 한다.
const liveLadoWorkerDisplayPrompt = `Call the cua-driver MCP tool list_windows exactly once, with no arguments. Do not call any other tool.
Then return only one JSON object, no prose and no code fence:
{"titles": [the title of every window that list_windows returned]}`

// Run explicitly with AO_LIVE_CLAUDE_ACP=1. It starts a worker display, puts a
// zenity window on it, and starts a real Claude Code Chat with a covered LADO
// worker's markers, an allow list holding only cua-driver, and the worker
// display's DISPLAY and XAUTHORITY (the two values the session manager hook
// adds). The model's list_windows must see the zenity window, the cua-driver
// under the chat host must carry the worker display in its environment, and
// the human display's input devices must stay the same.
func TestLiveLadoWorkerDisplay(t *testing.T) {
	if os.Getenv("AO_LIVE_CLAUDE_ACP") != "1" {
		t.Skip("set AO_LIVE_CLAUDE_ACP=1 to run against the local Claude Code account")
	}
	liveRequireHumanDisplay(t, "Xvfb", "xinput", "zenity")
	human := liveWatchHumanInput(t)
	display, xauthority := liveStartWorkerDisplay(t)
	title := "lado-chat-probe-" + liveRandomHex(t)
	liveStartWorkerZenity(t, display, xauthority, title)
	t.Logf("worker display %s, XAUTHORITY %s, zenity %q", display, xauthority, title)

	driver := New(claudecode.New(), nil, nil)
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer probeCancel()
	if _, err := driver.Probe(probeCtx); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	sessionID, dataDir := "live-lado-display", t.TempDir()
	mcpPath := filepath.Join(dataDir, "prompts", sessionID, domain.LadoWorkerMCPFileName)
	written, skipped, err := claudecode.New().WriteLadoWorkerMCP(map[string]string{"HOME": home, "CLAUDE_CONFIG_DIR": ""}, []string{"cua-driver"}, mcpPath)
	if err != nil || !slices.Contains(written, "cua-driver") {
		t.Fatalf("WriteLadoWorkerMCP: written %v, skipped %v, err %v; the user config needs a cua-driver MCP server", written, skipped, err)
	}
	env := map[string]string{
		domain.LadoWorkerToolTrimEnv: "1", domain.LadoWorkerMCPConfigEnv: mcpPath,
		domain.ClaudeAIConnectorsEnv: "false", "CLAUDE_CODE_ENABLE_CFC": "0",
		"DISPLAY": display, "XAUTHORITY": xauthority,
	}
	t.Cleanup(func() { _ = persistenthost.Shutdown(context.Background(), dataDir, sessionID) })
	conversation, err := driver.Start(ctx, ports.ChatStartConfig{
		SessionID: domain.SessionID(sessionID), DataDir: dataDir, WorkspacePath: t.TempDir(),
		Model: "sonnet", Env: env, Permissions: ports.PermissionModeBypassPermissions,
		SystemPrompt: "This is an AO worker display check. Do exactly what the user asks.",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	terminator := conversation.(ports.ChatProviderTerminator)
	defer terminator.Terminate()

	answer := sendLiveTurn(ctx, t, conversation, "lado-display-1", liveLadoWorkerDisplayPrompt)
	t.Logf("answer: %s", answer)
	if !strings.Contains(answer, title) {
		t.Errorf("the model's list_windows answer does not name the worker display's zenity %q", title)
	}
	drivers := checkLiveWorkerDisplayDriver(t, dataDir, display, xauthority)
	human.check("after the Chat turn")

	terminator.Terminate()
	_ = persistenthost.Shutdown(context.Background(), dataDir, sessionID)
	liveWaitExited(t, drivers, 20*time.Second)
	human.check("after the Chat worker ended")
}

func liveRequireHumanDisplay(t *testing.T, binaries ...string) {
	t.Helper()
	if os.Getenv("DISPLAY") == "" {
		t.Skip("DISPLAY is empty: the test compares the human X display before and after")
	}
	for _, name := range binaries {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s is not installed: %v", name, err)
		}
	}
}

func liveRandomHex(t *testing.T) string {
	t.Helper()
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(buf)
}

// checkLiveWorkerDisplayDriver 는 이 시험의 chat-host 자손 cua-driver 를 찾아
// 그 /proc environ 의 DISPLAY·XAUTHORITY 가 워커 화면 값인지 보고 pid 를 돌려준다.
func checkLiveWorkerDisplayDriver(t *testing.T, dataDir, display, xauthority string) []int {
	t.Helper()
	cmdlines, parents := liveProcessTable(t)
	var hosts []int
	for pid, argv := range cmdlines {
		if slices.Contains(argv, "chat-host") && slices.Contains(argv, dataDir) {
			hosts = append(hosts, pid)
		}
	}
	var drivers []int
	for _, pid := range liveDescendants(hosts, parents) {
		if argv := cmdlines[pid]; len(argv) > 0 && filepath.Base(argv[0]) == "cua-driver" {
			drivers = append(drivers, pid)
		}
	}
	if len(drivers) == 0 {
		t.Errorf("no cua-driver process under chat-host %v", hosts)
		return nil
	}
	for _, pid := range drivers {
		gotDisplay, gotXauthority, err := liveProcessDisplay(pid)
		t.Logf("chat-host %v descendant cua-driver pid %d %q: DISPLAY=%q XAUTHORITY=%q (read err %v)",
			hosts, pid, strings.Join(cmdlines[pid], " "), gotDisplay, gotXauthority, err)
		if err != nil || gotDisplay != display || gotXauthority != xauthority {
			t.Errorf("cua-driver pid %d runs with DISPLAY=%q XAUTHORITY=%q, want the worker display %q %q",
				pid, gotDisplay, gotXauthority, display, xauthority)
		}
	}
	return drivers
}

// liveProcessDisplay 는 /proc/<pid>/environ 의 DISPLAY·XAUTHORITY 를 읽는다.
func liveProcessDisplay(pid int) (display, xauthority string, err error) {
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
	if err != nil {
		return "", "", err
	}
	for _, entry := range strings.Split(string(raw), "\x00") {
		if value, ok := strings.CutPrefix(entry, "DISPLAY="); ok {
			display = value
		}
		if value, ok := strings.CutPrefix(entry, "XAUTHORITY="); ok {
			xauthority = value
		}
	}
	return display, xauthority, nil
}

// liveWaitExited 는 pids 가 모두 끝나거나 좀비가 될 때까지 기다린다.
func liveWaitExited(t *testing.T, pids []int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for _, pid := range pids {
		for liveProcessAlive(pid) {
			if time.Now().After(deadline) {
				t.Errorf("cua-driver pid %d is still running after the Chat worker ended", pid)
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
}

func liveProcessAlive(pid int) bool {
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	return len(fields) > 0 && fields[0] != "Z" && fields[0] != "X"
}

// ---- 워커 화면과 시험 앱 ----

// liveStartWorkerDisplay 는 임시 DataDir 의 ladodisplay 로 워커 화면을 띄우고, 끝에
// state.json 의 Xvfb 를 SIGTERM 으로 끈다(Service 에는 끄는 메서드가 없다).
func liveStartWorkerDisplay(t *testing.T) (display, xauthority string) {
	t.Helper()
	dataDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	display, xauthority, err := ladodisplay.New(ladodisplay.Options{DataDir: dataDir}).WorkerDisplay(ctx)
	if err != nil {
		t.Fatalf("ladodisplay WorkerDisplay: %v", err)
	}
	var state struct {
		PID int `json:"pid"`
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "lado", "worker-display", "state.json"))
	if err != nil || json.Unmarshal(raw, &state) != nil || state.PID <= 0 {
		t.Fatalf("read the worker display state: %v %s", err, raw)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(state.PID, syscall.SIGTERM)
		deadline := time.Now().Add(5 * time.Second)
		for liveProcessAlive(state.PID) {
			if time.Now().After(deadline) {
				t.Errorf("worker Xvfb pid %d did not exit on SIGTERM; killing it", state.PID)
				_ = syscall.Kill(state.PID, syscall.SIGKILL)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
	if display == os.Getenv("DISPLAY") {
		t.Fatalf("the worker display %s is the human display", display)
	}
	return display, xauthority
}

// liveStartWorkerZenity 는 워커 화면에 고유 제목의 zenity 입력 창을 띄운다.
func liveStartWorkerZenity(t *testing.T, display, xauthority, title string) {
	t.Helper()
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		return strings.HasPrefix(entry, "DISPLAY=") || strings.HasPrefix(entry, "XAUTHORITY=")
	})
	cmd := exec.Command("zenity", "--entry", "--title", title, "--text", "LADO worker display Chat check")
	cmd.Env = append(env, "DISPLAY="+display, "XAUTHORITY="+xauthority)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start zenity on the worker display: %v", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
	})
	// 모델이 부르기 전에 창이 뜨도록 잠깐 기다린다.
	time.Sleep(2 * time.Second)
}

// ---- 사람 화면 입력 장치 ----

// liveHumanInput 은 사람 화면의 `xinput list --short` 전체를 시험 전 값과 맞댄다.
type liveHumanInput struct {
	t      *testing.T
	before string
}

// liveWatchHumanInput 은 지금 목록을 적고, 끝에 사람 화면에 새로 생긴 «CUA»
// 마스터를 지우고 실패로 남기는 Cleanup 을 건다.
func liveWatchHumanInput(t *testing.T) *liveHumanInput {
	t.Helper()
	before, err := liveHumanXinput("list", "--short")
	if err != nil {
		t.Fatalf("xinput list --short on the human display: %v\n%s", err, before)
	}
	t.Logf("human display %s, xinput list --short before the test:\n%s", os.Getenv("DISPLAY"), before)
	h := &liveHumanInput{t: t, before: before}
	t.Cleanup(h.removeNewCUAMasters)
	return h
}

func (h *liveHumanInput) check(stage string) {
	h.t.Helper()
	now, err := liveHumanXinput("list", "--short")
	switch {
	case err != nil:
		h.t.Errorf("xinput list --short on the human display %s: %v", stage, err)
	case now != h.before:
		h.t.Errorf("human display input devices changed %s\nbefore:\n%s\nnow:\n%s", stage, h.before, now)
	default:
		h.t.Logf("human display xinput list --short unchanged %s", stage)
	}
}

var liveXinputMasterPointer = regexp.MustCompile(`^(.*?)\s+id=(\d+)\s+\[master pointer\s+\(\d+\)\]`)

func (h *liveHumanInput) removeNewCUAMasters() {
	now, err := liveHumanXinput("list", "--short")
	if err != nil {
		h.t.Errorf("final xinput list --short on the human display: %v", err)
		return
	}
	for _, line := range strings.Split(now, "\n") {
		match := liveXinputMasterPointer.FindStringSubmatch(strings.TrimLeft(line, "⎡⎜⎣↳ \t"))
		if match == nil || !strings.HasPrefix(match[1], "CUA ") || strings.Contains(h.before, line) {
			continue
		}
		out, err := liveHumanXinput("remove-master", match[2])
		h.t.Logf("removed the new MPX master %q id=%s from the human display: err=%v %s", match[1], match[2], err, strings.TrimSpace(out))
		h.t.Errorf("the test left an MPX master %q id=%s on the human display", match[1], match[2])
	}
}

// liveHumanXinput 은 이 시험 프로세스의 env, 곧 사람 화면으로 xinput 을 돌린다.
func liveHumanXinput(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "xinput", args...)
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	return string(out), err
}
