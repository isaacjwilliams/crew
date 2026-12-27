package main

import "testing"

// aReview is an automated review that found nothing.
var aReview = testReview{at: "2026-12-08 10:00"}

// Once an automated review has read the branch, a settled conflict takes the task on
// as it does before one has.
func TestAConflictSettledAfterAReview(t *testing.T) {
	for name, ready := range settlings {
		t.Run(name, func(t *testing.T) {
			s := ready(t)
			recordReviews(t, s.task, aReview)
			pushes := countPushes(t, s.f)
			s.f.driveTurns(t, s.task, takingTurns(t, s.f.settles(t, s.task)))
			s.wantCarriedOn(t, pushes())
			if comments := s.f.fakes.gh.Comments; len(comments) != 0 {
				t.Errorf("the PR has the comments %+v, want none", comments)
			}
		})
	}
}
