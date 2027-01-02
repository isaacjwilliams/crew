package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// pause marks the project paused, as crew pause would.
func pause(t *testing.T, f testCrew, project string) {
	t.Helper()
	writeFile(t, f.Crew, "by: crew pause\n", "projects", project, "paused")
}

// pauseAfterRefusal pauses the project p as crew records that it refused a
// call's return, before the next call.
func pauseAfterRefusal(t *testing.T, f testCrew) {
	t.Helper()
	gitHook(t, f.Home, "post-commit", `case $(git log -1 --format=%s) in *"call refused") echo 'by: crew pause' >projects/p/paused ;; esac`)
}

// unpause takes the project's mark off, as crew resume would.
func unpause(t *testing.T, f testCrew, project string) {
	t.Helper()
	if err := os.Remove(f.path("projects", project, "paused")); err != nil {
		t.Fatal(err)
	}
}

// However late a pause comes before a call's record, the driver records and
// starts no call, and exits without failing. Once the project is resumed, the
// next driver makes the call, in the session and with the prompt it would have
// had. Another project is paused throughout, and holds up nothing. Each case
// runs the driver into the pause, on a task at a step that makes a call.
func TestDriverStartsNoCallWhileItsProjectIsPaused(t *testing.T) {
	step := worker.AddressingObserver{}
	answered := answerTold("Keep the old flag?\nI'd drop it.", "Drop it.")
	for name, c := range map[string]struct {
		intoPause func(t *testing.T, f testCrew, task Task, a *watchedAgent) error
		paused    int    // calls made by the time the pause stops the driver
		want      []made // all the calls, once resumed
	}{
		"before the driver starts": {
			func(t *testing.T, f testCrew, task Task, a *watchedAgent) error {
				pause(t, f, task.Project())
				return f.driveWith(task, a)
			},
			0,
			[]made{{"a", callReturned, told(step)}},
		},
		"as crew makes a move of its own": {
			func(t *testing.T, f testCrew, task Task, a *watchedAgent) error {
				a.Then(agenttest.Returns(asks))
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
				answerOpen(t, task, "Drop it.")
				// The next commit is the move out of blocked.
				gitHook(t, f.Home, "post-commit", "echo 'by: crew pause' >projects/p/paused")
				return f.driveWith(task, a)
			},
			1,
			[]made{{"a", callReturned, told(step)}, {"a", callReturned, answered}},
		},
		"as crew waits for the ledger lock to record the call": {
			func(t *testing.T, f testCrew, task Task, a *watchedAgent) error {
				return f.drive(task, a, func(_ *Project, _ Task, s worker.Caller) (string, error) {
					// Another command holds the lock, and pauses the project
					// while the driver waits for it.
					lock, err := flock(f.path(".crew.lock"), 0, nil)
					if err != nil {
						t.Fatal(err)
					}
					f.fakes.change(func() {
						f.fakes.onSleep = func(time.Duration) {
							pause(t, f, task.Project())
							lock.Close()
						}
					})
					return testPrompt(s.Name()), nil
				})
			},
			0,
			[]made{{"a", callReturned, told(step)}},
		},
		"after a call was refused": {
			func(t *testing.T, f testCrew, task Task, a *watchedAgent) error {
				a.Then(agenttest.GivesUp(""))
				pauseAfterRefusal(t, f)
				return f.driveWith(task, a)
			},
			1,
			[]made{{"a", callRefused, told(step)}, {"a", callReturned, refusalTold(noResult)}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, step)
			pause(t, f, "another")
			a := watched(t)

			if err := c.intoPause(t, f, task, a); err != nil {
				t.Fatalf("a driver on a paused project = %v, want no failure", err)
			}
			if calls := callsMade(t, task, a); len(a.started) != c.paused || len(calls) != c.paused {
				t.Errorf("paused, the driver started %d calls and recorded %d, want %d of each", len(a.started), len(calls), c.paused)
			}
			if at := lastStep(t, task); at != step.Name() {
				t.Errorf("paused, the task is at %s, want it left at %s", at, step.Name())
			}
			says := step.Name() + " waits on crew resume: p is paused; 'crew resume --project p' lets its work go on\n"
			if log := f.driveLog(t); !strings.HasSuffix(log, says) {
				t.Errorf("drive.log holds\n%s\nwant it to end with %q", log, says)
			}

			unpause(t, f, task.Project())
			a.Then(agenttest.Returns(asks))
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), c.want)
		})
	}
}

