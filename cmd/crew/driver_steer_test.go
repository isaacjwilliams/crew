package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// said is all a command says of an order: what was done, or why nothing was.
func said(did string, err error) string {
	if err != nil {
		return did + "refused: " + err.Error()
	}
	return did
}

// steerNow has a command steer the task, with a note if there's one, and gives back
// what it says.
func (f testCrew) steerNow(task Task, a agent.Agent, do string, note ...string) string {
	return said(f.steer(task, a, order{Do: do, Note: strings.Join(note, "")}))
}

// orders gives the task's running driver an order, with a note if there's one. The
// function it returns waits for the reply.
func (f testCrew) orders(t *testing.T, task Task, do string, note ...string) (reply func() string) {
	t.Helper()
	given := driver{Crew: f.Crew, task: task}.mustGive(t, do, note...)
	return func() string { return said(given.reply()) }
}

// wantNoDriverStarted checks that no driver was started for the task. A driver opens its
// log as it's started. recordSteps can't show that none was: a step it records may not
// have run yet.
func (f testCrew) wantNoDriverStarted(t *testing.T, task Task) {
	t.Helper()
	if _, err := os.Stat(driver{Crew: f.Crew, task: task}.driveLog()); !os.IsNotExist(err) {
		t.Errorf("looking for the log a started driver makes gives %v, want no such log", err)
	}
}

func wantSaid(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("the command says\n%q\nwant\n%q", got, want)
	}
}

// stoppedAt is what a stop says that holds the task at step.
func stoppedAt(task Task, step worker.Step) string {
	return task.ID() + " is stopped at " + step.Name() + ", with no call running."
}

// endedLeft is what a stop adds once the task's first call has ended.
func endedLeft(t *testing.T, task Task) string {
	t.Helper()
	return " Its call " + firstCall(t, task) + " has ended, with everything it started. " +
		"crew can't see work handed to a daemon, a 'docker run' container say."
}

// mayStillRun is what a stop adds for a run of Codex that a dead driver left.
func mayStillRun(started Record) string {
	return " The run of Codex that started at " + started.At.Local().Format(logTime) +
		" has no end on record: it may still run, and crew can't end it."
}

// codexEnded is what a stop adds for the task's first run of Codex, which it ended.
func codexEnded(t *testing.T, task Task) string {
	t.Helper()
	run := items(recordsAfter(t, task, 0), kindCodexRun)[0]
	return " The run of Codex that started at " + run.At.Local().Format(logTime) +
		" has ended, with every process in its process group."
}

// onceRecorded has then run, once, as soon as a record of kind is on file.
func onceRecorded(t *testing.T, kind string, then func()) {
	t.Cleanup(func() { rename = os.Rename })
	rename = func(old, new string) error {
		written, _ := os.ReadFile(old)
		if err := os.Rename(old, new); err != nil {
			return err
		}
		if strings.Contains(string(written), `"`+kind+`"`) {
			rename = os.Rename
			then()
		}
		return nil
	}
}

// onceGroupEnded has then run, once, as soon as crew has ended a call's group.
func onceGroupEnded(then func()) {
	end := endCallGroup // testCrewIn puts it back
	endCallGroup = func(g proc.Group, grace time.Duration) ([]int, error) {
		left, err := end(g, grace)
		endCallGroup = end
		then()
		return left, err
	}
}

// firstCall is the ID of the task's first call.
func firstCall(t *testing.T, task Task) string {
	t.Helper()
	for _, r := range recordsAfter(t, task, 0) {
		if r.Called() != nil {
			return r.ID
		}
	}
	t.Fatal("the task has no call on record")
	return ""
}

