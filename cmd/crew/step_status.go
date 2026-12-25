package main

// The status of a driven task, one with a step on record: the one its step gives
// it, until the user merges or abandons it. Nobody sets it, and the status in the
// task's file says nothing of it (plans/worker-state-machine.md, "Statuses").

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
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
// task no driver has run.
type stepStatus struct {
	driven bool
	status Status // Unknown when crew can't tell it, which err explains
	err    error
}

// statusFromRecords is the status of the task with these records. A merge or an
// abandon counts from when it's on record, though the driver makes the task's
// last move only later.
func statusFromRecords(records []Record) stepStatus {
	s := statusOfStep(records)
	if over := endOfTask(records); s.driven && over != nil {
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
// its driver or, before it had one, by crew hand-over.
func handedOverIn(records []Record) bool {
	return slices.ContainsFunc(records, func(r Record) bool {
		step, change := r.Stepped(), r.StatusChanged()
		return step != nil && step.intoWithUser() || change != nil && change.To == PROpen
	})
}

func (s *Stepped) intoWithUser() bool { return s.Step == (worker.WithUser{}).Name() }

// drivenHistory is a driven task's status history: a status record for each
// change, timed and signed as the record that made it. The task's own status
// records make its changes up to its first step, and then its merge or abandon.
// In between, the steps do. The driver's last move, once the task has ended,
// changes nothing.
//
// A clock may be wrong, so whether a step or a status record came first goes by
// their lines in the file, not their times. Status records keep the order of
// their times among themselves, and steps the driver's (inOrder), as Status()
// reads them.
func drivenHistory(records []Record) []Record {
	statuses, steps := statusRecords(records), steppedInOrder(records)
	var history []Record
	var recorded, given Status // by the last status record, and by the last step
	handedOver := false
	for _, r := range records {
		switch {
		case r.StatusChanged() != nil:
			r, statuses = statuses[0], statuses[1:]
			recorded = r.StatusChanged().To
			handedOver = handedOver || recorded == PROpen
		case r.Stepped() != nil:
			r, steps = steps[0], steps[1:]
			handedOver = handedOver || r.Stepped().intoWithUser()
			given = r.Stepped().status(handedOver)
		default:
			continue
		}
		status := given
		if given == "" || recorded == Merged || recorded == Abandoned {
			status = recorded
		}
		if len(history) == 0 || history[len(history)-1].StatusChanged().To != status {
			r.Payload = &StatusChanged{To: status}
			history = append(history, r)
		}
	}
	return history
}

// status is the status the step gave the task when it entered it, or Unknown
// when this crew doesn't have the step.
func (s *Stepped) status(handedOver bool) Status {
	step, err := s.Load()
	if err != nil {
		return Unknown
	}
	status, _ := statusAt(step, s.Move, handedOver) // Unknown when it fails
	return status
}

// stepStatus is what the task's records say of its status now.
func (t Task) stepStatus() stepStatus {
	s := stepStatuses.of(t)
	if s.driven {
		// Not kept with the rest: crew migrate changes it, and not the records.
		if err := checkLedgerFormat(t.projectDir()); err != nil {
			return stepStatus{true, Unknown, err}
		}
	}
	return s
}

// readStepStatus reads the task's records for its status. When crew can't read
// them, it still has to know whether the task is driven. It is when the file has
// the key of a stepped record anywhere: text in a record can't look like the key,
// since its quotation marks are escaped.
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
var stepStatuses = statusCache{read: map[string]cachedStatus{}}

type statusCache struct {
	mu   sync.Mutex
	read map[string]cachedStatus // by the records file's path
}

// A cachedStatus is a stepStatus read once, when first asked for, from a records
// file as it was then.
type cachedStatus struct {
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
		r = cachedStatus{file, sync.OnceValue(func() stepStatus { return readStepStatus(t) })}
		c.read[t.RecordsPath()] = r
	}
	c.mu.Unlock()
	return r.status()
}

// warmStatuses reads the status of every task into stepStatuses, for a command
// about to ask for them all. It reads four at a time: more take as long, and
// use twice the CPU.
func (c *Crew) warmStatuses() {
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, t := range c.tasks("") {
		slots <- struct{}{}
		wg.Go(func() {
			stepStatuses.of(t)
			<-slots
		})
	}
	wg.Wait()
}

// sameVersion says whether a file is as it was. crew only ever adds to a records
// file, or puts another in its place.
func sameVersion(was, is os.FileInfo) bool {
	return os.SameFile(was, is) && was.Size() == is.Size() && was.ModTime().Equal(is.ModTime())
}
