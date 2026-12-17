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
	before, err := d.files()
	if err != nil {
		return err
	}
	wrote, err := d.apply(change)
	if err == nil {
		err = d.commitLedger("drive " + d.task.ID() + ": " + msg)
	}
	if err != nil {
		return errors.Join(err, d.putBack(before, wrote))
	}
	return nil
}

// apply makes the change to the task's ledger files, and gives what they hold
// then, or nothing when the change fails.
func (d driver) apply(change func(add func(Payload) Record) error) ([][]byte, error) {
	records, err := d.task.Records()
	if err != nil {
		return nil, err
	}
	var added []Record
	err = change(func(p Payload) Record {
		r := newRecord("crew drive", append(records, added...))
		r.Payload = p
		added = append(added, r)
		return r
	})
	if err == nil {
		err = d.task.AddRecords(added...)
	}
	if err != nil {
		return nil, err
	}
	return d.files()
}

// paths are the task's ledger files, which the driver writes: its task file
// and its records file.
func (d driver) paths() []string { return []string{d.task.Path, d.task.RecordsPath()} }

// files are what each of paths holds now.
func (d driver) files() ([][]byte, error) {
	var files [][]byte
	for _, path := range d.paths() {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		files = append(files, b)
	}
	return files, nil
}

// putBack writes each of paths back as it was (before). With no wrote, the
// change failed before the commit, and nothing but crew has touched the files
// since. With it, the commit failed, and someone may have edited the task file
// meanwhile, without the ledger lock: a file that no longer holds what crew
// wrote to it crew leaves as it is, so as not to lose their change, and says so.
func (d driver) putBack(before, wrote [][]byte) error {
	var errs []error
	for i, path := range d.paths() {
		var err error
		if wrote != nil {
			if bytes.Equal(wrote[i], before[i]) {
				continue // crew didn't change it
			}
			var now []byte
			now, err = os.ReadFile(path)
			if err == nil && !bytes.Equal(now, wrote[i]) {
				err = errors.New("someone changed it while crew committed")
			}
		}
		if err == nil {
			err = replaceFile(path, before[i])
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("crew couldn't put %s back as it was: %w", path, err))
		}
	}
	return errors.Join(errs...)
}
