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

// newsOf is what leads hear of a move of the task, and the ID of the record the
// news is of. added are the records the move adds to the task's. The news is ""
// for a move that waits on nobody.
func (d driver) newsOf(records, added []Record) (recordID, news string) {
	for _, r := range added {
		if q := r.Question(); q != nil {
			return r.ID, fmt.Sprintf("%s: waits on the %s (%s)", d.task.ID(), roleName(q.For), q.about())
		}
		s := r.Stepped()
		if s == nil {
			continue
		}
		switch s.Move {
		case moveHandedOver:
			return r.ID, d.newsWithUser(records)
		case moveConcluded:
			return r.ID, handedOverNews(d.task, Reported)
		}
	}
	return "", ""
}

// newsWithUser is what leads hear of the driver's hand-over of the task, whose
// records before it are records. One that only ends a move to the task's base says
// what moved instead: there's no new work to look at.
func (d driver) newsWithUser(records []Record) string {
	t := d.task
	news := d.baseMoveNews(records)
	if news == "" {
		news = handedOverNews(t, PROpen)
	}
	if t.PR() != "" {
		news += ", " + t.PR()
	}
	if !handedOverIn(records) {
		news += declinedNews(t, records)
	}
	return news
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

// baseMoveNews says what crew moved to the task's base, the branch or its PR alone,
// and why. The branch moved if crew has rebased it since the task left the user. It's
// "" when crew moved neither: someone else may have moved the branch first.
func (d driver) baseMoveNews(records []Record) string {
	moved := movedToBase(records)
	if moved.Stepped() == nil {
		return ""
	}
	t := d.task
	began := slices.IndexFunc(records, func(r Record) bool { return r.ID == moved.ID })
	for _, r := range slices.Backward(records[began:]) {
		if rebase := r.Restack(); rebase != nil {
			return fmt.Sprintf("%s: branch moved onto %s (%s)", t.ID(), t.Base(), d.whyRebased(rebase))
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
func (d driver) whyRebased(rebase *Restack) string {
	parent, _ := d.branches(d.task.Project()).parentWith(d.task, rebase.Base)
	if rebase.NewBase != rebase.Base {
		return parent.ID() + " merged"
	}
	return "it lacked " + parent.ID() + "'s latest commits"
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
