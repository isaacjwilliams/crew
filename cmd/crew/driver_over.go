package main

// What the driver does once the task is over (plans/worker-state-machine.md,
// "Stops partway"): the user merged its PR or abandoned it, whatever step it's
// in. crew records that without the driver lock, so it can come at any time.

import (
	"errors"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// The moves that end a task: the last ones of a task merged or abandoned, and of
// a spike whose report its reader is through with.
const (
	moveMerged    = "Merged"
	moveAbandon   = "Abandon"
	moveDismissed = "Dismissed"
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
	switch status.StatusChanged().To {
	case Merged:
		return &taskEnd{Merged, "the task was merged", stepMove{moveMerged, worker.Delivered{}}}
	case Abandoned:
		return &taskEnd{Abandoned, "the task was abandoned", stepMove{moveAbandon, worker.Abandoned{}}}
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
