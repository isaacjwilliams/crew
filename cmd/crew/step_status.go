package main

// The status of a driven task, one with a step on record: the one its step gives
// it, until the user merges or abandons it. Nobody sets it, and the status in the
// task's file says nothing of it (plans/worker-state-machine.md, "Statuses").

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// statusAt is the status step gives a task that entered it by move. A task at
// work is addressing feedback once it has been handed over.
func statusAt(step worker.Step, move string, handedOver bool) (Status, error) {
	switch step.(type) {
	case worker.Implementing, worker.Exhaling, worker.CheckingSize, worker.ProposingSplit,
		worker.Observing, worker.AddressingObserver, worker.SecurityReviewing, worker.AddressingSecurity,
		worker.GatheringEvidence, worker.FixingEvidence, worker.OpeningPR, worker.ShorteningEvidence,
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

// A stepStatus is what a task's records say of where it stands. The zero one is of
// a task no driver has run.
type stepStatus struct {
	driven bool
	status Status // Unknown when crew can't tell it, which err explains
	err    error

	entered  time.Time   // when it entered its step
	step     worker.Step // nil when crew can't load it
	openCall *Record     // its last call, while that has no end on record
}

// statusFromRecords is where the task with these records stands. A merge or an
// abandon counts from when it's on record, though the driver makes the task's
// last move only later: until then the driver may still run a call, so the step and
// the open call stay.
func statusFromRecords(records []Record) stepStatus {
	s := statusOfStep(records)
	if over := endOfTask(records); s.driven && over != nil {
		s.status, s.err = over.status, nil
	}
	return s
}

// statusOfStep is what these records say of the task, with the status its step
// gives it whatever the user has done to end it since.
func statusOfStep(records []Record) stepStatus {
	at, step, err := stepIn(records)
	if at.Stepped() == nil {
		return stepStatus{}
	}
	s := stepStatus{driven: true, status: Unknown, err: err, entered: at.At, step: step}
	if call, end := lastCall(records); end == nil {
		s.openCall = call
	}
	if err == nil {
		s.status, s.err = statusAt(step, at.Stepped().Move, handedOverIn(records))
	}
	return s
}

// handedOverIn: a task with these records has been handed over to the user, by
// its driver or, before it had one, by crew hand-over.
func handedOverIn(records []Record) bool { return slices.ContainsFunc(records, handsOver) }

func handsOver(r Record) bool {
	step, change := r.Stepped(), r.StatusChanged()
	return step != nil && step.Step == (worker.WithUser{}).Name() || change != nil && change.To == PROpen
}

// drivenHistory is a driven task's status history: a status record for each
// change, timed and signed as the record that made it. The task's own status
// records make its changes up to its first step, and from then on its steps do.
// A later status record counts only when it merges or abandons the task. The
// driver's last move, made after that, changes nothing, and a record that takes
// an abandon back returns the task to its step's status.
func drivenHistory(records []Record) []Record {
	var history []Record
	var recorded, stepped Status // from the last status record, and the last step
	handedOver := false
	for _, r := range statusesAndSteps(records) {
		handedOver = handedOver || handsOver(r)
		if r.Stepped() != nil {
			stepped = r.Stepped().status(handedOver)
		} else {
			recorded = r.StatusChanged().To
		}
		status := cmp.Or(stepped, recorded)
		if endBy(recorded) != nil {
			status = recorded
		}
		if len(history) == 0 || history[len(history)-1].StatusChanged().To != status {
			r.Payload = &StatusChanged{To: status}
			history = append(history, r)
		}
	}
	return history
}

// statusesAndSteps are the task's status and stepped records, in the order they
// were made. Status records go by their times and steps by the driver's order
// (inOrder), as Status() reads them. Which kind came first goes by the lines of
// the file, since a clock may be wrong: a line that holds a status record gets
// the next of those, and one that holds a step the next step.
func statusesAndSteps(records []Record) []Record {
	statuses, steps := statusRecords(records), steppedInOrder(records)
	var both []Record
	for _, r := range records {
		switch {
		case r.StatusChanged() != nil:
			both, statuses = append(both, statuses[0]), statuses[1:]
		case r.Stepped() != nil:
			both, steps = append(both, steps[0]), steps[1:]
		}
	}
	return both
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
	s := t.recordedStatus()
	if s.driven {
		// Not kept with the rest: crew migrate changes it, and not the records.
		if err := t.checkFormat(); err != nil {
			return stepStatus{driven: true, status: Unknown, err: err}
		}
	}
	return s
}

// recordedStatus is stepStatus whatever the format of the project's ledger. A report
// asks for each task's several times, so its snapshot keeps it: asking stepStatuses
// looks at the records file each time.
func (t Task) recordedStatus() stepStatus {
	if t.snapshot == nil {
		return stepStatuses.of(t)
	}
	s, _ := t.snapshot.statuses.of(t.RecordsPath(), func() (stepStatus, error) {
		s := stepStatuses.of(t)
		return s, s.err
	})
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
		return stepStatus{driven: true, status: Unknown, err: err}
	case !bytes.Contains(b, []byte(`"stepped":`)):
		return stepStatus{}
	}
	records, err := t.parseRecords(b)
	if err != nil {
		return stepStatus{driven: true, status: Unknown, err: err}
	}
	return statusFromRecords(records)
}

// stepStatuses keeps each task's stepStatus for as long as its records file stays
// as it is. A status it couldn't read isn't kept. crew status asks for every
// task's status many times over, and a driven task's records take a few
// milliseconds to read.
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
	s := r.status()
	if s.err != nil { // reading it may work the next time, with the file as it is
		c.mu.Lock()
		delete(c.read, t.RecordsPath())
		c.mu.Unlock()
	}
	return s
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

// sameVersion says whether a file looks as it did: the same file, of the same size, last
// changed at the same time. That's enough for a records file, since crew only ever adds to
// one or puts another in its place. A file that may be edited in place needs more
// (fileRead.holds).
func sameVersion(was, is os.FileInfo) bool {
	return os.SameFile(was, is) && was.Size() == is.Size() && was.ModTime().Equal(is.ModTime())
}
