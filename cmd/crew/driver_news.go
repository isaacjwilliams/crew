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
	news := baseMoveNews(t, records)
	if news == "" {
		news = handedOverNews(t, PROpen)
	}
	if t.PR() != "" {
		news += ", " + t.PR()
	}
	if !handedOverIn(records) {
		news += declinedNews(t, records)
	}
	return news + proposedNews(t, records)
}

// movedToBase is the record of the move to its base that took the task from the
// user. It's empty when something else did, or a call has worked on the task since.
func movedToBase(records []Record) Record {
	for _, r := range slices.Backward(inOrder(records)) {
		if r.Called() != nil {
			return Record{}
		}
		s := r.Stepped()
		if s == nil {
			continue
		}
		switch {
		case s.Move == moveParentMoved || s.Move == moveBaseChanged:
			return r
		case s.Step == (worker.WithUser{}).Name():
			return Record{} // it came to the user here, and something else took it from them
		}
	}
	return Record{}
}

// baseMoveNews says what crew moved to t's base, the branch or its PR alone, and why.
// The branch moved if it holds a rebase crew has made since the task left the user. It's
// "" when it holds none, unless the move was to be the PR's alone: someone else may have
// moved the branch.
func baseMoveNews(t Task, records []Record) string {
	moved := movedToBase(records)
	if moved.Stepped() == nil {
		return ""
	}
	began := slices.IndexFunc(records, func(r Record) bool { return r.ID == moved.ID })
	for _, restack := range slices.Backward(items(records[began:], kindRestack)) {
		if holds(t.Worktree(), "refs/heads/"+t.Branch(), rebasedCommit(restack)) {
			return fmt.Sprintf("%s: branch moved onto %s (%s)", t.ID(), t.Base(), whyRebased(restack.Restack()))
		}
	}
	if moved.Stepped().Move == moveBaseChanged {
		return fmt.Sprintf("%s: PR retargeted to %s (%s)", t.ID(), t.Base(), moved.Stepped().Why)
	}
	return ""
}

// whyRebased says why crew made rebase, as far as crew can know. Its parent merged if
// the rebase moved the task to another base. Otherwise the branch lacked commits its
// parent's has, and crew can't tell why: the parent got new ones, or someone gave the
// task that base.
func whyRebased(rebase *Restack) string {
	if rebase.NewBase != rebase.Base {
		return rebase.Parent + " merged"
	}
	return "it lacked " + rebase.Parent + "'s latest commits"
}

// declinedNews ends the news of a task's first hand-over with how many findings
// of its reviews before the PR the worker declined, for the lead to pass on with
// the PR. It's "" when it declined none.
func declinedNews(t Task, records []Record) string {
	var declined []string
	count := func(a worker.Addressed, reviewer string) {
		if len(a.Declined) > 0 {
			declined = append(declined, fmt.Sprintf("%d from the %s", len(a.Declined), reviewer))
		}
	}
	observers, _, _ := lastResult[worker.Addressed](records, worker.AddressingObserver{})
	count(observers, "casual observer")
	security, _, _ := lastResult[worker.SecurityAddressed](records, worker.AddressingSecurity{})
	count(security.Addressed, "security review")
	if declined == nil {
		return ""
	}
	return fmt.Sprintf("; findings declined: %s (`crew show %s` gives the reasons)", strings.Join(declined, ", "), t.ID())
}

// handedOverNews is what leads hear once t is handed over, with the status it
// has now.
func handedOverNews(t Task, now Status) string {
	return fmt.Sprintf("%s: handed over (%s)", t.ID(), now)
}
