package main

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// steerNow has a command steer the task, and gives back what it says.
func (f testCrew) steerNow(task Task, a agent.Agent, do string) string {
	return said(f.steer(task, a, order{do}))
}

// orders gives the task's running driver an order, and gives back how to wait
// for its reply.
func (f testCrew) orders(t *testing.T, task Task, do string) (reply func() string) {
	t.Helper()
	g, err := driver{Crew: f.Crew, task: task}.give(order{do}, time.Now().Add(10*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	return func() string { return said(g.reply()) }
}

// callID is the ID of the nth call a started.
func callID(a *watchedAgent, n int) string {
	return strings.TrimSuffix(filepath.Base(a.started[n].Output), ".jsonl")
}

// stoppedCallSaid is what a stop says that ended a's first call.
func stoppedCallSaid(task Task, step worker.Step, a *watchedAgent) string {
	return task.ID() + " is stopped at " + step.Name() + ": its call " + callID(a, 0) +
		" has ended, with everything it started. crew can't see work handed to a daemon, a 'docker run' container say."
}

// wantStaysStopped drives the stopped task, and checks that its driver makes no call
// and no move.
func (f testCrew) wantStaysStopped(t *testing.T, task Task) {
	t.Helper()
	a, before := watched(t), len(recordsAfter(t, task, 0))
	if err := f.driveWith(task, a); err != nil || len(a.started) != 0 {
		t.Errorf("a driver of the stopped task says %v, and made %d call(s), want none", err, len(a.started))
	}
	if added := recordsAfter(t, task, before); len(added) != 0 {
		t.Errorf("a driver of the stopped task recorded %+v, want nothing", added)
	}
}

// A stop puts the task in Stopped, interrupts the call within a second, then ends
// it with all it started. Only a release goes on: it starts a driver at once, whose
// call resumes the worker's session, or starts a side call's afresh.
func TestStopHoldsTheTaskUntilARelease(t *testing.T) {
	for _, c := range []struct {
		step    worker.Caller
		session string // the released call's
	}{{worker.AddressingObserver{}, "a"}, {worker.Observing{}, "b"}} {
		t.Run(c.step.Name(), func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			steps := recordSteps(t)
			task := f.taskAt(t, c.step)
			a := watched(t, agenttest.Holds())
			var reply func() string
			var given time.Time
			a.cut = func() error {
				if took := time.Since(given); took > time.Second {
					t.Errorf("the stop took %s to interrupt the call, want a second at most", took)
				} else {
					t.Logf("the stop interrupted the call in %s", took)
				}
				if at := lastStep(t, task); at != (worker.Stopped{}).Name() {
					t.Errorf("the call was interrupted with the task at %s, want it stopped by then", at)
				}
				return a.call.Interrupt()
			}
			a.during = func() {
				runInGroup(t, a.started[0].Group) // a child in the background
				pids, _ := a.started[0].Group.Running()
				t.Logf("before the stop, processes %v of the call run", pids)
				given = time.Now()
				reply = f.orders(t, task, doStop)
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantReply(t, reply(), stoppedCallSaid(task, c.step, a))
			wantNoneRunning(t, a)
			f.wantStaysStopped(t, task)

			wantReply(t, f.steerNow(task, a, doRelease), "released "+task.ID()+" to "+c.step.Name())
			waitUntil(t, "the release started a driver", func() bool { return slices.Contains(steps(), "drive "+task.ID()) })
			a.Then(agenttest.Returns(asks))
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{
				{"a", callStopped, told(c.step)},
				{c.session, callReturned, told(c.step, stoppedTold)},
			})
			wantMoves(t, task, moveStop, moveReleased, "Asked")
		})
	}
}

// A release that comes while the driver ends the stopped call waits until it has,
// and then that driver goes on.
func TestAReleaseWaitsForTheStopBeforeIt(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	allowGroups(t)
	steps := recordSteps(t)
	task := f.taskAt(t, step)
	a := watched(t, agenttest.Holds(), agenttest.Returns(asks))
	var stop, release func() string
	a.during = func() {
		runInGroup(t, a.started[0].Group)
		stop, release = f.orders(t, task, doStop), f.orders(t, task, doRelease)
	}
	a.starting = func(agent.Spec) error {
		if len(a.started) == 1 {
			wantNoneRunning(t, a)
		}
		return nil
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantReply(t, stop(), stoppedCallSaid(task, step, a))
	wantReply(t, release(), "released "+task.ID()+" to "+step.Name())
	wantMade(t, callsMade(t, task, a), []made{{"a", callStopped, told(step)}, {"a", callReturned, told(step, stoppedTold)}})
	if slices.Contains(steps(), "drive "+task.ID()) {
		t.Error("the release started another driver, want the one that runs to go on")
	}
}

// A call that doesn't exit by itself is ended: at once when it has no turn to
// interrupt, and otherwise after its turn has had some time to end.
func TestStopEndsACallThatDoesntExitByItself(t *testing.T) {
	const holds = "- Run this command in the foreground: sleep 600"
	const worksOn = "- Run this command in the background, and go on without waiting for it: sleep 600\n- Return this result: " + foundNone
	atOnce := func(took time.Duration) bool { return took < 30*time.Second }
	for name, c := range map[string]struct {
		asked   string
		cut     func() error
		turnHas time.Duration
		want    func(took time.Duration) bool
	}{
		"its turn goes on": {holds, func() error { return nil }, 500 * time.Millisecond,
			func(took time.Duration) bool { return took >= 500*time.Millisecond }},
		"the interrupt fails": {holds, func() error { return errors.New("broken pipe") }, time.Minute, atOnce},
		"its turn has ended, and work runs in the background": {worksOn, nil, time.Minute, atOnce},
	} {
		t.Run(name, func(t *testing.T) {
			wait := interruptedIn
			interruptedIn = c.turnHas
			t.Cleanup(func() { interruptedIn = wait })
			f := newTestCrew(t, "git")
			allowGroups(t)
			task := f.taskAt(t, worker.Observing{})
			a := watched(t)
			a.cut = c.cut
			var given time.Time
			a.during = func() {
				waitForGroup(t, a.started[0].Group)
				if c.asked == worksOn {
					waitUntilReturned(t, a)
				}
				given = time.Now()
				f.orders(t, task, doStop)
			}
			if err := f.drive(task, a, func(Task, worker.Caller) (string, error) { return c.asked, nil }); err != nil {
				t.Fatal(err)
			}
			if took := time.Since(given); !c.want(took) {
				t.Errorf("the stop took %s", took)
			}
			wantNoneRunning(t, a)
			if ends := callEnds(t, task); len(ends) != 1 || ends[0].Outcome != callStopped {
				t.Errorf("the calls ended %+v, want one, stopped", ends)
			}
		})
	}
}

// Whenever crew dies once it has interrupted a call the user stopped, the next
// driver ends what the call left, and nothing starts another.
func TestAStoppedTaskStaysStoppedWhenItsDriverDies(t *testing.T) {
	type death func(t *testing.T, a *watchedAgent, die func())
	for name, diesAt := range map[string]death{
		"as it interrupts the call": func(_ *testing.T, a *watchedAgent, die func()) {
			a.cut = func() error { die(); return nil }
		},
		"as the call's processes have ended": func(_ *testing.T, a *watchedAgent, die func()) {
			end := endCallGroup // allowGroups puts it back
			endCallGroup = func(g proc.Group, grace time.Duration) ([]int, error) {
				end(g, grace)
				endCallGroup = end
				die()
				return nil, nil
			}
		},
		"as the call's end goes on record": func(t *testing.T, a *watchedAgent, die func()) {
			t.Cleanup(func() { rename = os.Rename })
			rename = func(old, new string) error {
				b, _ := os.ReadFile(old)
				if err := os.Rename(old, new); err != nil {
					return err
				}
				if strings.Contains(string(b), `"call_ended"`) {
					rename = os.Rename
					die()
				}
				return nil
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			watchSoon(t)
			step := worker.AddressingObserver{}
			task := f.taskAt(t, step)
			a := watched(t, agenttest.Holds())
			died := false
			diesAt(t, a, func() {
				died, a.left = true, true
				a.call.CloseInput()
				runtime.Goexit()
			})
			a.during = func() {
				runInGroup(t, a.started[0].Group)
				f.orders(t, task, doStop)
			}
			f.driveUntilDead(task, a)
			if !died {
				t.Fatal("the driver didn't die")
			}
			if at := lastStep(t, task); at != (worker.Stopped{}).Name() {
				t.Errorf("the dead driver left the task at %s, want it stopped", at)
			}

			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantNoneRunning(t, a)
			wantMade(t, callsMade(t, task, a), []made{{"a", callStopped, told(step)}})
			wantMoves(t, task, moveStop)
			f.wantStaysStopped(t, task)
		})
	}
}

// A stop that crew can't carry through names what still runs, and holds the task:
// not even a release starts a call beside it.
func TestAStopNamesWhatStillRuns(t *testing.T) {
	step := worker.AddressingObserver{}
	for name, running := range map[string]bool{"a driver running": true, "no driver running": false} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			watchSoon(t)
			recordSteps(t)
			task := f.taskAt(t, step)
			var stop string
			var a *watchedAgent
			if running {
				a = watched(t, agenttest.ReturnsThenAgain(addressed, addressed, neverDone(t)))
				var reply func() string
				a.during = func() {
					waitUntilReturned(t, a)
					endCallGroup = func(g proc.Group, _ time.Duration) ([]int, error) { a.call.CloseInput(); return []int{42}, nil }
					reply = f.orders(t, task, doStop)
				}
				if err := f.driveWith(task, a); err == nil {
					t.Error("the driver that couldn't end the call says nothing of it")
				}
				stop = reply()
			} else {
				a = watched(t, agenttest.Exits())
				f.leaveAReturnedCall(t, task, a, false)
				endCallGroup = func(proc.Group, time.Duration) ([]int, error) { return []int{42}, nil }
				stop = f.steerNow(task, a, doStop)
			}
			why := "refused: " + task.ID() + " stays at stopped, with no end on record for its call " + callID(a, 0) +
				", since crew couldn't end all it started: processes [42] still run"
			wantReply(t, stop, why+". No other call starts before a release. crew can't see work handed to a daemon, a 'docker run' container say.")
			if release := f.steerNow(task, a, doRelease); !strings.HasPrefix(release, why) {
				t.Errorf("a release says %q, want it refused: %s", release, why)
			}
			wantMoves(t, task, moveStop)

			endCallGroup = func(proc.Group, time.Duration) ([]int, error) { return nil, nil }
			wantReply(t, f.steerNow(task, a, doRelease), "released "+task.ID()+" to "+step.Name())
		})
	}
}

