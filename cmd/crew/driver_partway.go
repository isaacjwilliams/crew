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
//   - when it was done, as if its own driver had waited for it;
//   - when it wasn't, as if it had crashed under its own driver, so the step's
//     next call carries on. A return it made before that may not be its last;
//   - when crew has a reason to end it (reasonToEnd), as that says.
//
// Nothing goes on record until everything the call started has ended. When
// something won't end, the driver exits, and the next one tries again.
//
// What a call on another host started, and what it wrote, are out of reach
// here: it was cut short when the task moved.
func (d driver) pickUp(p taskPlace) error {
	call := *p.open
	if host := call.Called().Host; host != d.Host {
		return d.stay(p.step, CallEnded{Call: call.ID, Outcome: callCutShort, Why: "the task moved here from " + host})
	}
	d.printf("%s: picking up call %s, which a driver before this one left\n", d.task.ID(), call.ID)
	spec := d.spec(call)
	if step, calls := p.step.(worker.Caller); calls { // what reads its return needs the schema
		spec.Schema = step.Call().Schema
	}
	var said callOutput
	reason, err := d.awaitLastReturn(spec, &said)
	// The call's input closed with its driver, so once it's done it exits by
	// itself, and only what it left still runs. Any other call has died already,
	// or crew ends it now.
	exited := said.done()
	if err == nil {
		err = endAll(spec.Group)
	}
	if err == nil {
		err = d.readLeft(spec, &said) // what it wrote as it ended
	}
	if err != nil {
		return d.noEnd(p.step, call, err)
	}
	// Ending it takes seconds, and the user may have stopped the task meanwhile.
	if p, err = d.current(); err != nil {
		return err
	}
	now, err := d.reasonToEnd(p)
	if err != nil {
		return err
	}
	reason = cmp.Or(now, reason)

	// A pause lets a call that's done make its move. A stop never does.
	overruled := reason != nil && (!exited || reason.Outcome == callStopped)
	last := cmp.Or(said.last, &agent.Return{})
	ended := CallEnded{Turns: last.Turns, Usage: last.Usage}
	var got returned
	switch {
	case overruled:
		ended.Outcome, ended.Why = reason.Outcome, reason.Why
	case said.last == nil:
		ended.Outcome = callDied
		ended.Why = "it hadn't returned when the next driver picked it up" + seeOutput(spec)
	default:
		_, read, err := d.callOf(p.step)
		if err != nil {
			return err
		}
		var crash error
		if !said.done() {
			crash = errStillWorking
		}
		ended, got = read.end(said.last, crash, spec)
	}
	ended.Exited = exited
	if said.done() && !exited {
		// It may have exited by itself just before crew ended it, and nothing says
		// whether it did. The session's later totals count what it spent if so, so
		// crew leaves that to the next call rather than count it twice.
		ended.Usage = agent.Usage{}
	}
	return d.finish(p, call, ended, got)
}

// reasonToEnd is how a call ends that crew has a reason to end, with the task at
// p: its Outcome and Why alone. It's nil when crew has none.
func (d driver) reasonToEnd(p taskPlace) (*CallEnded, error) {
	if _, stopped := p.step.(worker.Stopped); stopped {
		return &CallEnded{Outcome: callStopped, Why: "the user stopped the task"}, nil
	}
	project, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return nil, err
	}
	if project.Paused() {
		return &CallEnded{Outcome: callCutShort, Why: "the project is paused"}, nil
	}
	return nil, nil
}

// errStillWorking is why the last return of a call that isn't done can't be
// taken as final: another may come, or would have if the call hadn't died.
var errStillWorking = errors.New("it was still working when it last wrote")

// settleFor is how long a call that's done must have written nothing before
// crew takes it to have exited, whatever it left running. In between, background
// work that ended during its last turn may start another.
var settleFor = 10 * time.Second

// lookEvery is how often the driver looks at a call that another driver left. Each
// look lists every process on the machine, and the call may work for long.
var lookEvery = 5 * time.Second

// awaitLastReturn reads what a call wrote into said, and waits while it may
// return again. It stops waiting once one of these holds:
//   - the call never returned;
//   - the call still works, and crew has a reason to end it;
//   - nothing of the call runs;
//   - the call is done and quiet, whatever it left running.
//
// It gives back crew's reason to end the call, if it has one (reasonToEnd).
//
// An agent that crashed while it worked looks like one that still works. What
// it left running then holds the task until that ends, or crew has a reason to
// end it. So drive.log says that the driver waits. Once nothing of the call
// runs, a call that isn't done has died.
func (d driver) awaitLastReturn(spec agent.Spec, said *callOutput) (*CallEnded, error) {
	for noted := false; ; time.Sleep(lookEvery) {
		p, err := d.current()
		if err != nil {
			return nil, err
		}
		reason, err := d.reasonToEnd(p)
		if err != nil {
			return nil, err
		}
		// Listed before the read, so the output of a call that's gone is read whole.
		running, listErr := callGroupRunning(spec.Group)
		if err := d.readLeft(spec, said); err != nil {
			return nil, err
		}
		if said.last == nil || reason != nil && !said.done() {
			return reason, nil // whatever still runs
		}
		if listErr != nil {
			return nil, cantEndAll(listErr)
		}
		settled := said.done() && quietFor(spec.Output) >= settleFor
		if len(running) == 0 || settled {
			return reason, nil
		}
		if !said.done() && !noted {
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
	err := said.read(d.agent, spec, nil)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return cantRead(spec, err)
	}
	return nil
}

// quietFor is how long ago the file at path was last written.
func quietFor(path string) time.Duration {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return time.Since(info.ModTime())
}
