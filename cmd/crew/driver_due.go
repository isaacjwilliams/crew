package main

// What a driver does next for its task, and which tasks crew tick starts one for: each
// whose driver has something to do now. A driver is a process that syncs with origin, so
// none starts for a task that only waits.

import (
	"errors"
	"fmt"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// driverWork is what a driver does next for its task (nextWork).
type driverWork struct {
	kind workKind
	// move is the move that moveToBase or makeMove makes, and why the reason to record with
	// it, if any.
	move *stepMove
	why  string
	// baseWait is why the task's move to its base waits, when it does. The driver goes on
	// without it.
	baseWait error
}

type workKind int

const (
	nothingNext   workKind = iota
	pickUpCall             // end the call another driver left open, or take its return
	endTask                // make the last move of a task that was merged or abandoned
	settleRestack          // settle a restack crew was stopped in
	recordBase             // record what git shows of the branch and its base
	moveToBase             // take a task that's with the user to where its base went
	makeMove               // make any other move that takes no call
	workStep               // do the work of the step the task is at, or start its call
)

// nextWork is what the driver does next with the task at at. The driver carries it out
// (advance), and crew tick starts a driver by it (driverDue). It asks GitHub nothing and
// writes nothing.
func (d driver) nextWork(p *Project, idx Branches, at taskPlace) (driverWork, error) {
	_, ongoing := at.step.(worker.Ongoing)
	_, restacking := openRestack(at.records)
	switch {
	case at.open != nil:
		return driverWork{kind: pickUpCall}, nil
	// Before a restack is settled: the branch of a task that's over is no longer crew's
	// to move.
	case ongoing && at.over != nil:
		return driverWork{kind: endTask}, nil
	// Before anything the step does: its call starts in the worktree the restack left,
	// and crew's own moves read the branch.
	case ongoing && restacking:
		return driverWork{kind: settleRestack}, nil
	}
	var baseWait error
	// The base before any round, so a round's work starts from where the branch belongs.
	if s, ok := at.step.(worker.WithUser); ok && d.task.Status().InFlight() {
		given := idx.givenBase(d.task, at.records, p.Repo())
		// The move goes by what's on record. Someone may have moved the branch to its base
		// by hand, say: its PR can follow it then.
		if idx.baseUnrecorded(d.task, given, p.Repo()) {
			return driverWork{kind: recordBase}, nil
		}
		move, why, err := d.baseMove(p, idx, at.records, s, given)
		if _, waits := onlyWaits(err); waits {
			baseWait = err
		} else if err != nil || move != nil {
			return driverWork{kind: moveToBase, move: move, why: why}, err
		}
	}
	// Before the check for a resting step: one that waits on a question rests only until
	// it's answered.
	move, err := d.crewsMove(at)
	if err != nil {
		return driverWork{}, err
	}
	next := driverWork{kind: workStep, baseWait: baseWait}
	if move != nil {
		next.kind, next.move = makeMove, move
	} else if _, rests := at.step.(worker.Resting); rests {
		next.kind = nothingNext
	}
	return next, nil
}

// tickDriver starts t's driver if it has something to do (driverDue) and none runs. It
// doesn't wait for the driver.
func (c *Crew) tickDriver(p *Project, idx Branches, t Task) {
	if !t.stepStatus().driven || !c.driverDue(p, idx, t) {
		return
	}
	// When crew can't tell, it starts one: the driver fails on the same error, and drive.log
	// says why.
	if runs, _ := c.driverRuns(t); runs {
		return
	}
	if c.startDriver(t) {
		fmt.Printf("%s: its driver started\n", t.ID())
	}
}

// driverRuns says whether a driver of t runs. It holds the driver lock while it looks, and
// a driver that starts in that moment exits without a step. So start one only after asking,
// or leave it to the next tick.
func (c *Crew) driverRuns(t Task) (bool, error) {
	held, err := c.driverLock(t)
	if errors.Is(err, errLocked) {
		return true, nil
	}
	if err == nil {
		held.Close()
	}
	return false, err
}

// driverDue says whether a driver of t, a driven task, has something to do: work that
// nothing holds back (nextWork, heldBack), or commits to push, which nothing holds. One
// that would fail is due, as when the task's old session is still mid-turn
// (closeOldSession): drive.log then says why. But one that can't read the place of a task
// that's over has nothing left to do: crew cleanup needs no driver for it.
func (c *Crew) driverDue(p *Project, idx Branches, t Task) bool {
	d := driver{Crew: c, task: t}
	at, err := d.current()
	if err != nil {
		return !t.Status().Finished()
	}
	if d.hasWorkToPush(p, at) {
		return true
	}
	next, err := d.nextWork(p, idx, at)
	if err != nil {
		return stoppedOrPaused(p, at) == nil
	}
	_, held := onlyWaits(d.heldBack(p, at, next))
	return next.kind != nothingNext && !held
}

// heldBack is the wait for what holds next back, or the error that keeps crew from
// telling. It's nil when nothing does.
//
// Nothing holds picking up an open call, or the last move of a task that's over. A stop
// and a pause hold everything else. A usage limit holds what leads to a call, and a
// return kept from one: the move that takes it leads to the next call.
func (d driver) heldBack(p *Project, at taskPlace, next driverWork) error {
	switch next.kind {
	case nothingNext, pickUpCall, endTask:
		return nil
	}
	if held := stoppedOrPaused(p, at); held != nil {
		return held
	}
	if next.leadsToCall(at) {
		return d.heldByLimit(p.Name)
	}
	return nil
}

// stoppedOrPaused is the wait for a stop of the task at at, or for a pause of its
// project p. It's nil when there's neither.
func stoppedOrPaused(p *Project, at taskPlace) error {
	if _, stopped := at.step.(worker.Stopped); stopped {
		return wait{"crew release", "the task is stopped"}
	}
	if err := refuseIfPaused(p); err != nil {
		return wait{"crew resume", err.Error()}
	}
	return nil
}

// leadsToCall says whether the work ends at a step that makes a call, whether that call
// is still to make or its return was kept.
func (w driverWork) leadsToCall(at taskPlace) bool {
	step := at.step
	switch w.kind {
	case moveToBase, makeMove:
		step = w.move.to
	case workStep:
	default:
		return false
	}
	_, calls := step.(worker.Caller)
	return calls
}
