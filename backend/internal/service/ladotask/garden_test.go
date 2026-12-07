package ladotask

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/ladoknowledge"
)

// The knowledge service keeps the gardener's state.
var _ Gardens = (*ladoknowledge.Service)(nil)

// fakeGardens is the gardener's state as ladoknowledge keeps it, in memory.
type fakeGardens struct {
	mu       sync.Mutex
	now      func() time.Time
	due      map[domain.ProjectID]string
	worklist string
	active   map[domain.ProjectID]*ladoknowledge.GardenRun
	// ended are the finished runs, latest first.
	ended  map[domain.ProjectID][]ladoknowledge.GardenRun
	asked  []domain.ProjectID
	agents []ladoknowledge.GardenAgent
	next   int
}

func newFakeGardens(now func() time.Time) *fakeGardens {
	return &fakeGardens{
		now: now, due: map[domain.ProjectID]string{}, worklist: "- [[old-map]] needs checking",
		active: map[domain.ProjectID]*ladoknowledge.GardenRun{}, ended: map[domain.ProjectID][]ladoknowledge.GardenRun{},
	}
}

func (f *fakeGardens) GardenDue(_ context.Context, p domain.ProjectID) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, p)
	trigger, ok := f.due[p]
	return trigger, ok && f.active[p] == nil, nil
}

func (f *fakeGardens) RequestGardenRun(_ context.Context, p domain.ProjectID, trigger string) (ladoknowledge.GardenRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r := f.active[p]; r != nil {
		return *r, nil
	}
	f.next++
	run := ladoknowledge.GardenRun{ID: "run" + string(rune('0'+f.next)), Trigger: trigger, State: ladoknowledge.GardenStateRequested, RequestedAt: f.now(), MaxChanges: 50}
	delete(f.due, p)
	if f.worklist == "" {
		run.State, run.EndedAt = ladoknowledge.GardenStateNothingToDo, f.now()
		f.ended[p] = append([]ladoknowledge.GardenRun{run}, f.ended[p]...)
		return run, nil
	}
	f.active[p] = &run
	return run, nil
}

func (f *fakeGardens) GardenWorklist(context.Context, domain.ProjectID) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.worklist, nil
}

func (f *fakeGardens) run(p domain.ProjectID, id string) (*ladoknowledge.GardenRun, error) {
	r := f.active[p]
	if r == nil || r.ID != id {
		return nil, errors.New("not active")
	}
	return r, nil
}

func (f *fakeGardens) BeginGardenAttempt(_ context.Context, p domain.ProjectID, id string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, err := f.run(p, id)
	if err != nil {
		return 0, err
	}
	r.Attempts++
	return r.Attempts, nil
}

func (f *fakeGardens) SetGardenWaiting(_ context.Context, p domain.ProjectID, id, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, err := f.run(p, id)
	if err != nil {
		return err
	}
	r.WaitingReason = reason
	return nil
}

func (f *fakeGardens) StartGardenRun(_ context.Context, p domain.ProjectID, id string, session domain.SessionID, agent ladoknowledge.GardenAgent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, err := f.run(p, id)
	if err != nil {
		return err
	}
	r.SessionID, r.StartedAt, r.State, r.WaitingReason = string(session), f.now(), ladoknowledge.GardenStateRunning, ""
	f.agents = append(f.agents, agent)
	return nil
}

func (f *fakeGardens) FailGardenRun(_ context.Context, p domain.ProjectID, id, code, detail string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, err := f.run(p, id)
	if err != nil {
		return nil
	}
	ended := *r
	ended.State, ended.EndedAt, ended.FailureCode, ended.FailureDetail = ladoknowledge.GardenStateFailed, f.now(), code, detail
	f.ended[p] = append([]ladoknowledge.GardenRun{ended}, f.ended[p]...)
	delete(f.active, p)
	return nil
}

// finish ends the project's run as its session's report does.
func (f *fakeGardens) finish(p domain.ProjectID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ended := *f.active[p]
	ended.State, ended.EndedAt = ladoknowledge.GardenStateDone, f.now()
	f.ended[p] = append([]ladoknowledge.GardenRun{ended}, f.ended[p]...)
	delete(f.active, p)
}

