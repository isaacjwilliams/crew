package main

import (
	"fmt"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A pass has a review left while it has run fewer than its limit since it
// started, whichever move started it. One that was asked for has at least one.
func TestReviewBudget(t *testing.T) {
	type entry struct{ at, move string } // the task's move at that time, or a review for ""
	for name, c := range map[string]struct {
		records []entry
		limit   int
		review  int
		left    bool
	}{
		"no pass on record":                {[]entry{{"10:00", "dispatch"}}, 2, 0, false},
		"just opened":                      {[]entry{{"10:00", moveOpened}}, 2, 1, true},
		"one review of two":                {[]entry{{"10:00", moveOpened}, {"10:10", ""}}, 2, 2, true},
		"spent":                            {[]entry{{"10:00", moveOpened}, {"10:10", ""}, {"10:20", ""}}, 2, 3, false},
		"opened with reviews turned off":   {[]entry{{"10:00", moveOpened}}, 0, 1, false},
		"asked for, with them turned off":  {[]entry{{"10:00", moveReviewAsked}}, 0, 1, true},
		"asked for and run, with them off": {[]entry{{"10:00", moveReviewAsked}, {"10:10", ""}}, 0, 2, false},
		"a judge's, with them turned off":  {[]entry{{"10:00", moveNeedsReview}}, 0, 1, true},
		"a hand-over with no review":       {[]entry{{"10:00", moveRefusedNoReview}}, 1, 1, true},
		"an earlier pass's reviews":        {[]entry{{"10:00", moveOpened}, {"10:10", ""}, {"10:20", ""}, {"10:30", moveReviewAsked}, {"10:40", ""}}, 2, 2, true},
		"moves inside the pass":            {[]entry{{"10:00", moveOpened}, {"10:10", ""}, {"10:20", "FixedForReview"}, {"10:30", "AllHeldForReview"}}, 2, 2, true},
	} {
		t.Run(name, func(t *testing.T) {
			var rs testRecords
			reviews := 0
			for _, e := range c.records {
				at := fmt.Sprintf("2026-12-01 %s", e.at)
				if e.move == "" {
					reviews++
					rs.reviews(t, reviews, testReview{at: at})
				} else {
					rs.add(t, at, &Stepped{Step: worker.GatheringEvidence{}.Name(), Move: e.move})
				}
			}
			if review, left := reviewBudget(rs, c.limit); review != c.review || left != c.left {
				t.Errorf("the next review is %d, left %t; want %d, %t", review, left, c.review, c.left)
			}
		})
	}
}
