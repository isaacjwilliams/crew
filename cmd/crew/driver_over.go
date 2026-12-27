package main

// What the driver does once the task is over (plans/worker-state-machine.md,
// "Stops partway"): the user merged its PR or abandoned it, whatever step it's
// in. crew records that without the driver lock, so it can come at any time.

import (
	"errors"
	"slices"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A taskEnd is how the user ended a task: the status that gives it, the last move
// that makes, and why any call it had was cut short.
type taskEnd struct {
	status Status
	why    string
	next   stepMove
}

// endOfTask is how the user ended the task with these records, or nil while
// it's neither merged nor abandoned.
func endOfTask(records []Record) *taskEnd {
	status, ok := newest(records, func(r Record) bool { return r.StatusChanged() != nil })
	if !ok {
		return nil
	}
	return endBy(status.StatusChanged().To)
}

// endSince is the last end the user gave the task after the record r, whether or
// not they've taken it back since, or nil when they gave none.
func endSince(records []Record, r Record) *taskEnd {
	at := slices.IndexFunc(records, func(o Record) bool { return o.ID == r.ID })
	end, ok := newest(records[at+1:], func(o Record) bool {
		status := o.StatusChanged()
		return status != nil && endBy(status.To) != nil
	})
	if !ok {
		return nil
	}
	return endBy(end.StatusChanged().To)
}

// endBy is how a task ends when its status is set to s, or nil when s doesn't
// end it.
func endBy(s Status) *taskEnd {
	switch s {
	case Merged:
		return &taskEnd{Merged, "the task was merged", stepMove{"Merged", worker.Delivered{}}}
	case Abandoned:
		return &taskEnd{Abandoned, "the task was abandoned", stepMove{"Abandon", worker.Abandoned{}}}
	}
	return nil
}

// overNow is endOfTask from the records as they are now, for work that began
// before the task was over.
func (d driver) overNow() (*taskEnd, error) {
	records, err := d.task.Records()
	if err != nil {
		return nil, err
	}
	return endOfTask(records), nil
}

// endChanged says what became of p's step when the user has ended the task since p
// was read, whether or not they've taken that back. It's empty when they haven't,
// or crew can't tell.
func (d driver) endChanged(p taskPlace) string {
	records, err := d.task.Records()
	if err != nil || endSince(records, p.records[len(p.records)-1]) == nil {
		return ""
	}
	if over := endOfTask(records); over != nil {
		return "was left, since " + over.why
	}
	return "goes on, since the user took the abandon back"
}

// lastMove makes the move that ends the task. When the user has taken their
// abandon back by now, it makes none, and drive's next pass carries on with the
// step. It looks with the ledger lock held, as crew set writes the undo, so the
// two never pass each other.
func (d driver) lastMove(p taskPlace) error {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return err
	}
	over, err := d.overNow()
	if err != nil || over == nil {
		return err
	}
	// This move does without a head crew can't read: crew cleanup may have removed the
	// worktree and the branch by now.
	head, _ := branchHead(d.task)
	return d.ownMoveAt(head, p.step, over.next, "", nil)
}

// refuseIfOver fails once the task is over. drive then looks at the task again,
// ends any call it still has, and makes its last move.
func (d driver) refuseIfOver() error {
	over, err := d.overNow()
	if err == nil && over != nil {
		err = errors.New(over.why)
	}
	return err
}

// endIfOver ends everything in g, the group of a call that runs, once the task
// is over. run asks it as long as the call runs, since a call that has just
// started may join its group late. While crew can't read whether the task is
// over, the call works on: finish fails on that once the call has exited.
func (d driver) endIfOver(g proc.Group) error {
	if over, err := d.overNow(); err != nil || over == nil {
		return nil
	}
	return endAll(g)
}
