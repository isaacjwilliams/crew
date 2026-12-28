package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// When claude agents can't list the sessions, crew can't tell whether the
// worker is still running in the worktree, so cleanup leaves the worktree and
// the task as they are, saying why.
func TestCleanupLeavesTheWorktreeWhileClaudeCantListTheSessions(t *testing.T) {
	for _, b := range brokenListings {
		t.Run(b.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t, "status: merged")
			b.breaks(f.fakes)
			before := contents(t, task.Doc)

			said := watchTerminal(t)
			err := cmdCleanup(f.Crew, []string{testTask})
			out := said()
			var held *exitError
			if !errors.As(err, &held) || held.code != exitNotYet {
				t.Errorf("cleanup = %v, want it to exit %d", err, exitNotYet)
			}
			if want := "crew: 001-task: worktree stays: crew can't tell whether its worker is still running: " + b.says + "\n"; out != want {
				t.Errorf("cleanup said %q, want %q", out, want)
			}
			f.sessionsLeftAlone(t)
			if !isDir(f.worktree()) {
				t.Error("cleanup removed the worktree")
			}
			if after := contents(t, task.Doc); after != before {
				t.Errorf("cleanup changed the task file to\n%s\nfrom\n%s", after, before)
			}
		})
	}
}

// Cleanup finds the worker by its session: crew migrate drops the job from the task file.
func TestCleanupRemovesTheWorkerOfATaskWithNoJobOnRecord(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t, "status: merged", "worker_job: ")
	f.workers("idle", true)
	f.cleanupWith(t, testTask)
	if j := f.fakes.claude.job("w1"); j != nil {
		t.Errorf("claude still lists the worker: %+v", *j)
	}
	if isDir(f.worktree()) {
		t.Error("cleanup left the worktree")
	}
}

// On a machine that doesn't run the crew, cleanup refuses before it stops the
// worker or removes the worktree.
func TestCleanupChangesNothingOnAMachineThatDoesntRunTheCrew(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t, "status: merged")
	f.workers("working", true)
	writeFile(t, f.Crew, "laptop\n", "host")

	err := cmdCleanup(f.Crew, []string{testTask})
	if want := "crew runs on laptop; this machine can only read (crew host up --take moves it here)"; err == nil || err.Error() != want {
		t.Errorf("cleanup = %v, want %q", err, want)
	}
	if !isDir(f.worktree()) {
		t.Error("cleanup removed the worktree")
	}
	if j := f.fakes.claude.job("w1"); j == nil || !j.Open {
		t.Error("cleanup stopped the worker")
	}
}

// While another crew command works in the task's worktree, a restack say,
// cleanup leaves the worktree, saying why.
func TestCleanupLeavesTheWorktreeWhileAnotherCrewCommandWorksInIt(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t, "status: merged")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	held, err := f.worktreeLock(p, task)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	said := watchTerminal(t)
	err = cmdCleanup(f.Crew, []string{testTask})
	out := said()
	var stays *exitError
	if !errors.As(err, &stays) || stays.code != exitNotYet {
		t.Errorf("cleanup = %v, want it to exit %d", err, exitNotYet)
	}
	if want := "crew: 001-task: worktree stays: another crew command is working in 001-task's worktree; this one can run once it's done\n"; out != want {
		t.Errorf("cleanup said %q, want %q", out, want)
	}
	if !isDir(f.worktree()) {
		t.Error("cleanup removed the worktree")
	}
}

