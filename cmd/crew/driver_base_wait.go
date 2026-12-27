package main

// What crew tick says of a task that's with the user and can't move to its base by
// itself: why, for the leads to hear.

import (
	"fmt"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// tickBaseWait says why the move of t, a driven task that's with the user, to its base
// waits, if it does (baseWait). The driver says so only in drive.log, and none starts for
// a task that waits.
func (c *Crew) tickBaseWait(p *Project, idx Branches, t Task, news *tickNews) {
	if !t.stepStatus().driven {
		return
	}
	if why := (driver{Crew: c, task: t}).baseWait(p, idx); why != nil {
		news.heldBack(p.Name, "%s: the move to its base waits: %v", t.ID(), why)
	}
}

// baseWait is why the task, when it's with the user, can't move to its base by itself. It's
// nil when the move can go now, or there's none to make. A move that only a pause holds
// back waits for the pause.
func (d driver) baseWait(p *Project, idx Branches) error {
	if !d.task.Status().InFlight() {
		return nil
	}
	at, err := d.current()
	if err != nil {
		return nil // its driver fails on it, and drive.log says why
	}
	if !at.withUser() {
		return nil // its steps check its base
	}
	next, _ := d.nextWork(p, idx, at) // a move it fails to work out is due all the same
	if !p.Paused() {
		return next.baseWait // its driver makes a move that's due, or records first
	}
	due, why := next.kind == moveToBase, next.baseWait
	if next.kind == recordBase {
		due, why = d.moveOnceRecorded(p, idx, at)
	}
	if due {
		return fmt.Errorf("%s is paused", p.Name)
	}
	return why
}

// moveOnceRecorded says whether a move to its base will be due, or why it will wait, once
// what git shows of the task's branch and base is recorded (recordBase). A pause holds
// back that record too, so this works it out without writing it: it has to agree with what
// settleGivenBase records, and with what baseMove makes of that.
func (d driver) moveOnceRecorded(p *Project, idx Branches, at taskPlace) (due bool, why error) {
	t, repo, step := d.task, p.Repo(), at.step.(worker.WithUser)
	given := idx.givenBase(t, at.records, repo)
	start, found := idx.foundOnBase(t, given, repo)
	_, stacked := idx.liveParent(t)
	behind := stacked && !isAncestor(repo, idx.restackTarget(t, repo), "refs/heads/"+t.Branch())
	if start != "" && !behind {
		// The record is that the task's own commits start at start, a commit of its base.
		// So only its PR can be off the base, and nothing keeps it from following
		// (prCanFollow).
		retarget := step.BaseChanged(idx.effectiveBase(t))
		return idx.prOffBase(t) && !wasLastBaseMove(at.records, retarget), nil
	}
	if found {
		given = nil // the branch follows this base from then on, as it follows any parent
	}
	move, _, err := d.baseMove(p, idx, at.records, step, given)
	if _, waits := onlyWaits(err); waits {
		return false, err
	}
	return err != nil || move != nil, nil
}
