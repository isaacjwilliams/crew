package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// whileItRuns has a command run once the agent's first call does, as a process beside
// the driver's would. The function it returns waits for the command's error. The test
// fails if the command returns while the call has no end on record.
func (f testCrew) whileItRuns(t *testing.T, task Task, a *watchedAgent, command func(*Crew) error) (returned func() error) {
	t.Helper()
	done := make(chan error, 1)
	a.during = func() {
		go func() {
			err := command(f.Crew.withOwnLock())
			if err == nil && len(callEnds(t, task)) == 0 {
				t.Error("the command returned before the call had ended")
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
			task := f.taskAt(t, step, "worker_job: ")
			outcome, wrappedUp := agenttest.Holds(), make(chan struct{})
			if c.wrapsUp {
				outcome = agenttest.ReturnsThenAgain(asks, asks, wrappedUp)
			}
			a := watched(t, outcome)
			returned := f.whileItRuns(t, task, a, pauses(t, c.force))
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
	task := f.taskAt(t, step, "worker_job: ")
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
	task := f.taskAt(t, step, "worker_job: ")
	f.release(t, "v99.0.0")
	a := watched(t, agenttest.Holds())
	returned := f.whileItRuns(t, task, a, upgrades("v99.0.0"))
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
			task := f.taskAt(t, step, "worker_job: ")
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
