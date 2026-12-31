package ladoverify

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// #115: the merge order (mergeorder.go) on the recommendation's fixture, so
// each test can hold EarlierOverlaps against what the recommendation says of
// the same tasks. The fixture counts every call that leaves the service:
// "git.<method>" for each method of Git, "read.<method>" for the reads of
// tasks, plans, rule snapshots, projects and sessions, "list.ListLadoTasks"
// and "store.<method>" for the project's settings and check commands.

// callCounts counts calls by name.
type callCounts struct {
	mu    sync.Mutex
	calls map[string]int
}

func (c *callCounts) note(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.calls == nil {
		c.calls = map[string]int{}
	}
	c.calls[name]++
}

// of is how many calls were noted whose name starts with prefix.
func (c *callCounts) of(prefix string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	total := 0
	for name, n := range c.calls {
		if strings.HasPrefix(name, prefix) {
			total += n
		}
	}
	return total
}

// during returns the calls run made whose name starts with prefix, by name.
func (c *callCounts) during(prefix string, run func()) map[string]int {
	snapshot := func() map[string]int {
		c.mu.Lock()
		defer c.mu.Unlock()
		out := map[string]int{}
		for name, n := range c.calls {
			if strings.HasPrefix(name, prefix) {
				out[name] = n
			}
		}
		return out
	}
	before := snapshot()
	run()
	made := map[string]int{}
	for name, n := range snapshot() {
		if n > before[name] {
			made[name] = n - before[name]
		}
	}
	return made
}

// countedGit counts every call of the Git interface, RevParse too, which
// the loop's fake answers without a trace. It embeds nothing, so a method
// added to Git does not compile until it is counted. The reads of a head in
// failing fail, as when the repository lacks it.
type countedGit struct {
	git    Git
	counts *callCounts

	mu      sync.Mutex
	failing map[string]error
	// bases are the merge bases asked, as "<dir> <ref>".
	bases []string
}

var _ Git = (*countedGit)(nil)

func (g *countedGit) failHead(head string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failing == nil {
		g.failing = map[string]error{}
	}
	g.failing[head] = err
}

func (g *countedGit) basesAsked() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.bases)
}

func (g *countedGit) MergeBase(ctx context.Context, dir, a, b string) (string, error) {
	g.counts.note("git.MergeBase")
	g.mu.Lock()
	g.bases = append(g.bases, dir+" "+a)
	err := g.failing[b]
	g.mu.Unlock()
	if err != nil {
		return "", err
	}
	return g.git.MergeBase(ctx, dir, a, b)
}

func (g *countedGit) Commits(ctx context.Context, dir, from, to string) ([]Commit, error) {
	g.counts.note("git.Commits")
	return g.git.Commits(ctx, dir, from, to)
}

func (g *countedGit) ChangedPaths(ctx context.Context, dir, from, to string) ([]string, error) {
	g.counts.note("git.ChangedPaths")
	return g.git.ChangedPaths(ctx, dir, from, to)
}

func (g *countedGit) Reflog(ctx context.Context, dir, ref string) ([]ReflogEntry, error) {
	g.counts.note("git.Reflog")
	return g.git.Reflog(ctx, dir, ref)
}

func (g *countedGit) IsAncestor(ctx context.Context, dir, ancestor, descendant string) (bool, error) {
	g.counts.note("git.IsAncestor")
	return g.git.IsAncestor(ctx, dir, ancestor, descendant)
}

func (g *countedGit) RevParse(ctx context.Context, dir, ref string) (string, error) {
	g.counts.note("git.RevParse")
	return g.git.RevParse(ctx, dir, ref)
}

func (g *countedGit) HasCommit(ctx context.Context, dir, sha string) (bool, error) {
	g.counts.note("git.HasCommit")
	return g.git.HasCommit(ctx, dir, sha)
}

func (g *countedGit) Status(ctx context.Context, dir string) (string, error) {
	g.counts.note("git.Status")
	return g.git.Status(ctx, dir)
}

func (g *countedGit) Fetch(ctx context.Context, dir, remote, branch string) error {
	g.counts.note("git.Fetch")
	return g.git.Fetch(ctx, dir, remote, branch)
}