// A return kept while its work waited on GitHub waits for a paused project's resume too,
// since its work may change the PR. Then it makes its move, with no new call for its step.
func TestAKeptReturnWaitsForItsProjectsResume(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.OpeningPR{})
	f.openingPRDoes(listsPRs)
	a := watched(t, agenttest.Returns(prText))
	f.fakes.gh.Down = true
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	f.fakes.gh.Down = false
	pause(t, f, task.Project())
	if err := f.driveWith(task, a); err != nil || lastStep(t, task) != "opening-pr" || len(f.fakes.gh.PRs) > 0 {
		t.Errorf("paused, the driver = %v and left the task at %s, with %d PRs open; want it left at opening-pr with none", err, lastStep(t, task), len(f.fakes.gh.PRs))
	}

	unpause(t, f, task.Project())
	if err := f.driveWith(task, a); err == nil || err.Error() != cantRunReviewing {
		t.Errorf("the driver = %v, want the move into reviewing made, then %q", err, cantRunReviewing)
	}
	if at := lastStep(t, task); at != "reviewing" {
		t.Errorf("the task is at %s, want reviewing", at)
	}
	if len(a.started) != 1 {
		t.Errorf("the driver started %d calls, want only the one whose return it kept", len(a.started))
	}
}

// A usage limit holds only the next call: a return kept from before it still makes its move.
func TestAKeptReturnMakesItsMoveAtAUsageLimit(t *testing.T) {
	f, task := withAKeptReturn(t)
	f.holdAtALimit(t)
	a := watched(t)
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantLastMoves(t, task, "Found")
	if len(a.started) > 0 {
		t.Errorf("the driver started the calls %+v, want none until the limit lifts", a.started)
	}
}

// cutByPauseWhy is why a call ended that a pause cut short.
const cutByPauseWhy = "the project is paused"

// A pause ends the call that runs, and leaves the task at its step. After crew resume
// the step's call runs again: the worker's in its session, a side call afresh.
func TestAPauseEndsTheCallThatRuns(t *testing.T) {
	for name, c := range map[string]struct {
		step  worker.Step
		again made
	}{
		"the worker's": {worker.AddressingObserver{}, made{"a", callReturned, told(worker.AddressingObserver{}, cutShortTold)}},
		"a side call":  {worker.Observing{}, made{"b", callReturned, told(worker.Observing{})}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			recordSteps(t)
			task := f.taskAt(t, c.step)
			a := watched(t, agenttest.Holds(), agenttest.Returns(asks))
			var reply func() string
			a.during = func() {
				runInGroup(t, a.started[0].Group) // a child in the background
				pause(t, f, task.Project())
				reply = f.orders(t, task, doPause)
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantSaid(t, reply(), task.ID()+" runs no call now.")
			wantNoneRunning(t, a)
			if end := callEnds(t, task)[0]; end.Why != cutByPauseWhy || end.Turns != 1 || len(end.Usage.Models) == 0 {
				t.Errorf("the call ended %+v, want it cut short by the pause, with what its turn spent", end)
			}
			wantMoves(t, task)

			unpause(t, f, task.Project())
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{{"a", callCutShort, told(c.step)}, c.again})
		})
	}
}

// A call that takes in that it's to wrap up is cut short once its turn ends, whatever it
// returns: that isn't the step's work.
func TestACallThatWrapsUpIsCutShort(t *testing.T) {
	for _, step := range []worker.Step{worker.AddressingObserver{}, worker.Observing{}} {
		t.Run(step.Name(), func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			task := f.taskAt(t, step)
			wrappedUp := make(chan struct{})
			a := watched(t, agenttest.ReturnsThenAgain(asks, asks, wrappedUp))
			var reply func() string
			a.during = func() {
				pause(t, f, task.Project())
				reply = f.orders(t, task, doWrapUp)
				a.onceHeld(1, 1, func() { close(wrappedUp) })
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantSaid(t, reply(), task.ID()+"'s call was told to wrap up")
			wantMade(t, callsMade(t, task, a), []made{{"a", callCutShort, told(step)}})
			if end := callEnds(t, task)[0]; end.Why != cutByPauseWhy || !end.Exited {
				t.Errorf("the call ended %+v, want it cut short by the pause, having exited", end)
			}
			wantMoves(t, task)
		})
	}
}

