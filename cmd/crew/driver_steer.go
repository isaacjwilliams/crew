package main

// How a user stops and releases a task the driver runs, and sends its worker a note
// (plans/worker-state-machine.md, "Watching and steering a call"): with crew stop, crew
// release and crew followup, or the keys of crew attach. crew review and crew send-back
// have the driver take on the round they write. crew pause, and a machine that stops
// running the crew, end a task's call the same way (stop_drivers.go).

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// What an order may ask for.
const (
	doStop    = "stop"    // hold the task at its next call, until a release
	doRelease = "release" // go on from where a stop held it, with a note if there's one
	doNote    = "note"    // tell the worker a note, in the call it runs or its next one
	doNow     = "now"     // the same, but stop the call it runs and start the next at once
	doRound   = "round"   // look for a review round that has just gone on record
	doWrapUp  = "wrap-up" // tell the call that runs to end its turn, before a pause ends it
	doPause   = "pause"   // end the call that runs, since the project is paused
	doQuit    = "quit"    // end the call that runs, and exit
)

// steerWithin is how long a command tries to reach a task's driver, or to take its
// lock, before it gives up. Tests shorten it.
var steerWithin = 5 * time.Second

// steerFrom has o carried out on the task that arg names, for a command, and prints what
// was done.
func (c *Crew) steerFrom(arg string, o order) error {
	t, err := c.drivenTask(arg)
	if err != nil {
		return err
	}
	did, err := c.steer(t, callReader(), o)
	if err != nil {
		return err
	}
	fmt.Println(did)
	return nil
}

// steer has o carried out on t, and says what was done. The driver that runs t does
// it. With none running, steer does it itself, holding the driver lock, and starts a
// driver when o leaves one something to do (needsDriver). It does nothing when that
// driver couldn't start a call, nor when a driver holds the lock but doesn't answer. a
// only reads what calls did. While the project is paused, steer refuses an order that
// asks for a call. A round isn't one of those: sendRound leaves it for after the pause.
func (c *Crew) steer(t Task, a agent.Agent, o order) (did string, err error) {
	if (o.Do == doNote || o.Do == doNow) && o.Note == "" {
		return "", fail("a note needs its text")
	}
	if o.asksForCall() {
		p, err := c.loadProject(t.Project())
		if err != nil {
			return "", err
		}
		if err := refuseIfPaused(p); err != nil {
			return "", err
		}
	}
	deadline := time.Now().Add(steerWithin)
	for ; time.Now().Before(deadline); time.Sleep(readEvery) {
		held, err := c.driverLock(t)
		if err == nil {
			d := driver{Crew: c, task: t, agent: a, forCommand: true} // no prompt: an order starts no call
			starts := d.needsDriver(o)
			if starts {
				_, err = c.callStarter(t) // the new driver would fail with this in drive.log, out of sight
			}
			if err == nil {
				did, err = d.carryOut(o)
			}
			held.Close() // before the new driver takes it
			if err == nil && starts {
				c.startDriver(t)
			}
			return did, err
		}
		if !errors.Is(err, errLocked) {
			return "", err
		}
		given, err := c.give(t, o, deadline)
		if err == nil {
			return given.reply()
		}
		if !errors.Is(err, errNotTaken) {
			return "", err
		}
		// That driver is just starting, or has just exited and lets the lock go next.
	}
	return "", fail("a driver runs %s but doesn't answer, so nothing was done: it's stuck, or only just starting", t.ID())
}

// startDriver starts t's driver in a process of its own, and doesn't wait for it. All
// it prints goes in drive.log, so that says why one failed. started is false, with a
// warning, when it couldn't start. exited closes when it exits.
func (c *Crew) startDriver(t Task) (exited <-chan struct{}, started bool) {
	d := driver{Crew: c, task: t}
	// By its path: two projects can each have a task with this ID.
	exited, err := startDetached(d.driveLog(), "drive", t.Path)
	if err != nil {
		c.warn("couldn't start %s's driver, so the task waits for the next crew tick: %v", t.ID(), err)
		return nil, false
	}
	return exited, true
}