// notHeldAt is what a stop says that can't hold the task at step.
func notHeldAt(task Task, step, waits string) string {
	return "refused: " + task.ID() + " isn't held: it's at " + step + ", with no call to hold" + waits + ". The next driver goes on from there."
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

// A stop interrupts the turn of the call that runs, once it's on record, and then ends
// the call with all it started. What the turn spent is recorded. Once released, the
// step's next call resumes the session.
func TestAStopEndsTheCallThatRuns(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	allowGroups(t)
	recordSteps(t)
	task := f.taskAt(t, step)
	a := watched(t, agenttest.Holds(), agenttest.Returns(asks))
	var given time.Time
	var reply func() string
	a.during = func() {
		runInGroup(t, a.started[0].Group) // a child in the background
		pids, _ := a.started[0].Group.Running()
		t.Logf("processes %v of the call run before the stop", pids)
		given = time.Now()
		reply = f.orders(t, task, doStop)
	}
	a.interrupt = func() error {
		took := time.Since(given)
		t.Logf("the stop interrupted the turn after %s", took)
		if took > time.Second {
			t.Errorf("the stop took %s to interrupt the turn, want a second at most", took)
		}
		wantMoves(t, task, moveStop) // on record by now
		return a.call.Interrupt()
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantSaid(t, reply(), stoppedAt(task, step)+endedLeft(t, task))
	wantNoneRunning(t, a)
	if end := callEnds(t, task)[0]; end.Turns != 1 || len(end.Usage.Models) == 0 || !end.Exited {
		t.Errorf("the call ended %+v, want its interrupted turn and what it spent", end)
	}
	f.wantStaysStopped(t, task)

	f.steerNow(task, a, doRelease)
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMade(t, callsMade(t, task, a), []made{{"a", callStopped, told(step)}, {"a", callReturned, told(step, stoppedTold)}})
}

// A release that comes while the driver still ends the stopped call waits until it
// has. Then that driver goes on, with a side call afresh.
func TestAReleaseWaitsForTheStopBeforeIt(t *testing.T) {
	step := worker.Observing{}
	f := newTestCrew(t, "git")
	allowGroups(t)
	recordSteps(t)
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
	wantSaid(t, stop(), stoppedAt(task, step)+endedLeft(t, task))
	wantSaid(t, release(), task.ID()+" is released, and goes on at "+step.Name())
	wantMade(t, callsMade(t, task, a), []made{{"a", callStopped, told(step)}, {"b", callReturned, told(step)}})
	f.wantNoDriverStarted(t, task)
}

// A stop ends a call that doesn't exit by itself: once its turn has had time to end,
// and at once when waiting would bring nothing.
func TestAStopEndsACallThatDoesntExitByItself(t *testing.T) {
	for name, c := range map[string]struct {
		worksOn   bool // it has returned, with work in the background, when the stop comes
		interrupt func() error
		turnHas   time.Duration
		atOnce    bool
	}{
		"its turn goes on":              {interrupt: func() error { return nil }, turnHas: 500 * time.Millisecond},
		"it can't be interrupted":       {interrupt: func() error { return errors.New("broken pipe") }, turnHas: time.Minute, atOnce: true},
		"it has work in the background": {worksOn: true, turnHas: time.Minute, atOnce: true},
	} {
		t.Run(name, func(t *testing.T) {
			wait := interruptedIn
			interruptedIn = c.turnHas
			t.Cleanup(func() { interruptedIn = wait })
			f := newTestCrew(t, "git")
			allowGroups(t)
			step := worker.Observing{}
			task := f.taskAt(t, step)
			outcome := agenttest.Holds()
			if c.worksOn {
				outcome = agenttest.ReturnsThenAgain(foundNone, foundNone, groupEnds())
			}
			a := watched(t, outcome)
			a.interrupt = c.interrupt
			var given time.Time
			var reply func() string
			a.during = func() {
				runInGroup(t, a.started[0].Group)
				if c.worksOn {
					a.waitUntilReturned(t)
				}
				given = time.Now()
				reply = f.orders(t, task, doStop)
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			took := time.Since(given)
			t.Logf("the call had ended %s after the stop", took)
			if c.atOnce {
				if took > c.turnHas/2 {
					t.Errorf("the call ended %s after the stop, want it at once", took)
				}
			} else if took < c.turnHas {
				t.Errorf("the call ended %s after the stop, want its turn to have %s", took, c.turnHas)
			}
			wantSaid(t, reply(), stoppedAt(task, step)+endedLeft(t, task))
			wantNoneRunning(t, a)
			wantMade(t, callsMade(t, task, a), []made{{"a", callStopped, told(step)}})
			wantMoves(t, task, moveStop)
		})
	}
}

// A stop ends a call once the turn it interrupted has ended, even when crew reads that
// end together with the start of another turn, on a note the call still held.
func TestAStopDoesntWaitForATurnOnANote(t *testing.T) {
	nothingLeftRunning(t)
	ended := false
	onceGroupEnded(func() { ended = true })
	a := &scripted{reads: [][]agent.Event{
		{agent.TurnBegan{}, agent.TurnEnded{}, agent.TurnBegan{}, agent.Queued{ID: "a"}},
		{agent.TurnEnded{Return: agent.Return{Err: agent.ErrInterrupted}}, agent.Taken{ID: "a"}, agent.TurnBegan{}},
	}}
	var said callOutput
	var stop *interruption
	for i, want := range []bool{false, true} {
		if err := said.read(a, agent.Spec{}, nil); err != nil {
			t.Fatal(err)
		}
		if stop == nil {
			stop = interrupt(a, &said)
		}
		if err := stop.endCall(proc.Group{}, &said); err != nil || ended != want {
			t.Errorf("after read %d the call was ended: %v (%v), want %v", i+1, ended, err, want)
		}
	}
}

// groupEnds is closed once crew has ended a call's group: the fake's subagent, which
// is no process, works until then.
func groupEnds() <-chan struct{} {
	ended := make(chan struct{})
	onceGroupEnded(func() { close(ended) })
	return ended
}

// Whenever crew dies once a stop of a running call is on record, nothing restarts the
// task, and the next driver ends what the call left.
func TestAStoppedTaskStaysStoppedWhenItsDriverDies(t *testing.T) {
	for name, diesAt := range map[string]func(t *testing.T, a *watchedAgent, die func()){
		"before it interrupts the call": func(_ *testing.T, a *watchedAgent, die func()) {
			a.interrupt = func() error { die(); return nil }
		},
		"once the call's processes have ended": func(_ *testing.T, _ *watchedAgent, die func()) {
			onceGroupEnded(die)
		},
		"once the call's end is on record": func(t *testing.T, _ *watchedAgent, die func()) {
			onceRecorded(t, "call_ended", die)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			step := worker.AddressingObserver{}
			task := f.taskAt(t, step)
			a := watched(t, agenttest.Holds())
			diesAt(t, a, func() {
				a.left = true
				a.call.CloseInput()
				runtime.Goexit()
			})
			a.during = func() {
				runInGroup(t, a.started[0].Group)
				f.orders(t, task, doStop)
			}
			f.driveUntilDead(task, a)
			if !a.left {
				t.Fatal("the driver didn't die")
			}
			wantMoves(t, task, moveStop)

			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantNoneRunning(t, a)
			wantMade(t, callsMade(t, task, a), []made{{"a", callStopped, told(step)}})
			f.wantStaysStopped(t, task)
		})
	}
}

// A stop that comes once the driver's own call is done keeps its return, and holds the
// task at its next call. When no call comes next, the stop says so. What the call left
// running ends all the same.
func TestAStopKeepsTheReturnOfARunningCallThatWasDone(t *testing.T) {
	for name, c := range map[string]struct {
		step   worker.Caller
		result string
		moves  []string
		reply  func(Task) string
	}{
		"a call comes next": {worker.Observing{}, foundOne, []string{"Found", moveStop},
			func(task Task) string { return stoppedAt(task, worker.AddressingObserver{}) }},
		"no call comes next": {worker.AddressingObserver{}, asks, []string{"Asked"},
			func(task Task) string { return notHeldAt(task, "blocked", "") }},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			task := f.taskAt(t, c.step)
			a := watched(t, agenttest.Returns(c.result))
			a.during = func() { runInGroup(t, a.started[0].Group) }
			var reply func() string
			a.exit = func(err error) error {
				reply = f.orders(t, task, doStop)
				// The driver looks for orders between two reads. So it hears this one before
				// it knows that the call has exited.
				read := a.reads.Load()
				waitUntil(t, "the driver had read twice more", func() bool { return a.reads.Load() >= read+2 })
				return err
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantSaid(t, reply(), c.reply(task))
			wantNoneRunning(t, a)
			wantMade(t, callsMade(t, task, a), []made{{"a", callReturned, told(c.step)}})
			wantMoves(t, task, c.moves...)
		})
	}
}

// While its call runs, a driver answers a release, and a stop it can't hold the task
// for, without waiting for the call to end. The call goes on.
func TestADriverRefusesAnOrderWhileItsCallRuns(t *testing.T) {
	step := worker.AddressingObserver{}
	for name, c := range map[string]struct {
		do      string
		refused string
	}{
		"a release": {doRelease, "TASK isn't stopped: it's at " + step.Name()},
		"a stop that can't go on record": {doStop,
			"TASK isn't held: it goes on from " + step.Name() + ", since crew couldn't record the stop: the write didn't land"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, step)
			answered := make(chan struct{})
			a := watched(t, agenttest.ReturnsThenAgain(asks, asks, answered)) // runs until answered is closed
			a.during = func() {
				if c.do == doStop {
					failWrite(t, task.RecordsPath(), 1)
				}
				reply := f.orders(t, task, c.do)
				go func() {
					defer close(answered)
					said := make(chan string, 1)
					go func() { said <- reply() }()
					select {
					case got := <-said:
						wantSaid(t, got, "refused: "+strings.ReplaceAll(c.refused, "TASK", task.ID()))
					case <-time.After(10 * time.Second):
						t.Error("the driver doesn't answer while its call runs")
					}
				}()
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{{"a", callReturned, told(step)}})
			wantMoves(t, task, "Asked")
		})
	}
}

