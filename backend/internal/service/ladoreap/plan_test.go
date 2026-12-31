package ladoreap

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// targetPIDs flattens a plan's targets per session.
func targetPIDs(res planResult) map[domain.SessionID][]int {
	out := map[domain.SessionID][]int{}
	for id, ts := range res.targets {
		for _, tg := range ts {
			out[id] = append(out[id], tg.PID)
		}
	}
	return out
}

// logOnlyResults maps a plan's log-only pids to their reasons.
func logOnlyResults(res planResult) map[int]string {
	out := map[int]string{}
	for _, e := range res.logOnly {
		out[e.proc.PID] = e.result
	}
	return out
}

func TestPlanTargetsOnlyEndedRunWorkersOfThisInstallation(t *testing.T) {
	tr := newTestReaper(t, newFakeProcs(), nil)
	tr.sessions.ended("s-end")
	tr.sessions.live("s-part-waiting") // a part worker waiting for its review is not terminated
	tr.sessions.plain("s-plain")

	notOwned := ownProc(107, 1, "s-end")
	notOwned.Owned = false
	unread := ownProc(106, 1, "s-end")
	unread.EnvRead = false
	procs := []Proc{
		ownProc(100, 1, "s-end"),
		ownProc(101, 1, "s-part-waiting"),
		ownProc(102, 1, "s-gone"),
		ownProc(103, 1, "s-plain"),
		{PID: 104, PPID: 1, Start: 1040, Owned: true, EnvRead: true, Mark: mark(otherTestKey, "s-end")},
		plainProc(105, 1),
		unread,
		notOwned,
		{PID: 108, PPID: 1, Start: 1080, Owned: true, EnvRead: true, Mark: "no-colon"},
		{PID: 109, PPID: 1, Start: 1090, Owned: true, EnvRead: true, Mark: testKey + ":"},
	}
	res := tr.plan(context.Background(), procs, nil)

	if got, want := targetPIDs(res), map[domain.SessionID][]int{"s-end": {100}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("targets = %v, want %v", got, want)
	}
	wantLog := map[int]string{102: resultSessionMissing, 103: resultNotLadoRun}
	if got := logOnlyResults(res); !reflect.DeepEqual(got, wantLog) {
		t.Fatalf("log-only = %v, want %v", got, wantLog)
	}
}

func TestPlanProtects(t *testing.T) {
	const tty = 34816 // /dev/pts/0
	withTTY := func(p Proc) Proc { p.TTY = tty; return p }

	cases := []struct {
		name      string
		self      int
		procs     []Proc
		live      []domain.SessionID
		protected []int
		targets   []int
	}{
		{
			name:      "a process with a controlling terminal",
			self:      1,
			procs:     []Proc{withTTY(ownProc(10, 1, "s-end")), ownProc(11, 1, "s-end")},
			protected: []int{10},
			targets:   []int{11},
		},
		{
			name: "the ancestors of a process with a terminal, marked or not",
			self: 1,
			// 20 is a tmux server a worker started; 21 a person's shell in it
			// that lost the mark; 22 a server the shell started.
			procs:     []Proc{ownProc(20, 1, "s-end"), withTTY(plainProc(21, 20)), ownProc(22, 21, "s-end"), ownProc(23, 1, "s-end")},
			protected: []int{20},
			targets:   []int{22, 23},
		},
		{
			name: "the daemon, its ancestors and what they started",
			self: 31,
			// The daemon's environment in /proc still shows a mark it was
			// started with, so its own line roots a protected subtree.
			procs:     []Proc{ownProc(30, 1, "s-end"), ownProc(31, 30, "s-end"), ownProc(32, 31, "s-end"), ownProc(33, 1, "s-end")},
			protected: []int{30, 31, 32},
			targets:   []int{33},
		},
		{
			name: "the subtree of a marked ancestor of the daemon",
			self: 42,
			// 40 is the worker the daemon was started from, 41 a shell, 42 the
			// daemon; 43 is a sibling branch under 40.
			procs:     []Proc{ownProc(40, 1, "s-end"), plainProc(41, 40), plainProc(42, 41), ownProc(43, 40, "s-end"), ownProc(44, 43, "s-end")},
			protected: []int{40, 43, 44},
		},
		{
			name: "not the subtree of an ancestor marked by another installation",
			self: 52,
			procs: []Proc{
				{PID: 50, PPID: 1, Start: 500, Owned: true, EnvRead: true, Mark: mark(otherTestKey, "s-end")},
				plainProc(51, 50), plainProc(52, 51), ownProc(53, 50, "s-end"),
			},
			targets: []int{53},
		},
		{
			name:      "the ancestors of a process of a session that did not end",
			self:      1,
			procs:     []Proc{ownProc(60, 1, "s-end"), ownProc(61, 60, "s-live"), ownProc(62, 61, "s-end"), ownProc(63, 1, "s-end")},
			live:      []domain.SessionID{"s-live"},
			protected: []int{60},
			targets:   []int{62, 63},
		},
		{
			name:      "the ancestors of a process of a missing session",
			self:      1,
			procs:     []Proc{ownProc(70, 1, "s-end"), ownProc(71, 70, "s-gone")},
			protected: []int{70},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := newTestReaper(t, newFakeProcs(), nil)
			tr.selfPID = tc.self
			tr.sessions.ended("s-end")
			for _, id := range tc.live {
				tr.sessions.live(id)
			}
			res := tr.plan(context.Background(), tc.procs, nil)
			var protected []int
			for pid, result := range logOnlyResults(res) {
				if result == resultProtected {
					protected = append(protected, pid)
				}
			}
			if !sameInts(protected, tc.protected) {
				t.Fatalf("protected = %v, want %v", protected, tc.protected)
			}
			if got := targetPIDs(res)["s-end"]; !sameInts(got, tc.targets) {
				t.Fatalf("targets = %v, want %v", got, tc.targets)
			}
		})
	}
}