// needsDriver says whether o, once carried out with no driver running, leaves something
// for one to do now. A plain note does only on a task that's handed over: on any other,
// it waits for the worker's next call. A stopped task's round waits for its release.
func (d driver) needsDriver(o order) bool {
	switch o.Do {
	case doRelease, doNow:
		return true
	case doRound:
		return !d.isStopped()
	case doNote:
		return d.isWithUser()
	}
	return false
}

// isWithUser says whether the task is handed over, and waits on the user.
func (d driver) isWithUser() bool {
	p, err := d.current()
	return err == nil && p.withUser()
}

// isStopped says whether a stop holds the task.
func (d driver) isStopped() bool {
	p, err := d.current()
	_, stopped := p.step.(worker.Stopped)
	return err == nil && stopped
}

// carryOutOrders answers the orders in the driver's inbox, and says whether it did
// any of them, rather than refuse them all: the driver may then have more to do.
// Call it only while no call of the driver's own runs, nor what onStop ends.
func (d driver) carryOutOrders() (acted bool) {
	for {
		o, ok := d.inbox.next()
		if !ok {
			return acted
		}
		did, err := d.carryOut(o.order)
		d.inbox.answerNext(did, err)
		acted = acted || err == nil
	}
}

// heedOrders has the driver heed its orders while something runs for the task: a call,
// or what onStop ends. When an order has crew end what runs, it gives back how that ends
// (its Outcome and Why alone), and the caller has to end it. The order stays in the inbox,
// for carryOutOrders to answer once that has ended. When done says that what runs has
// finished by now, heedOrders leaves the order there and the task as it is: the driver
// then goes on, and carries the order out before its next call.
//
// A stop holds the task at its step. A pause and an order to quit leave it there, so the
// step's call runs again after crew resume, or on the next host. A pause first sends an
// order to wrap up, and heedOrders sends the running call a message that says so.
//
// A note goes into the worker's own call, when that can take one.
// A note now is a stop too while the worker's own call runs. Its note goes on record
// with the stop, and carryOutOrders then releases the task.
//
// Any other order, and a stop it can't hold the task for, heedOrders answers at once.
// Don't call it for a task that's stopped already: a release then waits until what ran
// has ended.
func (d driver) heedOrders(done func() bool) (cut *CallEnded) {
	for {
		o, ok := d.inbox.next()
		if !ok {
			return nil
		}
		if o.Do == doWrapUp && d.running != nil && !done() {
			d.inbox.answerNext(d.tellToWrapUp())
			continue
		}
		if o.Do == doNote && d.workersCall != nil && d.running != nil && !done() {
			d.inbox.answerNext(d.sendNote(o.Note))
			continue
		}
		if !o.endsCall(d.workersCall != nil) {
			d.inbox.answerNext(d.carryOut(o.order))
			continue
		}
		if done() {
			return nil
		}
		cut, err := d.cutBy(o.order)
		if err == nil {
			d.inbox.noteRecorded()
			if d.onStop != nil {
				d.onStop()
			}
			return cut
		}
		d.inbox.answerNext("", notSent(o.Note, err))
	}
}

// cutBy is how what runs ends for o, an order that ends it. It holds the task first
// when the order is the user's. It fails when o has no reason to end anything.
func (d driver) cutBy(o order) (*CallEnded, error) {
	switch o.Do {
	case doPause:
		return pausedCall(), d.requirePause()
	case doQuit:
		return d.cutByQuitting(), nil
	}
	p, err := d.current()
	if err != nil {
		return nil, err
	}
	if _, err := d.hold(p, waitingNote(o.Note)...); err != nil {
		return nil, err
	}
	return stoppedByUser(), nil
}

// interruptedIn is how long an interrupted call has to end its turn and exit, before crew
// ends it. Tests shorten it.
var interruptedIn = 10 * time.Second

