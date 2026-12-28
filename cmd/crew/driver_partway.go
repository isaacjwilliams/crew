package main

// What the driver does about a call that a driver before it left with no end on
// record (plans/worker-state-machine.md, "Stops partway").

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// pickUp ends the call that another driver left open, and records its end:
//   - when it was done, as if its own driver had waited for it. One that was told to
//     wrap up is cut short, whatever it returned;
//   - when it wasn't, as if it had crashed under its own driver, so the step's
//     next call carries on. A return it made before that may not be its last;
//   - when crew has a reason to end it (reasonToEnd), as that says.
//
// Nothing goes on record until everything the call started has ended. When
// something won't end, the driver exits, and the next one tries again.
//
// What a call on another host started, and what it wrote, are out of reach
// here, but for the commits it pushed: it was cut short when the task moved.
func (d driver) pickUp(p taskPlace) error {
	call := *p.open
	if host := call.Called().Host; host != d.Host {
		ended := CallEnded{Call: call.ID, Outcome: callCutShort, Why: "the task moved here from " + host, LastActive: call.At}
		ended.Head = d.fastForwardForMovedCall(p, call.Called().Head)
		return d.stay(p.step, ended)
	}
	d.printf("%s: picking up call %s, which a driver before this one left\n", d.task.ID(), call.ID)
	spec := d.specToRead(p.records, call)
	var said callOutput
	endReason, err := d.awaitCall(p, spec, &said)
	// The call's input closed with its driver, so a call that's done by now exits
	// by itself, and only what it left still runs. Any other call has died
	// already, or crew ends it now.
	doneBefore := said.progress.Done()
	if err == nil {
		err = endAll(spec.Group)
	}
	if err == nil {
		err = d.readLeft(spec, &said) // what it wrote as it ended
		if endReason != nil {
			err = nil // what it returned is dropped, so only what it cost may be missing
		}
	}
	if err != nil {
		return d.noEnd(p.step, call, err)
	}

	doneNow := said.progress.Done()
	var ended CallEnded
	var got returned
	switch {
	case endReason != nil:
		ended = *endReason
		if said.last != nil {
			ended.Turns, ended.Usage = said.last.Turns, said.last.Usage
		}
	case said.last == nil:
		ended.Outcome = callDied
		ended.Why = "it hadn't returned when the next driver picked it up" + seeOutput(spec)
	default:
		_, read, err := d.callOf(p.step)
		if err != nil {
			return err
		}
		var crash error // makes read.end take the call as died, whatever it returned
		if !doneNow {
			crash = errStillWorking
		}
		ended, got = read.end(said.last, crash, spec)
		if ended.gaveReturn() && toldToWrapUp(p.records, call.ID) {
			// It may have returned before it took that in. Nothing says so once its driver
			// is gone, and to run the step again is safe.
			cut := pausedCall()
			cut.Turns, cut.Usage = ended.Turns, ended.Usage
			ended, got = *cut, returned{}
		}
	}
	ended.Exited = doneBefore
	if doneNow && !doneBefore {
		// It may have exited by itself just before crew ended it, and nothing says
		// whether it did. The session's later totals count what it spent if so, so
		// crew leaves that to the next call rather than count it twice.
		ended.Usage = agent.Usage{}
	}
	ended.LastActive = cmp.Or(lastWrote(spec.Output), call.At)
	if ended.gaveReturn() && worksInWorktree(p) {
		// What the call returned is checked against the branch, in the worktree.
		if err := d.needWorktree(); err != nil {
			return d.noEnd(p.step, call, err)
		}
	}
	return d.finish(p, call, ended, got)
}

// reasonToEnd is how a call ends that crew has a reason to end, with the task at
// p: its Outcome and Why alone. It's nil when crew has none. mayBeDone is whether
// the call is done, as far as crew can tell. A stop that comes while the driver picks
// the call up isn't in p: awaitCall hears it.
func (d driver) reasonToEnd(p taskPlace, mayBeDone bool) (*CallEnded, error) {
	over, err := d.overNow()
	if err != nil {
		return nil, err
	}
	if over != nil {
		return &CallEnded{Outcome: callCutShort, Why: over.why}, nil
	}
	if _, stopped := p.step.(worker.Stopped); stopped {
		return stoppedByUser(), nil
	}
	// The move of a call that's done can't go on record once another host has the lease.
	if d.quittingLeftCall && (!mayBeDone || d.requireHost() != nil) {
		return d.cutByQuitting(), nil
	}
	if mayBeDone {
		return nil, nil // it still makes its move while the project is paused
	}
	project, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return nil, err
	}
	if project.Paused() {
		return pausedCall(), nil
	}
	return nil, nil
}

