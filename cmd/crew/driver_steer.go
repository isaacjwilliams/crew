package main

// How a user stops and releases the task a driver runs
// (plans/worker-state-machine.md, "Watching and steering a call"). No command
// does yet: crew stop and crew release are to.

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
	d := driver{Crew: c, task: t, agent: a}
	for deadline := time.Now().Add(driverHearsIn); ; time.Sleep(readEvery) {
		held, err := c.driverLock(t)
		if err == nil {
			did, err := d.carryOut(o)
			held.Close() // before the new driver takes it
			if err == nil && o.Do == doRelease {
				d.startDriver()
			}
			return did, err
		}
		if !errors.Is(err, errLocked) {
			return "", err
		}
		if g, err := d.give(o, deadline); err == nil {
			return g.reply()
		}
		if time.Now().After(deadline) {
			return "", fail("a driver runs %s but doesn't answer, so nothing was done: it's stuck, or only just starting", t.ID())
		}
	}
}

// startDriver starts `crew drive` for the task in a session of its own, and
// doesn't wait for it.
func (d driver) startDriver() {
	if err := startDetached(d.driveLog(), "drive", d.task.ID()); err != nil {
		d.warn("couldn't start %s's driver, so the task waits for the next crew tick: %v", d.task.ID(), err)
	}
}

// carryOutOrders carries out the orders the driver has, while no call of its own
// runs, and says whether it had any. They may leave the task at another step.
func (d driver) carryOutOrders() (had bool) {
	for {
		o, ok := d.inbox.next()
		if !ok {
			return had
		}
		d.inbox.answerNext(d.carryOut(o.order))
		had = true
	}
}

// carryOut does what o asks, while the task's driver runs no call of its own, and
// says what it did.
func (d driver) carryOut(o order) (did string, err error) {
	switch o.Do {
	case doStop:
		return d.stop()
	case doRelease:
		return d.release()
	}
	return "", fail("%s's driver can't do %q", d.task.ID(), o.Do)
}

// stop holds the task until a release, ends what a call of it left, and says what
// has ended.
func (d driver) stop() (did string, err error) {
	stopped, err := d.hold()
	if err != nil {
		return "", err
	}
	p, err := d.withNoCallOpen()
	if err != nil {
		return "", fail("%v. No other call starts before a release. %s", err, cantSeeDaemons)
	}
	at := fmt.Sprintf("%s is stopped at %s", d.task.ID(), stopped.Then.Name())
	call := stoppedCall(p.records)
	if call == "" {
		return at + ", with no call running", nil
	}
	return fmt.Sprintf("%s: its call %s has ended, with everything it started. %s", at, call, cantSeeDaemons), nil
}

// cantSeeDaemons is what a stop can't promise.
const cantSeeDaemons = "crew can't see work handed to a daemon, a 'docker run' container say."

// hold makes the move to Stopped, unless the task is there already, and gives back
// where that leaves it. It refuses when no call runs or comes next: at a step that
// makes none, and while crew has yet to do the work of a call that returned. A
// reviewer's return is no such work: it's kept until the review is done.
func (d driver) hold() (worker.Stopped, error) {
	p, err := d.current()
	if err != nil {
		return worker.Stopped{}, err
	}
	if stopped, already := p.step.(worker.Stopped); already {
		return stopped, nil
	}
	refuse := func(why string) (worker.Stopped, error) {
		return worker.Stopped{}, fail("nothing of %s's runs that a stop could end: it's at %s%s", d.task.ID(), p.step.Name(), why)
	}
	const waits = " waits on origin or GitHub. Its next call, if any, starts once they answer"
	step, calls := p.step.(worker.Caller)
	_, rests := p.step.(worker.Resting)
	_, reviews := p.step.(worker.Reviewing)
	switch {
	case rests:
		return refuse("")
	case !calls:
		return refuse(", where crew's own work" + waits)
	case p.kept != nil && !reviews:
		return refuse(", whose call has returned, and crew's work on the return" + waits)
	}
	stopped := worker.Stop(step)
	return stopped, d.ownMove(step, stepMove{moveStop, stopped}, "")
}

// release makes the move out of Stopped, once nothing the stopped call started
// runs.
func (d driver) release() (did string, err error) {
	p, err := d.current()
	if err != nil {
		return "", err
	}
	stopped, ok := p.step.(worker.Stopped)
	if !ok {
		return "", fail("%s isn't stopped: it's at %s", d.task.ID(), p.step.Name())
	}
	if _, err := d.withNoCallOpen(); err != nil {
		return "", err
	}
	if err := d.ownMove(stopped, stepMove{moveReleased, stopped.Released("")}, ""); err != nil {
		return "", err
	}
	return fmt.Sprintf("released %s to %s", d.task.ID(), stopped.Then.Name()), nil
}

// withNoCallOpen is the task's place once no call of it is open. It ends one whose
// driver died, or couldn't end it.
func (d driver) withNoCallOpen() (taskPlace, error) {
	p, err := d.current()
	if err != nil || p.open == nil {
		return p, err
	}
	if err := d.pickUp(p); err != nil {
		return p, err
	}
	return d.current()
}

// stoppedCall is the ID of the call the task's last stop ended, or "" when it
// ended none.
func stoppedCall(records []Record) string {
	last, _ := lastDriverRecord(records, func(r Record) bool {
		return r.Stepped() != nil && r.Stepped().Move == moveStop || r.CallEnded() != nil && r.CallEnded().Outcome == callStopped
	})
	if end := last.CallEnded(); end != nil {
		return end.Call
	}
	return ""
}

// hear carries out the orders that have come while a call runs, a stop apart. For
// that, it holds the task and says so, for its caller to end the call. The driver
// answers the stop once that's done (carryOutOrders).
func (d driver) hear() (stopped bool) {
	for {
		o, ok := d.inbox.next()
		if !ok {
			return false
		}
		if o.Do != doStop {
			d.inbox.answerNext(d.carryOut(o.order))
			continue
		}
		if _, err := d.hold(); err != nil {
			d.inbox.answerNext("", err)
			continue
		}
		return true
	}
}

// interruptedIn is how long the turn of a call the user stopped has to end, before
// crew ends the call's group anyway. Tests shorten it.
var interruptedIn = 10 * time.Second

// interrupt interrupts the turn of a call the user stopped, and gives back the time
// by which it has to end: at once when crew couldn't interrupt it.
func interrupt(call agent.Call) (by time.Time) {
	if call.Interrupt() != nil {
		return time.Now()
	}
	return time.Now().Add(interruptedIn)
}

// endStopped ends a call the user stopped, with all it started, once its turn has
// ended, or by the time given at the latest. A call with nothing in the background
// exits by itself once its turn has ended, as lastReturn closes its input, so it's
// left to: it then writes all that it cost.
func endStopped(spec agent.Spec, said *callOutput, by time.Time) error {
	exits := said.progress.InputCanClose()
	if time.Now().Before(by) && (exits || !said.progress.BetweenTurns()) {
		return nil
	}
	return endAll(spec.Group)
}

// stoppedByUser is how a call ends that the user stopped: its Outcome and Why
// alone.
var stoppedByUser = CallEnded{Outcome: callStopped, Why: "the user stopped the task"}
