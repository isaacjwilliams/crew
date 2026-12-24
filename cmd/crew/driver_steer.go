package main

// How a user stops, releases and gives notes to the task a driver runs
// (plans/worker-state-machine.md, "Watching and steering a call"). No command
// does yet: crew stop, crew release and crew followup are to.

import (
	"errors"
	"fmt"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// steer has o carried out on t, and says what was done. t's driver does it when
// one runs. When none does, steer does it here, holding the driver lock, and then
// starts a driver for a task it released. When a driver holds the lock but
// doesn't answer, steer does nothing.
func (c *Crew) steer(t Task, a agent.Agent, o order) (did string, err error) {
	for deadline := time.Now().Add(driverHearsIn); ; time.Sleep(readEvery) {
		held, err := c.driverLock(t)
		if err == nil {
			d := driver{Crew: c, task: t, agent: a}
			did, released, err := d.carryOut(o)
			held.Close() // before the new driver takes it
			if released {
				c.startDriver(t)
			}
			return did, err
		}
		if !errors.Is(err, errLocked) {
			return "", err
		}
		if g, err := c.give(t, o, deadline); err == nil {
			return g.reply()
		}
		if time.Now().After(deadline) {
			return "", fail("a driver runs %s but doesn't answer, so nothing was done: it's stuck, or only just starting", t.ID())
		}
	}
}

// startDriver starts `crew drive` for t in a session of its own, and doesn't wait
// for it.
func (c *Crew) startDriver(t Task) {
	if err := startDetached(c.path("runs", t.Project(), t.ID(), "drive.log"), "drive", t.ID()); err != nil {
		c.warn("couldn't start %s's driver, so the task waits for the next crew tick: %v", t.ID(), err)
	}
}

// carryOut does what o asks, while the task's driver runs no call of its own. It
// says what it did, and whether that released the task from a stop.
func (d driver) carryOut(o order) (did string, released bool, err error) {
	p, err := d.current()
	if err != nil {
		return "", false, err
	}
	if o.Do == doStop || o.Do == doNow && p.open != nil {
		if err := d.stop(p); err != nil {
			return "", false, err
		}
		if p, err = d.current(); err != nil {
			return "", false, err
		}
	}
	stopped, isStopped := p.step.(worker.Stopped)
	if isStopped && p.open != nil && o.Do != doNote {
		// Its driver died, or couldn't end the call.
		if err := d.pickUp(p); err != nil {
			return "", false, err
		}
	}
	switch {
	case o.Do == doStop:
		return fmt.Sprintf("%s is stopped at %s, with no call running", d.task.ID(), stopped.Then.Name()), false, nil
	case o.Do == doRelease && !isStopped:
		return "", false, fail("%s isn't stopped: it's at %s", d.task.ID(), p.step.Name())
	}
	released = isStopped && o.Do != doNote
	err = d.write(o.Do, func(add func(Payload) Record) error {
		if err := d.refuseIfOver(); err != nil {
			return err
		}
		if o.Note != "" {
			add(&FollowedUp{Note: o.Note})
		}
		if !released {
			return nil
		}
		stepped, err := d.stepped(stopped, stepMove{moveReleased, stopped.Released(o.Note)})
		if err != nil {
			return err
		}
		add(stepped)
		return nil
	})
	switch {
	case err != nil:
		return "", false, fail("crew couldn't record that for %s: %v", d.task.ID(), err)
	case !released:
		return "the note waits for " + d.task.ID() + "'s next call", false, nil
	case o.Note != "":
		return fmt.Sprintf("released %s to %s, with the note", d.task.ID(), stopped.Then.Name()), true, nil
	}
	return fmt.Sprintf("released %s to %s", d.task.ID(), stopped.Then.Name()), true, nil
}

// stop makes the move to Stopped from the place p, unless the task is there
// already. It refuses at a step that makes no call, and once the step's call has
// returned: crew has yet to do that call's work.
func (d driver) stop(p taskPlace) error {
	if _, stopped := p.step.(worker.Stopped); stopped {
		return nil
	}
	step, calls := p.step.(worker.Caller)
	if !calls {
		return fail("nothing of %s's runs that a stop could end: it's at %s", d.task.ID(), p.step.Name())
	}
	if p.kept != nil {
		return fail("%s's call has returned, and crew has yet to do its work, so there's nothing to stop", d.task.ID())
	}
	return d.ownMove(step, stepMove{moveStop, worker.Stop(step)}, "")
}

// answerNext carries out the next order the driver has, if there's one, while no
// call of its own runs.
func (d driver) answerNext() (answered bool) {
	h, ok := d.inbox.next()
	if ok {
		did, _, err := d.carryOut(h.order)
		h.answer(did, err)
	}
	return ok
}

// hear takes the orders that have come while a call runs. It carries out each
// one but a stop, and sends a note into the call with send. For a stop, or a
// note that's wanted now, it moves the task to Stopped and puts the order back.
// It says so, for its caller to end the call: the order is carried out after
// that.
func (d driver) hear(send func(note string) error) (stopped bool) {
	for {
		h, ok := d.inbox.next()
		if !ok {
			return false
		}
		if h.Do == doStop || h.Do == doNow {
			p, err := d.current()
			if err == nil {
				err = d.stop(p)
			}
			if err == nil {
				d.inbox.putBack(h)
				return true
			}
			h.answer("", err)
			continue
		}
		did, _, err := d.carryOut(h.order)
		if err == nil && send(h.Note) == nil {
			did = "sent the note into " + d.task.ID() + "'s call; if the call ends before it takes the note in, the next one gets it"
		}
		h.answer(did, err)
	}
}

// interruptedIn is how long crew waits for the turn of a call the user stopped to
// end, before it ends the call's group anyway. Tests shorten it.
var interruptedIn = 10 * time.Second

// endStopped ends the call the user stopped at the time given: all it started, once
// its turn has ended or has had interruptedIn to. A call with nothing in the
// background exits by itself once its turn has ended, as lastReturn closes its
// input, so it's left to: it then writes all that it cost.
func endStopped(spec agent.Spec, said *callOutput, at time.Time) error {
	exits := said.progress.InputCanClose()
	if time.Since(at) < interruptedIn && (exits || !said.progress.BetweenTurns()) {
		return nil
	}
	return endAll(spec.Group)
}

// stoppedByUser is how a call ends that the user stopped: its Outcome and Why
// alone.
var stoppedByUser = CallEnded{Outcome: callStopped, Why: "the user stopped the task"}