// A stop reaches a driver that waits for a call another driver left. It ends that call
// at once, unless the call is done: then its return is kept, and its next call held.
func TestAStopOfACallThatADriverPickedUp(t *testing.T) {
	step := worker.Observing{}
	for name, c := range map[string]struct {
		stillWorks bool
		ended      CallOutcome
		moves      []string
	}{
		"it still works": {true, callStopped, []string{moveStop}},
		"it was done":    {false, callReturned, []string{"Found", moveStop}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			task := f.taskAt(t, step)
			outcome := agenttest.Returns(foundOne)
			if c.stillWorks {
				outcome = agenttest.ReturnsThenAgain(foundOne, foundOne, groupEnds())
			}
			a := watched(t, outcome)
			f.leaveAReturnedCall(t, task, a, c.stillWorks)
			runInGroup(t, a.started[0].Group)
			watchSoon(t)
			if c.stillWorks {
				lookEvery = time.Minute // watchSoon puts it back: only the stop has the driver look again
			}
			var reply func() string
			var given time.Time
			a.during = func() { given, reply = time.Now(), f.orders(t, task, doStop) }
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			if took := time.Since(given); took > 30*time.Second {
				t.Errorf("the driver acted %s after the stop, want it at once", took)
			}
			at, note := worker.Step(step), endedLeft(t, task)
			if !c.stillWorks {
				at, note = worker.AddressingObserver{}, ""
			}
			wantSaid(t, reply(), stoppedAt(task, at)+note)
			wantNoneRunning(t, a)
			wantMade(t, callsMade(t, task, a), []made{{"a", c.ended, told(step)}})
			wantMoves(t, task, c.moves...)
		})
	}
}

// A stop with no driver running ends the call that a dead driver left, with all it
// started. Only a release goes on: it starts a driver at once, whose call resumes the
// worker's session, or starts a side call's afresh.
func TestAStopHoldsTheTaskUntilARelease(t *testing.T) {
	for _, c := range []struct {
		step     worker.Caller
		released made // the call after the release
	}{
		{worker.AddressingObserver{}, made{"a", callReturned, told(worker.AddressingObserver{}, stoppedTold)}},
		{worker.Observing{}, made{"b", callReturned, told(worker.Observing{})}},
	} {
		t.Run(c.step.Name(), func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			steps := recordSteps(t)
			task := f.taskAt(t, c.step)
			a := watched(t, agenttest.Holds(), agenttest.Returns(asks))
			f.leaveACall(t, task, a, func() { runInGroup(t, a.started[0].Group) })

			wantSaid(t, f.steerNow(task, a, doStop), stoppedAt(task, c.step)+endedLeft(t, task))
			wantNoneRunning(t, a)
			f.wantStaysStopped(t, task)
			f.wantNoDriverStarted(t, task)

			wantSaid(t, f.steerNow(task, a, doRelease), task.ID()+" is released, and goes on at "+c.step.Name())
			waitUntil(t, "the release started a driver", func() bool { return slices.Contains(steps(), "drive "+task.Path) })
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{{"a", callStopped, told(c.step)}, c.released})
			wantMoves(t, task, moveStop, moveReleased, "Asked")
		})
	}
}

// observingLeavesWork has what an observer's call returns take work of crew's before
// the task moves on to Exhaling.
func observingLeavesWork(t *testing.T, work func() error) {
	t.Helper()
	swapReading(t, func(worker.Observing) reading {
		return func(json.RawMessage) (returned, error) {
			return returned{
				next: movesTo(stepMove{"Nothing", worker.Exhaling{}}),
				work: func(driver, CallEnded) error { return work() },
			}, nil
		}
	})
}

// A stop that comes while crew does a step's work holds the task at its next call.
func TestAStopDuringCrewsWorkHoldsTheNextCall(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(foundNone))
	var stop func() string
	observingLeavesWork(t, func() error {
		stop = f.orders(t, task, doStop)
		return nil
	})
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantSaid(t, stop(), stoppedAt(task, worker.Exhaling{}))
	wantMoves(t, task, "Nothing", moveStop)
	if len(a.started) != 1 {
		t.Errorf("%d calls started, want the first alone", len(a.started))
	}
}

// What failed just before a stop is in drive.log, since the driver then exits as held.
func TestAStopAfterAnErrorKeepsTheErrorInTheLog(t *testing.T) {
	f := newTestCrew(t, "git")
	step := worker.AddressingObserver{}
	task := f.taskAt(t, step)
	var stop func() string
	err := f.drive(task, watched(t), func(*Project, Task, worker.Caller) (string, error) {
		stop = f.orders(t, task, doStop)
		return "", errors.New("no prompt to give")
	})
	if err != nil {
		t.Fatal(err)
	}
	wantSaid(t, stop(), stoppedAt(task, step))
	log, err := os.ReadFile(filepath.Join(f.runsDir(task), "drive.log"))
	if err != nil || !strings.Contains(string(log), "no prompt to give") {
		t.Errorf("drive.log holds %q (%v), want the error", log, err)
	}
}

// holdPushes has each push of the task's branch wait until letEnd is called. pushes
// says whether one has begun.
func (f testCrew) holdPushes(t *testing.T) (pushes func() bool, letEnd func()) {
	t.Helper()
	pushing, goOn := filepath.Join(t.TempDir(), "pushing"), filepath.Join(t.TempDir(), "go-on")
	gitHook(t, f.repo, "pre-push", ">"+pushing+"\nuntil [ -e "+goOn+" ]; do "+sleepPath+" 0.01; done")
	letEnd = func() { os.WriteFile(goOn, nil, 0o644) }
	t.Cleanup(letEnd)
	return func() bool { return exists(pushing) }, letEnd
}

// A stop refused while the driver makes its last push has no work tried again.
func TestAStopRefusedAsADriverExitsRunsNothingAgain(t *testing.T) {
	f := newTestCrew(t, "git")
	step := worker.Observing{}
	task := f.taskAt(t, step)
	tries := 0
	observingLeavesWork(t, func() error {
		if tries++; tries == 1 {
			gitRepo{t, task.Worktree()}.commit("unpushed", "a.txt", "a") // for the last push
		}
		return originWait("pushes are paused")
	})
	pushes, letPushEnd := f.holdPushes(t)
	exited := make(chan error, 1)
	go func() { exited <- f.driveWith(task, watched(t, agenttest.Returns(foundNone))) }()
	waitUntil(t, "the driver pushed", pushes)
	stop := f.orders(t, task, doStop)
	letPushEnd()
	if err := <-exited; err != nil {
		t.Fatal(err)
	}
	wantSaid(t, stop(), notHeldAt(task, step.Name(), ", and waits on origin"))
	if tries != 1 {
		t.Errorf("the driver tried the work %d times, want once", tries)
	}
}