func (f *fakeGardens) ActiveGardenRuns(context.Context) ([]ladoknowledge.ActiveGardenRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ladoknowledge.ActiveGardenRun
	for p, r := range f.active {
		out = append(out, ladoknowledge.ActiveGardenRun{ProjectID: p, Run: *r})
	}
	slices.SortFunc(out, func(a, b ladoknowledge.ActiveGardenRun) int {
		return strings.Compare(string(a.ProjectID), string(b.ProjectID))
	})
	return out, nil
}

func (f *fakeGardens) Garden(_ context.Context, p domain.ProjectID) (ladoknowledge.GardenView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return ladoknowledge.GardenView{Settings: domain.DefaultLadoKnowledgeGardenSettings(), Active: f.active[p], Runs: slices.Clone(f.ended[p])}, nil
}

// activeRun returns the project's active run.
func (f *fakeGardens) activeRun(t *testing.T, p domain.ProjectID) ladoknowledge.GardenRun {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.active[p]
	if r == nil {
		t.Fatalf("no active run of %s", p)
	}
	return *r
}

// lastEnded returns the project's latest finished run.
func (f *fakeGardens) lastEnded(t *testing.T, p domain.ProjectID) ladoknowledge.GardenRun {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.ended[p]) == 0 {
		t.Fatalf("no finished run of %s", p)
	}
	return f.ended[p][0]
}

func (f *fakeGardens) askedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.asked)
}

// request puts a requested run on project p, as the owner's "tidy now" does.
func (f *fakeGardens) request(t *testing.T, p domain.ProjectID) ladoknowledge.GardenRun {
	t.Helper()
	run, err := f.RequestGardenRun(context.Background(), p, ladoknowledge.GardenTriggerManual)
	if err != nil || run.State != ladoknowledge.GardenStateRequested {
		t.Fatalf("request = %+v, %v", run, err)
	}
	return run
}

// newGardenFixture is a plan fixture whose project "demo" (LADO mode) has
// the knowledge gardener.
func newGardenFixture(t *testing.T) (*planFixture, *fakeGardens) {
	t.Helper()
	pf := newPlanFixture(t)
	gardens := newFakeGardens(func() time.Time { return pf.now })
	pf.svc.deps.Gardens = gardens
	return pf, gardens
}

// A due project gets a run whose read-only gardener starts with the agent,
// model and effort of the project's plan workers (planAgent: the project's
// orchestrator's), a gardener's client request id and hash, and a first
// message with the cap and the work list. A plan worker started after it
// runs the same agent, model and effort.
func TestDueKnowledgeStartsAGardenerLikeAPlanWorker(t *testing.T) {
	pf, gardens := newGardenFixture(t)
	ctx := context.Background()
	project, _, err := pf.store.GetProject(ctx, "demo")
	if err != nil {
		t.Fatalf("read project: %v", err)
	}
	project.Config.Orchestrator = domain.RoleOverride{Harness: domain.HarnessClaudeCode, AgentConfig: domain.AgentConfig{Model: "fable", Effort: "medium"}}
	if err := pf.store.UpsertProject(ctx, project); err != nil {
		t.Fatalf("set the orchestrator agent: %v", err)
	}
	gardens.due["demo"] = ladoknowledge.GardenTriggerIndexOverflow
	pf.svc.DriveKnowledgeGardens(ctx)

	run := gardens.activeRun(t, "demo")
	spawns := pf.sessions.spawns()
	if len(spawns) != 1 || run.State != ladoknowledge.GardenStateRunning || run.Attempts != 1 {
		t.Fatalf("run %+v, %d spawns; want the gardener started", run, len(spawns))
	}
	sp := spawns[0]
	id := domain.LadoGardenerClientRequestID("demo", run.ID, 1)
	if sp.ClientRequestID != id || sp.ClientRequestHash != domain.LadoGardenerHash(id) || sp.Kind != domain.KindWorker ||
		sp.Harness != domain.HarnessClaudeCode || sp.RequestedMode != domain.SessionModeChat || sp.ProjectID != "demo" ||
		sp.DisplayName != "지식 정리 demo" {
		t.Errorf("spawn = %+v", sp)
	}
	if want := (ports.AgentConfig{Model: "fable", Effort: "medium", Permissions: domain.PermissionModeAuto}); sp.AgentConfig != want {
		t.Errorf("agent = %+v, want the project orchestrator's %+v", sp.AgentConfig, want)
	}
	for _, want := range []string{"at most 50 notes", "[[old-map]]", "ao lado knowledge garden-report", "trigger: index_overflow"} {
		if !strings.Contains(sp.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, sp.Prompt)
		}
	}
	if want := (ladoknowledge.GardenAgent{Harness: string(domain.HarnessClaudeCode), Model: "fable", Effort: "medium"}); len(gardens.agents) != 1 || gardens.agents[0] != want {
		t.Errorf("recorded agent = %+v, want %+v", gardens.agents, want)
	}

	pf.requestAndStart(t, PlanRequestInput{TaskID: pf.task.ID})
	spawns = pf.sessions.spawns()
	if len(spawns) != 2 || !domain.IsLadoPlanWorkerClientRequestID(spawns[1].ClientRequestID) {
		t.Fatalf("%d spawns; want the gardener, then a plan worker", len(spawns))
	}
	if designer := spawns[1]; designer.Harness != sp.Harness || designer.AgentConfig != sp.AgentConfig {
		t.Errorf("plan worker runs %s %+v, gardener %s %+v; want the same", designer.Harness, designer.AgentConfig, sp.Harness, sp.AgentConfig)
	}
}

