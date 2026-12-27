package main

// Which tasks crew tick starts a driver for: each one whose driver would make a move
// now. A driver is a process that syncs with origin, so none starts for a task that
// only waits.

import (
	"errors"
	"fmt"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// tickDriver starts t's driver if it has something to do (driverDue) and none runs, and
// says whether it did. It doesn't wait for the driver.
func (c *Crew) tickDriver(p *Project, idx Branches, t Task) (started bool) {
	if !t.stepStatus().driven || !c.driverDue(p, idx, t) {
		return false
	}
	// This holds the lock for a moment, and a driver that starts just then exits. So once
	// the lock was free, there's always one to start. On any other error, the driver fails
	// too, and drive.log says why.
	lock, err := c.driverLock(t)
	if errors.Is(err, errLocked) {
		return false
	}
	if err == nil {
		lock.Close()
	}
	if !c.startDriver(t) {
		return false
	}
	fmt.Printf("%s: its driver started\n", t.ID())
	return true
}

// driverDue says whether t, a driven task, has a move for its driver to make that
// nothing holds back. It goes by the records, the ledger and git here, asks GitHub
// nothing and writes nothing. A driver that would fail is due: drive.log then says why.
//
// It follows driver.advance, so a move added there needs its like here. What advance does
// on the way to a step's call, such as making a missing worktree, needs none: the call
// makes the task due.
//
// A pause holds every move but two: ending or picking up a call that's open, and the last
// move of a task that's over. A stop holds the same, and a usage limit only what leads to
// a call.
func (c *Crew) driverDue(p *Project, idx Branches, t Task) bool {
	d := driver{Crew: c, task: t}
	at, err := d.current()
	if err != nil {
		return true
	}
	_, ongoing := at.step.(worker.Ongoing)
	_, stopped := at.step.(worker.Stopped)
	_, restacking := openRestack(at.records)
	switch {
	case at.open != nil, ongoing && at.over != nil:
		return true
	case !ongoing, stopped, p.Paused():
		return false
	case restacking: // crew was stopped in it, and nothing goes on until it's settled
		return true
	case d.hasBaseToRecord(p, idx, at):
		return true
	}
	next, err := d.nextStep(p, idx, at)
	if err != nil {
		return true
	}
	if _, calls := next.(worker.Caller); !calls || at.returnWaits() {
		return next != nil
	}
	_, held := onlyWaits(c.heldByLimit(p.Name))
	return !held
}

// nextStep is the step a driver would work on from the task's place: the one it's at, or
// the one that what it waited for leads to. It's nil while the task still waits.
func (d driver) nextStep(p *Project, idx Branches, at taskPlace) (worker.Step, error) {
	var next *stepMove
	var err error
	switch s := at.step.(type) {
	case worker.SizeQuestion:
		next = choiceMove(at.records, s)
	case worker.Blocked, worker.BaseQuestion:
		next, err = d.crewsMove(at)
	case worker.WithUser:
		// The base before any round, as in advance.
		next, _, err = d.baseMove(p, idx, at.records, s, idx.givenBase(d.task, at.records, p.Repo()))
		if _, waits := onlyWaits(err); waits || err == nil && next == nil {
			next, err = d.crewsMove(at)
		}
	case worker.Resting:
	default:
		return s, nil
	}
	if next == nil {
		return nil, err
	}
	return next.to, nil
}

// hasBaseToRecord says whether the task is with the user and its branch turns out to be on
// its base, which its driver has yet to record (settleGivenBase).
func (d driver) hasBaseToRecord(p *Project, idx Branches, at taskPlace) bool {
	if !at.withUser() {
		return false
	}
	_, found := idx.foundOnBase(d.task, idx.givenBase(d.task, at.records, p.Repo()), p.Repo())
	return found
}