// A second pause's order to wrap up can come once the call's input has closed, so it can't
// be sent. The call took in the first one, so what it returns still isn't the step's work.
func TestACallThatWrapsUpIsCutShortWhenItCantBeToldAgain(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	allowGroups(t)
	task := f.taskAt(t, step)
	wrappedUp := make(chan struct{})
	a := watched(t, agenttest.ReturnsThenAgain(asks, asks, wrappedUp))
	refused := make(chan string, 1)
	a.during = func() {
		pause(t, f, task.Project())
		f.orders(t, task, doWrapUp)
		a.onceHeld(1, 1, func() {
			a.call.CloseInput()
			reply := f.orders(t, task, doWrapUp)
			go func() {
				refused <- reply()
				close(wrappedUp)
			}()
		})
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	if got := <-refused; !strings.Contains(got, "crew couldn't tell "+task.ID()+"'s call to wrap up") {
		t.Errorf("the second order says %q, want that the call couldn't be told", got)
	}
	wantMade(t, callsMade(t, task, a), []made{{"a", callCutShort, told(step)}})
	wantMoves(t, task)
}

// A call that was told to wrap up, and returned once its driver had died, is cut short by
// the next driver: that return isn't the step's work either.
func TestACallThatWrapsUpAfterItsDriverDiedIsCutShort(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	allowGroups(t)
	task := f.taskAt(t, step)
	wrappedUp := make(chan struct{})
	a := watched(t, agenttest.ReturnsThenAgain(asks, asks, wrappedUp))
	a.during = func() {
		pause(t, f, task.Project())
		f.orders(t, task, doWrapUp)
		a.onceHeld(1, 1, func() {
			a.diesNow(func() {
				close(wrappedUp)
				<-a.exited
			})
		})
	}
	f.driveUntilDead(task, a)
	if ends := callEnds(t, task); len(ends) != 0 {
		t.Fatalf("the dead driver recorded the call's end: %+v", ends[0])
	}

	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMade(t, callsMade(t, task, a), []made{{"a", callCutShort, told(step)}})
	if end := callEnds(t, task)[0]; end.Why != cutByPauseWhy || end.Turns == 0 {
		t.Errorf("the call ended %+v, want it cut short by the pause, with the turns it took", end)
	}
	wantMoves(t, task)
}

// Once the project is resumed, an order of the pause's that comes late neither ends the
// call nor tells it to wrap up.
func TestAPauseOfAResumedProjectLeavesTheCallAlone(t *testing.T) {
	t.Parallel()
	step := worker.AddressingObserver{}
	for _, do := range []string{doWrapUp, doPause} {
		t.Run(do, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, step)
			answered := make(chan struct{})
			a := watched(t, agenttest.ReturnsThenAgain(asks, asks, answered))
			a.during = func() {
				reply := f.orders(t, task, do)
				go func() {
					defer close(answered)
					wantSaid(t, reply(), "refused: project p isn't paused, so "+task.ID()+" goes on")
				}()
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			if a.sent != 0 {
				t.Errorf("the call got %d messages, want none", a.sent)
			}
			wantMade(t, callsMade(t, task, a), []made{{"a", callReturned, told(step)}})
		})
	}
}

// With no driver running, the command ends the call that a dead one left. One that was
// done makes its move, but not once another host has the lease: a move can't go on record
// here then.
func TestThePauseAndQuitOrdersEndACallThatADeadDriverLeft(t *testing.T) {
	step := worker.AddressingObserver{}
	quit := "crew stopped running on here"
	for name, c := range map[string]struct {
		do        string
		done      bool
		leaseGone bool
		ended     CallOutcome
		why       string
	}{
		"a pause":                              {do: doPause, ended: callCutShort, why: cutByPauseWhy},
		"a pause, and the call was done":       {do: doPause, done: true, ended: callReturned},
		"a quit":                               {do: doQuit, ended: callCutShort, why: quit},
		"a quit, and the call was done":        {do: doQuit, done: true, ended: callReturned},
		"a quit with the lease gone":           {do: doQuit, leaseGone: true, ended: callCutShort, why: quit},
		"a quit with the lease gone, and done": {do: doQuit, done: true, leaseGone: true, ended: callCutShort, why: quit},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			recordSteps(t)
			task := f.taskAt(t, step)
			outcome := agenttest.Holds()
			if c.done {
				outcome = agenttest.Returns(asks)
			}
			a := watched(t, outcome)
			f.leaveACall(t, task, a, func() {
				if c.done {
					<-a.exited
				}
			})
			if c.do == doPause {
				pause(t, f, task.Project())
			}
			if c.leaseGone {
				writeFile(t, f.Crew, "laptop\n", "host")
			}
			wantSaid(t, f.steerNow(task, a, c.do), task.ID()+" runs no call now.")
			if end := callEnds(t, task)[0]; end.Outcome != c.ended || end.Why != c.why {
				t.Errorf("the call ended %s: %q, want %s: %q", end.Outcome, end.Why, c.ended, c.why)
			}
			wantNoneRunning(t, a)
		})
	}
}