func TestPlanOnlyLimitsTargetsButNotProtection(t *testing.T) {
	tr := newTestReaper(t, newFakeProcs(), nil)
	tr.sessions.ended("s-a")
	tr.sessions.ended("s-b")
	tr.sessions.live("s-c")
	procs := []Proc{
		ownProc(10, 1, "s-a"),
		ownProc(11, 10, "s-c"), // keeps 10 protected even in a pass limited to s-a
		ownProc(12, 1, "s-a"),
		ownProc(20, 1, "s-b"),
		ownProc(30, 1, "s-gone"),
	}
	res := tr.plan(context.Background(), procs, map[domain.SessionID]bool{"s-a": true})
	if got, want := targetPIDs(res), map[domain.SessionID][]int{"s-a": {12}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("targets = %v, want %v", got, want)
	}
	if got, want := logOnlyResults(res), map[int]string{10: resultProtected}; !reflect.DeepEqual(got, want) {
		t.Fatalf("log-only = %v, want %v", got, want)
	}
}

func TestPlanLeavesSessionsItCannotReadAlone(t *testing.T) {
	tr := newTestReaper(t, newFakeProcs(), nil)
	tr.sessions.ended("s-end")
	tr.sessions.err = errors.New("database is locked")
	res := tr.plan(context.Background(), []Proc{ownProc(10, 1, "s-end")}, nil)
	if len(res.targets) != 0 || len(res.logOnly) != 0 {
		t.Fatalf("plan with an unreadable store = %+v, want nothing", res)
	}
}

func TestPlanReadsEachSessionOnce(t *testing.T) {
	tr := newTestReaper(t, newFakeProcs(), nil)
	tr.sessions.ended("s-end")
	procs := []Proc{ownProc(10, 1, "s-end"), ownProc(11, 1, "s-end"), ownProc(12, 11, "s-end"), plainProc(13, 1)}
	tr.plan(context.Background(), procs, nil)
	if tr.sessions.calls != 1 {
		t.Fatalf("session reads = %d, want 1", tr.sessions.calls)
	}
	tr.sessions.calls = 0
	tr.plan(context.Background(), []Proc{plainProc(13, 1)}, nil)
	if tr.sessions.calls != 0 {
		t.Fatalf("a scan without marks read %d sessions", tr.sessions.calls)
	}
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	count := map[int]int{}
	for _, v := range a {
		count[v]++
	}
	for _, v := range b {
		count[v]--
	}
	for _, n := range count {
		if n != 0 {
			return false
		}
	}
	return true
}