// A release that comes while the driver that carried out the stop is exiting has
// that driver start the call, and starts no other driver.
func TestAReleaseReachesADriverThatIsExiting(t *testing.T) {
	f := newTestCrew(t, "git")
	recordSteps(t)
	step := worker.AddressingObserver{}
	task := f.taskAt(t, step)
	a := watched(t, agenttest.GivesUp(""), agenttest.Returns(asks))
	// The driver pushes the commit as it exits, and the push takes until the release
	// is given.
	var stop func() string
	a.exit = func(err error) error {
		a.exit = nil
		gitRepo{t, task.Worktree()}.commit("unpushed", "a.txt", "a")
		stop = f.orders(t, task, doStop)
		return err
	}
	pushes, letPushEnd := f.holdPushes(t)
	exited := make(chan error, 1)
	go func() { exited <- f.driveWith(task, a) }()
	waitUntil(t, "the driver pushed", pushes)
	wantSaid(t, stop(), stoppedAt(task, step))
	release := f.orders(t, task, doRelease)
	letPushEnd()
	if err := <-exited; err != nil {
		t.Fatal(err)
	}
	wantSaid(t, release(), task.ID()+" is released, and goes on at "+step.Name())
	wantMoves(t, task, moveStop, moveReleased, "Asked")
	f.wantNoDriverStarted(t, task)
}

// Words sent back to a driver that has read its last records, and is about to exit, keep
// it running, so it reads the new round too.
func TestASendBackKeepsADriverFromExiting(t *testing.T) {
	f, task, _ := withUserTask(t)
	f.fakes.gh.Login = "isaac"
	recordSteps(t)
	held, err := f.driverLock(task)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	d := driver{Crew: f.Crew, task: task}
	if d.inbox, err = d.listen(); err != nil {
		t.Fatal(err)
	}

	sent := make(chan error, 1)
	go func() { sent <- cmdSendBack(f.Crew, []string{testTask, testNote}) }()
	waitUntil(t, "the driver heard of the round", d.inbox.hasOrders)
	if d.inbox.closeIfEmpty() {
		t.Error("the driver exits, want it to go on")
	}
	if !d.carryOutOrders() {
		t.Error("the driver has nothing more to do, want it to read the records again")
	}
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	f.wantNoDriverStarted(t, task)
}

// A stop holds a task whose next call waits on its base check, for someone to move
// the branch, whether or not a driver runs.
func TestAStopHoldsACallThatWaitsOnItsBaseCheck(t *testing.T) {
	for name, runs := range map[string]bool{"a driver runs": true, "no driver runs": false} {
		t.Run(name, func(t *testing.T) {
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
			before := len(recordsAfter(t, task, 0))
			a := watched(t)
			var stop string
			if runs {
				var reply func() string
				f.fakes.onRun = func([]string) {
					if reply == nil {
						reply = f.orders(t, task, doStop)
					}
				}
				if err := f.driveWith(task, a); err != nil || reply == nil {
					t.Fatalf("the driver says %v, want a stop given as it checked the base", err)
				}
				stop = reply()
			} else {
				stop = f.steerNow(task, a, doStop)
			}
			wantSaid(t, stop, stoppedAt(task, step))
			if added := recordsAfter(t, task, before); len(added) != 1 || added[0].Stepped() == nil || added[0].Stepped().Move != moveStop {
				t.Errorf("the stop added %+v to the records, want its move alone", added)
			}
			if len(a.started) != 0 {
				t.Errorf("%d calls started, want none", len(a.started))
			}
		})
	}
}

// While a step waits on GitHub or origin and there's no call to hold, a stop is
// refused. It names what the task waits on when the driver has just found that out;
// a command that finds no driver running doesn't know. The task goes on once they
// answer.
func TestAStopIsRefusedWhileCrewsWorkWaits(t *testing.T) {
	type waiting struct {
		f     testCrew
		task  Task
		a     *watchedAgent
		until func() // has them answer
	}
	for name, c := range map[string]struct {
		make func(t *testing.T, during func(testCrew, Task)) waiting
		at   string
		on   string // what the task waits on
		then string // the step once they answer
	}{
		"a step of crew's own, which asks GitHub": {func(t *testing.T, during func(testCrew, Task)) waiting {
			f, task, _ := handedOverOnAParent(t)
			f.enter(t, task, worker.HandingOver{})
			f.fakes.gh.Down = true
			f.whileRuns([]string{"gh"}, func() { during(f, task) })
			return waiting{f, task, watched(t), func() { f.fakes.gh.Down = false }}
		}, "handing-over", forGitHub, "with-user"},
		"the work of a return, which pushes": {func(t *testing.T, during func(testCrew, Task)) waiting {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Observing{})
			var refused error = originWait("pushes are paused")
			observingLeavesWork(t, func() error {
				if refused != nil {
					during(f, task)
				}
				return refused
			})
			return waiting{f, task, watched(t, agenttest.Returns(foundNone), agenttest.Returns(asks)), func() { refused = nil }}
		}, "observing", forOrigin, "blocked"},
	} {
		t.Run(name, func(t *testing.T) {
			var reply func() string
			w := c.make(t, func(f testCrew, task Task) {
				if reply != nil {
					t.Error("the driver tried again after it refused the stop")
					return
				}
				reply = f.orders(t, task, doStop)
			})
			if err := w.f.driveWith(w.task, w.a); err != nil {
				t.Fatal(err)
			}
			wantSaid(t, reply(), notHeldAt(w.task, c.at, ", and waits on "+c.on))
			before := ledgerFiles(t, w.task)
			wantSaid(t, w.f.steerNow(w.task, w.a, doStop), notHeldAt(w.task, c.at, ""))
			if after := ledgerFiles(t, w.task); after != before {
				t.Errorf("the refused stop changed the task's files to\n%s\nfrom\n%s", after, before)
			}

			w.until()
			if err := w.f.driveWith(w.task, w.a); err != nil {
				t.Fatal(err)
			}
			if at := lastStep(t, w.task); at != c.then {
				t.Errorf("once they answer, the task is at %s, want %s", at, c.then)
			}
		})
	}
}

