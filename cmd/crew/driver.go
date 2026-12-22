package main

// The driver takes a task through the steps of the worker's machine (package
// worker), one after another, until the task waits on someone. It makes every
// move: a step's call only returns what the move is decided from. No command
// starts it yet: plans/worker-state-machine.md says when one will.

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A driver runs one task. It holds the task's driver lock throughout, and the
// ledger lock only while it writes (write).
type driver struct {
	*Crew
	task   Task
	agent  agent.Agent
	prompt func(worker.Caller) string // what a step's call is asked to do
}

// drive runs t's steps until t waits on someone or has ended, a step's work
// waits on origin or GitHub, or no call may start. It first picks up a call that
// a driver before it left. A call that's refused, fails or dies runs again, up
// to maxTries. One that couldn't resume its session runs again too, and doesn't
// count. The driver fails when a call ends any other way with no move, when it
// can't end what a call started, and when it can't record what it did. A wait is
// no failure: it goes in drive.log, and the next driver tries again.
func (c *Crew) drive(t Task, a agent.Agent, prompt func(worker.Caller) string) error {
	held, err := c.driverLock(t)
	if err != nil {
		return err
	}
	defer held.Close()
	d := driver{Crew: c, task: t, agent: a, prompt: prompt}
	// Before the first step, so its work starts from what origin has; and on
	// every way out, so no step's work stays only on this machine.
	d.syncWithOrigin()
	defer d.syncWithOrigin()
	for {
		p, err := d.current()
		if err != nil {
			return err
		}
		rests, err := d.advance(p)
		if w, waits := errors.AsType[wait](err); waits {
			d.noteWait(p.step.Name()+" waits on origin or GitHub", w)
			return nil
		}
		if h, held := errors.AsType[heldBack](err); held {
			d.noteWait(p.step.Name()+"'s call waits", h)
			return nil
		}
		if err != nil || rests {
			return err
		}
	}
}

// advance does what the task's place calls for: it picks up a call another
// driver left, ends a task that's over, makes crew's own move, takes a kept
// return or runs the step's call. rests is whether there's nothing to do there.
func (d driver) advance(p taskPlace) (rests bool, err error) {
	if p.open != nil {
		if err := d.pickUp(p); err != nil {
			return false, err
		}
		d.syncWithOrigin() // with the branch the driver's again
		return false, nil
	}
	if p.over != nil {
		return false, d.ownMove(p.step, p.over.next)
	}
	// Before the check for a resting step: a Blocked one rests only until its
	// question is answered.
	next, err := d.crewsMove(p.step)
	if err != nil {
		return false, err
	}
	if next != nil {
		return false, d.ownMove(p.step, *next)
	}
	if _, rests := p.step.(worker.Resting); rests {
		d.printf("%s is at %s, where crew has nothing to run\n", d.task.ID(), p.step.Name())
		return true, nil
	}
	step, read, err := d.callOf(p.step)
	if err != nil {
		return false, err
	}
	if p.kept != nil {
		return false, d.retake(step, *p.kept, read)
	}
	return false, d.call(p, step, read)
}

// callOf is step as one that makes a call, and how crew reads what it returns.
func (d driver) callOf(step worker.Step) (worker.Caller, reading, error) {
	caller, calls := step.(worker.Caller)
	read := readingOf(step)
	if !calls || read == nil {
		return nil, nil, fail("crew can't run %s's step %s yet", d.task.ID(), step.Name())
	}
	return caller, read, nil
}

// driverLock takes t's driver lock, without waiting: one driver runs a task at
// a time. Close the file to let it go.
func (c *Crew) driverLock(t Task) (*os.File, error) {
	held, err := flock(c.path(".crew-drive-"+t.Project()+"-"+t.ID()+".lock"), 0, time.Sleep)
	if errors.Is(err, errLocked) {
		return nil, notYet("another driver is running %s already", t.ID())
	}
	return held, err
}

// A taskPlace is where the task's records say it is.
type taskPlace struct {
	records []Record // all the task's
	at      Record   // the one that says which step
	step    worker.Step
	// over is set once the user has merged or abandoned the task, until the
	// move that ends it is made.
	over *taskEnd
	// open is the task's newest call while it has no end on record. The driver
	// that made it is gone: this one holds the lock. Something the call started
	// may still run, and no other call can start beside it.
	open *Record
	// kept is the end of the step's call when it returned but its move wasn't
	// made, since its work waited.
	kept *CallEnded
}