// interruption is the interrupt of a call by an order that ends it. The call then has to
// end its turn and exit.
type interruption struct {
	last  *agent.Return // of the call's last turn to end before the interrupt
	endAt time.Time     // when crew ends the call, unless it has exited
}

// interrupt ends the turn the call is in, as Ctrl-C does. said is what crew has read of
// the call's output. A call that can't be interrupted gets no time to end its turn.
func interrupt(call agent.Call, said *callOutput) *interruption {
	endAt := time.Now()
	if call.Interrupt() == nil {
		endAt = endAt.Add(interruptedIn)
	}
	return &interruption{said.last, endAt}
}

// endCall ends everything in g, the interrupted call's group, once the call's turn has
// ended or endAt has come. It doesn't wait for a turn the call begins after that one, on
// a note it still held say. Until then it does nothing, and nor does it to a call that's
// done: the call still writes what it cost, as its turn ends or as it exits.
func (i interruption) endCall(g proc.Group, said *callOutput) error {
	turnEnded := said.progress.BetweenTurns() || said.last != i.last
	if (!turnEnded || said.progress.Done()) && time.Now().Before(i.endAt) {
		return nil
	}
	return endAll(g)
}

// carryOut does what o asks, and says what it did.
func (d driver) carryOut(o order) (did string, err error) {
	switch o.Do {
	case doStop:
		return d.stop()
	case doRelease:
		did, err = d.release(o.Note)
		return did, notSent(o.Note, err)
	case doNote:
		return d.keepNote(o.Note)
	case doNow:
		return d.noteNow(o.Note)
	case doRound:
		return d.takeRound()
	case doWrapUp:
		return fmt.Sprintf("%s runs no call that can wrap up", d.task.ID()), nil
	case doPause, doQuit:
		return d.endLeftCall(o)
	}
	return "", fail("%s's driver can't do %q", d.task.ID(), o.Do)
}

// takeRound says what comes of the task's new round. There's nothing to do for it here:
// the driver reads the records again after any order it did.
func (d driver) takeRound() (did string, err error) {
	if d.isStopped() {
		return fmt.Sprintf("the task is stopped, so it waits for 'crew release %s'", d.task.ID()), nil
	}
	return "its driver takes it on", nil
}

// stop holds the task at its next call until a release, unless heedOrders has held it
// already, at the call that ran. It ends a call that's still open: one that a dead
// driver left, or that this driver couldn't end. When that call was done, crew takes
// its return first, as any driver would, and holds the call after it. Otherwise the
// return is dropped, and the step is held. stop refuses when no call comes next.
func (d driver) stop() (did string, err error) {
	// This stop stays in the inbox until its reply, and picking up a call heeds the
	// stops there. So the driver looks at no inbox here, in its own copy of d. finish
	// needs none to end what a call left: pickUp has ended that before it.
	d.inbox = nil
	p, err := d.current()
	if err != nil {
		return "", err
	}
	ended := "" // what the reply says of a call it picked up
	if p.open != nil && d.pickUpBeforeStop(p) {
		call := *p.open
		if p, err = d.pickUpNow(p); err != nil {
			return "", fail("%v%s", err, codexMayRun(p.records))
		}
		ended = d.endedNote(call)
		if p.open != nil { // its return waits, not on record yet
			return "", fail("%v%s%s", d.notHeld(p), ended, codexMayRun(p.records))
		}
	}
	stopped, err := d.hold(p)
	if err != nil {
		return "", fail("%v%s%s", err, ended, codexMayRun(p.records))
	}
	at := fmt.Sprintf("%s is stopped at %s", d.task.ID(), stopped.Then.Name())
	endErr := d.endStoppedCall()
	if p, err = d.current(); err != nil {
		return "", err
	}
	ended += d.endedSinceStop(p.records)
	if endErr != nil {
		return "", fail("%s, but no call can start, not even after a release, until crew can end this one: %v%s%s", at, endErr, ended, codexMayRun(p.records))
	}
	return at + ", with no call running." + ended + codexMayRun(p.records), nil
}