func (g *countedGit) FetchPullHead(ctx context.Context, dir, remote, ref string) error {
	g.counts.note("git.FetchPullHead")
	return g.git.FetchPullHead(ctx, dir, remote, ref)
}

func (g *countedGit) TreeFiles(ctx context.Context, dir, rev string, paths ...string) ([]string, error) {
	g.counts.note("git.TreeFiles")
	return g.git.TreeFiles(ctx, dir, rev, paths...)
}

// countedReads counts the reads of tasks, plans, rule snapshots, projects
// and sessions.
type countedReads struct {
	reads  *verifyReads
	counts *callCounts
}

func (r countedReads) LadoTask(ctx context.Context, id domain.LadoTaskID) (domain.LadoTask, bool, error) {
	r.counts.note("read.LadoTask")
	return r.reads.LadoTask(ctx, id)
}

func (r countedReads) ApprovedPlan(ctx context.Context, id domain.LadoPlanRevisionID) (domain.LadoPlan, error) {
	r.counts.note("read.ApprovedPlan")
	return r.reads.ApprovedPlan(ctx, id)
}

func (r countedReads) LadoPolicySnapshot(ctx context.Context, id domain.LadoPlanApprovalID) (domain.LadoPolicySnapshot, bool, error) {
	r.counts.note("read.LadoPolicySnapshot")
	return r.reads.LadoPolicySnapshot(ctx, id)
}

func (r countedReads) GetProject(ctx context.Context, id string) (domain.ProjectRecord, bool, error) {
	r.counts.note("read.GetProject")
	return r.reads.GetProject(ctx, id)
}

func (r countedReads) ListWorkspaceRepos(ctx context.Context, id string) ([]domain.WorkspaceRepoRecord, error) {
	r.counts.note("read.ListWorkspaceRepos")
	return r.reads.ListWorkspaceRepos(ctx, id)
}

func (r countedReads) GetSession(ctx context.Context, id domain.SessionID) (domain.SessionRecord, bool, error) {
	r.counts.note("read.GetSession")
	return r.reads.GetSession(ctx, id)
}

// countedTasks counts the lists of a project's tasks.
type countedTasks struct {
	tasks  ProjectTasks
	counts *callCounts
}

func (p countedTasks) ListLadoTasks(ctx context.Context, projectID domain.ProjectID, includeCancelled bool) ([]domain.LadoTask, error) {
	p.counts.note("list.ListLadoTasks")
	return p.tasks.ListLadoTasks(ctx, projectID, includeCancelled)
}

// countedStore counts the reads of a project's settings and of its check
// commands, which headInputs reads and the merge order must not.
type countedStore struct {
	Store
	counts *callCounts
}

func (s countedStore) LadoProjectSettings(ctx context.Context, projectID domain.ProjectID) (domain.LadoProjectSettings, error) {
	s.counts.note("store.LadoProjectSettings")
	return s.Store.LadoProjectSettings(ctx, projectID)
}

func (s countedStore) LadoProjectChecks(ctx context.Context, projectID domain.ProjectID) ([]domain.LadoCheckCommand, int, error) {
	s.counts.note("store.LadoProjectChecks")
	return s.Store.LadoProjectChecks(ctx, projectID)
}

// mergeOrderFixture is the recommendation's fixture whose service counts
// what it asks of git and of its stores, and logs to logs.
type mergeOrderFixture struct {
	*recommendFixture
	counts  *callCounts
	gitSeen *countedGit
	logs    *lockedBuffer
}

// newMergeOrderFixture puts the counters around the fixture's fakes. It
// does so on the built service: no loop runs yet.
func newMergeOrderFixture(t *testing.T) *mergeOrderFixture {
	t.Helper()
	f := &mergeOrderFixture{recommendFixture: newRecommendFixture(t), counts: &callCounts{}, logs: &lockedBuffer{}}
	deps := &f.svc.deps
	f.gitSeen = &countedGit{git: deps.Git, counts: f.counts}
	reads := countedReads{reads: f.reads, counts: f.counts}
	deps.Git = f.gitSeen
	deps.Tasks, deps.Plans, deps.Snapshots, deps.Projects, deps.Sessions = reads, reads, reads, reads, reads
	deps.ProjectTasks = countedTasks{tasks: f.tasks, counts: f.counts}
	deps.Store = countedStore{Store: deps.Store, counts: f.counts}
	deps.Log = slog.New(slog.NewTextHandler(f.logs, nil))
	return f
}

