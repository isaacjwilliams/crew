package main

// What leads hear of a task's driver: that it handed the task over, moved a
// handed-over task to its base, or left the task waiting on an answer.

import (
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// moveConcluded hands a spike's report to its reader.
const moveConcluded = "Concluded"

// newsOf is what leads hear of a move of t, and the ID of the record the news is
// of. added are the records the move adds to the task's. The news is "" for a
// move that waits on nobody.
func newsOf(t Task, records, added []Record) (recordID, news string) {
	for _, r := range added {
		if q := r.Question(); q != nil {
			return r.ID, fmt.Sprintf("%s: waits on the %s (%s)", t.ID(), roleName(q.For), q.about())
		}
		s := r.Stepped()
		if s == nil {
			continue
		}
		switch s.Move {
		case moveHandedOver:
			return r.ID, newsWithUser(t, records)
		case moveConcluded:
			return r.ID, handedOverNews(t, Reported)
		}
	}
	return "", ""
}

// newsWithUser is what leads hear of the driver's hand-over of t, whose records
// before it are records. One that only ends a move to the task's base says what
// moved instead: there's no new work to look at.
func newsWithUser(t Task, records []Record) string {
	var news string
	switch moved := movedToBase(records); {
	case moved == nil:
		news = handedOverNews(t, PROpen)
	case moved.Move == moveBaseChanged:
		news = fmt.Sprintf("%s: PR retargeted to %s (%s)", t.ID(), t.Base(), moved.Why)
	default:
		news = fmt.Sprintf("%s: branch moved onto %s (%s)", t.ID(), t.Base(), moved.Why)
	}
	if t.PR() != "" {
		news += ", " + t.PR()
	}
	if !handedOverIn(records) {
		news += declinedNews(t, records)
	}
	return news
}

// movedToBase is the move to its base that took the task from the user, or nil
// when something else did, or a call has worked on the task since.
func movedToBase(records []Record) *Stepped {
	for _, r := range slices.Backward(inOrder(records)) {
		if r.Called() != nil {
			return nil
		}
		s := r.Stepped()
		if s == nil {
			continue
		}
		switch {
		case s.Move == moveParentMoved || s.Move == moveBaseChanged:
			return s
		case s.Step == (worker.WithUser{}).Name():
			return nil // it came to the user here, and something else took it from them
		}
	}
	return nil
}

// declinedNews ends the news of a task's first hand-over with how many findings
// of its reviews before the PR the worker declined, for the lead to pass on with
// the PR. It's "" when it declined none.
func declinedNews(t Task, records []Record) string {
	var declined []string
	count := func(step worker.Step, reviewer string) {
		if a, _, _ := lastResult[worker.Addressed](records, step); len(a.Declined) > 0 {
			declined = append(declined, fmt.Sprintf("%d from the %s", len(a.Declined), reviewer))
		}
	}
	count(worker.AddressingObserver{}, "casual observer")
	count(worker.AddressingSecurity{}, "security review")
	if declined == nil {
		return ""
	}
	return fmt.Sprintf("; findings declined: %s (`crew show %s` gives the reasons)", strings.Join(declined, ", "), t.ID())
}