// While a driven task's driver or call runs, cleanup leaves the worktree, --force or
// not, and says why. Once they're gone it cleans up.
func TestCleanupLeavesTheWorktreeWhileTheTasksDriverOrCallRuns(t *testing.T) {
	for name, c := range map[string]struct {
		runs func(t *testing.T, f testCrew, task Task) (ends func())
		why  string // CALL stands for the call's ID
	}{
		"its driver": {func(t *testing.T, f testCrew, task Task) func() {
			held, err := f.driverLock(task)
			if err != nil {
				t.Fatal(err)
			}
			return func() { held.Close() }
		}, "its driver is still running"},
		"a call its driver left": {func(t *testing.T, f testCrew, task Task) func() {
			a := watched(t, agenttest.Holds())
			f.leaveACall(t, task, a, func() {})
			return func() { endAll(a.started[0].Group) }
		}, "its call CALL is still running"},
		"a call crew can't look for": {func(t *testing.T, f testCrew, task Task) func() {
			f.leaveACall(t, task, watched(t, agenttest.Returns(foundNone)), func() {})
			callGroupRunning = func(proc.Group) ([]int, error) { return nil, errors.New("systemd is gone") }
			return func() { nothingLeftRunning(t) }
		}, "crew can't tell whether its call CALL is still running: systemd is gone"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			task := f.enter(t, implemented(t, f.task(t)), worker.Observing{})
			ends := c.runs(t, f, task)
			end(t, task, Merged)

			why := c.why
			if call, started := lastDriverRecord(recordsAfter(t, task, 0), func(r Record) bool { return r.Called() != nil }); started {
				why = strings.ReplaceAll(why, "CALL", call.ID)
			}
			for _, args := range [][]string{{testTask}, {testTask, "--force"}} {
				out, stays := f.cleanupWith(t, args...)
				f.unlock()
				if want := "crew: 001-task: worktree stays: " + why + "\n"; !stays || out != want || !isDir(f.worktree()) {
					t.Errorf("cleanup %v said %q, want %q and the worktree left", args, out, want)
				}
			}
			ends()
			if out, stays := f.cleanupWith(t, testTask); stays || isDir(f.worktree()) {
				t.Errorf("cleanup left the worktree once nothing ran: %s", out)
			}
		})
	}
}

// cleanupWith runs crew cleanup with args, and gives back what it said and
// whether it left a task's worktree (exitNotYet).
func (f testCrew) cleanupWith(t *testing.T, args ...string) (out string, stays bool) {
	t.Helper()
	said := watchTerminal(t)
	err := cmdCleanup(f.Crew, args)
	out = said()
	var exit *exitError
	if err != nil && !(errors.As(err, &exit) && exit.code == exitNotYet) {
		t.Fatalf("cleanup: %v\n%s", err, out)
	}
	return out, err != nil
}

// cleanupWait is one of the waits in crew cleanup: hold has cleanup run
// meanwhile, once, while it waits there on the task whose worktree is at dir,
// and gives back a func, for once cleanup has ended, that waits for meanwhile.
type cleanupWait struct {
	name string
	tool string // WORKTREE_TOOL
	hold func(t *testing.T, f testCrew, dir string, meanwhile func()) (joined func())
}

// cleanupWaits are the waits crew cleanup makes without the ledger lock: on
// the worker's session, on the processes left in the worktree, and on the
// worktree tool's hooks.
var cleanupWaits = []cleanupWait{
	{"while claude stops the worker", "git", func(t *testing.T, f testCrew, dir string, meanwhile func()) func() {
		f.workers("working", true)
		f.whileRuns([]string{"claude", "stop"}, meanwhile)
		return func() {}
	}},
	{"while a process in the worktree is stopping", "git", func(t *testing.T, f testCrew, dir string, meanwhile func()) func() {
		// Longer than go test lets a test run, so cleanup goes on only once
		// the process stops, after meanwhile.
		grace := termGrace
		termGrace = 24 * time.Hour
		t.Cleanup(func() { termGrace = grace })
		termed, stop := stopsWhenTold(t, dir)
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer stop()
			if !appears(termed) {
				t.Error("cleanup never sent the process TERM")
				return
			}
			meanwhile()
		}()
		return func() { <-done }
	}},
	{"while the worktree tool's hooks run", "worktrunk", func(t *testing.T, f testCrew, dir string, meanwhile func()) func() {
		f.whileRuns([]string{"wt", "-C", f.repo, "remove"}, meanwhile)
		return func() {}
	}},
}

// stopsWhenTold starts a process in dir that, sent TERM, writes the file
// termed and stops only once stop is called, as a dev server may take its time.
func stopsWhenTold(t *testing.T, dir string) (termed string, stop func()) {
	t.Helper()
	files := t.TempDir()
	ready, termed, told := filepath.Join(files, "ready"), filepath.Join(files, "termed"), filepath.Join(files, "told")
	startIn(t, dir, `trap ': >"`+termed+`"; until [ -e "`+told+`" ]; do /bin/sleep 0.05; done; exit' TERM
: >"`+ready+`"
while :; do /bin/sleep 0.05; done`)
	if !appears(ready) {
		t.Fatal("the process never started")
	}
	return termed, func() {
		if err := os.WriteFile(told, nil, 0o644); err != nil {
			t.Error(err)
		}
	}
}

// appears says whether the file is there within 10 seconds.
func appears(file string) bool {
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if isFile(file) {
			return true
		}
	}
	return false
}

