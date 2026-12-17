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
	"path/filepath"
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
// ledger lock. When it can't, it puts back what the change wrote, so nothing of
// it is left to land with another command's commit. A change writes its files
// through edit: write puts back no other.
func (d driver) write(msg string, change func(*ledgerChange) error) error {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return err
	}
	records, err := d.task.Records()
	if err != nil {
		return err
	}
	c := &ledgerChange{records: records}
	err = change(c)
	if err == nil {
		err = c.edit(d.task.RecordsPath(), func(lines []byte) ([]byte, error) { return appendRecords(lines, c.added...) })
	}
	if err == nil {
		err = d.commitLedger("drive " + d.task.ID() + ": " + msg)
	}
	if err != nil {
		return errors.Join(err, d.putBack(c.wrote))
	}
	return nil
}

// A ledgerChange is one of the driver's writes as it's made: the records it
// adds, and each file it has written so far.
type ledgerChange struct {
	records []Record // the task's records, the ones added included
	added   []Record
	wrote   []fileWrite
}

// A fileWrite is what a file held before the change wrote to it, and what the
// change left there.
type fileWrite struct {
	path          string
	before, after []byte
}

// add adds a record of p to the change.
func (c *ledgerChange) add(p Payload) Record {
	r := newRecord("crew drive", c.records)
	r.Payload = p
	c.records = append(c.records, r)
	c.added = append(c.added, r)
	return r
}

// edit writes to path what change makes of the file's text. It keeps the text
// from before and what it wrote, so the put-back knows exactly what was crew's.
func (c *ledgerChange) edit(path string, change func([]byte) ([]byte, error)) error {
	before, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	after, err := change(before)
	if err == nil {
		err = replaceFile(path, after) // which leaves the file as it was when it fails
	}
	if err != nil {
		return err
	}
	c.wrote = append(c.wrote, fileWrite{path, before, after})
	return nil
}

// putBack writes each file back as it was before the change wrote to it, the
// latest write first.
func (d driver) putBack(wrote []fileWrite) error {
	var errs []error
	for _, w := range slices.Backward(wrote) {
		errs = append(errs, d.putBackFile(w))
	}
	return errors.Join(errs...)
}

// putBackFile writes w's file back as it was before. It leaves a file that no
// longer holds what crew wrote there: someone edited it, without the ledger
// lock, and putting it back would lose their edit. It leaves one the home's
// HEAD holds as crew wrote it too: git failed after it committed the change.
func (d driver) putBackFile(w fileWrite) error {
	if bytes.Equal(w.after, w.before) {
		return nil // there's nothing to put back
	}
	now, err := os.ReadFile(w.path)
	switch {
	case err != nil:
	case !bytes.Equal(now, w.after):
		return fmt.Errorf("crew left %s as it is: someone changed it after crew wrote it", w.path)
	case d.committed(w):
		return fmt.Errorf("crew left %s as it is: git committed it before it failed", w.path)
	default:
		err = replaceFile(w.path, w.before)
	}
	if err != nil {
		return fmt.Errorf("crew couldn't put %s back as it was: %w", w.path, err)
	}
	return nil
}

// committed reports whether the home's HEAD holds the file as w left it.
func (d driver) committed(w fileWrite) bool {
	path, err := filepath.Rel(d.Home, w.path)
	if err != nil {
		return false
	}
	head, err := gitCombined(d.Home, "cat-file", "blob", "HEAD:"+filepath.ToSlash(path))
	return err == nil && bytes.Equal(head, w.after)
}