// overlaps asks the merge order of project p1 about execs.
func (f *mergeOrderFixture) overlaps(execs ...domain.LadoExecution) (map[domain.SessionID]domain.LadoMergeReason, map[domain.SessionID]error) {
	f.t.Helper()
	held, unread, err := f.svc.EarlierOverlaps(f.ctx, "p1", execs)
	if err != nil {
		f.t.Fatalf("EarlierOverlaps = %v", err)
	}
	return held, unread
}

// relist changes the execution the project's task list holds for exec's
// task, as when its PR moves.
func (f *mergeOrderFixture) relist(exec domain.LadoExecution, change func(*domain.LadoExecution)) {
	f.tasks.mu.Lock()
	defer f.tasks.mu.Unlock()
	for i := range f.tasks.tasks {
		if f.tasks.tasks[i].ID == exec.TaskID {
			change(&f.tasks.tasks[i].Execution)
		}
	}
}

// overlapWith is the earlier_overlap reason naming earlier's PR and paths.
func overlapWith(earlier domain.LadoExecution, paths ...string) domain.LadoMergeReason {
	return domain.LadoMergeReason{
		Code: domain.LadoMergeReasonEarlierOverlap, TaskID: earlier.TaskID, Issue: earlier.PR.Number,
		PRURL: earlier.PR.URL, PRNumber: earlier.PR.Number, Paths: paths,
	}
}

var approvedWaiting = domain.LadoExecutionIntegration{
	HeadApproved: true, StatusState: domain.LadoIntegrationStatusPosted, MergeMode: domain.LadoMergeApproveOnly, MergeState: domain.LadoMergeWaiting,
}

// (a) Where the recommendation says earlier_overlap, the merge order holds
// the execution behind the same task, PR and paths.
func TestMergeOrderHoldsBehindThePRTheRecommendationNames(t *testing.T) {
	f := newMergeOrderFixture(t)
	earlier := f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
	want := overlapWith(earlier, "src/login.go")
	if got := f.recommendation().Reasons; !reflect.DeepEqual(got, []domain.LadoMergeReason{want}) {
		t.Fatalf("recommendation reasons = %+v, want %+v", got, want)
	}
	held, unread := f.overlaps(f.self)
	if !reflect.DeepEqual(held, map[domain.SessionID]domain.LadoMergeReason{f.self.SessionID: want}) || len(unread) != 0 {
		t.Fatalf("held = %+v, unread = %v; want %s held by %+v", held, unread, f.self.SessionID, want)
	}
}

// (b) An earlier PR approved without merging still holds the later task,
// though the recommendation only names it approved_waiting: the later task
// must not show as mergeable the moment the earlier one is approved.
func TestMergeOrderHoldsBehindAnApprovedPRThatWaits(t *testing.T) {
	f := newMergeOrderFixture(t)
	earlier := f.other("26", verifyHead2, t0.Add(-time.Hour), approvedWaiting)
	rec := f.recommendation()
	if rec.Mode != domain.LadoMergeApproveOnly || len(rec.Reasons) != 1 || rec.Reasons[0].Code != domain.LadoMergeReasonApprovedWaiting {
		t.Fatalf("recommendation = %+v, want approve only as approved_waiting", rec)
	}
	held, unread := f.overlaps(f.self)
	if want := overlapWith(earlier, "src/login.go"); !reflect.DeepEqual(held[f.self.SessionID], want) || len(unread) != 0 {
		t.Fatalf("held = %+v, unread = %v; want held by %+v", held, unread, want)
	}
}