// neverDone is background work that lasts as long as the test.
func neverDone(t *testing.T) chan struct{} {
	working := make(chan struct{})
	t.Cleanup(func() { close(working) })
	return working
}

// A stop that comes while crew does a step's work holds the task at its next
// call, whatever that call waits for. Once the task waits on someone else, there's
// nothing to stop.
func TestStopWhileCrewDoesAStepsWork(t *testing.T) {
	for name, c := range map[string]struct {
		next   worker.Step
		paused bool
		moves  []string
		reply  string // after the task's ID
	}{
		"a call comes next":           {worker.Exhaling{}, false, []string{"Nothing", moveStop}, " is stopped at exhaling, with no call running"},
		"a call that waits is next":   {worker.Exhaling{}, true, []string{"Nothing", moveStop}, " is stopped at exhaling, with no call running"},
		"the user is what comes next": {worker.WithUser{}, false, []string{"Nothing"}, "'s runs that a stop could end: it's at with-user"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			task := f.taskAt(t, worker.Observing{})
			a := watched(t, agenttest.Returns(foundNone))
			var reply func() string
			swapReading(t, func(worker.Observing) reading {
				return func(json.RawMessage) (returned, error) {
					return returned{next: movesTo(stepMove{"Nothing", c.next}), work: func(driver) error {
						if c.paused {
							pause(t, f, task.Project())
						}
						reply = f.orders(t, task, doStop)
						return nil
					}}, nil
				}
			})
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			if got := reply(); !strings.HasSuffix(got, task.ID()+c.reply) {
				t.Errorf("the stop says %q, want it to end %q", got, c.reply)
			}
			wantMoves(t, task, c.moves...)
			if len(a.started) != 1 {
				t.Errorf("%d calls started, want the first alone", len(a.started))
			}
		})
	}
}