// LADO asks a project once every gardenDueInterval, only in LADO mode, and
// a run with nothing to do starts no session.
func TestGardenAsksEachProjectEveryHalfHour(t *testing.T) {
	pf, gardens := newGardenFixture(t)
	ctx := context.Background()
	pf.svc.DriveKnowledgeGardens(ctx)
	pf.svc.DriveKnowledgeGardens(ctx)
	if n := gardens.askedCount(); n != 1 {
		t.Fatalf("asked %d times, want once", n)
	}
	pf.now = pf.now.Add(gardenDueInterval)
	gardens.due["demo"] = ladoknowledge.GardenTriggerNoteCount
	gardens.worklist = ""
	pf.svc.DriveKnowledgeGardens(ctx)
	if n := gardens.askedCount(); n != 2 {
		t.Fatalf("asked %d times, want twice", n)
	}
	if got := gardens.lastEnded(t, "demo"); got.State != ladoknowledge.GardenStateNothingToDo || len(pf.sessions.spawns()) != 0 {
		t.Fatalf("run %+v, %d spawns; want nothing to do without a session", got, len(pf.sessions.spawns()))
	}

	if _, err := pf.store.SetLadoMode(ctx, "demo", false, pf.now); err != nil {
		t.Fatal(err)
	}
	pf.now = pf.now.Add(gardenDueInterval)
	pf.svc.DriveKnowledgeGardens(ctx)
	if n := gardens.askedCount(); n != 2 {
		t.Fatalf("asked %d times; a project out of LADO mode is not asked", n)
	}
	// A run requested before the mode went off ends instead of waiting, so it
	// holds no other project's run (review of #117): another project that is
	// due gets its run and its gardener.
	gardens.worklist = "- [[x]]"
	run := gardens.request(t, "demo")
	zeta, _, err := pf.store.GetProject(ctx, "demo")
	if err != nil {
		t.Fatal(err)
	}
	zeta.ID, zeta.Path = "zeta", t.TempDir()
	if err := pf.store.UpsertProject(ctx, zeta); err != nil {
		t.Fatal(err)
	}
	if _, err := pf.store.SetLadoMode(ctx, "zeta", true, pf.now); err != nil {
		t.Fatal(err)
	}
	gardens.due["zeta"] = ladoknowledge.GardenTriggerStaleCount
	pf.svc.DriveKnowledgeGardens(ctx)
	if got := gardens.lastEnded(t, "demo"); got.ID != run.ID || got.State != ladoknowledge.GardenStateFailed || got.FailureCode != GardenFailedModeOff {
		t.Fatalf("demo's run = %+v; want it failed as %s", got, GardenFailedModeOff)
	}
	pf.svc.DriveKnowledgeGardens(ctx)
	if got := gardens.activeRun(t, "zeta"); got.SessionID == "" || len(pf.sessions.spawns()) != 1 {
		t.Fatalf("zeta's run = %+v, %d spawns; want its gardener started", got, len(pf.sessions.spawns()))
	}
}