// (c) A head with pre-merge SQL is recommended to merge now, and only now,
// yet it is held behind an earlier overlap, which the recommendation lists
// too.
func TestMergeOrderHoldsAHeadWhoseSQLFixesMergingNow(t *testing.T) {
	f := newMergeOrderFixture(t)
	db := newFakeDBChanges(t)
	db.set(func(f *fakeDBChanges) { f.hold, f.pending = true, []domain.LadoDBChangeFileRef{dbChangesTestFile} })
	f.svc.SetDBChanges(db)
	earlier := f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
	want := overlapWith(earlier, "src/login.go")
	rec := f.recommendation()
	if rec.Mode != domain.LadoMergeNow || !rec.Fixed || len(rec.Reasons) != 2 ||
		rec.Reasons[0].Code != domain.LadoMergeReasonDBChange || !reflect.DeepEqual(rec.Reasons[1], want) {
		t.Fatalf("recommendation = %+v, want merge now, fixed, for db_change with %+v", rec, want)
	}
	if held, unread := f.overlaps(f.self); !reflect.DeepEqual(held[f.self.SessionID], want) || len(unread) != 0 {
		t.Fatalf("held = %+v, unread = %v; want held by %+v", held, unread, want)
	}
}

// (d) What does not hold an execution back.
func TestMergeOrderLeavesTheseAlone(t *testing.T) {
	for name, arrange := range map[string]func(*mergeOrderFixture){
		"a task imported later": func(f *mergeOrderFixture) {
			f.other("27", verifyHead2, t0.Add(time.Hour), domain.LadoExecutionIntegration{})
		},
		"an earlier PR on other paths": func(f *mergeOrderFixture) {
			f.git.setBranch(verifyHead2, nil, []string{"docs/guide.md"})
			f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
		},
		"an earlier PR that merged": func(f *mergeOrderFixture) {
			earlier := f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
			f.relist(earlier, func(e *domain.LadoExecution) { e.PR.Merged = true })
		},
		"an earlier PR that closed": func(f *mergeOrderFixture) {
			earlier := f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
			f.relist(earlier, func(e *domain.LadoExecution) { e.PR.Closed = true })
		},
		"an earlier PR without a head": func(f *mergeOrderFixture) {
			earlier := f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
			f.relist(earlier, func(e *domain.LadoExecution) { e.PR.HeadSHA = "" })
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMergeOrderFixture(t)
			arrange(f)
			if held, unread := f.overlaps(f.self); len(held) != 0 || len(unread) != 0 {
				t.Fatalf("held = %+v, unread = %v; want neither", held, unread)
			}
		})
	}
}

// (d) In a workspace each PR is read in its own repository, on the remote
// its target is tracked on, and its paths count from the project root. A PR
// in a repository that is no child repository changes no path of the
// project: it is passed over, not unreadable.
func TestMergeOrderReadsAWorkspacePRInItsRepository(t *testing.T) {
	f := newMergeOrderFixture(t)
	branches := &verifyBranches{byDir: map[string]string{}, remote: "upstream"}
	f.svc.deps.Branches = branches
	self, _ := f.addWorkspaceExecution("3", verifyHead1)
	f.reads.updatePlan(self.PlanRevisionID, func(plan *domain.LadoPlan) { plan.AffectedPaths = []string{"api/src/**", "web/src/**"} })
	earlier, web, _ := f.addCrossRepoExecution("26", verifyHead2)
	branches.byDir[web] = "main"
	list := func(exec domain.LadoExecution, created time.Time) {
		f.tasks.add(domain.LadoTask{
			ID: exec.TaskID, ProjectID: "ws", Repo: domain.TrackerRepo{Provider: domain.TrackerProviderGitHub, Native: "acme/demo"},
			IssueRef: domain.IssueID("github:acme/demo#" + strconv.Itoa(exec.PR.Number)), CreatedAt: created, Execution: exec,
			Plan: domain.LadoTaskPlan{Approval: domain.LadoPlanApproval{ID: exec.PlanApprovalID}},
		})
	}
	list(self, t0)
	list(earlier, t0.Add(-time.Hour))

	held, unread, err := f.svc.EarlierOverlaps(f.ctx, "ws", []domain.LadoExecution{self})
	if want := overlapWith(earlier, "web/src/login.go"); err != nil || !reflect.DeepEqual(held[self.SessionID], want) || len(unread) != 0 {
		t.Fatalf("held = %+v, unread = %v, err = %v; want held by %+v", held, unread, err, want)
	}
	api := filepath.Join(filepath.Dir(web), "api")
	if got, want := f.gitSeen.basesAsked(), []string{api + " refs/remotes/origin/main", web + " refs/remotes/upstream/main"}; !slices.Equal(got, want) {
		t.Fatalf("merge bases asked = %q, want %q", got, want)
	}

	f.relist(earlier, func(e *domain.LadoExecution) { e.PR.URL = "https://github.com/acme/other/pull/26" })
	held, unread, err = f.svc.EarlierOverlaps(f.ctx, "ws", []domain.LadoExecution{self})
	if err != nil || len(held) != 0 || len(unread) != 0 {
		t.Fatalf("behind a PR outside the workspace: held = %+v, unread = %v, err = %v; want neither", held, unread, err)
	}
}

