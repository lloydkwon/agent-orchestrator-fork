package terminal

// LADO fork: `ao attach` 가 driver 역할로 붙었을 때의 PTY 크기 규칙 시험.

import (
	"context"
	"testing"
	"time"
)

// recvResize 는 다음 서버 resize 프레임을 받아 크기와 driven 표시를 확인한다.
func recvResize(t *testing.T, c *fakeConn, cols, rows uint16, driven bool) {
	t.Helper()
	r := recv(t, c, chTerminal, msgResize, 2*time.Second)
	if r.Cols != cols || r.Rows != rows || r.Driven != driven {
		t.Fatalf("resize = %dx%d driven=%v, want %dx%d driven=%v", r.Cols, r.Rows, r.Driven, cols, rows, driven)
	}
}

// expectNoResize 는 ping/pong 을 장벽으로 써서 그 앞에 resize 프레임이 없었음을 확인한다.
func expectNoResize(t *testing.T, c *fakeConn) {
	t.Helper()
	c.in <- clientMsg{Ch: chSystem, Type: msgPing}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case m := <-c.out:
			if m.Ch == chTerminal && m.Type == msgResize {
				t.Fatalf("unexpected resize %dx%d driven=%v", m.Cols, m.Rows, m.Driven)
			}
			if m.Ch == chSystem && m.Type == msgPong {
				return
			}
		case <-deadline:
			t.Fatal("no pong within 2s")
		}
	}
}

func lastResize(p *fakePTY) [2]uint16 {
	calls := p.resizeCalls()
	if len(calls) == 0 {
		return [2]uint16{}
	}
	return calls[len(calls)-1]
}

// 데스크톱(primary)이 더 커도 ao attach(driver)가 붙어 있는 동안에는 driver 의 크기가
// PTY 크기가 되고, driver 가 떨어지면 그동안 바뀐 데스크톱 크기로 돌아온다.
func TestServeDriverHoldsSharedGridUntilItLeaves(t *testing.T) {
	desktopPTY, driverPTY := newFakePTY(), newFakePTY()
	sp := &fakeSpawner{ptys: []*fakePTY{desktopPTY, driverPTY}}
	src := &fakeSource{alive: true, spawner: sp}
	mgr := NewManager(src, nil, testLogger(), WithHeartbeat(0))
	defer mgr.Close()

	desktop, driver := newFakeConn(), newFakeConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go mgr.Serve(ctx, desktop)
	go mgr.Serve(ctx, driver)

	desktop.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen, Cols: 200, Rows: 50}
	recvResize(t, desktop, 200, 50, false)
	// PTY 를 붙는 순서대로 나눠 주도록 데스크톱의 attach 가 먼저 끝나기를 기다린다.
	eventually(t, time.Second, func() bool { return sp.calls() == 1 })

	driver.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen, Cols: 100, Rows: 30, Role: roleDriver}
	recvResize(t, desktop, 100, 30, true)
	recvResize(t, driver, 100, 30, true)
	eventually(t, time.Second, func() bool {
		return lastResize(desktopPTY) == [2]uint16{30, 100} && lastResize(driverPTY) == [2]uint16{30, 100}
	})

	// 데스크톱 창이 바뀌어도 driver 가 붙어 있는 동안에는 PTY 크기가 그대로다.
	desktop.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgResize, Cols: 210, Rows: 55}
	expectNoResize(t, desktop)
	if got := lastResize(desktopPTY); got != [2]uint16{30, 100} {
		t.Fatalf("PTY after a desktop resize under a driver = %v, want rows 30 cols 100", got)
	}

	// driver 의 터미널 창이 바뀌면 PTY 가 따라간다.
	driver.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgResize, Cols: 90, Rows: 28}
	recvResize(t, desktop, 90, 28, true)
	recvResize(t, driver, 90, 28, true)

	// driver 가 떨어지면 데스크톱이 마지막으로 알린 크기로 돌아온다.
	driver.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgClose}
	recvResize(t, desktop, 210, 55, false)
	eventually(t, time.Second, func() bool { return lastResize(desktopPTY) == [2]uint16{55, 210} })
}

