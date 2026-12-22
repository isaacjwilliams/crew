package main

// What the driver does about a call that a driver before it left with no end on
// record (plans/worker-state-machine.md, "Stops partway").

import (
	"cmp"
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
//   - when it didn't, as died with its driver, so the step's next call carries on;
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
	if step, calls := p.step.(worker.Caller); calls {
		spec.Schema = step.Call().Schema
	}
	var said callOutput
	reason, err := d.untilDone(&p, spec, &said)
	// The call's input closed with its driver, so once it's done it exits by
	// itself. Any other call has died already, or crew ends it now.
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

	last := cmp.Or(said.last, &agent.Return{})
	ended := CallEnded{Turns: last.Turns, Usage: last.Usage}
	var got returned
	switch {
	case reason != nil && (!exited || reason.outcome == callStopped):
		ended.Outcome, ended.Why = reason.outcome, reason.why
	case said.last == nil:
		ended.Outcome = callDied
		ended.Why = "it hadn't returned when the next driver picked it up" + seeOutput(spec)
	default:
		_, read, err := d.callOf(p.step)
		if err != nil {
			return err
		}
		ended, got = read.end(said.last, nil, spec)
	}
	ended.Exited = exited
	return d.finish(p, call, ended, got)
}

// A reason crew ends a call before it's done. A stopped task's call makes no
// move even when it's done.
type endReason struct {
	outcome CallOutcome
	why     string
}

// reasonToEnd is why crew should end the call of a task at p, or nil when it
// shouldn't. A paused project's call still makes its move if it's done.
func (d driver) reasonToEnd(p taskPlace) (*endReason, error) {
	if _, stopped := p.step.(worker.Stopped); stopped {
		return &endReason{callStopped, "the user stopped the task"}, nil
	}
	project, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return nil, err
	}
	if project.Paused() {
		return &endReason{callCutShort, "the project is paused"}, nil
	}
	return nil, nil
}

// settleFor is how long a call that's done must have written nothing before
// crew takes it to have exited, whatever it left running. In between, background
// work that has just ended may start another turn.
var settleFor = 10 * time.Second

// lookEvery is how often the driver looks at a call that another driver left. Each
// look lists every process on the machine, and the call may work for long.
var lookEvery = 5 * time.Second

// untilDone waits while a call that has returned still works: its background
// work may start another turn. It stops once the call is done and quiet,
// whatever it left running, or once nothing of it runs. It never waits for a
// call that hasn't returned, nor for one that still works when crew has a
// reason to end it. It gives back that reason, nil when there's none. p keeps
// the task's place, since the user may stop the task meanwhile, and said what
// the call wrote.
func (d driver) untilDone(p *taskPlace, spec agent.Spec, said *callOutput) (*endReason, error) {
	for ; ; time.Sleep(lookEvery) {
		now, err := d.current()
		if err != nil {
			return nil, err
		}
		*p = now
		reason, err := d.reasonToEnd(now)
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