// A stop holds a task whose next call waits on its base check, for someone to
// move the branch.
func TestAStopHoldsACallThatWaitsOnItsBaseCheck(t *testing.T) {
	nothingLeftRunning(t)
	f, task, _ := handedOverOnAParent(t)
	step := worker.Observing{}
	f.giveBase(t, task, "main")
	f.followed(t, task, step, moveConflicted)
	resolved := f.resolving(t, task).Resolved(worker.Resolved{})
	gitRepo{t, f.worktree()}.commit("more", "more.go", "package a // left off the base\n")
	f.enter(t, task, resolved)
	if to := f.driveOn(t, task); to != "" || !strings.Contains(f.driveLog(t), resolved.Name()+" waits on someone to move the branch") {
		t.Fatalf("the driver came to the work of %q, want the base check to wait", to)
	}
	var reply func() string
	f.fakes.onRun = func([]string) {
		if reply == nil {
			reply = f.orders(t, task, doStop)
		}
	}
	a := watched(t)
	if err := f.driveWith(task, a); err != nil || reply == nil {
		t.Fatalf("the driver says %v, want a stop given as it checked the base", err)
	}
	wantReply(t, reply(), task.ID()+" is stopped at "+step.Name()+", with no call running")
	if len(a.started) != 0 {
		t.Errorf("%d calls started, want none", len(a.started))
	}
}

