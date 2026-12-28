package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// drivenTask is a front-matter line that takes the background job off a task of task's,
// since a driver runs its calls: a pause would stop that job too.
const drivenTask = "worker_job: "

// whileItRuns has a command run once the agent's first call does, as a process beside
// the driver's would. The function it returns waits for the command's error. The test
// fails if the command succeeds while anything of the call still runs.
func (f testCrew) whileItRuns(t *testing.T, a *watchedAgent, command func(*Crew) error) (returned func() error) {
	t.Helper()
	done := make(chan error, 1)
	a.during = func() {
		beside := f.Crew.withOwnLock()
		go func() {
			err := command(beside)
			if err == nil {
				wantNoneRunning(t, a)
			}
			done <- err
		}()
	}
	return func() error {
		select {
		case err := <-done:
			return err
		case <-time.After(30 * time.Second):
			return errors.New("the command hasn't returned")
		}
	}
}

// pauses is crew pause of the project p.
func pauses(t *testing.T, force bool) func(*Crew) error {
	return func(c *Crew) error {
		p, err := c.ledgerProject("p")
		if err != nil {
			return err
		}
		return c.pause([]*Project{p}, "crew pause", force)
	}
}

// crew pause tells the call that runs to wrap up, and gives it WRAP_UP_SECONDS. It ends
// one that hasn't by then, and with --force it ends the call at once.
func TestPauseEndsTheCallsOfItsProject(t *testing.T) {
	step := worker.AddressingObserver{}
	for name, c := range map[string]struct {
		wrapUp  string // WRAP_UP_SECONDS
		force   bool
		wrapsUp bool
		told    int // messages the call got
	}{
		"one that wraps up": {wrapUp: "600", wrapsUp: true, told: 1},
		"one that goes on":  {wrapUp: "1", told: 1},
		"with --force":      {wrapUp: "600", force: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			recordSteps(t)
			f.Settings["WRAP_UP_SECONDS"] = c.wrapUp
			task := f.taskAt(t, step, drivenTask)
			outcome, wrappedUp := agenttest.Holds(), make(chan struct{})
			if c.wrapsUp {
				outcome = agenttest.ReturnsThenAgain(asks, asks, wrappedUp)
			}
			a := watched(t, outcome)
			returned := f.whileItRuns(t, a, pauses(t, c.force))
			if c.wrapsUp {
				paused := a.during
				a.during = func() {
					paused()
					a.onceHeld(1, 1, func() { close(wrappedUp) })
				}
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			if err := returned(); err != nil {
				t.Errorf("crew pause = %v, want no failure", err)
			}
			wantNoneRunning(t, a)
			if a.sent != c.told {
				t.Errorf("the call got %d messages, want %d", a.sent, c.told)
			}
			wantMade(t, callsMade(t, task, a), []made{{"a", callCutShort, told(step)}})
			if end := callEnds(t, task)[0]; end.Why != cutByPauseWhy {
				t.Errorf("the call ended since %q, want %q", end.Why, cutByPauseWhy)
			}
			wantMoves(t, task)
		})
	}
}

// resumes lifts the pause of the project p, as crew resume would.
func resumes(t *testing.T, c *Crew) {
	t.Helper()
	p, err := c.ledgerProject("p")
	if err == nil {
		err = c.resume([]*Project{p})
	}
	if err != nil {
		t.Error(err)
	}
}