// current is the task's place now.
func (d driver) current() (taskPlace, error) {
	records, err := d.task.Records()
	if err != nil {
		return taskPlace{}, fail("%v", err)
	}
	at, ok := newest(records, func(r Record) bool { return r.Stepped() != nil })
	if !ok {
		return taskPlace{}, fail("%s is in no step", d.task.ID())
	}
	p := taskPlace{records: records, at: at}
	last, called := newest(records, func(r Record) bool { return r.Called() != nil })
	end, ended := endOf(records, last.ID)
	switch {
	case called && !ended:
		p.open = &last
	// A call that returned and made its move recorded its end in the move's
	// commit, so a returned end with no move after it was kept: its step's
	// work waited (take).
	case called && last.Called().Step == at.ID && end.CallEnded().Outcome == callReturned:
		p.kept = end.CallEnded()
	}
	p.step, err = at.Stepped().Load()
	if _, ongoing := p.step.(worker.Ongoing); ongoing {
		p.over = endOfTask(records)
	}
	return p, err
}

// A taskEnd is how the user ended a task.
type taskEnd struct {
	end  endReason // how its running call ends
	next stepMove  // the move it makes, from any step
}

// endOfTask is how the user ended the task, by its newest status, or nil while
// it goes on. A PR can merge in a step the machine gives no Merged move, such as
// one that waits on a question: the task is delivered all the same.
func endOfTask(records []Record) *taskEnd {
	status, ok := newest(records, func(r Record) bool { return r.StatusChanged() != nil })
	if !ok {
		return nil
	}
	switch status.StatusChanged().To {
	case Merged:
		return &taskEnd{endReason{callCutShort, "the task was merged", true}, stepMove{"Merged", worker.Delivered{}}}
	case Abandoned:
		return &taskEnd{endReason{callCutShort, "the task was abandoned", true}, stepMove{"Abandon", worker.Abandoned{}}}
	}
	return nil
}

// crewsMove is the move crew makes itself out of step, with no call, or nil
// when it has none to make.
func (d driver) crewsMove(step worker.Step) (*stepMove, error) {
	switch s := step.(type) {
	case worker.CheckingSize:
		next, err := d.checkSize(s)
		return &next, err
	case worker.Blocked:
		return d.answered(s)
	}
	return nil, nil
}

// ownMove records next, the move crew made itself out of step, which makes no
// call, in a commit of its own. A driver stopped before that commit has moved
// nothing, so the next one makes the move again from git and the records.
func (d driver) ownMove(step worker.Step, next stepMove) error {
	err := d.write("from "+step.Name(), func(add func(Payload) Record) error {
		stepped, err := d.stepped(next)
		if err != nil {
			return err
		}
		add(stepped)
		return nil
	})
	if err != nil {
		return fail("%s goes no further: crew couldn't record its move from %s: %v", d.task.ID(), step.Name(), err)
	}
	d.printf("%s: %s, now %s\n", d.task.ID(), next.name, next.to.Name())
	return nil
}

// write records what change adds to the task, and commits it, under the
// ledger lock (record).
func (d driver) write(msg string, change func(add func(Payload) Record) error) error {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return err
	}
	return d.record(msg, change)
}

// record records what change adds to the task, and commits it. Call it with
// the ledger lock held. When it can't, it puts the records back as they were,
// so nothing of them is left to land with another command's commit. It writes
// nothing else: crew decides from records alone, so lines for people come
// after the commit (list).
func (d driver) record(msg string, change func(add func(Payload) Record) error) error {
	records, err := d.task.Records()
	if err != nil {
		return err
	}
	var added []Record
	err = change(func(p Payload) Record {
		r := newRecord("crew drive", append(records, added...))
		r.Payload = p
		added = append(added, r)
		return r
	})
	if err != nil {
		return err
	}
	path := d.task.RecordsPath()
	before, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := d.task.AddRecords(added...); err != nil {
		return err // AddRecords leaves the file as it was
	}
	if err := d.commitWrite(msg); err != nil {
		if putBack := replaceFile(path, before); putBack != nil {
			err = errors.Join(err, fmt.Errorf("crew couldn't put %s back as it was: %w", path, putBack))
		}
		return err
	}
	return nil
}

// commitWrite commits the ledger for one of the driver's writes, which holds
// the ledger lock.
func (d driver) commitWrite(msg string) error {
	msg = "drive " + d.task.ID() + ": " + msg
	head := d.head()
	err := d.commitLedger(msg)
	if err != nil && d.head() != head {
		// git made the commit, then failed: a post-commit hook ran too long, say.
		d.warn("git failed after it committed %q: %v", msg, err)
		return nil
	}
	return err
}

// head is the commit the home's HEAD names, or "" before the first. crew's
// commands commit there only under the ledger lock, which the driver holds
// while it commits, so a HEAD that moved during its commit is that commit.
func (d driver) head() string {
	head, _ := git(d.Home, "rev-parse", "-q", "--verify", "HEAD")
	return head
}