// stoppedByUser is how a call ends that a stop cut short: its Outcome and Why alone.
func stoppedByUser() *CallEnded {
	return &CallEnded{Outcome: callStopped, Why: "the user stopped the task"}
}

// cutByPause is pausedCall, for the task's project. It fails when the project isn't
// paused, or no longer is.
func (d driver) cutByPause() (*CallEnded, error) {
	p, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return nil, err
	}
	if !p.Paused() {
		return nil, fail("project %s isn't paused, so %s goes on", p.Name, d.task.ID())
	}
	return pausedCall(), nil
}

// pausedCall is how a call ends that a pause cut short: its Outcome and Why alone.
func pausedCall() *CallEnded {
	return &CallEnded{Outcome: callCutShort, Why: "the project is paused"}
}

// cutByQuitting is how a call ends when crew stops running on this host: its Outcome and
// Why alone.
func (d driver) cutByQuitting() *CallEnded {
	return &CallEnded{Outcome: callCutShort, Why: "crew stopped running on " + d.Host}
}

// errStillWorking is why the last return of a call that isn't done can't be
// taken as final: another may come, or would have if the call hadn't died.
var errStillWorking = errors.New("it was still working when it last wrote")

// settleFor is how long a call that's done must have written nothing before
// crew ends what it left running: by then it has exited itself. Tests shorten it.
var settleFor = 10 * time.Second

// lookEvery is how often the driver looks at a call that another driver left. Each
// look lists every process on the machine, and the call may work for long. Tests
// shorten it.
var lookEvery = 5 * time.Second

// awaitCall reads what a call wrote into said, and waits while it may return
// again. It stops waiting once one of these holds:
//   - the call never returned;
//   - the call isn't done, and crew has a reason to end it;
//   - nothing of the call runs;
//   - the call is done and quiet, whatever it left running.
//
// It gives back crew's reason to end the call, if it has one. A stop, a pause, a
// merge or an abandon may come while it waits, so it asks at each look, and a stop
// has it look at once. It fails when it can't read what the call wrote, unless crew
// has a reason to end the call.
//
// An agent that crashed while it worked looks like one that still works. What
// it left running then holds the task until that ends, or the project is
// paused. So drive.log says that the driver waits. Once nothing of the call
// runs, a call that isn't done has died.
func (d driver) awaitCall(p taskPlace, spec agent.Spec, said *callOutput) (endReason *CallEnded, err error) {
	_, stoppedBefore := p.step.(worker.Stopped)
	// No note can be sent into a call another driver left, and none it takes in goes on
	// record: what it took in before that driver died is unknown.
	d.workersCall = newWorkersCall(*p.open)
	for noted := false; ; d.inbox.sleepUntilOrdered(lookEvery) {
		// Listed before the read, so the output of a call that's gone is read whole.
		running, listErr := callGroupRunning(spec.Group)
		if !stoppedBefore {
			if endReason = d.heedOrders(func() bool { return d.isDone(spec, said) }); endReason != nil {
				return endReason, nil // whatever still runs
			}
		}
		readErr := d.readLeft(spec, said)
		done := said.progress.Done()
		if endReason, err = d.reasonToEnd(p, done || readErr != nil); err != nil {
			return nil, err
		}
		if endReason == nil && readErr != nil {
			return nil, readErr
		}
		if said.last == nil || endReason != nil && !done {
			return endReason, nil // whatever still runs
		}
		if listErr != nil {
			return nil, cantEndAll(listErr)
		}
		if len(running) == 0 || done && time.Since(lastWrote(spec.Output)) >= settleFor {
			return endReason, nil
		}
		if !done && !noted {
			d.noteWait("waiting for a call another driver left", fmt.Errorf("%w%s", errStillWorking, seeOutput(spec)))
			noted = true
		}
	}
}

// callGroupRunning lists what runs in a call's group. Tests swap it, as they do
// endCallGroup.
var callGroupRunning = proc.Group.Running

// readLeft reads on in the output of the call spec started. A call that ended
// before it wrote anything has none.
func (d driver) readLeft(spec agent.Spec, said *callOutput) error {
	if err := said.read(d.agent, spec, nil); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return cantRead(spec, err)
	}
	return nil
}

// isDone reads on in the output of the call spec started, and says whether the call
// is done by now. One whose output crew can't read isn't, as far as crew can tell.
func (d driver) isDone(spec agent.Spec, said *callOutput) bool {
	return d.readLeft(spec, said) == nil && said.progress.Done()
}

// lastWrote is when a call last wrote to its output, or the zero time when it
// wrote none.
func lastWrote(output string) time.Time {
	info, err := os.Stat(output)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}
