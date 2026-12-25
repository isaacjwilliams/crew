package main

// The status a task on the worker machine has: the one its step gives it, until
// the user merges or abandons it. Nobody sets it, and the status in the task's
// file says nothing of it (plans/worker-state-machine.md, "Statuses").

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"sync"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// statusAt is the status step gives a task that entered it by move. A task at
// work is addressing feedback once it has been handed over.
func statusAt(step worker.Step, move string, handedOver bool) (Status, error) {
	switch step.(type) {
	case worker.Implementing, worker.Exhaling, worker.CheckingSize, worker.ProposingSplit,
		worker.Observing, worker.AddressingObserver, worker.SecurityReviewing, worker.AddressingSecurity,
		worker.GatheringEvidence, worker.FixingEvidence, worker.OpeningPR,
		worker.Reviewing, worker.AddressingReview, worker.HandingOver,
		worker.MergingBase, worker.FixingCI, worker.Answering,
		worker.Restacking, worker.ResolvingRestack, worker.JudgingResolution, worker.Retargeting,
		worker.Resolving, worker.Trying:
		if handedOver {
			return AddressingFeedback, nil
		}
		return Working, nil
	case worker.SizeQuestion, worker.Blocked, worker.BaseQuestion, worker.SplitChosen, worker.Stopped:
		return NeedsInput, nil
	case worker.WithUser:
		return PROpen, nil
	case worker.WithReader:
		return Reported, nil
	case worker.Delivered:
		if move == moveDismissed {
			return Done, nil // a spike's report, which its reader is through with
		}
		return Merged, nil
	case worker.Abandoned:
		return Abandoned, nil
	}
	return Unknown, fmt.Errorf("crew has no status for the step %s", step.Name())
}

// A stepStatus is what a task's records say of its status. The zero one is of a
// task that isn't on the worker machine.
type stepStatus struct {
	onMachine bool
	status    Status // Unknown when crew can't tell it, which err explains
	err       error
}

// statusFromRecords is the status of the task with these records. A merge or an
// abandon counts from when it's on record, though the driver makes the task's
// last move only later.
func statusFromRecords(records []Record) stepStatus {
	s := statusOfStep(records)
	if over := endOfTask(records); s.onMachine && over != nil {
		return stepStatus{true, over.status, nil}
	}
	return s
}

// statusOfStep is the status the step in these records gives the task, whatever
// the user has done to end it since.
func statusOfStep(records []Record) stepStatus {
	at, step, err := stepIn(records)
	switch {
	case at.Stepped() == nil:
		return stepStatus{}
	case err != nil:
		return stepStatus{true, Unknown, err}
	}
	status, err := statusAt(step, at.Stepped().Move, handedOverIn(records))
	return stepStatus{true, status, err}
}

// handedOverIn: a task with these records has been handed over to the user, by
// its driver or, before it was on the worker machine, by crew hand-over.
func handedOverIn(records []Record) bool {
	for _, r := range records {
		if s := r.Stepped(); s != nil && s.Step == (worker.WithUser{}).Name() {
			return true
		}
	}
	return !firstChangeIn(statusHistory(records), PROpen).IsZero()
}

// stepStatus is what the task's records say of its status now.
func (t Task) stepStatus() stepStatus {
	s := stepStatuses.of(t)
	if s.onMachine {
		// Not kept with the rest: crew migrate changes it, and not the records.
		if err := checkLedgerFormat(t.projectDir()); err != nil {
			return stepStatus{true, Unknown, err}
		}
	}
	return s
}

// readStepStatus reads the task's records for its status. Records crew can't
// read hide the status of a task on the machine, which any line with a stepped
// record's key shows it is. crew writes that key nowhere else, and a quotation
// mark in a record's text has a backslash before it.
func readStepStatus(t Task) stepStatus {
	b, err := os.ReadFile(t.RecordsPath())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return stepStatus{}
	case err != nil:
		return stepStatus{true, Unknown, err}
	case !bytes.Contains(b, []byte(`"stepped":`)):
		return stepStatus{}
	}
	records, err := t.parseRecords(b)
	if err != nil {
		return stepStatus{true, Unknown, err}
	}
	return statusFromRecords(records)
}

// stepStatuses keeps each task's stepStatus for as long as its records file stays
// as it is. crew status asks for every task's status many times over, and a
// driven task's records take a few milliseconds to read.
var stepStatuses = statusCache{read: map[string]statusRead{}}

type statusCache struct {
	mu   sync.Mutex
	read map[string]statusRead // by the records file's path
}

// A statusRead is a stepStatus read once, when first asked for, from a records
// file as it was then.
type statusRead struct {
	file   os.FileInfo
	status func() stepStatus
}

func (c *statusCache) of(t Task) stepStatus {
	file, err := os.Stat(t.RecordsPath())
	if err != nil {
		return readStepStatus(t) // most often a task with no records
	}
	c.mu.Lock()
	r, ok := c.read[t.RecordsPath()]
	if !ok || !sameVersion(r.file, file) {
		r = statusRead{file, sync.OnceValue(func() stepStatus { return readStepStatus(t) })}
		c.read[t.RecordsPath()] = r
	}
	c.mu.Unlock()
	return r.status()
}

// readStatuses reads the status of every task into stepStatuses, many at
// a time, for a command about to ask for them all.
func (c *Crew) readStatuses() {
	tasks := make(chan Task)
	var wg sync.WaitGroup
	for range runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for t := range tasks {
				stepStatuses.of(t)
			}
		})
	}
	for _, t := range c.tasks("") {
		tasks <- t
	}
	close(tasks)
	wg.Wait()
}

// sameVersion says whether a file is as it was. crew only ever adds to a records
// file, or puts another in its place.
func sameVersion(was, is os.FileInfo) bool {
	return os.SameFile(was, is) && was.Size() == is.Size() && was.ModTime().Equal(is.ModTime())
}