// (e) A read that fails marks the execution it was for and no other: the
// one behind the earlier PR LADO could not read, and the one whose own head
// it could not read. An earlier PR that overlaps still holds an execution
// while another earlier PR is unreadable.
func TestMergeOrderMarksOnlyTheExecutionItCouldNotRead(t *testing.T) {
	f := newMergeOrderFixture(t)
	gone := errors.New("fatal: bad object")
	f.gitSeen.failHead(verifyHead2, gone)
	f.git.setBranch(verifyHead3, nil, []string{"docs/guide.md"})
	middle := f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
	first := f.other("25", verifyHead3, t0.Add(-2*time.Hour), domain.LadoExecutionIntegration{})

	held, unread := f.overlaps(f.self, middle, first)
	if len(held) != 0 || len(unread) != 2 {
		t.Fatalf("held = %+v, unread = %v; want the two executions behind the missing head unread", held, unread)
	}
	if err := unread[f.self.SessionID]; !errors.Is(err, gone) || !strings.Contains(err.Error(), "read pull request "+middle.PR.URL+" of the earlier task "+string(middle.TaskID)) {
		t.Errorf("unread[%s] = %v, want the earlier task and PR named", f.self.SessionID, err)
	}
	if err := unread[middle.SessionID]; !errors.Is(err, gone) || !strings.Contains(err.Error(), "read what the execution changes") {
		t.Errorf("unread[%s] = %v, want its own head named", middle.SessionID, err)
	}

	f.relist(first, func(e *domain.LadoExecution) { e.PR.HeadSHA = verifyHead4 })
	first.PR.HeadSHA = verifyHead4
	held, unread = f.overlaps(f.self)
	if want := overlapWith(first, "src/login.go"); !reflect.DeepEqual(held[f.self.SessionID], want) || len(unread) != 0 {
		t.Fatalf("held = %+v, unread = %v; want held by %+v past the unreadable PR", held, unread, want)
	}
}

// (f) Without the project's tasks nothing is known of any execution.
func TestMergeOrderFailsWhenTheTasksCannotBeListed(t *testing.T) {
	f := newMergeOrderFixture(t)
	f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
	f.tasks.mu.Lock()
	f.tasks.err = context.DeadlineExceeded
	f.tasks.mu.Unlock()
	for range 2 {
		held, unread, err := f.svc.EarlierOverlaps(f.ctx, "p1", []domain.LadoExecution{f.self})
		if !errors.Is(err, context.DeadlineExceeded) || held != nil || unread != nil {
			t.Fatalf("EarlierOverlaps = %+v, %v, %v; want only the list's error", held, unread, err)
		}
	}
	if n := strings.Count(f.logs.String(), "could not list a project's tasks for the merge order"); n != 1 {
		t.Errorf("warnings = %d, want 1:\n%s", n, f.logs.String())
	}

	f.svc.deps.ProjectTasks = nil
	if _, _, err := f.svc.EarlierOverlaps(f.ctx, "p1", []domain.LadoExecution{f.self}); !errors.Is(err, errNoProjectTasks) {
		t.Fatalf("EarlierOverlaps without ProjectTasks = %v, want %v", err, errNoProjectTasks)
	}
}