// A stop that comes once the call is done, but hasn't all exited, ends nothing:
// the call's return is taken, and the task is held at its next call. That goes for
// a call another driver left, too.
func TestAStopOfACallThatsDoneHoldsTheNext(t *testing.T) {
	for name, left := range map[string]bool{"the driver's own call": false, "a call another driver left": true} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			watchSoon(t)
			task := f.taskAt(t, worker.Observing{})
			a := watched(t, agenttest.Returns(foundOne))
			var reply func() string
			stop := func() { reply = f.orders(t, task, doStop) }
			if left {
				f.leaveAReturnedCall(t, task, a, false)
				callGroupRunning = func(proc.Group) ([]int, error) { return []int{42}, nil } // nothingLeftRunning puts it back
				a.during = stop
			} else {
				a.exit = func(err error) error {
					stop()
					time.Sleep(3 * readEvery) // the driver looks at the call again
					return err
				}
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantReply(t, reply(), task.ID()+" is stopped at addressing-observer, with no call running")
			wantMade(t, callsMade(t, task, a), []made{{"a", callReturned, told(worker.Observing{})}})
			wantMoves(t, task, "Found", moveStop)
		})
	}
}

// waitUntilReturned waits until a's first call has written its return.
func waitUntilReturned(t *testing.T, a *watchedAgent) {
	t.Helper()
	waitUntil(t, "the call returned", func() bool {
		var said callOutput
		said.read(a.Fake, a.started[0], nil)
		return said.last != nil
	})
}