// A stop is refused in a step of crew's own whose driver died, and the next driver
// does the step.
func TestAStopIsRefusedWhereADriverDiedInCrewsOwnStep(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.enter(t, task, worker.HandingOver{})
	a := watched(t)
	f.whileRuns([]string{"gh"}, runtime.Goexit)
	if err := f.driveUntilDead(task, a); err != nil {
		t.Fatalf("the driver says %v, want it dead", err)
	}
	before := ledgerFiles(t, task)
	wantSaid(t, f.steerNow(task, a, doStop), notHeldAt(task, "handing-over", ""))
	if after := ledgerFiles(t, task); after != before {
		t.Errorf("the refused stop changed the task's files to\n%s\nfrom\n%s", after, before)
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	if at := lastStep(t, task); at != "with-user" || len(a.started) != 0 {
		t.Errorf("the next driver left the task at %s after %d call(s), want it with-user after none", at, len(a.started))
	}
}

// With no driver running and no call open, a command does what it asks itself.
func TestSteeringATaskNoDriverRuns(t *testing.T) {
	step := worker.Observing{}
	for name, c := range map[string]struct {
		at    worker.Step
		ends  bool // the user merges the task first
		do    string
		reply string // TASK standing for the task's ID
		moves []string
	}{
		"a stop before a call":             {step, false, doStop, "TASK is stopped at observing, with no call running.", []string{moveStop}},
		"a stop before a review":           {worker.Reviewing{Review: 1}, false, doStop, "TASK is stopped at reviewing, with no call running.", []string{moveStop}},
		"a stop of a stopped task":         {worker.Stop(step), false, doStop, "TASK is stopped at observing, with no call running.", nil},
		"a stop of one that waits":         {worker.WithUser{}, false, doStop, "refused: TASK isn't held: it's at with-user, with no call to hold. The next driver goes on from there.", nil},
		"a stop of one just merged":        {step, true, doStop, "refused: TASK has ended: the task was merged.", nil},
		"a stop of one that has ended":     {worker.Delivered{}, false, doStop, "refused: TASK has ended: it's at delivered.", nil},
		"a release of one that isn't held": {step, false, doRelease, "refused: TASK isn't stopped: it's at observing", nil},
		"a release of one just merged":     {worker.Stop(step), true, doRelease, "refused: TASK has ended: the task was merged.", nil},
		"a round of a stopped task":        {worker.Stop(step), false, doRound, "the task is stopped, so it waits for 'crew release TASK'", nil},
		"what no driver can do":            {step, false, "dance", "refused: TASK's driver can't do \"dance\"", nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			recordSteps(t)
			task := f.taskAt(t, c.at)
			if c.ends {
				end(t, task, Merged)
			}
			wantSaid(t, f.steerNow(task, watched(t), c.do), strings.ReplaceAll(c.reply, "TASK", task.ID()))
			wantMoves(t, task, c.moves...)
			f.wantNoDriverStarted(t, task)
		})
	}
}

// A release and a note are each for a call to start, and a paused project starts none.
// A stop only holds the task.
func TestAPausedProjectTakesAStopAndNoReleaseOrNote(t *testing.T) {
	step := worker.Observing{}
	paused := "refused: p is paused; 'crew resume --project p' lets its work go on"
	for _, c := range []struct {
		at       worker.Step
		do, note string
		says     string // TASK standing for the task's ID
		moves    []string
	}{
		{worker.Stop(step), doRelease, "", paused, nil},
		{worker.WithUser{}, doNote, testNote, paused, nil},
		{worker.Stop(step), doNow, testNote, paused, nil},
		{step, doStop, "", "TASK is stopped at observing, with no call running.", []string{moveStop}},
	} {
		t.Run(c.do, func(t *testing.T) {
			f := newTestCrew(t, "git")
			recordSteps(t)
			task := f.taskAt(t, c.at)
			pause(t, f, "p")
			wantSaid(t, f.steerNow(task, watched(t), c.do, c.note), strings.ReplaceAll(c.says, "TASK", task.ID()))
			wantMoves(t, task, c.moves...)
			f.wantNoDriverStarted(t, task)
		})
	}
}

// breakMCPServers gives the project an MCP server that needs a setting nobody set, so no
// call can start.
func breakMCPServers(t *testing.T, f testCrew) {
	t.Helper()
	writeFile(t, f.Crew, `{"mcpServers": {"t": {"env": {"K": "${SECRET_KEY}"}}}}`, "projects", "p", "mcp.json")
}

// A driver that can't start a call would fail out of sight. So with none running, a
// command that would start one says why it can't, and leaves the task as it is.
func TestSteeringStartsNoDriverThatWouldFail(t *testing.T) {
	for do, at := range map[string]worker.Step{
		doRelease: worker.Stop(worker.Implementing{}),
		doNow:     worker.Stop(worker.Implementing{}),
		doNote:    worker.WithUser{},
		doRound:   worker.WithUser{},
	} {
		t.Run(do, func(t *testing.T) {
			f := newTestCrew(t, "git")
			recordSteps(t)
			task := f.taskAt(t, at)
			before := len(recordsAfter(t, task, 0))
			breakMCPServers(t, f)
			if says := f.steerNow(task, watched(t), do, testNote); !strings.Contains(says, "${SECRET_KEY} isn't set") {
				t.Errorf("the command says %q, want why no call can start", says)
			}
			if got := recordsAfter(t, task, before); len(got) != 0 {
				t.Errorf("the command recorded %+v, want nothing", got)
			}
			f.wantNoDriverStarted(t, task)
		})
	}
}

// A stop that crew can neither commit nor take back off its records holds, and says so.
func TestAStopThatCantBeTakenBackHolds(t *testing.T) {
	f := newTestCrew(t, "git")
	step := worker.Observing{}
	task := f.taskAt(t, step)
	uncommittable["git refuses the commit"].breaks(t, f)
	failWrite(t, task.RecordsPath(), 2) // the stop's own write is the first
	wantSaid(t, f.steerNow(task, watched(t), doStop), stoppedAt(task, step))
	if at := lastStep(t, task); at != "stopped" {
		t.Errorf("the task is at %s, want stopped", at)
	}
}

// When the call that a dead driver left was done, a stop with no driver running
// takes its return as any driver would. Then it holds the task at its next call, or
// is refused when none comes next. What the return led to isn't lost.
func TestAStopTakesTheReturnOfACallThatWasDone(t *testing.T) {
	step := worker.Observing{}
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		work    error // what crew's work on the return meets
		ended   CallOutcome
		moves   []string
		reply   func(Task) string
	}{
		"a call comes next": {agenttest.Returns(foundOne), nil, callReturned, []string{"Found", moveStop},
			func(task Task) string { return stoppedAt(task, worker.AddressingObserver{}) }},
		"crew refuses the return": {agenttest.GivesUp(""), nil, callRefused, []string{moveStop},
			func(task Task) string { return stoppedAt(task, step) }},
		"it met a usage limit": {agenttest.EndsWith(limitOver), nil, callUsageLimited, []string{moveStop},
			func(task Task) string { return stoppedAt(task, step) }},
		"it asks a question": {agenttest.Returns(asks), nil, callReturned, []string{"Asked"},
			func(task Task) string { return notHeldAt(task, "blocked", "") }},
		"crew's work on it waits": {agenttest.Returns(foundNone), originWait("pushes are paused"), callReturned, nil,
			func(task Task) string { return notHeldAt(task, "observing", ", and waits on origin") }},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, step)
			a := watched(t, c.outcome)
			if c.work != nil {
				observingLeavesWork(t, func() error { return c.work })
			}
			f.leaveAReturnedCall(t, task, a, false)
			wantSaid(t, f.steerNow(task, a, doStop), c.reply(task)+endedLeft(t, task))
			wantMade(t, callsMade(t, task, a), []made{{"a", c.ended, told(step)}})
			wantMoves(t, task, c.moves...)
			if c.work != nil {
				f.wantRow(t, "waits on origin")
			}
		})
	}
}