// endedSinceStop is what a stop says of the call, and then of the run of Codex, whose
// ends went on record after the move that stopped the task, the newest of its moves.
func (d driver) endedSinceStop(records []Record) string {
	call, codex := "", ""
	for _, r := range slices.Backward(records) {
		if r.Stepped() != nil {
			break
		}
		if end := r.CallEnded(); end != nil {
			call = d.endedNote(recordOf(records, end.Call)) + call
		}
		if end := r.CodexEnded(); end != nil {
			codex = fmt.Sprintf(" The run of Codex that started at %s has ended, with every process in its process group.",
				recordOf(records, end.Run).At.Local().Format(logTime)) + codex
		}
	}
	return call + codex
}

// endLeftCall ends the call the task still has open here, if any: one that a dead driver
// left, or that this driver couldn't end. The task stays at its step, unless the call was
// done: that one makes its move, as reasonToEnd says. o is a pause or an order to quit.
func (d driver) endLeftCall(o order) (did string, err error) {
	if o.Do == doPause {
		if err := d.requirePause(); err != nil {
			return "", err
		}
	}
	d.inbox = nil // the order stays in it until its reply, as for stop
	d.quittingLeftCall = o.Do == doQuit
	p, err := d.current()
	if err != nil {
		return "", err
	}
	if p.open != nil && p.open.Called().Host == d.Host {
		pickUpErr := d.pickUp(p)
		if p, err = d.current(); err != nil {
			return "", err
		}
		if p.open != nil { // pickUp fails whenever it puts no end on record
			return "", pickUpErr
		}
		// The call has ended. What failed is the work on what it returned, which is kept.
		d.noteWait("what the call returned waits for the next driver", pickUpErr)
	}
	return fmt.Sprintf("%s runs no call now.%s", d.task.ID(), codexMayRun(p.records)), nil
}

// pickUpBeforeStop says whether to pick up the call left open at p before the task is
// held. A call that was done is, since pickUp drops what a held task's call returned.
// So is one made on another host, or for a task that has ended: pickUp cuts those
// short either way. A call whose output crew can't read counts as not done.
func (d driver) pickUpBeforeStop(p taskPlace) bool {
	if _, stopped := p.step.(worker.Stopped); stopped {
		return false
	}
	if p.over != nil || p.open.Called().Host != d.Host {
		return true
	}
	return d.isDone(d.specToRead(p.records, *p.open), &callOutput{})
}

// pickUpNow picks up the call left open at p, as any driver would, and gives back
// where the task is then. A wait is no failure: it comes only once everything the
// call started has ended, and goes in waitsOn.
func (d *driver) pickUpNow(p taskPlace) (taskPlace, error) {
	err := d.pickUp(p)
	if w, waits := onlyWaits(err); waits {
		d.waitsOn = w.on
		d.keepStepTry(w)
	} else if err != nil {
		return p, fail("%s isn't held, and the next driver tries again: %v", d.task.ID(), err)
	}
	return d.current()
}

// endStoppedCall ends the call that a stopped task still has open, if it has one.
// The task has to be at Stopped already: that's what has pickUp drop what the call
// returned (reasonToEnd), rather than take it.
func (d driver) endStoppedCall() error {
	p, err := d.current()
	if err != nil || p.open == nil {
		return err
	}
	return d.pickUp(p)
}

// endedNote is what a stop says of a call that has ended.
func (d driver) endedNote(call Record) string {
	if host := call.Called().Host; host != d.Host {
		return fmt.Sprintf(" Its call %s was made on %s, where crew can't end what it started.", call.ID, host)
	}
	return fmt.Sprintf(" Its call %s has ended, with everything it started. %s", call.ID, cantSeeDaemons)
}

// cantSeeDaemons is what a stop can't promise.
const cantSeeDaemons = "crew can't see work handed to a daemon, a 'docker run' container say."

