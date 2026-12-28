package main

// How a pause, and a machine that stops running the crew, end the calls of the tasks
// that drivers run: they order each driver to (steer), wait until it has exited, and end
// a call whose driver had died. crew pause does it for the projects it pauses, and a
// stand-down and crew host down for every task here.

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// driverEndsWithin is how long a driver has to carry out an order to wrap up, pause or
// quit, and then as long again to exit after the last two. It pushes the task's branch on
// its way out. Tests shorten it.
var driverEndsWithin = 2 * time.Minute

// tasksAtWork are the projects' tasks with something of theirs running on this machine: a
// driver, or a call that a dead one left with no end on record. Its error names the tasks
// crew can't tell that of, and it still gives the others.
func (c *Crew) tasksAtWork(projects []string) (atWork []Task, err error) {
	for _, project := range projects {
		for _, t := range c.tasks(project) {
			if !t.stepStatus().driven {
				continue
			}
			runs, cantTell := c.atWork(t)
			if cantTell != nil {
				err = errors.Join(err, fail("crew can't tell whether a call of %s runs: %v", t.ID(), cantTell))
			}
			if runs {
				atWork = append(atWork, t)
			}
		}
	}
	return atWork, err
}

func (c *Crew) atWork(t Task) (bool, error) {
	if runs, err := c.driverRuns(t); runs || err != nil {
		return runs, err
	}
	records, err := t.Records()
	if err != nil {
		return false, err
	}
	call, end := lastCall(records)
	return call != nil && end == nil && call.Called().Host == c.Host, nil
}

// driverRuns says whether a driver of t runs. It holds the driver lock for a moment, and a
// driver that starts just then exits, so ask only while none is to start.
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

// waitForDriver waits up to within for t's driver to exit, or until callOff says to wait
// no more, and says whether the driver has exited.
func (c *Crew) waitForDriver(t Task, within time.Duration, callOff func() bool) (exited bool, err error) {
	for deadline := time.Now().Add(within); ; time.Sleep(readEvery) {
		runs, err := c.driverRuns(t)
		if err != nil {
			return false, err
		}
		if !runs {
			return true, nil
		}
		if callOff() || time.Now().After(deadline) {
			return false, nil
		}
	}
}

// endCalls runs end for each of the tasks, all at once, and returns once they're all done.
// end gets a Crew that takes the ledger lock beside the others, and the task's project and
// agent. Its error has to name the task.
func (c *Crew) endCalls(tasks []Task, end func(beside *Crew, p *Project, t Task, a agent.Agent) error) error {
	failed := make([]error, len(tasks))
	var ending sync.WaitGroup
	for i, t := range tasks {
		p, err := c.ledgerProject(t.Project())
		var a agent.Agent
		if err == nil {
			a, err = c.driverAgent(p)
		}
		if err != nil {
			failed[i] = fail("crew can't end %s's call: %v", t.ID(), err)
			continue
		}
		ending.Go(func() { failed[i] = end(c.withOwnLock(), p, t, a) })
	}
	ending.Wait()
	return errors.Join(failed...)
}

// endCall gives t the order do, a pause or a quit, which ends its call, and waits for its
// driver to exit, or until callOff says to wait no more.
func (c *Crew) endCall(t Task, a agent.Agent, do string, callOff func() bool) error {
	did, err := c.steer(t, a, order{Do: do})
	if err != nil {
		return err
	}
	fmt.Println(did)
	exited, err := c.waitForDriver(t, driverEndsWithin, callOff)
	if err == nil && !exited && !callOff() {
		err = fail("%s's driver hasn't exited, %s after it ended its call", t.ID(), plainDuration(driverEndsWithin))
	}
	return err
}

// pauseCalls ends the calls of the projects, which have just been paused, and returns once
// their drivers have exited. A call is told to wrap up first, and has up to wrapUp for it,
// unless that's 0. A task whose project is resumed meanwhile goes on.
func (c *Crew) pauseCalls(projects []*Project, wrapUp time.Duration) error {
	var names []string
	for _, p := range projects {
		names = append(names, p.Name)
	}
	// The pause keeps any other call from starting, so these are all there will be.
	tasks, cantTell := c.tasksAtWork(names)
	if len(tasks) > 0 && wrapUp > 0 {
		fmt.Printf("waiting up to %s for the calls of %d task(s) to wrap up: %s\n", plainDuration(wrapUp), len(tasks), taskIDs(tasks))
	}
	return errors.Join(cantTell, c.endCalls(tasks, func(c *Crew, p *Project, t Task, a agent.Agent) error {
		resumed := func() bool { return !p.Paused() }
		if wrapUp > 0 {
			until := time.Now().Add(wrapUp)
			if _, err := c.steer(t, a, order{Do: doWrapUp}); err != nil {
				warn("%v", err) // it still has the time to end its turn by itself
			}
			if _, err := c.waitForDriver(t, time.Until(until), resumed); err != nil {
				return err
			}
		}
		if !resumed() {
			// The driver refuses to end a call for a pause that's over.
			if err := c.endCall(t, a, doPause, resumed); !resumed() {
				return err
			}
		}
		fmt.Printf("%s was resumed; %s goes on\n", p.Name, t.ID())
		return nil
	}))
}

// quitDrivers has every driver on this machine end its call and exit, and ends the calls
// that dead ones left. It fails, naming the task, if one doesn't.
func (c *Crew) quitDrivers() error {
	tasks, cantTell := c.tasksAtWork(c.projects(""))
	return errors.Join(cantTell, c.endCalls(tasks, func(c *Crew, _ *Project, t Task, a agent.Agent) error {
		return c.endCall(t, a, doQuit, func() bool { return false })
	}))
}

// refuseAtWork fails if a driver or a call runs on this machine, for any task. Ask it with
// the ledger lock held, before giving up the lease: no call can start until that's gone.
func (c *Crew) refuseAtWork() error {
	tasks, err := c.tasksAtWork(c.projects(""))
	if len(tasks) > 0 {
		return fail("crew started work again meanwhile: %s", taskIDs(tasks))
	}
	return err
}

func taskIDs(tasks []Task) string {
	var ids []string
	for _, t := range tasks {
		ids = append(ids, t.ID())
	}
	return strings.Join(ids, ", ")
}