// startIn starts script in dir, in a session of its own, so it has no
// terminal and stopProcessesIn treats it as a background process. The
// channel is closed once it has exited; the test kills it when it ends.
func startIn(t *testing.T, dir, script string) <-chan struct{} {
	t.Helper()
	p := exec.Command("/bin/sh", "-c", script)
	p.Dir = dir
	p.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { p.Wait(); close(exited) }()
	t.Cleanup(func() { p.Process.Kill(); <-exited })
	return exited
}

// While crew cleanup waits on the worker's session, the processes left in the
// worktree or the worktree tool's hooks, another crew command takes the ledger
// lock at once, and what it writes stays.
func TestNoCrewCommandWaitsOnWhatCleanupWaitsOn(t *testing.T) {
	wontStop := cleanupWait{"while the worker won't stop", "git", func(t *testing.T, f testCrew, dir string, meanwhile func()) func() {
		f.workers("working", true)
		f.fakes.claude.Jobs[0].Stuck = true
		var once sync.Once
		f.fakes.change(func() { f.fakes.onSleep = func(time.Duration) { once.Do(meanwhile) } })
		return func() {}
	}}
	for _, w := range append(cleanupWaits, wontStop) {
		t.Run(w.name, func(t *testing.T) {
			f := newTestCrew(t, w.tool)
			task := f.task(t, "status: merged")
			var landed func()
			joined := w.hold(t, f, f.worktree(), func() { landed = f.logMeanwhile(t, task) })
			f.cleanupWith(t, testTask)
			joined()
			if landed == nil {
				t.Fatal("cleanup never waited")
			}
			landed()
		})
	}
}

// crew cleanup --merged takes the ledger lock for each task only to record
// what it did: while it waits on a later task, another crew command takes the
// lock at once.
func TestCleanupMergedLetsGoOfTheLedgerLockBetweenTasks(t *testing.T) {
	f := newTestCrew(t, "git")
	first := f.task(t, "status: merged")
	other := filepath.Join(f.work, "p", "002-other")
	runIn(t, f.repo, "git", "worktree", "add", "-q", "-b", "agent/other", other, "main")
	reportTask(t, f.Crew, "p", "002-other", false, "project: p", "status: merged", "base: main", "branch: agent/other",
		"worktree: "+other, "worker_job: w2", "worker_session: w2-session")
	f.fakes.claude.Jobs = []fakeJob{{ID: "w2", State: "working", Status: "busy", SessionID: "w2-session", Open: true}}
	var landed func()
	f.whileRuns([]string{"claude", "stop", "w2"}, func() { landed = f.logMeanwhile(t, first) })

	f.cleanupWith(t, "--merged", "--project", "p")
	if landed == nil {
		t.Fatal("cleanup --merged never stopped the second task's worker")
	}
	landed()
}