// codexMayRun is what a stop says of the runs of Codex, in the review the task is
// at, whose driver died before it recorded their end. No run of this driver's own is
// under way when it answers.
func codexMayRun(records []Record) string {
	var said strings.Builder
	for _, run := range codexRunsHere(records) {
		if run.Open() {
			fmt.Fprintf(&said, " The run of Codex that started at %s has no end on record: it may still run, and crew can't end it.", run.At.Local().Format(logTime))
		}
	}
	return said.String()
}

// hold moves the task at p to Stopped, unless it's there already, and gives back
// where that leaves it. It refuses when no call comes next. also is what else the move
// puts on record.
func (d driver) hold(p taskPlace, also ...Payload) (worker.Stopped, error) {
	if err := d.refuseEnded(p); err != nil {
		return worker.Stopped{}, err
	}
	if stopped, already := p.step.(worker.Stopped); already {
		return stopped, nil
	}
	step, calls := p.step.(worker.Caller)
	if !calls || p.returnWaits() {
		return worker.Stopped{}, d.notHeld(p)
	}
	// With no driver running, nothing has made sure of it yet, and the move names the
	// branch's head.
	if err := d.needWorktree(); err != nil {
		return worker.Stopped{}, fail("%s isn't held: it's at %s, and crew couldn't make its worktree: %v. The next driver goes on from there.", d.task.ID(), step.Name(), err)
	}
	stopped := worker.Stop(step)
	head, err := branchHead(d.task)
	if err == nil {
		err = d.writeMove(head, step, stepMove{moveStop, stopped}, "", adding(also))
	}
	if err != nil {
		return worker.Stopped{}, fail("%s isn't held: it goes on from %s, since crew couldn't record the stop: %v", d.task.ID(), step.Name(), err)
	}
	return stopped, nil
}

// notHeld refuses a stop of the task at p, where no call comes next: crew has a step
// of its own to do, or work on what a call returned, or the task waits on someone.
func (d driver) notHeld(p taskPlace) error {
	waits := ""
	if d.waitsOn != "" {
		waits = ", and waits on " + d.waitsOn
	}
	return fail("%s isn't held: it's at %s, with no call to hold%s. The next driver goes on from there.", d.task.ID(), p.step.Name(), waits)
}

// refuseEnded refuses to stop or release a task that has ended, or to take a note for it.
func (d driver) refuseEnded(p taskPlace) error {
	if p.over != nil {
		return fail("%s has ended: %s.", d.task.ID(), p.over.why)
	}
	if _, ongoing := p.step.(worker.Ongoing); !ongoing {
		return fail("%s has ended: it's at %s.", d.task.ID(), p.step.Name())
	}
	return nil
}

// release goes on from where a stop held the task, with note for its worker unless
// that's "". It refuses while something the stopped call started still runs.
func (d driver) release(note string) (did string, err error) {
	p, err := d.current()
	if err != nil {
		return "", err
	}
	if err := d.refuseEnded(p); err != nil {
		return "", err
	}
	stopped, ok := p.step.(worker.Stopped)
	if !ok {
		return "", fail("%s isn't stopped: it's at %s", d.task.ID(), p.step.Name())
	}
	if err := d.endStoppedCall(); err != nil {
		return "", fail("%s isn't released: %v", d.task.ID(), err)
	}
	// A stopped task may have no worktree here: the driver makes one only to push its
	// commits or settle a restack.
	if err := d.needWorktree(); err != nil {
		return "", fail("%s isn't released, since crew couldn't make its worktree: %v", d.task.ID(), err)
	}
	if err := d.ownMove(stopped, stepMove{moveReleased, stopped.Released()}, "", waitingNote(note)...); err != nil {
		return "", err
	}
	did = fmt.Sprintf("%s is released, and goes on at %s", d.task.ID(), stopped.Then.Name())
	if p, err = d.current(); err != nil {
		return did, nil
	}
	return did + notesAtRelease(p), nil
}
