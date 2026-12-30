package main

// A task's status: the statuses there are, and how each change of status is
// recorded, logged and read back as the task's history.

import (
	"fmt"
	"slices"
	"time"
)

// A task's status. "In flight" means working, needs-input, addressing-feedback
// or pr-open. Reported is neither in flight nor finished: a spike's worker is
// through, and its report waits on its reader.
type Status string

const (
	Draft              Status = "draft"
	Ready              Status = "ready"
	Working            Status = "working"
	NeedsInput         Status = "needs-input"
	PROpen             Status = "pr-open"
	AddressingFeedback Status = "addressing-feedback"
	Reported           Status = "reported"
	Merged             Status = "merged"
	Done               Status = "done"
	Abandoned          Status = "abandoned"
)

var taskStatuses = []Status{Draft, Ready, Working, NeedsInput, PROpen, AddressingFeedback, Reported, Merged, Done, Abandoned}

// taskStatusMeans is what crew help says of each.
var taskStatusMeans = map[Status]string{
	Draft:              "its brief is being written",
	Ready:              "brief complete and approved, not dispatched",
	Working:            "its worker is on it",
	NeedsInput:         "waits on an answer, or was stopped",
	PROpen:             "its PR waits for your review",
	AddressingFeedback: "a review round, red CI, a conflict or a\nmoved base",
	Reported:           "a spike's report waits to be read, then\ncrew dismiss",
	Merged:             "its PR merged, or work with no PR finished",
	Done:               "a spike whose report was read",
	Abandoned:          "dropped",
}

// Unknown is the status of a driven task when crew can't tell which its step
// gives it: a newer crew wrote the step, say, or the records can't
// be read. It's no status a task is given, so taskStatuses leaves it out.
const Unknown Status = "unknown"

// Status is the task's status now: what its step gives a driven one (stepStatus),
// else the one in its file. It's Unknown when readStatus fails.
func (t Task) Status() Status {
	s, _ := t.readStatus()
	return s
}

// readStatus is Status, with why it's Unknown when it is.
func (t Task) readStatus() (Status, error) {
	if s := t.stepStatus(); s.driven {
		return s.status, s.err
	}
	return Status(t.Get("status")), nil
}

// BeforeDispatch is draft or ready: no worker has started on the task.
func (s Status) BeforeDispatch() bool { return s == Draft || s == Ready }

// InFlight counts an Unknown status, since the task may be at work: it keeps
// its slot in its goal, and nothing goes ahead as if it were over.
func (s Status) InFlight() bool {
	return s == Working || s == NeedsInput || s == AddressingFeedback || s == PROpen || s == Unknown
}

// WorkersTurn is working or addressing-feedback: the worker has the task. The
// other statuses in flight, needs-input and pr-open, wait on you.
func (s Status) WorkersTurn() bool { return s == Working || s == AddressingFeedback }

// Finished is merged, done or abandoned: nothing more happens to the task.
func (s Status) Finished() bool { return s.Delivered() || s == Abandoned }

// WorkEnded: no worker has anything left to do on the task. It's finished, or
// it's a spike whose report waits on its reader, which isn't Finished: it keeps
// its worktree, and what depends on it waits.
func (s Status) WorkEnded() bool { return s.Finished() || s == Reported }

// Concluded is reported or done, for a spike: its conclusion is in, whether or
// not its reader is through with the report.
func (s Status) Concluded() bool { return s == Reported || s == Done }

// Delivered is merged or done: what the task was for is in, on the default
// branch or in its report, so nothing is left to merge and its worktree and
// local branch can go.
func (s Status) Delivered() bool { return s == Merged || s == Done }

// statusLogged begins the Log line of every change to a task's or a proposal's
// status: "status → pr-open", say.
const statusLogged = "status → "

// SetStatus records a change of the task's status, made by the crew command
// `by`, then writes the status and logs the change. A step changes the status
// without it, whether a driver, crew dispatch or crew dismiss wrote the step
// (drivenHistory).
// Every other change goes through it, so each has a record and a line in the
// Log. It records first, so a task whose records it can't write, in a ledger not
// yet migrated, say, keeps its status. Setting the status the task already has
// changes nothing.
//
// A go-ahead lasts only while the task is ready, so any other status ends it.
// No command writes a finished task's review rounds, so before it finishes,
// any round a stopped run recorded is written.
func (t Task) SetStatus(s Status, by string) error {
	return t.changeStatus(&StatusChanged{To: s}, by)
}