// driver 가 데스크톱과 크기가 같아도 데스크톱은 driver 가 크기를 쥐었다는 것과 돌려준 것을
// 알림으로 받는다. PTY 는 크기가 그대로라 다시 크기를 바꾸지 않는다.
func TestServeDriverWithTheDesktopGridStillFlipsDriven(t *testing.T) {
	desktopPTY, driverPTY := newFakePTY(), newFakePTY()
	sp := &fakeSpawner{ptys: []*fakePTY{desktopPTY, driverPTY}}
	src := &fakeSource{alive: true, spawner: sp}
	mgr := NewManager(src, nil, testLogger(), WithHeartbeat(0))
	defer mgr.Close()

	desktop, driver := newFakeConn(), newFakeConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go mgr.Serve(ctx, desktop)
	go mgr.Serve(ctx, driver)

	desktop.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen, Cols: 120, Rows: 40}
	recvResize(t, desktop, 120, 40, false)
	eventually(t, time.Second, func() bool { return sp.calls() == 1 && len(desktopPTY.resizeCalls()) > 0 })
	before := len(desktopPTY.resizeCalls())

	driver.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen, Cols: 120, Rows: 40, Role: roleDriver}
	recvResize(t, desktop, 120, 40, true)
	recvResize(t, driver, 120, 40, true)
	// driver 자신의 attach 스트림은 크기를 받아야 한다(공유 크기가 그대로여도).
	eventually(t, time.Second, func() bool {
		s := sp.spawnSizes()
		return len(s) == 2 && s[1] == [2]uint16{40, 120}
	})
	expectNoResize(t, driver)

	driver.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgClose}
	recvResize(t, desktop, 120, 40, false)
	if got := len(desktopPTY.resizeCalls()); got != before {
		t.Fatalf("desktop PTY resize calls = %d, want %d: the grid never changed", got, before)
	}
}

// 데스크톱이 driver 보다 늦게 붙어도 driver 의 크기와 driven 표시를 받는다.
func TestServeDesktopJoiningUnderADriverIsToldTheDriversGrid(t *testing.T) {
	sp := &fakeSpawner{}
	src := &fakeSource{alive: true, spawner: sp}
	mgr := NewManager(src, nil, testLogger(), WithHeartbeat(0))
	defer mgr.Close()

	desktop, driver := newFakeConn(), newFakeConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go mgr.Serve(ctx, desktop)
	go mgr.Serve(ctx, driver)

	driver.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen, Cols: 80, Rows: 24, Role: roleDriver}
	recvResize(t, driver, 80, 24, true)
	eventually(t, time.Second, func() bool { return sp.calls() == 1 })

	desktop.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen, Cols: 200, Rows: 50}
	recvResize(t, desktop, 80, 24, true)
	eventually(t, time.Second, func() bool {
		s := sp.spawnSizes()
		return len(s) == 2 && s[1] == [2]uint16{24, 80}
	})
	expectNoResize(t, driver)
}

// ao attach 가 둘 붙으면 나중에 붙은 쪽이 크기를 정하고, 그쪽이 떨어지면 먼저 붙은 쪽으로 간다.
func TestServeNewestDriverHoldsTheGrid(t *testing.T) {
	src := &fakeSource{alive: true, spawner: &fakeSpawner{}}
	mgr := NewManager(src, nil, testLogger(), WithHeartbeat(0))
	defer mgr.Close()

	desktop, first, second := newFakeConn(), newFakeConn(), newFakeConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go mgr.Serve(ctx, desktop)
	go mgr.Serve(ctx, first)
	go mgr.Serve(ctx, second)

	desktop.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen, Cols: 200, Rows: 50}
	recvResize(t, desktop, 200, 50, false)
	first.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen, Cols: 100, Rows: 30, Role: roleDriver}
	recvResize(t, desktop, 100, 30, true)
	second.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen, Cols: 150, Rows: 40, Role: roleDriver}
	recvResize(t, desktop, 150, 40, true)

	second.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgClose}
	recvResize(t, desktop, 100, 30, true)
	first.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgClose}
	recvResize(t, desktop, 200, 50, false)
}

// driver 가 붙지 않았을 때는 authoritativeGrid 가 기존 largestGrid 와 같은 답을 낸다.
func TestAuthoritativeGridWithoutADriverIsLargestGrid(t *testing.T) {
	desktopA, desktopB, phone, unsizedDriver := &connState{}, &connState{}, &connState{}, &connState{}
	members := map[*connState]*termMember{
		desktopA:      {cols: 120, rows: 40, primary: true, joined: 1},
		desktopB:      {cols: 160, rows: 40, primary: true, joined: 2},
		phone:         {cols: 300, rows: 90, primary: false, joined: 3},
		unsizedDriver: {cols: 0, rows: 0, primary: true, driver: true, joined: 4},
	}
	wantCols, wantRows := largestGrid(members)
	cols, rows, driven := authoritativeGrid(members)
	if cols != wantCols || rows != wantRows || driven {
		t.Fatalf("authoritativeGrid = %dx%d driven=%v, want largestGrid's %dx%d undriven", cols, rows, driven, wantCols, wantRows)
	}
	if cols != 160 || rows != 40 {
		t.Fatalf("largestGrid = %dx%d, want the larger desktop's 160x40", cols, rows)
	}
}
