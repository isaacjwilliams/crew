package main

import (
	"bytes"
	"errors"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// The moves out of HandingOver that say more than where the task goes. Each
// refusal's name starts with movesRefused, and no other step's move does.
const (
	moveHandedOver = "HandedOver"
	movesRefused   = "Refused"
)

// handOver is HandingOver's work, which makes no call: crew hand-over's checks,
// then the task's whole PR body written from the records. The task moves to
// WithUser, or to the step that settles what the checks refused. The base check
// comes first, so origin has the branch by now, and the PR targets its base.
//
// GitHub can be slow to take a body, so crew writes it without the ledger lock,
// then checks again. It hands the task over only once a check passes with the
// body it wrote last still the one the records give.
func (d driver) handOver(step worker.HandingOver) error {
	if err := d.evidenceOnOrigin(); err != nil {
		return err
	}
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	// The worktree lock keeps any other command from editing the PR meanwhile.
	held, err := d.worktreeLock(p, d.task)
	if err != nil {
		return err
	}
	defer held.Close()
	var written prBodyEdit // none yet, which is also what a task with no PR needs
	for {
		edit, left, err := d.leaveHandingOver(p, step, written)
		if err != nil || left {
			return err
		}
		var said bytes.Buffer
		if err := p.editPRBody(edit.url, edit.body, &said); err != nil {
			return waitOn(said.Bytes(), err)
		}
		written = edit
	}
}

// leaveHandingOver checks the task under the ledger lock, and makes the move
// that leads to. When the PR's body has to be written first, since written
// isn't what the records give now, it moves nothing and returns that body.
func (d driver) leaveHandingOver(p *Project, step worker.HandingOver, written prBodyEdit) (edit prBodyEdit, left bool, err error) {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return prBodyEdit{}, false, err
	}
	err = d.checkReadyForUser(p, d.task)
	if err == nil && d.task.PR() != "" {
		edit, err = prBodyFor(p, d.task)
	}
	if refused, ok := errors.AsType[handOverRefusal](err); ok {
		return prBodyEdit{}, true, d.ownMove(step, refused.next, refused.Error())
	}
	if err != nil || edit != written {
		return edit, false, err
	}
	return prBodyEdit{}, true, d.ownMove(step, stepMove{moveHandedOver, step.HandedOver()}, "")
}