// (g) However many executions are asked about, the project's tasks are
// listed once and its settings read once.
func TestMergeOrderListsTheTasksOnceForManyExecutions(t *testing.T) {
	f := newMergeOrderFixture(t)
	later := []domain.LadoExecution{
		f.other("2", verifyHead2, t0.Add(time.Hour), domain.LadoExecutionIntegration{}),
		f.other("3", verifyHead3, t0.Add(2*time.Hour), domain.LadoExecutionIntegration{}),
		f.other("4", verifyHead4, t0.Add(3*time.Hour), domain.LadoExecutionIntegration{}),
	}
	held, unread := f.overlaps(append([]domain.LadoExecution{f.self}, later...)...)
	if len(held) != len(later) || len(unread) != 0 {
		t.Fatalf("held = %+v, unread = %v; want the three later executions held", held, unread)
	}
	for _, exec := range later {
		if want := overlapWith(f.self, "src/login.go"); !reflect.DeepEqual(held[exec.SessionID], want) {
			t.Errorf("held[%s] = %+v, want the first task %+v", exec.SessionID, held[exec.SessionID], want)
		}
	}
	if lists, settings := f.counts.of("list."), f.counts.of("store.LadoProjectSettings"); lists != 1 || settings != 1 {
		t.Fatalf("task lists = %d, settings reads = %d; want 1 and 1", lists, settings)
	}
}

// (h) An execution with no earlier task's open PR costs the one list of
// tasks: no git, no plan, no project, no settings.
func TestMergeOrderReadsNothingWithoutAnEarlierCandidate(t *testing.T) {
	f := newMergeOrderFixture(t)
	f.other("27", verifyHead2, t0.Add(time.Hour), domain.LadoExecutionIntegration{})
	made := f.counts.during("", func() {
		if held, unread := f.overlaps(f.self); len(held) != 0 || len(unread) != 0 {
			t.Fatalf("held = %+v, unread = %v; want neither", held, unread)
		}
	})
	if want := map[string]int{"list.ListLadoTasks": 1}; !reflect.DeepEqual(made, want) {
		t.Fatalf("calls = %v, want %v", made, want)
	}
}

// A task the list leaves out, as a cancelled one, is read from the store as
// the recommendation reads it; one that is gone is unreadable.
func TestMergeOrderReadsAnUnlistedTaskFromTheStore(t *testing.T) {
	f := newMergeOrderFixture(t)
	earlier := f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
	f.tasks.mu.Lock()
	f.tasks.tasks = slices.DeleteFunc(f.tasks.tasks, func(task domain.LadoTask) bool { return task.ID == f.self.TaskID })
	f.tasks.mu.Unlock()
	if held, unread := f.overlaps(f.self); !reflect.DeepEqual(held[f.self.SessionID], overlapWith(earlier, "src/login.go")) || len(unread) != 0 {
		t.Fatalf("held = %+v, unread = %v; want the unlisted task held by #26", held, unread)
	}
	f.reads.deleteTask(f.self.TaskID)
	if held, unread := f.overlaps(f.self); len(held) != 0 || unread[f.self.SessionID] == nil {
		t.Fatalf("held = %+v, unread = %v; want the task that is gone unread", held, unread)
	}
}