// A stop that can't take a done call's return yet leaves the call for the next driver,
// rather than hold the task and lose the return.
func TestAStopIsRefusedUntilADoneCallsReturnIsTaken(t *testing.T) {
	step := worker.AddressingObserver{}
	for name, c := range map[string]struct {
		breaks func(t *testing.T, f testCrew, task Task) (mend func())
		reply  func(t *testing.T, task Task) string
	}{
		"what it left still runs": {func(*testing.T, testCrew, Task) func() {
			end := endCallGroup // testCrewIn puts it back
			endCallGroup = func(proc.Group, time.Duration) ([]int, error) { return []int{42}, nil }
			return func() { endCallGroup = end }
		}, func(t *testing.T, task Task) string {
			return "refused: " + task.ID() + " isn't held, and the next driver tries again: " + task.ID() + " stays at " + step.Name() +
				", with no end on record for its call " + firstCall(t, task) + ", since crew couldn't end all it started: processes [42] still run"
		}},
		"its worktree can't be made": {func(t *testing.T, f testCrew, task Task) func() {
			wt, aside := task.Worktree(), task.Worktree()+"-aside"
			move := func(from, to string) {
				if err := os.Rename(from, to); err != nil {
					t.Fatal(err)
				}
			}
			move(wt, aside)
			if err := os.WriteFile(wt, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			return func() { os.Remove(wt); move(aside, wt) }
		}, func(t *testing.T, task Task) string {
			return notHeldAt(task, step.Name(), ", and waits on its worktree") + endedLeft(t, task)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, step)
			a := watched(t, agenttest.Returns(asks))
			f.leaveAReturnedCall(t, task, a, false)
			mend := c.breaks(t, f, task)
			before := ledgerFiles(t, task)
			wantSaid(t, f.steerNow(task, a, doStop), c.reply(t, task))
			if after := ledgerFiles(t, task); after != before {
				t.Errorf("the refused stop changed the task's files to\n%s\nfrom\n%s", after, before)
			}

			mend()
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{{"a", callReturned, told(step)}})
			wantMoves(t, task, "Asked")
		})
	}
}

// A stop drops what a call returned while it still worked, and the step runs again
// after a release.
func TestAStopDropsTheReturnOfACallThatStillWorks(t *testing.T) {
	step := worker.Observing{}
	f := newTestCrew(t, "git")
	recordSteps(t)
	task := f.taskAt(t, step)
	works := make(chan struct{})
	a := watched(t, agenttest.ReturnsThenAgain(foundOne, foundOne, works), agenttest.Returns(asks))
	f.leaveAReturnedCall(t, task, a, true)
	endCallGroup = func(proc.Group, time.Duration) ([]int, error) { return nil, nil } // testCrewIn puts it back
	wantSaid(t, f.steerNow(task, a, doStop), stoppedAt(task, step)+endedLeft(t, task))
	wantMoves(t, task, moveStop)

	close(works)
	f.steerNow(task, a, doRelease)
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMade(t, callsMade(t, task, a), []made{{"a", callStopped, told(step)}, {"b", callReturned, told(step)}})
}

// A stop can't end what a call made on another host left there, and says so.
func TestAStopNamesTheHostOfACallMadeElsewhere(t *testing.T) {
	f := newTestCrew(t, "git")
	step := worker.AddressingObserver{}
	task, _, _ := f.leftElsewhere(t, step)
	wantSaid(t, f.steerNow(task, watched(t), doStop),
		stoppedAt(task, step)+" Its call "+firstCall(t, task)+" was made on elsewhere, where crew can't end what it started.")
	if ends := callEnds(t, task); len(ends) != 1 || ends[0].Outcome != callCutShort {
		t.Errorf("the calls ended %+v, want one, cut short", ends)
	}
}

// A driver that died in a review may have left Codex running, which crew can't end:
// a stop names each such run. The review starts over once it's released.
func TestAStopNamesTheRunOfCodexThatMayStillRun(t *testing.T) {
	f, task := taskToReview(t, "yes")
	recordSteps(t)
	f.fakes.codex = codexReports()
	f.fakes.onRun = func(args []string) {
		if args[0] == "codex" && codexStarts(t, task) == 1 {
			runtime.Goexit() // before the run's end goes on record, as when a driver dies
		}
	}
	a := watched(t, agenttest.Exits(), agenttest.Returns(claudeReports()))
	a.leavesNextCall(func() {
		<-a.exited
		waitUntil(t, "Codex had started", func() bool { return codexStarts(t, task) > 0 })
	})
	f.driveUntilDead(task, a)
	wantSaid(t, f.steerNow(task, a, doStop), stoppedAt(task, worker.Reviewing{})+endedLeft(t, task)+
		mayStillRun(items(recordsAfter(t, task, 0), kindCodexRun)[0].Record))
	wantMoves(t, task, moveStop)
	f.wantStaysStopped(t, task)

	f.steerNow(task, a, doRelease)
	got, err := f.runReviewers(t, task, a, "")
	if err != nil || got == nil || len(a.started) != 2 || codexStarts(t, task) != 2 {
		t.Errorf("the released review = %+v, %v after %d runs of Claude and %d of Codex, want both run again", got, err, len(a.started), codexStarts(t, task))
	}
}

// A stop names a run of Codex with no end on record while the task is at the review
// that ran it, and no more once the task has moved on.
func TestAStopNamesOnlyTheRunsOfCodexOfItsReview(t *testing.T) {
	first := worker.Reviewing{Review: 1}
	for name, c := range map[string]struct {
		then  worker.Caller // where the task went after the first review, nil when it's there still
		named bool
	}{
		"in the review it ran for": {nil, true},
		"at a later step":          {worker.AddressingReview{Review: 1}, false},
		"in a later review":        {worker.Reviewing{Review: 2}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, first)
			entered, _ := lastDriverRecord(recordsAfter(t, task, 0), isEntry)
			var runs string
			for range 2 { // the first review started again after a driver died in it
				run := add(t, task, Record{Payload: &CodexStarted{Step: entered.ID}})
				runs += mayStillRun(run)
			}
			at := worker.Caller(first)
			if c.then != nil {
				at = c.then
				f.enter(t, task, at)
			}
			want := stoppedAt(task, at)
			if c.named {
				want += runs
			}
			wantSaid(t, f.steerNow(task, watched(t), doStop), want)
		})
	}
}