// One gardener runs at a time: another project's requested run waits for it.
func TestOneGardenerRunsAtATime(t *testing.T) {
	pf, gardens := newGardenFixture(t)
	ctx := context.Background()
	zeta, _, err := pf.store.GetProject(ctx, "demo")
	if err != nil {
		t.Fatal(err)
	}
	zeta.ID, zeta.Path = "zeta", t.TempDir()
	if err := pf.store.UpsertProject(ctx, zeta); err != nil {
		t.Fatal(err)
	}
	if _, err := pf.store.SetLadoMode(ctx, "zeta", true, pf.now); err != nil {
		t.Fatal(err)
	}
	gardens.request(t, "demo")
	pf.now = pf.now.Add(time.Second)
	gardens.request(t, "zeta")
	pf.svc.DriveKnowledgeGardens(ctx)
	if n := len(pf.sessions.spawns()); n != 1 {
		t.Fatalf("%d spawns, want one", n)
	}
	if got := gardens.activeRun(t, "zeta"); got.WaitingReason != GardenWaitingBusy || got.Attempts != 0 {
		t.Fatalf("zeta's run = %+v, want it waiting for the running gardener", got)
	}
	gardens.finish("demo")
	pf.svc.DriveKnowledgeGardens(ctx)
	if got := gardens.activeRun(t, "zeta"); got.SessionID == "" || len(pf.sessions.spawns()) != 2 {
		t.Fatalf("zeta's run = %+v, %d spawns; want it started once the first ended", got, len(pf.sessions.spawns()))
	}
}

// A gardener waits without a task's alert while memory is tight, its
// account is at its limit or its agent cannot start.
func TestAGardenerWaitsWithoutAnAlert(t *testing.T) {
	pf, gardens := newGardenFixture(t)
	ctx := context.Background()
	run := gardens.request(t, "demo")

	pf.queue.mu.Lock()
	pf.queue.tight = true
	pf.queue.mu.Unlock()
	pf.svc.DriveKnowledgeGardens(ctx)
	if got := gardens.activeRun(t, "demo"); got.WaitingReason != domain.LadoPlanWaitingMemory {
		t.Fatalf("run = %+v, want waiting for memory", got)
	}
	pf.queue.mu.Lock()
	pf.queue.tight = false
	pf.queue.mu.Unlock()

	limits := &fakeLimits{resetAt: pf.now.Add(time.Hour)}
	pf.svc.deps.AccountLimits = limits
	pf.svc.DriveKnowledgeGardens(ctx)
	if got := gardens.activeRun(t, "demo"); got.WaitingReason != domain.LadoWaitingAccountLimited {
		t.Fatalf("run = %+v, want waiting for the account", got)
	}
	pf.svc.deps.AccountLimits = nil

	preflight := &fakePreflight{err: errors.New("claude: native binary not found")}
	pf.svc.deps.Preflight = preflight
	pf.svc.DriveKnowledgeGardens(ctx)
	if got := gardens.activeRun(t, "demo"); got.WaitingReason != domain.LadoWaitingAgentUnavailable || got.Attempts != 0 {
		t.Fatalf("run = %+v, want waiting for the agent", got)
	}
	if len(pf.sessions.spawns()) != 0 {
		t.Fatal("a gardener started while held")
	}
	if alerts, err := pf.store.ListLadoAlertsByTask(ctx, pf.task.ID); err != nil || len(alerts) != 0 {
		t.Fatalf("alerts = %+v, %v; a gardener raises none", alerts, err)
	}
	preflight.mu.Lock()
	preflight.err = nil
	preflight.mu.Unlock()
	pf.svc.DriveKnowledgeGardens(ctx)
	if got := gardens.activeRun(t, "demo"); got.ID != run.ID || got.SessionID == "" || got.WaitingReason != "" {
		t.Fatalf("run = %+v, want started", got)
	}
}