// While a step waits on origin or GitHub and no call could be held, a stop says so
// and does nothing, whether or not a driver runs. The task goes on once they answer.
func TestAStopIsRefusedWhileCrewsWorkWaits(t *testing.T) {
	const waits = " waits on origin or GitHub. Its next call, if any, starts once they answer"
	// A step of crew's own, which asks GitHub.
	handOver := func(t *testing.T, during func(testCrew, Task)) (testCrew, Task, *watchedAgent, func()) {
		nothingLeftRunning(t)
		f, task, _ := handedOverOnAParent(t)
		f.enter(t, task, worker.HandingOver{})
		f.fakes.gh.Down = true
		asked := false
		f.fakes.onRun = func(args []string) {
			if args[0] == "gh" && !asked {
				asked = true
				during(f, task)
			}
		}
		return f, task, watched(t), func() { f.fakes.gh.Down = false }
	}
	// The work of a call's return, which pushes.
	keptReturn := func(t *testing.T, during func(testCrew, Task)) (testCrew, Task, *watchedAgent, func()) {
		nothingLeftRunning(t)
		f := newTestCrew(t, "git")
		task := f.taskAt(t, worker.Observing{})
		var refused error = originWait("pushes are paused")
		swapReading(t, func(worker.Observing) reading {
			return func(json.RawMessage) (returned, error) {
				return returned{next: movesTo(stepMove{"Nothing", worker.Exhaling{}}), work: func(driver) error {
					if refused != nil {
						during(f, task)
					}
					return refused
				}}, nil
			}
		})
		return f, task, watched(t, agenttest.Returns(foundNone), agenttest.Returns(asks)), func() { refused = nil }
	}
	for name, c := range map[string]struct {
		make  func(*testing.T, func(testCrew, Task)) (testCrew, Task, *watchedAgent, func())
		reply string // after the task's ID
		then  string // the step once they answer
	}{
		"a step of crew's own": {handOver, "'s runs that a stop could end: it's at handing-over, where crew's own work" + waits, "with-user"},
		"the work of a return": {keptReturn, "'s runs that a stop could end: it's at observing, whose call has returned, and crew's work on the return" + waits, "blocked"},
	} {
		t.Run(name, func(t *testing.T) {
			var reply func() string
			f, task, a, answer := c.make(t, func(f testCrew, task Task) {
				if reply == nil {
					reply = f.orders(t, task, doStop)
				}
			})
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			refused := "refused: nothing of " + task.ID() + c.reply
			wantReply(t, reply(), refused)
			before := ledgerFiles(t, task)
			wantReply(t, f.steerNow(task, a, doStop), refused)
			if after := ledgerFiles(t, task); after != before {
				t.Errorf("the refused stop changed the task's files to\n%s\nfrom\n%s", after, before)
			}

			answer()
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			if at := lastStep(t, task); at != c.then {
				t.Errorf("once they answer, the task is at %s, want %s", at, c.then)
			}
		})
	}
}

// With no driver running, a command does what it asks itself, and a stop holds a
// step whose call comes next.
func TestSteeringATaskNoDriverRuns(t *testing.T) {
	step := worker.Observing{}
	for name, c := range map[string]struct {
		at    worker.Step
		do    string
		reply string // from the task's ID on
		moves []string
	}{
		"a stop before a call":        {step, doStop, " is stopped at observing, with no call running", []string{moveStop}},
		"a stop of a stopped task":    {worker.Stop(step), doStop, " is stopped at observing, with no call running", nil},
		"a stop of one that waits":    {worker.WithUser{}, doStop, "'s runs that a stop could end: it's at with-user", nil},
		"a release of one that isn't": {step, doRelease, " isn't stopped: it's at observing", nil},
		"what no driver can do":       {step, "dance", "'s driver can't do \"dance\"", nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, c.at)
			if got := f.steerNow(task, watched(t), c.do); !strings.HasSuffix(got, task.ID()+c.reply) {
				t.Errorf("the command says %q, want it to end %q", got, c.reply)
			}
			wantMoves(t, task, c.moves...)
			if c.do == doStop {
				f.wantStaysStopped(t, task)
			}
		})
	}
}