// When something a call started outlives the KILL, a stop names it and holds the
// task. No call starts beside it, not even after a release, until crew can end it.
func TestAStopNamesWhatStillRuns(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	recordSteps(t)
	task := f.taskAt(t, step)
	a := watched(t, agenttest.Exits(), agenttest.Returns(asks))
	f.leaveACall(t, task, a, func() { <-a.exited })
	endCallGroup = func(proc.Group, time.Duration) ([]int, error) { return []int{42}, nil } // testCrewIn puts it back

	why := task.ID() + " stays at stopped, with no end on record for its call " + firstCall(t, task) +
		", since crew couldn't end all it started: processes [42] still run"
	wantSaid(t, f.steerNow(task, a, doStop),
		"refused: "+task.ID()+" is stopped at "+step.Name()+", but no call can start, not even after a release, until crew can end this one: "+why)
	wantSaid(t, f.steerNow(task, a, doRelease), "refused: "+task.ID()+" isn't released: "+why)
	if err := f.driveWith(task, a); err == nil || len(a.started) != 1 {
		t.Errorf("a driver of the task says %v after %d calls, want it to fail, with no call after the first", err, len(a.started))
	}
	wantMoves(t, task, moveStop)

	endCallGroup = func(proc.Group, time.Duration) ([]int, error) { return nil, nil }
	wantSaid(t, f.steerNow(task, a, doRelease), task.ID()+" is released, and goes on at "+step.Name())
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMade(t, callsMade(t, task, a), []made{{"a", callStopped, told(step)}, {"a", callReturned, told(step, stoppedTold)}})
}

// When something the running call started outlives the KILL, the stop names it. The
// call has no end on record then, whether crew interrupted it or it was done.
func TestAStopNamesWhatStillRunsOfTheRunningCall(t *testing.T) {
	step := worker.AddressingObserver{}
	held := func(task Task) string {
		return " is stopped at " + step.Name() + ", but no call can start, not even after a release, until crew can end this one: " + task.ID() + " stays at stopped"
	}
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		done    bool // when the stop comes
		moves   []string
		why     func(Task) string
	}{
		"it was interrupted": {agenttest.Holds(), false, []string{moveStop}, held},
		"it was done": {agenttest.Returns(asks), true, nil, func(task Task) string {
			return " isn't held, and the next driver tries again: " + task.ID() + " stays at " + step.Name()
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			watchSoon(t)
			task := f.taskAt(t, step)
			a := watched(t, c.outcome)
			endCallGroup = func(proc.Group, time.Duration) ([]int, error) { return []int{42}, nil } // nothingLeftRunning puts it back
			var reply func() string
			stop := func() { reply = f.orders(t, task, doStop) }
			if c.done {
				a.exit = func(err error) error { stop(); return err }
			} else {
				a.during = stop
			}
			if err := f.driveWith(task, a); err == nil {
				t.Error("the driver that couldn't end the call says nothing of it")
			}
			wantSaid(t, reply(), "refused: "+task.ID()+c.why(task)+", with no end on record for its call "+firstCall(t, task)+
				", since crew couldn't end all it started: processes [42] still run")
			wantMoves(t, task, c.moves...)
			if ends := callEnds(t, task); len(ends) != 0 {
				t.Errorf("the calls ended %+v, want no end on record", ends)
			}
		})
	}
}

// codexProcess is the fakes with a real process for codex exec: a shell with a child
// in the background, which never ends unless it exits.
type codexProcess struct {
	*fakes
	exits bool
	pid   atomic.Int64 // the newest one's, and its process group's
}

func (c *codexProcess) start(cmd *exec.Cmd, l limit) (running, error) {
	if cmd.Args[0] != "codex" {
		return c.fakes.start(cmd, l)
	}
	script := "sleep 600 & sleep 600"
	if c.exits {
		script = "sleep 600 &"
	}
	sh := exec.Command("sh", "-c", script)
	started, err := startWithin(sh, l)
	if err != nil {
		return nil, err
	}
	c.pid.Store(int64(sh.Process.Pid))
	return started, nil
}

// wantEnded checks that nothing runs in the newest Codex's process group.
func (c *codexProcess) wantEnded(t *testing.T) {
	t.Helper()
	pid := int(c.pid.Load())
	if pid == 0 {
		t.Fatal("Codex never ran")
	}
	if !errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH) {
		t.Error("something of Codex's process group still runs")
	}
}

// A stop's reply goes by the end on record of a run of Codex to say that its process
// group has ended. So it has by then, even when Codex exited by itself.
func TestCodexsProcessGroupHasEndedOnceItsRunHasOnRecord(t *testing.T) {
	f, task := taskToReview(t, "yes")
	t.Setenv("PATH", goTestPath)
	onlyOnPath(t, "git", "sh", "sleep")
	codex := &codexProcess{fakes: f.fakes, exits: true}
	f.tools = tools{toolset: codex}
	checked := false
	onceRecorded(t, "codex_ended", func() {
		codex.wantEnded(t)
		checked = true
	})
	if _, err := f.runReviewers(t, task, watched(t, agenttest.Returns(claudeReports())), ""); err != nil || !checked {
		t.Fatalf("the review gave %v, with an end of Codex on record: %v", err, checked)
	}
}