// A project resumed while crew pause waits on its call keeps the call, and crew pause
// doesn't fail.
func TestPauseLeavesTheCallsOfAProjectResumedMeanwhile(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	allowGroups(t)
	f.Settings["WRAP_UP_SECONDS"] = "600"
	task := f.taskAt(t, step, drivenTask)
	goesOn := make(chan struct{})
	// The first call takes in that it's to wrap up, so what it returns then isn't used.
	a := watched(t, agenttest.ReturnsThenAgain(asks, asks, goesOn), agenttest.Returns(asks))
	returned := make(chan error, 1)
	a.during = func() {
		beside := f.Crew.withOwnLock()
		go func() {
			returned <- pauses(t, false)(beside)
			close(goesOn)
		}()
		a.onceHeld(1, 1, func() { resumes(t, beside) })
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	if err := <-returned; err != nil {
		t.Errorf("crew pause = %v, want no failure", err)
	}
	wantMade(t, callsMade(t, task, a), []made{{"a", callCutShort, told(step)}, {"a", callReturned, told(step, cutShortTold)}})
}

// A project resumed before crew pause tells its call to wrap up is no trouble to report: the
// call goes on, and crew pause says only that.
func TestPauseWarnsOfNothingWhenItsProjectWasResumedFirst(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	task := f.taskAt(t, step, drivenTask)
	goesOn := make(chan struct{})
	a := watched(t, agenttest.ReturnsThenAgain(asks, asks, goesOn))
	paused := make(chan error, 1)
	a.during = func() {
		beside := f.Crew.withOwnLock()
		go func() {
			paused <- beside.pauseCall(task, 10*time.Minute)
			close(goesOn)
		}()
	}
	said := watchTerminal(t)
	err := f.driveWith(task, a) // its project isn't paused, as after crew resume
	pauseErr, out := <-paused, said()
	if err != nil || pauseErr != nil {
		t.Fatalf("the driver = %v and crew pause = %v, want no failure", err, pauseErr)
	}
	if want := "p was resumed; " + task.ID() + " goes on\n"; out != want {
		t.Errorf("crew pause says %q, want %q", out, want)
	}
	wantMade(t, callsMade(t, task, a), []made{{"a", callReturned, told(step)}})
}

// release has upstream hold crew's release tag, which adds the file new.md. The home
// gets the .gitignore every home has, since crew upgrade refuses one with changes.
func (f testCrew) release(t *testing.T, tag string) {
	t.Helper()
	ignored, err := os.ReadFile("../../.gitignore")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.Crew, string(ignored), ".gitignore")
	runIn(t, f.Home, "git", "add", ".gitignore")
	runIn(t, f.Home, "git", "commit", "-qm", "gitignore")
	upstream := filepath.Join(t.TempDir(), "upstream")
	runIn(t, f.Home, "git", "clone", "-q", f.Home, upstream)
	if err := os.WriteFile(filepath.Join(upstream, "new.md"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runIn(t, upstream, "git", "add", "new.md")
	runIn(t, upstream, "git", "commit", "-qm", "a release")
	runIn(t, upstream, "git", "tag", "-a", tag, "-m", tag)
	runIn(t, f.Home, "git", "remote", "add", "upstream", upstream)
}

// upgrades is what crew upgrade does to every project before it installs tag.
func upgrades(tag string) func(*Crew) error {
	return func(c *Crew) error {
		projects, err := c.ledgerProjects("")
		if err != nil {
			return err
		}
		return c.pauseAndMerge(tag, projects)
	}
}

// crew upgrade merges the release only once every call has ended.
func TestAnUpgradeMergesOnceEveryCallHasEnded(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	allowGroups(t)
	recordSteps(t)
	f.Settings["WRAP_UP_SECONDS"] = "1"
	task := f.taskAt(t, step, drivenTask)
	f.release(t, "v99.0.0")
	a := watched(t, agenttest.Holds())
	returned := f.whileItRuns(t, a, upgrades("v99.0.0"))
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	if err := returned(); err != nil {
		t.Fatalf("the upgrade = %v, want the release merged", err)
	}
	wantNoneRunning(t, a)
	if !isFile(f.path("new.md")) {
		t.Error("the upgrade merged no release")
	}
	if !isFile(f.path("projects", "p", "paused")) {
		t.Error("the project isn't paused once the release is merged, want it paused until that's installed")
	}
}

// A call that won't end fails crew pause, which names its task, and keeps crew upgrade
// from merging. The upgrade then lifts its own pause.
func TestPauseAndUpgradeFailWhileACallWontEnd(t *testing.T) {
	step := worker.AddressingObserver{}
	for name, c := range map[string]struct {
		command func(*Crew) error
		paused  bool // afterwards
	}{
		"crew pause":   {pauses(t, false), true},
		"crew upgrade": {upgrades("v99.0.0"), false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.release(t, "v99.0.0")
			task := f.taskAt(t, step, drivenTask)
			a := watched(t, agenttest.Exits())
			f.leaveACall(t, task, a, func() { <-a.exited })
			endCallGroup = func(proc.Group, time.Duration) ([]int, error) { return []int{42}, nil } // testCrewIn puts it back
			want := task.ID() + " stays at " + step.Name() + ", with no end on record for its call " + firstCall(t, task) +
				", since crew couldn't end all it started: processes [42] still run"
			if err := c.command(f.Crew); err == nil || err.Error() != want {
				t.Errorf("the command = %v, want %q", err, want)
			}
			if isFile(f.path("new.md")) {
				t.Error("the release is merged")
			}
			if paused := isFile(f.path("projects", "p", "paused")); paused != c.paused {
				t.Errorf("afterwards, whether the project is paused = %t, want %t", paused, c.paused)
			}
		})
	}
}

// crew pause doesn't wait for good on a driver that takes its orders and carries none
// out. It fails, and names the task.
func TestPauseFailsWhenADriverNeverAnswers(t *testing.T) {
	f := newTestCrew(t, "git")
	f.Settings["WRAP_UP_SECONDS"] = "1"
	task := f.taskAt(t, worker.AddressingObserver{}, drivenTask)
	within := doneWithin
	doneWithin = time.Second
	t.Cleanup(func() { doneWithin = within })
	f.holdDriverLock(t, task)
	driver{Crew: f.Crew, task: task}.mustListen(t)
	paused := make(chan error, 1)
	go func() { paused <- pauses(t, false)(f.Crew) }()
	select {
	case err := <-paused:
		want := task.ID() + "'s driver hasn't done what it was told to within 1 second: it's stuck, or still busy with something else. " +
			"It may still do it, so look at where the task is before you try again"
		if err == nil || err.Error() != want {
			t.Errorf("crew pause = %v, want %q", err, want)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("crew pause still waits on the driver after 30s")
	}
}

// Settings that keep crew from launching a call don't keep it from ending one that a dead
// driver left.
func TestPauseEndsACallThoughNoneCanBeLaunched(t *testing.T) {
	f := newTestCrew(t, "git")
	allowGroups(t)
	task := f.taskAt(t, worker.AddressingObserver{}, drivenTask)
	a := watched(t, agenttest.Holds())
	f.leaveACall(t, task, a, func() {})
	writeFile(t, f.Crew, "{", "config", "worker-settings.json")
	if err := pauses(t, true)(f.Crew); err != nil {
		t.Errorf("crew pause = %v, want no failure", err)
	}
	wantNoneRunning(t, a)
	if ends := callEnds(t, task); len(ends) != 1 || ends[0].Why != cutByPauseWhy {
		t.Errorf("the ends on record are %+v, want one, cut short by the pause", ends)
	}
}

// losesLease has laptop claim the lease on the home's origin, as its crew host up would.
func losesLease(t *testing.T, origin string) {
	t.Helper()
	laptop := filepath.Join(t.TempDir(), "laptop")
	runIn(t, origin, "git", "clone", "-q", origin, laptop)
	if err := os.WriteFile(filepath.Join(laptop, "host"), []byte("laptop\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runIn(t, laptop, "git", "commit", "-qam", "host: laptop")
	runIn(t, laptop, "git", "push", "-q", "origin", "HEAD")
}

// standsDown is what crew tick does on a machine whose lease another has taken.
func standsDown(c *Crew) error {
	holder, taken := c.leaseTakenElsewhere()
	if !taken {
		return errors.New("crew tick wouldn't stand down: the lease isn't taken elsewhere")
	}
	return c.standDown(holder, &tickNews{c: c})
}

func stepsDown(c *Crew) error { return c.hostDown(true) }

// A goal lead that another command is starting as the lease goes is stopped too.
func TestAStandDownStopsASessionThatWasStarting(t *testing.T) {
	f := newTestCrew(t, "git")
	losesLease(t, f.homeOrigin(t))
	other := f.another()
	if err := other.lock(); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	f.fakes.onSleep = func(time.Duration) { // the stand-down waits for the ledger lock
		once.Do(func() {
			f.fakes.change(func() {
				f.fakes.claude.Jobs = []fakeJob{{ID: "g1", Name: "crew-p-goal-001", State: "working", Status: "idle", Open: true, SessionID: "g1-session"}}
			})
			other.unlock()
		})
	}
	if err := standsDown(f.Crew); err != nil {
		t.Fatal(err)
	}
	if jobs := f.fakes.claude.Jobs; len(jobs) != 1 || jobs[0].Open {
		t.Errorf("the sessions are %+v, want the goal lead's stopped", jobs)
	}
}

// Another machine runs the crew now, so a stand-down stops the sessions even when it can't
// have the ledger lock. It still fails, so the next tick tries again.
func TestAStandDownStopsTheSessionsWhileTheLedgerIsLocked(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.services.enabled = slices.Clone(crewServices)
	losesLease(t, f.homeOrigin(t))
	f.fakes.claude.Jobs = []fakeJob{{ID: "g1", Name: "crew-p-goal-001", State: "working", Status: "idle", Open: true, SessionID: "g1-session"}}
	other := f.another()
	if err := other.lock(); err != nil {
		t.Fatal(err)
	}
	defer other.unlock()

	const want = "crew now runs on laptop, but this machine hasn't stood down: ledger is locked by another crew command"
	if err := standsDown(f.Crew); err == nil || err.Error() != want {
		t.Errorf("the stand-down = %v, want %q", err, want)
	}
	if f.fakes.claude.job("g1").Open {
		t.Error("the goal lead's session is still open")
	}
	if on := f.fakes.services.enabled; !slices.Equal(on, crewServices) {
		t.Errorf("the services on are %q, want them all left on", on)
	}
}

// Once a stand-down or crew host down has succeeded, no call runs here, whether or not
// its driver still ran, and no driver can start one. The call's end is on record.
func TestAMachineThatStopsRunningTheCrewEndsEveryCall(t *testing.T) {
	step := worker.AddressingObserver{}
	for name, c := range map[string]struct {
		command func(*Crew) error
		loses   bool // the lease, before the command
		dead    bool // the call's driver, before the command
		refuses string
	}{
		"a stand-down":                    {command: standsDown, loses: true, refuses: "crew runs on laptop"},
		"a stand-down, the driver dead":   {command: standsDown, loses: true, dead: true, refuses: "crew runs on laptop"},
		"crew host down":                  {command: stepsDown, refuses: "no machine runs the crew"},
		"crew host down, the driver dead": {command: stepsDown, dead: true, refuses: "no machine runs the crew"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			recordSteps(t)
			f.fakes.services.enabled = slices.Clone(crewServices)
			task := f.taskAt(t, step, drivenTask)
			origin := f.homeOrigin(t)
			if c.loses {
				losesLease(t, origin)
			}
			a := watched(t, agenttest.Holds(), agenttest.Returns(asks))
			var err error
			if c.dead {
				f.leaveACall(t, task, a, func() {})
				err = c.command(f.Crew)
			} else {
				returned := f.whileItRuns(t, a, c.command)
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
				err = returned()
			}
			if err != nil {
				t.Fatalf("the command = %v, want it to succeed", err)
			}
			wantNoneRunning(t, a)
			if on := f.fakes.services.enabled; len(on) > 0 {
				t.Errorf("the services %q are still on", on)
			}
			if err := f.driveWith(task, a); err == nil || !strings.Contains(err.Error(), c.refuses) {
				t.Errorf("a driver started afterwards = %v, want it refused, since %q", err, c.refuses)
			}
			if len(a.started) > 1 {
				t.Error("a call started afterwards")
			}
			// A stand-down keeps what origin lacks on a branch of the home.
			home := gitRepo{t, f.Home}
			if c.loses {
				home.git("checkout", "-qf", home.git("branch", "--list", "lost/*", "--format=%(refname:short)"))
			}
			ends := callEnds(t, task)
			if len(ends) != 1 || ends[0].Outcome != callCutShort || ends[0].Why != "crew stopped running on here" {
				t.Errorf("the ends on record are %+v, want one, cut short since crew stopped running here", ends)
			}
		})
	}
}

// A call that won't end fails a stand-down, which leaves the services on for the next
// tick to try again, and crew host down, which keeps the lease. The stand-down stops the
// machine's sessions all the same, since another machine runs the crew. Each succeeds once
// the call can be ended.
func TestAMachineKeepsRunningTheCrewWhileACallWontEnd(t *testing.T) {
	step := worker.AddressingObserver{}
	for name, c := range map[string]struct {
		command  func(*Crew) error
		loses    bool
		services []string // on, after it fails
		before   string   // what its error says before what still runs
		after    string
	}{
		"a stand-down": {command: standsDown, loses: true, services: crewServices,
			before: "crew now runs on laptop, but this machine hasn't stood down: "},
		"crew host down": {command: stepsDown,
			after: "\ncrew still runs here, with its services off: run crew host down again, or crew host up to go on here"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.fakes.services.enabled = slices.Clone(crewServices)
			task := f.taskAt(t, step, drivenTask)
			origin := f.homeOrigin(t)
			if c.loses {
				losesLease(t, origin)
			}
			a := watched(t, agenttest.Exits())
			f.leaveACall(t, task, a, func() { <-a.exited })
			f.fakes.claude.Jobs = []fakeJob{{ID: "g1", Name: "crew-p-goal-001", State: "working", Status: "idle", Open: true, SessionID: "g1-session"}}
			ends := endCallGroup
			endCallGroup = func(proc.Group, time.Duration) ([]int, error) { return []int{42}, nil } // testCrewIn puts it back

			said := watchTerminal(t)
			err := c.command(f.Crew)
			out := said()
			want := c.before + task.ID() + " stays at " + step.Name() + ", with no end on record for its call " + firstCall(t, task) +
				", since crew couldn't end all it started: processes [42] still run" + c.after
			if err == nil || err.Error() != want {
				t.Errorf("the command = %v, want %q", err, want)
			}
			if on := f.fakes.services.enabled; !slices.Equal(on, c.services) {
				t.Errorf("the services on are %q, want %q", on, c.services)
			}
			if f.holder() != f.Host {
				t.Errorf("the home's host file names %q, want %q", f.holder(), f.Host)
			}
			if stopped := !f.fakes.claude.job("g1").Open; stopped != c.loses {
				t.Errorf("whether the goal lead's session is stopped = %t, want %t", stopped, c.loses)
			}
			// Each tick tries again, so it's news only once the machine stands down.
			if strings.Contains(out, "standing down here") {
				t.Errorf("the command said %q, want nothing of standing down", out)
			}

			endCallGroup = ends
			if err := c.command(f.Crew); err != nil {
				t.Errorf("the command, once the call can be ended = %v, want it to succeed", err)
			}
		})
	}
}

// A driver that another command starts while the machine stops keeps it from giving up:
// the home isn't reset, and the lease isn't released.
func TestAMachineKeepsRunningTheCrewWhenADriverStartsMeanwhile(t *testing.T) {
	for name, c := range map[string]struct {
		command func(*Crew) error
		loses   bool
	}{
		"a stand-down":   {standsDown, true},
		"crew host down": {stepsDown, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.AddressingObserver{}, drivenTask)
			origin := f.homeOrigin(t)
			if c.loses {
				losesLease(t, origin)
			}
			// Both stop a goal lead's session once they've ended the drivers, before they
			// look for one again.
			f.fakes.claude.Jobs = []fakeJob{{ID: "g1", Name: "crew-p-goal-001", State: "working", Status: "idle", Open: true, SessionID: "g1-session"}}
			f.whileRuns([]string{"claude", "stop"}, func() {
				held, err := f.driverLock(task)
				if err != nil {
					t.Error(err)
					return
				}
				t.Cleanup(func() { held.Close() })
			})
			if err := c.command(f.Crew); err == nil || !strings.HasPrefix(err.Error(), "crew started work again meanwhile: "+task.ID()) {
				t.Errorf("the command = %v, want it to name %s", err, task.ID())
			}
			if f.holder() != f.Host {
				t.Errorf("the home's host file names %q, want %q", f.holder(), f.Host)
			}
		})
	}
}
