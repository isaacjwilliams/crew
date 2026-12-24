package main

import "slices"

// The moves that start a pass of automated review, with moveNeedsReview: the PR
// was opened, the user asked for a review, or a hand-over was refused for having
// none.
const (
	moveOpened          = "Opened"
	moveReviewAsked     = "ReviewAsked"
	moveRefusedNoReview = "RefusedNoReview"
)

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
// task in, and whether the pass has one left. A pass runs up to limit reviews,
// counted from the move that started it, and one the user or a judge asked for
// runs at least one. With no start on record there's no pass, so none is left.
func reviewBudget(records []Record, limit int) (review int, left bool) {
	ordered := inOrder(records)
	start, asked := -1, false
	for i, r := range slices.Backward(ordered) {
		if r.Stepped() == nil {
			continue
		}
		move := r.Stepped().Move
		asked = move == moveReviewAsked || move == moveNeedsReview
		if asked || move == moveOpened || move == moveRefusedNoReview {
			start = i
			break
		}
	}
	if start < 0 {
		return 0, false
	}
	if asked {
		limit = max(limit, 1)
	}
	review = 1
	for _, r := range reviewRecords(records) {
		since := slices.ContainsFunc(ordered[start+1:], func(o Record) bool { return o.ID == r.ID })
		if since && r.whole() {
			review++
		}
	}
	return review, review <= limit
}