// A stop during a review ends the Claude reviewer's call and Codex's run, whichever of
// them runs, and names what it ended. Codex's run ends without waiting for the call's.
// Once released, a Claude reviewer whose report is on record isn't run again. Codex is,
// since its report is on no record.
func TestAStopEndsWhatAReviewRuns(t *testing.T) {
	reports := agenttest.Returns(claudeReports(claudeFound))
	for name, c := range map[string]struct {
		claudeReports, codexReports bool // before the stop
		ended                       func(*testing.T, Task) string
		claudeRuns                  int // by the released review's end
	}{
		"both run": {false, false,
			func(t *testing.T, task Task) string { return endedLeft(t, task) + codexEnded(t, task) }, 2},
		"Codex has reported":               {false, true, endedLeft, 2},
		"the Claude reviewer has reported": {true, false, codexEnded, 1},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := taskToReview(t, "yes")
			allowGroups(t)
			recordSteps(t)
			f.fakes.codex = codexReports(codexFound)
			codex := &codexProcess{fakes: f.fakes}
			if !c.codexReports {
				f.tools = tools{toolset: codex}
			}
			claude := agenttest.Holds()
			if c.claudeReports {
				claude = reports
			}
			a := watched(t, claude)
			var reply func() string
			stop := func() {
				waitUntil(t, "Codex ran, or had reported", func() bool {
					return codexStarts(t, task) == 1 && (codexEnds(t, task) == 1) == c.codexReports
				})
				if !c.codexReports {
					waitUntil(t, "Codex's process ran", func() bool { return codex.pid.Load() != 0 })
				}
				reply = f.orders(t, task, doStop)
			}
			if c.claudeReports {
				onceRecorded(t, "call_ended", stop)
			} else {
				a.during = func() { waitForGroup(t, a.started[0].Group); stop() }
				a.interrupt = func() error {
					waitUntil(t, "Codex's run had ended", func() bool { return codexEnds(t, task) == 1 })
					return a.call.Interrupt()
				}
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantSaid(t, reply(), stoppedAt(task, worker.Reviewing{})+c.ended(t, task))
			wantNoneRunning(t, a)
			if !c.codexReports {
				codex.wantEnded(t)
			}
			wantMoves(t, task, moveStop)
			f.wantStaysStopped(t, task)

			f.tools = tools{toolset: f.fakes}
			a.Then(reports)
			f.steerNow(task, a, doRelease)
			got, err := f.runReviewers(t, task, a, "")
			if err != nil || got == nil || len(got.Findings) != 2 {
				t.Errorf("the released review = %+v, %v, want both reviewers' findings", got, err)
			}
			if len(a.started) != c.claudeRuns || codexStarts(t, task) != 2 {
				t.Errorf("the review took %d runs of Claude and %d of Codex, want %d and 2", len(a.started), codexStarts(t, task), c.claudeRuns)
			}
		})
	}
}

// A stop that a driver has in hand before a review starts holds it, with no reviewer
// started. One that comes as a run of the reviewer ends holds it there, rather than
// after the reviewer's next run.
func TestAStopHoldsAReview(t *testing.T) {
	for name, runs := range map[string]int{"before it starts": 0, "between the reviewer's runs": 1} {
		t.Run(name, func(t *testing.T) {
			f, task := taskToReview(t, "no")
			a := watched(t, agenttest.Exits(), agenttest.Returns(claudeReports()))
			d, _ := f.driverOf(t, task, a)
			d.inbox = d.mustListen(t)
			var reply func() string
			stop := func() { reply = f.orders(t, task, doStop) }
			if runs == 0 {
				stop()
			} else {
				onceRecorded(t, "call_ended", stop)
			}
			if _, err := d.takeSteps(); err != nil || len(a.started) != runs {
				t.Errorf("the driver says %v after %d runs of the reviewer, want %d", err, len(a.started), runs)
			}
			d.carryOutOrders() // as drive does once it has no step to run
			wantSaid(t, reply(), stoppedAt(task, worker.Reviewing{}))
			wantMoves(t, task, moveStop)
		})
	}
}

// A stop and a release first make the task's worktree when it isn't on this machine.
// When crew can't make it, they're refused, and the task stays where it is.
func TestSteeringATaskWhoseWorktreeIsntHere(t *testing.T) {
	step := worker.Observing{}
	for name, c := range map[string]struct {
		at      worker.Step
		do      string
		did     func(Task) string
		refused string // TASK standing for the task's ID, and WHY for why there's no worktree
		move    string
	}{
		"a stop": {step, doStop, func(task Task) string { return stoppedAt(task, step) },
			"refused: TASK isn't held: it's at observing, and crew couldn't make its worktree: WHY. The next driver goes on from there.", moveStop},
		"a release": {worker.Stop(step), doRelease, func(task Task) string { return task.ID() + " is released, and goes on at observing" },
			"refused: TASK isn't released, since crew couldn't make its worktree: WHY", moveReleased},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			recordSteps(t)
			task := f.taskAt(t, c.at)
			head := gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD")
			f.movesHere(t, task)
			inTheWay := f.worktree()
			if err := os.WriteFile(inTheWay, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			why := "crew makes it at " + inTheWay + ", and something else is there: move it or remove it"
			wantSaid(t, f.steerNow(task, watched(t), c.do), strings.NewReplacer("TASK", task.ID(), "WHY", why).Replace(c.refused))
			wantMoves(t, task)

			os.Remove(inTheWay)
			wantSaid(t, f.steerNow(task, watched(t), c.do), c.did(task))
			wantMoves(t, task, c.move)
			f.wantWorktree(t, task, head)
		})
	}
}

// A stop that a driver carries out may have it pick up a call first: one it couldn't
// end before, of a task the user has merged since. The stop is still in the inbox
// then, but it's answered once.
func TestAStopThatPicksUpACallIsAnsweredOnce(t *testing.T) {
	f := newTestCrew(t, "git")
	nothingLeftRunning(t)
	task := f.taskAt(t, worker.AddressingObserver{})
	a := watched(t, agenttest.Exits())
	f.leaveACall(t, task, a, func() {})
	end(t, task, Merged)
	d, _ := f.driverOf(t, task, a)
	d.inbox = d.mustListen(t)
	reply := f.orders(t, task, doStop)
	d.carryOutOrders()
	wantSaid(t, reply(), "refused: "+task.ID()+" has ended: the task was merged."+endedLeft(t, task))
}

// A command that finds a driver running has that driver act, and says what it says.
func TestACommandHasTheRunningDriverSteer(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	held, err := f.driverLock(task)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	d, _ := f.driverOf(t, task, watched(t))
	d.inbox = d.mustListen(t)
	for _, c := range []struct{ do, says string }{
		{doStop, stoppedAt(task, worker.Observing{})},
		{"dance", "refused: " + task.ID() + "'s driver can't do \"dance\""},
	} {
		says := make(chan string, 1)
		go func() { says <- f.steerNow(task, watched(t), c.do) }()
		waitUntil(t, "the driver had the order", d.inbox.hasOrders)
		d.carryOutOrders()
		wantSaid(t, <-says, c.says)
	}
	wantMoves(t, task, moveStop)
}

// A command does nothing behind a driver that holds the task and doesn't answer.
// Nor does that driver, should it wake up, do what the command gave up on.
func TestSteeringATaskWhoseDriverIsStuck(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	held, err := f.driverLock(task)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	within := steerWithin
	steerWithin = 200 * time.Millisecond
	t.Cleanup(func() { steerWithin = within })
	d, _ := f.driverOf(t, task, watched(t))
	listener := d.listenOnly(t)
	before := ledgerFiles(t, task)
	wantSaid(t, f.steerNow(task, watched(t), doStop),
		"refused: a driver runs "+task.ID()+" but doesn't answer, so nothing was done: it's stuck, or only just starting")

	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	d.inbox = newInbox(listener) // once the driver wakes up
	d.inbox.receive(conn)
	if d.carryOutOrders() {
		t.Error("the driver carried out an order that its command gave up on")
	}
	if after := ledgerFiles(t, task); after != before {
		t.Errorf("the stop changed the task's files to\n%s\nfrom\n%s", after, before)
	}
}