// crew cleanup reads the task again after each wait. A task set back while
// the worker stops keeps its worktree; one set back later loses its clean
// worktree but keeps its branch, and its record shows its status after the
// wait. A task abandoned meanwhile is cleaned up as abandoned. A worktree made
// again meanwhile stays, and the task isn't recorded as cleaned up.
func TestCleanupActsOnTheTaskAsItIsAfterEachWait(t *testing.T) {
	stopping, terming, hooks := cleanupWaits[0], cleanupWaits[1], cleanupWaits[2]
	setTo := func(st Status) func(t *testing.T, f testCrew, task Task) {
		return func(t *testing.T, f testCrew, task Task) {
			if err := task.SetStatus(st, "test"); err != nil {
				t.Error(err)
			}
		}
	}
	setBack, abandon := setTo(PROpen), setTo(Abandoned)
	makeAgain := func(t *testing.T, f testCrew, task Task) {
		if err := os.MkdirAll(f.worktree(), 0o755); err != nil {
			t.Error(err)
		}
	}
	for _, c := range []struct {
		name      string
		wait      cleanupWait
		meanwhile func(t *testing.T, f testCrew, task Task)
		stays     string // what cleanup says of the worktree it leaves, with %s for the task's own path
		removed   bool   // the recorded worktree is gone
		cleanedUp string // the status the task's Log says it was cleaned up in, or "" when it records its worktree still
	}{
		{name: "set back", wait: stopping, meanwhile: setBack, stays: "it is 'pr-open' (crew cleanup --force removes it)"},
		{name: "set back", wait: terming, meanwhile: setBack, removed: true, cleanedUp: "pr-open"},
		{name: "set back", wait: hooks, meanwhile: setBack, removed: true, cleanedUp: "pr-open"},
		{name: "abandoned", wait: stopping, meanwhile: abandon, removed: true, cleanedUp: "abandoned"},
		{name: "abandoned", wait: terming, meanwhile: abandon, removed: true, cleanedUp: "abandoned"},
		{name: "abandoned", wait: hooks, meanwhile: abandon, removed: true, cleanedUp: "abandoned"},
		{name: "made again", wait: terming, meanwhile: makeAgain, stays: "%s was made again while crew removed it", removed: true},
		{name: "made again", wait: hooks, meanwhile: makeAgain, stays: "%s was made again while crew removed it", removed: true},
	} {
		t.Run(c.name+" "+c.wait.name, func(t *testing.T) {
			f := newTestCrew(t, c.wait.tool)
			task := f.task(t, "status: merged")
			// Recorded at another machine's path, which is here too, so crew
			// removes that one, and the task's own path is free meanwhile.
			recorded := filepath.Join(t.TempDir(), testTask)
			g := gitRepo{t, f.repo}
			g.git("worktree", "remove", f.worktree())
			g.git("worktree", "add", "-q", recorded, testBranch)
			if err := task.Set("worktree", recorded); err != nil {
				t.Fatal(err)
			}
			joined := c.wait.hold(t, f, recorded, func() { c.meanwhile(t, f, task) })

			out, stays := f.cleanupWith(t, testTask)
			joined()
			if want := "crew: 001-task: worktree stays: " + strings.ReplaceAll(c.stays, "%s", f.worktree()) + "\n"; stays != (c.stays != "") || stays && !strings.HasSuffix(out, want) {
				t.Errorf("cleanup said %q, want it to leave the worktree: %v, saying %q", out, c.stays != "", want)
			}
			if gone := !isDir(recorded); gone != c.removed {
				t.Errorf("cleanup removed the worktree: %v, want %v", gone, c.removed)
			}
			if !gitOK(f.repo, "show-ref", "--verify", "--quiet", "refs/heads/"+testBranch) {
				t.Error("cleanup deleted the branch of a task it read as merged before it waited")
			}
			cleanedUp := ""
			if task.Worktree() == "" {
				cleanedUp, _ = strings.CutPrefix(lastLog(task), "cleaned up worktree (")
				cleanedUp, _ = strings.CutSuffix(cleanedUp, ")")
			}
			if cleanedUp != c.cleanedUp {
				t.Errorf("the task records worktree %q, its Log ending %q; want it cleaned up in status %q", task.Worktree(), lastLog(task), c.cleanedUp)
			}
		})
	}
}

// A task given another branch while crew cleanup removes its worktree keeps
// both, whether the task delivered or a failed dispatch left its branch
// without commits: cleanup deletes a branch only if the task still has the
// one it read before it waited. The first wait is cleanup's first look at the
// worktree, and the last is the hooks.
func TestCleanupKeepsTheBranchesOfATaskGivenAnotherWhileItWaits(t *testing.T) {
	for _, w := range []cleanupWait{whileItChecksForChanges, cleanupWaits[2]} {
		for _, c := range []struct {
			name     string
			status   Status
			recorded bool // the task records its worktree
		}{
			{"delivered", Merged, true},
			{"after a failed dispatch", Abandoned, false},
		} {
			t.Run(c.name+" "+w.name, func(t *testing.T) {
				f := newTestCrew(t, w.tool)
				task := f.task(t, "status: "+string(c.status))
				if !c.recorded {
					if err := task.Set("worktree", ""); err != nil {
						t.Fatal(err)
					}
				}
				const other = "agent/other"
				gitRepo{t, f.repo}.git("branch", other, "main")
				joined := w.hold(t, f, f.worktree(), func() {
					if err := task.Set("branch", other); err != nil {
						t.Error(err)
					}
				})

				f.cleanupWith(t, testTask)
				joined()
				for _, b := range []string{testBranch, other} {
					if !gitOK(f.repo, "show-ref", "--verify", "--quiet", "refs/heads/"+b) {
						t.Errorf("cleanup deleted %s", b)
					}
				}
				if want := "cleaned up worktree (" + string(c.status) + ")"; lastLog(task) != want {
					t.Errorf("the task's Log ends %q, want %q", lastLog(task), want)
				}
			})
		}
	}
}