// A second call with the same heads asks git nothing, RevParse included,
// and reads nothing of the PRs; it never reads what only a verification
// needs. A new head is read again, and only that PR.
func TestMergeOrderKeepsWhatItReadOfAHead(t *testing.T) {
	f := newMergeOrderFixture(t)
	earlier := f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
	want := map[domain.SessionID]domain.LadoMergeReason{f.self.SessionID: overlapWith(earlier, "src/login.go")}

	first := f.counts.during("", func() {
		if held, _ := f.overlaps(f.self); !reflect.DeepEqual(held, want) {
			t.Fatalf("held = %+v, want %+v", held, want)
		}
	})
	if wantCalls := map[string]int{
		"list.ListLadoTasks": 1, "store.LadoProjectSettings": 1, "read.ApprovedPlan": 1,
		"read.GetProject": 2, "git.MergeBase": 2, "git.ChangedPaths": 2,
	}; !reflect.DeepEqual(first, wantCalls) {
		t.Fatalf("first call = %v, want %v", first, wantCalls)
	}

	second := f.counts.during("", func() {
		if held, _ := f.overlaps(f.self); !reflect.DeepEqual(held, want) {
			t.Fatalf("held again = %+v, want %+v", held, want)
		}
	})
	if wantCalls := map[string]int{"list.ListLadoTasks": 1, "store.LadoProjectSettings": 1}; !reflect.DeepEqual(second, wantCalls) {
		t.Fatalf("second call = %v, want only the two reads of the project %v", second, wantCalls)
	}

	f.git.setBranch(verifyHead3, nil, []string{"docs/guide.md"})
	f.relist(earlier, func(e *domain.LadoExecution) { e.PR.HeadSHA = verifyHead3 })
	third := f.counts.during("", func() {
		if held, unread := f.overlaps(f.self); len(held) != 0 || len(unread) != 0 {
			t.Fatalf("behind the new head: held = %+v, unread = %v; want neither", held, unread)
		}
	})
	if third["git.MergeBase"] != 1 || third["git.ChangedPaths"] != 1 || third["read.ApprovedPlan"] != 0 {
		t.Fatalf("call after the earlier PR's new head = %v, want that head alone read again", third)
	}
}

// A kept read stands for mergeOrderTTL, a head that now changes other paths
// (its merge base moved) included, and is read again after it.
func TestMergeOrderReadsAHeadAgainAfterItsLifetime(t *testing.T) {
	f := newMergeOrderFixture(t)
	f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
	if held, _ := f.overlaps(f.self); len(held) != 1 {
		t.Fatalf("held = %+v, want the execution held", held)
	}
	f.git.setBranch(verifyHead2, nil, []string{"docs/guide.md"})
	f.clock.advance(mergeOrderTTL - time.Second)
	git := f.counts.of("git.")
	if held, _ := f.overlaps(f.self); len(held) != 1 || f.counts.of("git.") != git {
		t.Fatalf("held = %+v with %d more git calls, want the kept read to stand", held, f.counts.of("git.")-git)
	}
	f.clock.advance(time.Second)
	if held, unread := f.overlaps(f.self); len(held) != 0 || len(unread) != 0 || f.counts.of("git.") == git {
		t.Fatalf("held = %+v, unread = %v with %d more git calls; want the heads read again", held, unread, f.counts.of("git.")-git)
	}
}

// A read that failed is asked again the next time.
func TestMergeOrderDoesNotKeepAFailedRead(t *testing.T) {
	f := newMergeOrderFixture(t)
	earlier := f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
	f.gitSeen.failHead(verifyHead2, errors.New("fatal: bad object"))
	for range 2 {
		made := f.counts.during("git.", func() {
			if held, unread := f.overlaps(f.self); len(held) != 0 || unread[f.self.SessionID] == nil {
				t.Fatalf("held = %+v, unread = %v; want the execution unread", held, unread)
			}
		})
		if made["git.MergeBase"] == 0 {
			t.Fatalf("git calls = %v, want the failed head asked again", made)
		}
	}
	f.gitSeen.failHead(verifyHead2, nil)
	if held, unread := f.overlaps(f.self); !reflect.DeepEqual(held[f.self.SessionID], overlapWith(earlier, "src/login.go")) || len(unread) != 0 {
		t.Fatalf("held = %+v, unread = %v; want the execution held once the head reads", held, unread)
	}
}

// The integration approval reads its paths past the memo: its dry run asks
// git the same whether the merge order read the heads before or not.
func TestMergeOrderLeavesTheApprovalsReadsAlone(t *testing.T) {
	dryRun := func(orderFirst bool) map[string]int {
		f := newMergeOrderFixture(t)
		f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
		if orderFirst {
			if held, _ := f.overlaps(f.self); len(held) != 1 {
				t.Fatalf("held = %+v, want the execution held", held)
			}
		}
		return f.counts.during("git.", func() { f.preview(f.self) })
	}
	plain, after := dryRun(false), dryRun(true)
	if plain["git.MergeBase"] == 0 || !reflect.DeepEqual(plain, after) {
		t.Fatalf("dry run git calls = %v, after the merge order read the heads = %v; want the same", plain, after)
	}
}

