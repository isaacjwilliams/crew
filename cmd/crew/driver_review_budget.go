package main

import "slices"

// The moves that start a pass of automated review: the PR was opened, the user
// asked for a review, or a hand-over was refused for having none.
// moveNeedsReview (driver_rerun.go), a judge's say that a conflict's resolution
// needs a review, starts one too.
const (
	moveOpened          = "Opened"
	moveReviewAsked     = "ReviewAsked"
	moveRefusedNoReview = "RefusedNoReview"
)

// passStarts are the moves that start a pass, each with whether the user or a
// judge asked for the pass.
var passStarts = map[string]bool{
	moveOpened:          false,
	moveReviewAsked:     true,
	moveRefusedNoReview: false,
	moveNeedsReview:     true,
}

// nextInPass is the number, in the task's pass of automated review, of the
// next review, and whether the pass has one left (reviewBudget).
func (d driver) nextInPass() (review int, left bool, err error) {
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return 0, false, err
	}
	records, err := d.task.Records()
	if err != nil {
		return 0, false, fail("%v", err)
	}
	review, left = reviewBudget(records, atoiOr0(d.task.AutoReviews(p.Settings["AUTO_REVIEWS"])))
	return review, left, nil
}

// reviewBudget is the number of the next review in the pass records leave the
// task in, and whether the pass has one left. Reviews are numbered from 1 in
// each pass, unlike AutomatedReview.Number, which runs on across them. A pass runs up to limit reviews,
// counted from the move that started it, and one the user or a judge asked for
// runs at least one. With no start on record there's no pass, so none is left.
func reviewBudget(records []Record, limit int) (review int, left bool) {
	start, ok := lastDriverRecord(records, func(r Record) bool {
		if r.Stepped() == nil {
			return false
		}
		_, starts := passStarts[r.Stepped().Move]
		return starts
	})
	if !ok {
		return 0, false
	}
	if asked := passStarts[start.Stepped().Move]; asked {
		limit = max(limit, 1)
	}
	// inOrder says what came after the start, and reviewRecords which of those
	// are reviews: it needs the findings too, which have no order of their own.
	ordered := inOrder(records)
	since := ordered[slices.IndexFunc(ordered, func(r Record) bool { return r.ID == start.ID })+1:]
	review = 1
	for _, r := range reviewRecords(records) {
		// A review with findings missing is recorded again, so it isn't one yet.
		if r.whole() && slices.ContainsFunc(since, func(o Record) bool { return o.ID == r.ID }) {
			review++
		}
	}
	return review, review <= limit
}