// whileItChecksForChanges holds cleanup in its first look at the worktree,
// the git status that tells whether it has uncommitted changes. git asks the
// worktree's fsmonitor hook what changed, and the hook answers only once
// meanwhile is done.
var whileItChecksForChanges = cleanupWait{"while it checks for uncommitted changes", "git", func(t *testing.T, f testCrew, dir string, meanwhile func()) func() {
	files := t.TempDir()
	hook, asked, answer := filepath.Join(files, "fsmonitor"), filepath.Join(files, "asked"), filepath.Join(files, "answer")
	// Exit 1 says the hook can't tell, so git looks at every file itself.
	script := `#!/bin/sh
[ -e "` + answer + `" ] && exit 1
: >"` + asked + `"
until [ -e "` + answer + `" ]; do /bin/sleep 0.05; done
exit 1
`
	if err := os.WriteFile(hook, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	gitRepo{t, f.repo}.git("config", "extensions.worktreeConfig", "true")
	runIn(t, dir, "git", "config", "--worktree", "core.fsmonitor", hook)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if err := os.WriteFile(answer, nil, 0o644); err != nil {
				t.Error(err)
			}
		}()
		if !appears(asked) {
			t.Error("cleanup never ran git status in the worktree")
			return
		}
		meanwhile()
	}()
	return func() { <-done }
}}

// No session crew starts or resumes for a task while crew cleanup waits runs
// in the worktree cleanup removes, and cleanup stops none: dispatch and
// followup are held back until cleanup is done.
func TestNoSessionStartsInTheWorktreeCleanupRemoves(t *testing.T) {
	launches := []struct {
		name   string
		launch func(c *Crew, task Task) error
	}{
		{"crew dispatch", func(c *Crew, task Task) error {
			return cmdDispatch(c, []string{"--force", testTask})
		}},
		{"a followup that resumes the worker", func(c *Crew, task Task) error {
			_, err := c.followup(task, "crew followup", followupWith{note: "Carry on."})
			return err
		}},
		{"a followup that starts a fresh worker", func(c *Crew, task Task) error {
			_, err := c.followup(task, "crew followup", followupWith{fresh: true, note: "Carry on."})
			return err
		}},
	}
	for _, w := range cleanupWaits {
		for _, l := range launches {
			t.Run(l.name+" "+w.name, func(t *testing.T) {
				f := newTestCrew(t, w.tool)
				task := f.task(t, "status: merged")
				// A process stands in for each session claude starts, in the
				// directory it runs in.
				type standIn struct {
					dir    string
					exited <-chan struct{}
				}
				var standIns []standIn
				f.fakes.claude.StandIn = func(dir string) {
					standIns = append(standIns, standIn{dir, startIn(t, dir, "exec /bin/sleep 60")})
				}
				var launched error
				joined := w.hold(t, f, f.worktree(), func() {
					// Set back, with its worker idle, so only cleanup holds the launch back.
					if err := task.SetStatus(PROpen, "test"); err != nil {
						t.Error(err)
					}
					f.fakes.change(func() {
						if j := f.fakes.claude.job("w1"); j != nil {
							j.State, j.Status, j.Open = "idle", "", false
						}
					})
					other := f.another()
					launched = l.launch(other, task)
					other.unlock()
				})

				f.cleanupWith(t, testTask)
				joined()
				var held *exitError
				if want := "another crew command is working in 001-task's worktree; this one can run once it's done"; !errors.As(launched, &held) || held.code != exitNotYet || launched.Error() != want {
					t.Errorf("%s while cleanup waited = %v, want it held back, saying %q", l.name, launched, want)
				}
				for _, s := range standIns {
					select {
					case <-s.exited:
						t.Errorf("cleanup ended the session started in %s while it waited", s.dir)
					default:
						if !isDir(s.dir) {
							t.Errorf("cleanup removed %s, where a session started while it waited runs", s.dir)
						}
					}
				}
				f.fakes.mu.Lock()
				defer f.fakes.mu.Unlock()
				for _, ran := range f.fakes.ran {
					if job, ok := strings.CutPrefix(ran, "claude stop "); ok && job != "w1" {
						t.Errorf("cleanup stopped job %s, which wasn't on record when it began", job)
					}
				}
			})
		}
	}
}

// A spike's worktree, and its branch here, go once its report is dismissed.
func TestCleanupKeepsASpikeUntilItsReportIsDismissed(t *testing.T) {
	eachSpike(t, func(t *testing.T, f testCrew, _ Goal, spike Task, delivered bool) {
		wantGone := func(when string, want bool) {
			t.Helper()
			f.cleanupWith(t, testTask)
			worktree := !isDir(f.worktree())
			branch := !gitOK(f.repo, "rev-parse", "-q", "--verify", "refs/heads/"+testBranch)
			if worktree != want || branch != want {
				t.Errorf("%s, cleanup removed its worktree: %v, and its branch: %v; want %v", when, worktree, branch, want)
			}
		}
		if !delivered {
			wantGone("while its report waits", false)
			f.dismiss(t, spike)
		}
		wantGone("once it's delivered", true)
	})
}
