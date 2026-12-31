package ladoreap

import (
	"context"
	"sort"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// Proc is one process a scan saw. It never holds the environment or the
// command line: only the owner mark is taken out of the environment.
type Proc struct {
	PID  int
	PPID int
	// Start is the start time in clock ticks since boot (/proc/<pid>/stat
	// field 22). With PID it names one process even after the pid is reused.
	Start uint64
	// TTY is the controlling terminal (tty_nr), 0 when there is none.
	TTY int
	// Owned: the process runs as the daemon's user, so its environment was
	// read.
	Owned bool
	// EnvRead: the environment was read in full, or the mark was found before
	// the size limit. A process whose environment could not be read is never
	// a target.
	EnvRead bool
	// Mark is the value of domain.LadoOwnerEnv, "" when the process has none.
	Mark string
}

// Target is one process the reaper may signal, as the scan saw it. The
// signal side checks Start and Mark again after it holds the process.
type Target struct {
	PID   int
	Start uint64
	Mark  string
}

// Results written to the log, one per process and outcome.
const (
	resultSigterm          = "sigterm"
	resultSigkill          = "sigkill"
	resultObserve          = "observe"
	resultProtected        = "protected"
	resultSessionMissing   = "session_missing"
	resultNotLadoRun       = "not_lado_run"
	resultIdentityChanged  = "identity_changed"
	resultPidfdUnavailable = "pidfd_unavailable"
	resultSignalFailed     = "signal_failed"
	resultLookupFailed     = "session_lookup_failed"
)

// maxAncestorWalk bounds a walk up the parent links.
const maxAncestorWalk = 4096

// sessionState is what the session store says about one marked session.
type sessionState int

const (
	// stateUnknown: the row could not be read. The session's processes are
	// left alone and protect their ancestors.
	stateUnknown sessionState = iota
	// stateLive: the session is not terminated, e.g. a part worker waiting
	// for its review, or a session restored meanwhile.
	stateLive
	// stateMissing: no row. Whether the session ended cannot be told, so
	// its processes are only logged.
	stateMissing
	// stateNotRun: terminated, but not a LADO execution worker.
	stateNotRun
	// stateEnded: a terminated LADO execution worker: its processes are
	// targets unless protected.
	stateEnded
)

// logEntry is a process that is only logged, never signaled.
type logEntry struct {
	proc    Proc
	session domain.SessionID
	result  string
}

// planResult is one pass's decision before any guard is taken.
type planResult struct {
	// targets holds, per ended session, the processes to signal, by pid.
	targets map[domain.SessionID][]Target
	// logOnly are processes of this installation left alone with a reason
	// worth a log line.
	logOnly []logEntry
	// sessions is every marked session of this installation the scan saw.
	sessions map[domain.SessionID]sessionState
}

// plan decides, from one scan, which processes of this installation belong
// to ended LADO execution workers and may be signaled. Only processes running
// as the daemon's user whose whole environment carries this installation's
// mark count. When only is not nil, targets and log lines are limited to
// those sessions; protection is still worked out over the whole scan.
//
// Protected, and so only logged (decision 6 of the plan):
//   - the daemon and its ancestors;
//   - the subtree of any ancestor of the daemon carrying this installation's
//     mark (a daemon started from its own worker);
//   - every process with a controlling terminal and its ancestors (a person's
//     shell in a tmux server a worker started);
//   - the ancestors of processes of sessions that did not end.
func (r *Reaper) plan(ctx context.Context, procs []Proc, only map[domain.SessionID]bool) planResult {
	res := planResult{sessions: map[domain.SessionID]sessionState{}}
	byPID := make(map[int]*Proc, len(procs))
	type ours struct {
		proc    *Proc
		session domain.SessionID
	}
	var marked []ours
	markOf := map[int]domain.SessionID{}
	for i := range procs {
		p := &procs[i]
		byPID[p.PID] = p
		id, ok := r.ownMark(*p)
		if !ok {
			continue
		}
		marked = append(marked, ours{proc: p, session: id})
		markOf[p.PID] = id
		res.sessions[id] = stateUnknown
	}
	if len(marked) == 0 {
		return res
	}
	for id := range res.sessions {
		res.sessions[id] = r.lookupSession(ctx, id)
	}

	// up holds pids whose ancestors are protected too; it lets a walk stop at
	// the first pid already in it.
	up := map[int]bool{}
	protectAncestors := func(pid int) {
		for steps := 0; pid > 0 && !up[pid] && steps < maxAncestorWalk; steps++ {
			up[pid] = true
			p := byPID[pid]
			if p == nil {
				return
			}
			pid = p.PPID
		}
	}
	self := r.selfPID
	protectAncestors(self)
	for i := range procs {
		if procs[i].TTY != 0 {
			protectAncestors(procs[i].PID)
		}
	}
	for _, m := range marked {
		if res.sessions[m.session] != stateEnded {
			protectAncestors(m.proc.PID)
		}
	}
	subtree := r.markedAncestorSubtrees(self, byPID, markOf, procs)

	for _, m := range marked {
		if only != nil && !only[m.session] {
			continue
		}
		switch res.sessions[m.session] {
		case stateEnded:
			if up[m.proc.PID] || subtree[m.proc.PID] {
				res.logOnly = append(res.logOnly, logEntry{proc: *m.proc, session: m.session, result: resultProtected})
				continue
			}
			if res.targets == nil {
				res.targets = map[domain.SessionID][]Target{}
			}
			res.targets[m.session] = append(res.targets[m.session], Target{PID: m.proc.PID, Start: m.proc.Start, Mark: m.proc.Mark})
		case stateMissing:
			res.logOnly = append(res.logOnly, logEntry{proc: *m.proc, session: m.session, result: resultSessionMissing})
		case stateNotRun:
			res.logOnly = append(res.logOnly, logEntry{proc: *m.proc, session: m.session, result: resultNotLadoRun})
		}
	}
	for id := range res.targets {
		ts := res.targets[id]
		sort.Slice(ts, func(i, j int) bool { return ts[i].PID < ts[j].PID })
	}
	return res
}

// ownMark reports the session of p's mark when p runs as the daemon's user,
// its environment was read and the mark is this installation's.
func (r *Reaper) ownMark(p Proc) (domain.SessionID, bool) {
	if !p.Owned || !p.EnvRead || p.Mark == "" {
		return "", false
	}
	key, id, ok := domain.ParseLadoOwnerMark(p.Mark)
	if !ok || key != r.key {
		return "", false
	}
	return id, true
}

// markedAncestorSubtrees is the set of pids under any ancestor of self that
// carries this installation's mark, the daemon's own line included.
func (r *Reaper) markedAncestorSubtrees(self int, byPID map[int]*Proc, markOf map[int]domain.SessionID, procs []Proc) map[int]bool {
	var roots []int
	pid := self
	for steps := 0; pid > 0 && steps < maxAncestorWalk; steps++ {
		p := byPID[pid]
		if p == nil {
			break
		}
		if _, ok := markOf[pid]; ok {
			roots = append(roots, pid)
		}
		pid = p.PPID
	}
	if len(roots) == 0 {
		return nil
	}
	children := map[int][]int{}
	for i := range procs {
		children[procs[i].PPID] = append(children[procs[i].PPID], procs[i].PID)
	}
	out := map[int]bool{}
	stack := roots
	for len(stack) > 0 {
		pid := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if out[pid] {
			continue
		}
		out[pid] = true
		stack = append(stack, children[pid]...)
	}
	return out
}

// lookupSession reads one marked session's row outside any guard. The guard
// reads it again before a signal.
func (r *Reaper) lookupSession(ctx context.Context, id domain.SessionID) sessionState {
	rec, ok, err := r.sessions.GetSession(ctx, id)
	switch {
	case err != nil:
		if ctx.Err() == nil {
			r.log.Warn("LADO reap cannot read a session", "session", string(id), "result", resultLookupFailed, "err", err)
		}
		return stateUnknown
	case !ok:
		return stateMissing
	case !rec.IsTerminated:
		return stateLive
	case !domain.IsLadoRunClientRequestID(rec.ClientRequestID):
		return stateNotRun
	}
	return stateEnded
}