// A stop ends the call that a dead driver left, whether or not another driver
// waits for it.
func TestStoppingACallAnotherDriverLeft(t *testing.T) {
	step := worker.Observing{}
	for name, pickedUp := range map[string]bool{"no driver runs": false, "a driver waits for it": true} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			watchSoon(t)
			task := f.taskAt(t, step)
			a := watched(t, agenttest.ReturnsThenAgain(foundNone, foundNone, neverDone(t)))
			f.leaveAReturnedCall(t, task, a, true)
			runInGroup(t, a.started[0].Group)
			var stop string
			if pickedUp {
				var reply func() string
				a.during = func() { reply = f.orders(t, task, doStop) }
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
				stop = reply()
			} else {
				stop = f.steerNow(task, a, doStop)
			}
			wantReply(t, stop, stoppedCallSaid(task, step, a))
			wantNoneRunning(t, a)
			wantMade(t, callsMade(t, task, a), []made{{"a", callStopped, told(step)}})
			wantMoves(t, task, moveStop)
		})
	}
}

// A stop that comes before a review starts holds it, with no reviewer started.
func TestAStopHoldsAReview(t *testing.T) {
	f, task := taskToReview(t, "yes")
	f.fakes.onRun = func(args []string) {
		if args[0] == "codex" {
			t.Errorf("crew ran %q", args)
		}
	}
	a := watched(t)
	d := driver{Crew: f.Crew, task: task, agent: a, prompt: stepPrompt}
	var err error
	if d.inbox, err = d.listen(); err != nil {
		t.Fatal(err)
	}
	reply := f.orders(t, task, doStop)
	if err := d.takeSteps(); err != nil || len(a.started) != 0 {
		t.Errorf("the driver says %v, and started %d reviewer(s), want none", err, len(a.started))
	}
	d.inbox.closeIfEmpty()
	wantReply(t, reply(), task.ID()+" is stopped at reviewing, with no call running")
}

// A stop that comes while a review waits for Codex alone ends Codex's run, and
// holds the review. Once released, the review runs Codex again, and keeps what the
// Claude reviewer reported.
func TestAStopEndsCodexsRun(t *testing.T) {
	f, task := taskToReview(t, "no")
	recordSteps(t)
	a := watched(t, agenttest.Returns(claudeReports(claudeFound)))
	if _, err := f.runReviewers(t, task, a, ""); err != nil {
		t.Fatal(err)
	}
	f.setting(t, "CODEX_REVIEW=yes")
	f.fakes.codex = codexReports(codexFound)
	f.fakes.codex.Stalls = true
	var reply func() string
	f.fakes.onRun = func(args []string) {
		if args[0] == "codex" && slices.Contains(args, "exec") && reply == nil {
			reply = f.orders(t, task, doStop)
		}
	}
	began := time.Now()
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 30*time.Second {
		t.Errorf("the driver took %s, want Codex's run ended", took)
	}
	wantReply(t, reply(), task.ID()+" is stopped at reviewing, with no call running")
	wantMoves(t, task, moveStop)
	f.wantStaysStopped(t, task)

	f.fakes.codex.Stalls = false
	f.steerNow(task, a, doRelease)
	got, err := f.runReviewers(t, task, a, "")
	if err != nil || len(got.Findings) != 2 || len(a.started) != 1 {
		t.Errorf("the released review = %+v, %v after %d runs of Claude, want both reviewers' findings after one", got, err, len(a.started))
	}
}

// A command does nothing behind a driver that holds the task and doesn't answer.
// Nor does that driver, should it wake up, do what the command gave up on.
func TestSteeringATaskWhoseDriverIsStuck(t *testing.T) {
	hears := driverHearsIn
	driverHearsIn = 300 * time.Millisecond
	t.Cleanup(func() { driverHearsIn = hears })
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	held, err := f.driverLock(task)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	socket := driver{Crew: f.Crew, task: task}.socket()
	if err := os.MkdirAll(filepath.Dir(socket), 0o755); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	before := ledgerFiles(t, task)
	wantReply(t, f.steerNow(task, watched(t), doStop),
		"refused: a driver runs "+task.ID()+" but doesn't answer, so nothing was done: it's stuck, or only just starting")
	if after := ledgerFiles(t, task); after != before {
		t.Errorf("the stop changed the task's files to\n%s\nfrom\n%s", after, before)
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	in := &inbox{} // the driver's, once it wakes up
	in.receive(conn)
	if h, ok := in.next(); ok {
		t.Errorf("the driver took the order %+v, which its command gave up on", h.order)
	}
}