// changeStatus is SetStatus for a change that says more than the status.
func (t Task) changeStatus(change *StatusChanged, by string) error {
	s := change.To
	if t.Status() == s {
		return nil
	}
	if s.Finished() {
		if _, _, err := t.finishRounds(); err != nil {
			return err
		}
	}
	records, err := t.Records()
	if err != nil {
		return err
	}
	r := newRecord(by, records)
	r.Payload = change
	if err := t.AddRecords(r); err != nil {
		return err
	}
	if s != Ready {
		if err := t.endGoAhead(s); err != nil {
			return err
		}
	}
	return t.setStatus(string(s))
}

// endGoAhead ends the task's go-ahead, if it has one, as it goes from ready to s.
func (t Task) endGoAhead(s Status) error {
	g := t.Get("go_ahead")
	if g == "" {
		return nil
	}
	if err := t.Set("go_ahead", ""); err != nil {
		return err
	}
	return t.Log(fmt.Sprintf("go-ahead (%s) ended: the task is %s now", g, s))
}

// canRecordStatus fails when SetStatus couldn't record a change of the task's
// status: its records can't be read, in a ledger not yet migrated, say. A
// command that changes the status after it resumes a worker asks it
// first, so it never sends what it then can't record, and only warns if the
// change fails all the same: the worker is running by then. A command that
// changes nothing else returns SetStatus's error.
func (t Task) canRecordStatus() error {
	_, err := t.Records()
	return err
}

// StatusHistory is the task's status changes, oldest first, each as a status
// record. They're the records SetStatus wrote, and those crew migrate made from
// the Log of a task older than them. A driven task's also come from its steps,
// whose changes have no status record (drivenHistory). Its times may then run
// backwards where a clock was wrong.
func (t Task) StatusHistory() ([]Record, error) {
	records, err := t.Records()
	if err != nil {
		return nil, err
	}
	return statusHistory(records), nil
}

// statusHistory is StatusHistory, from the task's records.
func statusHistory(records []Record) []Record {
	if isDriven(records) {
		return drivenHistory(records)
	}
	return statusRecords(records)
}

// statusRecords are the status records among records, oldest first. A merge of
// two clones' records may put a later one first, so they go by when each was
// made.
func statusRecords(records []Record) []Record {
	changes := slices.DeleteFunc(slices.Clone(records), func(r Record) bool { return r.StatusChanged() == nil })
	slices.SortStableFunc(changes, func(a, b Record) int { return a.At.Compare(b.At) })
	return changes
}

// isDriven says whether a driver has run the task with these records: a step is
// on record.
func isDriven(records []Record) bool {
	return slices.ContainsFunc(records, func(r Record) bool { return r.Stepped() != nil })
}

// firstChangeTo is when the task's status first changed to s, by its status
// history, or the zero time when it never has.
func (t Task) firstChangeTo(s Status) (time.Time, error) {
	history, err := t.StatusHistory()
	if err != nil {
		return time.Time{}, err
	}
	return firstChangeIn(history, s), nil
}

// firstChangeIn is when a status history first changed to s, or the zero time
// when it never has.
func firstChangeIn(history []Record, s Status) time.Time {
	for _, r := range history {
		if r.StatusChanged().To == s {
			return r.At
		}
	}
	return time.Time{}
}

// setStatus writes the file's status and logs the change: a task's, or a
// proposal's through crew set. It takes a string, since a proposal's statuses
// aren't a task's. Setting the status a file already has logs nothing, so a
// status line always means the status changed.
func (d Doc) setStatus(s string) error {
	if d.Get("status") == s {
		return nil
	}
	if err := d.Set("status", s); err != nil {
		return err
	}
	return d.Log(statusLogged + s)
}

// HandedOver: the task has been handed over to the user, whatever it's doing now.
// Until then, its first run is still making the branch. A task back at work on a
// review round, or waiting on an answer after one, was handed over all the same.
// It fails when it can't read the records.
func (t Task) HandedOver() (bool, error) {
	records, err := t.Records()
	return handedOverIn(records), err
}
