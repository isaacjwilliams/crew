package main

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
// each pass, unlike AutomatedReview.Number, which runs on across them. A pass
// runs up to limit reviews, counted from the move that started it, and one the
// user or a judge asked for runs at least one. With no start on record there's
// no pass, so none is left.
func reviewBudget(records []Record, limit int) (review int, left bool) {
	// A review with findings missing is recorded again, so it isn't one yet.
	// Which have them all takes the findings too, which have no order.
	ran := map[string]bool{}
	for _, r := range reviewRecords(records) {
		ran[r.ID] = r.whole()
	}
	started, asked := false, false
	for _, r := range inOrder(records) {
		if s := r.Stepped(); s != nil {
			if byAsking, starts := passStarts[s.Move]; starts {
				started, asked, review = true, byAsking, 1
			}
		}
		if ran[r.ID] {
			review++
		}
	}
	if !started {
		return 0, false
	}
	if asked {
		limit = max(limit, 1)
	}
	return review, review <= limit
}