// A gardener that does not start twice fails its run as spawn_failed; one
// AO started before a lost reply is the run's.
func TestGardenerSpawnFailures(t *testing.T) {
	pf, gardens := newGardenFixture(t)
	ctx := context.Background()
	gardens.request(t, "demo")
	pf.sessions.spawnErrs = []error{errors.New("boom"), errors.New("boom again")}
	pf.svc.DriveKnowledgeGardens(ctx)
	if got := gardens.activeRun(t, "demo"); got.Attempts != 1 || got.SessionID != "" {
		t.Fatalf("run = %+v after one failed start", got)
	}
	pf.svc.DriveKnowledgeGardens(ctx)
	if got := gardens.lastEnded(t, "demo"); got.FailureCode != GardenFailedSpawn || got.FailureDetail != "boom again" {
		t.Fatalf("run = %+v, want spawn_failed", got)
	}

	// A session AO started for the last attempt is taken, not spawned again.
	run := gardens.request(t, "demo")
	cfg := ports.SpawnConfig{ProjectID: "demo", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode}
	cfg.ClientRequestID = domain.LadoGardenerClientRequestID("demo", run.ID, 1)
	cfg.ClientRequestHash = domain.LadoGardenerHash(cfg.ClientRequestID)
	session, _, _, _ := pf.sessions.Spawn(ctx, cfg)
	if _, err := gardens.BeginGardenAttempt(ctx, "demo", run.ID); err != nil {
		t.Fatal(err)
	}
	spawned := len(pf.sessions.spawns())
	pf.svc.DriveKnowledgeGardens(ctx)
	if got := gardens.activeRun(t, "demo"); got.SessionID != string(session.ID) || len(pf.sessions.spawns()) != spawned {
		t.Fatalf("run = %+v, %d spawns; want the started session taken", got, len(pf.sessions.spawns()))
	}
}

// startGardener requests a run of demo and starts its session and returns its session.
func startGardener(t *testing.T, svc *Service, gardens *fakeGardens) (ladoknowledge.GardenRun, domain.SessionID) {
	t.Helper()
	gardens.request(t, "demo")
	svc.DriveKnowledgeGardens(context.Background())
	run := gardens.activeRun(t, "demo")
	if run.SessionID == "" {
		t.Fatalf("run = %+v, want started", run)
	}
	return run, domain.SessionID(run.SessionID)
}

// A run's session stops once the run is done.
func TestAGardenerStopsOnceItsRunIsDone(t *testing.T) {
	pf, gardens := newGardenFixture(t)
	_, session := startGardener(t, pf.svc, gardens)
	pf.svc.DriveKnowledgeGardens(context.Background())
	if slices.Contains(pf.sessions.stops(), session) {
		t.Fatal("the gardener stopped while its run runs")
	}
	gardens.finish("demo")
	pf.svc.DriveKnowledgeGardens(context.Background())
	if !slices.Contains(pf.sessions.stops(), session) {
		t.Fatal("the gardener of a done run still runs")
	}
}

