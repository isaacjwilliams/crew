package main

import "slices"

// The moves that start a pass of automated review, by their names on record:
// the PR was opened, the user asked for a review, a hand-over was refused for
// having none, or a judge said a conflict's resolution needs one
// (moveNeedsReview).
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
// counted from its start, and one the user or a judge asked for runs at least
// one. With no start on record there's no pass, so none is left.
func reviewBudget(records []Record, limit int) (review int, left bool) {
	entries := steppedInOrder(records)
	slices.Reverse(entries)
	start := slices.IndexFunc(entries, func(r Record) bool {
		return slices.Contains([]string{moveOpened, moveReviewAsked, moveRefusedNoReview, moveNeedsReview}, r.Stepped().Move)
	})
	if start < 0 {
		return 0, false
	}
	if move := entries[start].Stepped().Move; move == moveReviewAsked || move == moveNeedsReview {
		limit = max(limit, 1)
	}
	review = 1
	for _, r := range recordedReviews(records) {
		if !r.At.Before(entries[start].At) {
			review++
		}
	}
	return review, review <= limit
}
