package main

// What the driver does about a call that a driver before it left with no end on
// record (plans/worker-state-machine.md, "Stops partway").

import (
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// pickUp ends the call that another driver left open, and records its end:
//   - when it returned, as if its own driver had waited for it;
//   - when it didn't, as cut short, so the step's next call carries on;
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
		return d.finish(p, call, CallEnded{Outcome: callCutShort, Why: "the task moved here from " + host}, returned{})
	}
	d.printf("%s: picking up call %s, which a driver before this one left\n", d.task.ID(), call.ID)
	spec := d.spec(call)
	if step, calls := p.step.(worker.Caller); calls {
		spec.Schema = step.Call().Schema
	}
	var said callOutput
	reason, err := d.untilDone(p, spec, &said)
	if err == nil {
		err = endAll(spec.Group)
	}
	if err == nil {
		err = d.readLeft(spec, &said) // what it wrote as it ended
	}
	if err != nil {
		return d.noEnd(p.step, call, err)
	}
	switch {
	case reason != nil && (reason.whatever || !said.done()):
		ended := CallEnded{Outcome: reason.outcome, Why: reason.why}
		if said.last != nil {
			ended.Turns, ended.Usage = said.last.Turns, said.last.Usage
		}
		return d.finish(p, call, ended, returned{})
	case said.last == nil:
		return d.finish(p, call, CallEnded{Outcome: callCutShort, Died: true,
			Why: "its driver stopped before it returned" + seeOutput(spec)}, returned{})
	}
	_, read, err := d.callOf(p.step)
	if err != nil {
		return err
	}
	ended, got := read.end(said.last, nil, spec)
	return d.finish(p, call, ended, got)
}

// A reason crew ends a call before it's done, or drops what it returned.
type endReason struct {
	outcome  CallOutcome
	why      string
	whatever bool // the call makes no move even when it's done
}

// reasonToEnd is why crew should end the task's call now, or nil when it
// shouldn't. A paused project's call still makes its move if it's done.
func (d driver) reasonToEnd(p taskPlace) (*endReason, error) {
	if _, stopped := p.step.(worker.Stopped); stopped {
		return &endReason{callStopped, "the user stopped the task", true}, nil
	}
	project, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return nil, err
	}
	if project.Paused() {
		return &endReason{callCutShort, "the project is paused", false}, nil
	}
	return nil, nil
}

// settleFor is how long a call that's done must have written nothing before
// crew takes it to be over, whatever it left running. In between, background
// work that has just ended may start another turn, and the call may exit.
var settleFor = 10 * time.Second

// lookEvery is how often the driver looks at a call it only watches.
var lookEvery = time.Second

// untilDone waits while the call spec started, which another driver left, still
// works on what it returned: said keeps what it wrote. It doesn't wait for a
// call that has returned nothing yet, for what a call that's done left running,
// a dev server say, or for one crew has a reason to end, which it gives back.
func (d driver) untilDone(p taskPlace, spec agent.Spec, said *callOutput) (*endReason, error) {
	for ; ; time.Sleep(lookEvery) {
		reason, err := d.reasonToEnd(p)
		if reason != nil || err != nil {
			return reason, err
		}
		if err := d.readLeft(spec, said); err != nil {
			return nil, err
		}
		if said.last == nil || said.done() && quietFor(spec.Output) >= settleFor {
			return nil, nil
		}
		if running, err := callGroupRunning(spec.Group); err != nil || len(running) == 0 {
			return nil, nil // endAll says why, if the group can't be listed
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