// Ending a call that a dead driver left needs nothing of the project's clone, unless the
// call was done: crew checks what it returned there.
func TestThePauseAndQuitOrdersEndACallWithoutTheClone(t *testing.T) {
	step := worker.AddressingObserver{}
	for name, c := range map[string]struct {
		do   string
		done bool
	}{
		"a pause":                        {do: doPause},
		"a quit":                         {do: doQuit},
		"a pause, and the call was done": {do: doPause, done: true},
		"a quit, and the call was done":  {do: doQuit, done: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			recordSteps(t)
			task := f.taskAt(t, step)
			outcome := agenttest.Holds()
			if c.done {
				outcome = agenttest.Returns(asks)
			}
			a := watched(t, outcome)
			f.leaveACall(t, task, a, func() {
				if c.done {
					<-a.exited
				}
			})
			pause(t, f, task.Project())
			if err := os.Rename(f.repo, f.repo+"-gone"); err != nil {
				t.Fatal(err)
			}
			got := f.steerNow(task, a, c.do)
			wantNoneRunning(t, a)
			if !c.done {
				wantSaid(t, got, task.ID()+" runs no call now.")
				if end := callEnds(t, task)[0]; end.Outcome != callCutShort {
					t.Errorf("the call ended %s, want it cut short", end.Outcome)
				}
				return
			}
			wantSaid(t, got, "refused: "+task.ID()+" stays at "+step.Name()+", with no end on record for its call "+firstCall(t, task)+
				", since no clone of p on this machine (crew host up makes one, or run 'crew project add' in your clone of it)")
		})
	}
}

// When something of the call outlives the KILL, a pause and an order to quit name it.
func TestThePauseAndQuitOrdersNameWhatStillRuns(t *testing.T) {
	for _, do := range []string{doPause, doQuit} {
		t.Run(do, func(t *testing.T) {
			step := worker.AddressingObserver{}
			f := newTestCrew(t, "git")
			task := f.taskAt(t, step)
			a := watched(t, agenttest.Exits())
			f.leaveACall(t, task, a, func() { <-a.exited })
			pause(t, f, task.Project())
			restoreGroupCalls(t)
			endCallGroup = func(proc.Group, time.Duration) ([]int, error) { return []int{42}, nil }
			wantSaid(t, f.steerNow(task, a, do), "refused: "+task.ID()+" stays at "+step.Name()+", with no end on record for its call "+
				firstCall(t, task)+", since crew couldn't end all it started: processes [42] still run")
		})
	}
}

// A driver told to quit ends the call that runs, takes no other step and exits, though
// nothing else keeps the task's next call from starting.
func TestADriverToldToQuitStartsNothingMore(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	allowGroups(t)
	recordSteps(t)
	task := f.taskAt(t, step)
	a := watched(t, agenttest.Holds())
	var reply func() string
	a.during = func() { reply = f.orders(t, task, doQuit) }
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantSaid(t, reply(), task.ID()+" runs no call now.")
	wantNoneRunning(t, a)
	wantMade(t, callsMade(t, task, a), []made{{"a", callCutShort, told(step)}})
	if end := callEnds(t, task)[0]; end.Why != "crew stopped running on here" {
		t.Errorf("the call ended since %q, want that crew stopped running here", end.Why)
	}
}

// A stand-down during a review ends Codex's run as well as the call, and puts both ends on
// record, though another host has the lease by then.
func TestADriverToldToQuitRecordsThatCodexEnded(t *testing.T) {
	f, task := taskToReview(t, "yes")
	allowGroups(t)
	recordSteps(t)
	codex := &codexProcess{fakes: f.fakes}
	f.tools = tools{toolset: codex}
	a := watched(t, agenttest.Holds())
	var reply func() string
	a.during = func() {
		waitForGroup(t, a.started[0].Group)
		waitUntil(t, "Codex's process ran", func() bool { return codex.pid.Load() != 0 })
		writeFile(t, f.Crew, "laptop\n", "host")
		reply = f.orders(t, task, doQuit)
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantSaid(t, reply(), task.ID()+" runs no call now.")
	codex.wantEnded(t)
	if ends := codexEnds(t, task); ends != 1 {
		t.Errorf("%d ends of Codex are on record, want 1", ends)
	}
}