// The same failure is logged once per execution and cause, an unreadable
// earlier PR in other words than the execution's own head, naming the
// earlier task and PR.
func TestMergeOrderWarnsOnceOfAFailure(t *testing.T) {
	f := newMergeOrderFixture(t)
	f.gitSeen.failHead(verifyHead2, errors.New("fatal: bad object"))
	middle := f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
	first := f.other("25", verifyHead3, t0.Add(-2*time.Hour), domain.LadoExecutionIntegration{})
	f.git.setBranch(verifyHead3, nil, []string{"docs/guide.md"})
	const ownWords, earlierWords = "could not read what an execution changes for the merge order", "could not read the pull request of an earlier task for the merge order"
	for range 3 {
		f.overlaps(f.self, middle, first)
	}
	logs := f.logs.String()
	if own, earlier := strings.Count(logs, ownWords), strings.Count(logs, earlierWords); own != 1 || earlier != 1 {
		t.Fatalf("warnings = %d of an own head and %d of an earlier PR, want 1 and 1:\n%s", own, earlier, logs)
	}
	for _, want := range []string{"session=" + string(f.self.SessionID), "earlierTask=" + string(middle.TaskID), "earlierPR=" + middle.PR.URL, "session=" + string(middle.SessionID)} {
		if !strings.Contains(logs, want) {
			t.Errorf("warnings lack %s:\n%s", want, logs)
		}
	}

	f.gitSeen.failHead(verifyHead2, errors.New("fatal: not a git repository"))
	f.overlaps(f.self)
	if n := strings.Count(f.logs.String(), earlierWords); n != 2 {
		t.Errorf("warnings of the earlier PR = %d after another cause, want 2:\n%s", n, f.logs.String())
	}
}

// The memo holds at most mergeOrderMax heads and as many failures.
func TestMergeOrderMemoStartsOverAtItsCap(t *testing.T) {
	var memo mergeOrderMemo
	for i := range mergeOrderMax {
		memo.put(mergeOrderKey{head: strconv.Itoa(i)}, mergeOrderPaths{at: t0})
		memo.firstFailure(strconv.Itoa(i))
	}
	memo.put(mergeOrderKey{head: "0"}, mergeOrderPaths{at: t0})
	if len(memo.paths) != mergeOrderMax || len(memo.warned) != mergeOrderMax {
		t.Fatalf("memo holds %d heads and %d failures, want %d of each", len(memo.paths), len(memo.warned), mergeOrderMax)
	}
	memo.put(mergeOrderKey{head: "new"}, mergeOrderPaths{at: t0})
	if !memo.firstFailure("new") || len(memo.paths) != 1 || len(memo.warned) != 1 {
		t.Fatalf("memo holds %d heads and %d failures past its cap, want 1 of each", len(memo.paths), len(memo.warned))
	}
}

// Session lists ask at once: the memo's lock keeps the reads apart (-race).
func TestMergeOrderAnswersCallsAtOnce(t *testing.T) {
	f := newMergeOrderFixture(t)
	earlier := f.other("26", verifyHead2, t0.Add(-time.Hour), domain.LadoExecutionIntegration{})
	want := map[domain.SessionID]domain.LadoMergeReason{f.self.SessionID: overlapWith(earlier, "src/login.go")}
	var wg sync.WaitGroup
	results := make([]map[domain.SessionID]domain.LadoMergeReason, 8)
	for i := range results {
		wg.Go(func() {
			results[i], _, _ = f.svc.EarlierOverlaps(f.ctx, "p1", []domain.LadoExecution{f.self})
		})
	}
	wg.Wait()
	for i, held := range results {
		if !reflect.DeepEqual(held, want) {
			t.Fatalf("call %d: held = %+v, want %+v", i, held, want)
		}
	}
}
