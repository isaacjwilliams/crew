package main

// What the driver does once the task is over (plans/worker-state-machine.md,
// "Stops partway"): the user merged its PR or abandoned it, whatever step it's
// in. crew records that without the driver lock, so it can come at any time.

import (
	"errors"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A taskEnd is how the user ended a task: the last move that makes, and why any
// call it had was cut short.
type taskEnd struct {
	why  string
	next stepMove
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
		return &taskEnd{"the task was merged", stepMove{"Merged", worker.Delivered{}}}
	case Abandoned:
		return &taskEnd{"the task was abandoned", stepMove{"Abandon", worker.Abandoned{}}}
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

// refuseIfOver fails once the task is over. mayCall, stepped and pushCommit ask
// it, so no call, push or move but the last follows a merge or an abandon. drive
// then looks at the task again, and makes its last move.
func (d driver) refuseIfOver() error {
	over, err := d.overNow()
	if err == nil && over != nil {
		err = errors.New(over.why)
	}
	return err
}

// overEvery is how often the driver checks, while its call runs, whether the
// task is over. Tests shorten it.
var overEvery = time.Second

// endCallOnceOver ends everything in g, the group of a call that runs, once the task
// is over. It goes on until stop, which returns once nothing more is being
// ended: a call that has just started may join its group late. What it can't
// read or end is left to finish, which fails on it once the call has exited.
func (d driver) endCallOnceOver(g proc.Group) (stop func()) {
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-quit:
				return
			case <-time.After(overEvery):
			}
			if over, err := d.overNow(); err == nil && over != nil {
				endAll(g)
			}
		}
	}()
	return func() { close(quit); <-done }
}
