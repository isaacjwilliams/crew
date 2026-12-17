package main

// The driver takes a task through the steps of the worker's machine (package
// worker), one after another, until the task waits on someone. It makes every
// move: a step's call only returns what the move is decided from. No command
// starts it yet: plans/worker-state-machine.md says when one will.

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"slices"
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

// drive runs t's steps until t waits on someone or has ended. It fails when a
// call makes no move, and when it can't record what it did.
func (c *Crew) drive(t Task, a agent.Agent, prompt func(worker.Caller) string) error {
	held, err := c.driverLock(t)
	if err != nil {
		return err
	}
	defer held.Close()
	d := driver{Crew: c, task: t, agent: a, prompt: prompt}
	for {
		at, step, err := d.current()
		if err != nil {
			return err
		}
		if _, resting := step.(worker.Resting); resting {
			c.printf("%s is at %s, where crew has nothing to run\n", t.ID(), step.Name())
			return nil
		}
		caller, calls := step.(worker.Caller)
		read := readingOf(step)
		if !calls || read == nil {
			return fail("crew can't run %s's step %s yet", t.ID(), step.Name())
		}
		if err := d.call(at, caller, read); err != nil {
			return err
		}
	}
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

// current is the step the task is in, and the record that says so. It refuses
// a task whose last call has no end on record: something that call started may
// still run, and no other call can start beside it.
func (d driver) current() (Record, worker.Step, error) {
	records, err := d.task.Records()
	if err != nil {
		return Record{}, nil, fail("%v", err)
	}
	at, ok := newest(records, func(r Record) bool { return r.Stepped() != nil })
	if !ok {
		return Record{}, nil, fail("%s is in no step", d.task.ID())
	}
	last, called := newest(records, func(r Record) bool { return r.Called() != nil })
	endsLast := func(r Record) bool { e := r.CallEnded(); return e != nil && e.Call == last.ID }
	if called && !slices.ContainsFunc(records, endsLast) {
		return Record{}, nil, fail("%s's call %s has no end on record, and crew can't pick one up yet", d.task.ID(), last.ID)
	}
	step, err := at.Stepped().Load()
	return at, step, err
}

// write makes one change to the task's ledger files and commits it, under the
// ledger lock: the records change adds, and whatever it writes in the task
// file. When it can't, it puts the files back as they were, so nothing of the
// change is left to land with another command's commit.
func (d driver) write(msg string, change func(add func(Payload) Record) error) error {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return err
	}
	before, err := d.readTaskFiles()
	if err != nil {
		return err
	}
	if err := d.apply(change); err != nil {
		return errors.Join(err, d.putBack(before, d.taskPaths()...))
	}
	after, err := d.readTaskFiles()
	if err != nil {
		return errors.Join(err, d.putBack(before, d.taskPaths()...))
	}
	if err := d.commitLedger("drive " + d.task.ID() + ": " + msg); err != nil {
		return errors.Join(err, d.putBackAfterCommit(before, after))
	}
	return nil
}

// apply makes the change to the task's ledger files.
func (d driver) apply(change func(add func(Payload) Record) error) error {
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
	return d.task.AddRecords(added...)
}

// taskFiles are what the task's ledger files held at one moment, by path.
type taskFiles map[string][]byte

// taskPaths are the task's ledger files, which the driver writes: its task file
// and its records file.
func (d driver) taskPaths() []string { return []string{d.task.Path, d.task.RecordsPath()} }

func (d driver) readTaskFiles() (taskFiles, error) {
	files := taskFiles{}
	for _, path := range d.taskPaths() {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		files[path] = b
	}
	return files, nil
}

// putBack writes each of paths back as it was before crew's change.
func (d driver) putBack(before taskFiles, paths ...string) error {
	var errs []error
	for _, path := range paths {
		if err := replaceFile(path, before[path]); err != nil {
			errs = append(errs, notPutBack(path, err))
		}
	}
	return errors.Join(errs...)
}

// putBackAfterCommit puts back each file crew's change wrote to, after a commit
// that failed. The commit may have run for minutes, and someone may have edited
// the task file meanwhile, without the ledger lock: crew leaves a file that no
// longer holds what its change left there as it is, so as not to lose their
// edit, and says so.
func (d driver) putBackAfterCommit(before, after taskFiles) error {
	var errs []error
	var changed []string
	for _, path := range d.taskPaths() {
		switch now, err := os.ReadFile(path); {
		case bytes.Equal(after[path], before[path]):
			// crew's change left it as it was, so there's nothing to put back
		case err != nil:
			errs = append(errs, notPutBack(path, err))
		case !bytes.Equal(now, after[path]):
			errs = append(errs, notPutBack(path, errors.New("someone changed it while crew committed")))
		default:
			changed = append(changed, path)
		}
	}
	return errors.Join(append(errs, d.putBack(before, changed...))...)
}

func notPutBack(path string, why error) error {
	return fmt.Errorf("crew couldn't put %s back as it was: %w", path, why)
}