// A run fails with its code: past its time, its session ended, or its turn
// ended twice around a reminder without a report. Its session stops.
func TestGardenerFailures(t *testing.T) {
	ctx := context.Background()
	t.Run("timed_out", func(t *testing.T) {
		pf, gardens := newGardenFixture(t)
		_, session := startGardener(t, pf.svc, gardens)
		pf.now = pf.now.Add(gardenRunTimeout + time.Second)
		pf.svc.DriveKnowledgeGardens(ctx)
		if got := gardens.lastEnded(t, "demo"); got.FailureCode != GardenFailedTimedOut || !slices.Contains(pf.sessions.stops(), session) {
			t.Fatalf("run = %+v, stops %v", got, pf.sessions.stops())
		}
	})
	t.Run("ended_without_report", func(t *testing.T) {
		pf, gardens := newGardenFixture(t)
		_, session := startGardener(t, pf.svc, gardens)
		pf.sessions.end(session)
		pf.svc.DriveKnowledgeGardens(ctx)
		if got := gardens.lastEnded(t, "demo"); got.FailureCode != GardenFailedEndedNoReport {
			t.Fatalf("run = %+v", got)
		}
	})
	t.Run("no_report", func(t *testing.T) {
		pf, gardens := newGardenFixture(t)
		_, session := startGardener(t, pf.svc, gardens)
		pf.now = pf.now.Add(5 * time.Minute)
		pf.sessions.idle(session, pf.now.Add(-planIdleGrace+time.Second))
		pf.svc.DriveKnowledgeGardens(ctx)
		if n := len(pf.sessions.messages(session)); n != 0 {
			t.Fatalf("%d reminders before the grace ended", n)
		}
		pf.now = pf.now.Add(time.Minute)
		pf.svc.DriveKnowledgeGardens(ctx)
		if msgs := pf.sessions.messages(session); len(msgs) != 1 || !strings.Contains(msgs[0], "garden-report") {
			t.Fatalf("messages = %q, want one reminder", msgs)
		}
		pf.svc.DriveKnowledgeGardens(ctx)
		if len(pf.sessions.messages(session)) != 1 {
			t.Fatal("reminded twice")
		}
		pf.now = pf.now.Add(time.Minute)
		pf.sessions.idle(session, pf.now)
		pf.now = pf.now.Add(planIdleGrace)
		pf.svc.DriveKnowledgeGardens(ctx)
		if got := gardens.lastEnded(t, "demo"); got.FailureCode != GardenFailedNoReport || !slices.Contains(pf.sessions.stops(), session) {
			t.Fatalf("run = %+v, stops %v", got, pf.sessions.stops())
		}
	})
}

// After a restart LADO goes on with the running run it finds, and stops the
// session of a run that ended while it was down.
func TestGardenerGoesOnAfterARestart(t *testing.T) {
	pf, gardens := newGardenFixture(t)
	ctx := context.Background()
	_, first := startGardener(t, pf.svc, gardens)
	gardens.finish("demo")
	// The daemon stops before the loop sees the run end.
	restarted := New(pf.svc.deps)
	restarted.DriveKnowledgeGardens(ctx)
	if !slices.Contains(pf.sessions.stops(), first) {
		t.Fatal("the session of a run done while LADO was down still runs")
	}

	_, second := startGardener(t, restarted, gardens)
	again := New(pf.svc.deps)
	pf.now = pf.now.Add(gardenRunTimeout + time.Second)
	again.DriveKnowledgeGardens(ctx)
	if got := gardens.lastEnded(t, "demo"); got.FailureCode != GardenFailedTimedOut || !slices.Contains(pf.sessions.stops(), second) {
		t.Fatalf("run = %+v; want the restarted loop to watch it", got)
	}
}

// The gardener's first message and reminder show the report command as the
// domain gives it, which the gardener's hook takes (cli's cross test), and
// the first message states the run's change cap.
func TestGardenerMessagesShowTheDomainReportCommand(t *testing.T) {
	run := ladoknowledge.GardenRun{ID: "20261202T000000-abcdef", Trigger: ladoknowledge.GardenTriggerManual, MaxChanges: 37}
	want := domain.LadoKnowledgeCommandExample(domain.LadoKnowledgeCommandGardenReport)
	for name, text := range map[string]string{
		"prompt":   gardenerPrompt("demo", run, "- [[area-map]]\n"),
		"reminder": gardenerReminder(),
	} {
		blocks := shellBlocks(text)
		if len(blocks) != 1 || blocks[0] != want {
			t.Fatalf("%s blocks = %q, want only the domain's report example", name, blocks)
		}
	}
	if !strings.Contains(gardenerPrompt("demo", run, "- [[area-map]]\n"), "at most 37 notes") {
		t.Fatal("the gardener's first message does not state the run's change cap")
	}
}
