package main

// Reading a task's review rounds by their numbered headings, and pairing each
// round with the automated reviews before it.

import (
	"strings"
	"time"
)

// numberedHeading reads what follows "### Round " in a heading, or "###
// Automated review " in one crew migrate reads: the number, and the time after
// the dash, as in "3 — 2026-11-11 10:00 (PR #12)". The time is zero when the
// heading has none.
func numberedHeading(rest string) (int, time.Time) {
	num, stamp, _ := strings.Cut(rest, " — ")
	stamp, _, _ = strings.Cut(stamp, " (")
	at, _ := time.ParseInLocation(logTime, stamp, time.Local)
	return atoiOr0(num), at
}

// CommentsAfterReview is the user's comments in the rounds recorded after an
// automated review, oldest first: each is a point that review could have
// raised first. A round without a time in its heading can't be placed, so its
// comments aren't among them. It fails when crew can't read the task's reviews.
func (t Task) CommentsAfterReview() ([]CommentAfterReview, error) {
	reviews, err := t.AutomatedReviews()
	if err != nil {
		return nil, err
	}
	var after []CommentAfterReview
	for _, round := range t.ReviewRounds() {
		var followed *AutomatedReview // the last before the round: reviews are oldest first
		for i, rv := range reviews {
			if rv.At.Before(round.At) {
				followed = &reviews[i]
			}
		}
		if followed == nil {
			continue
		}
		for _, cm := range round.Comments {
			after = append(after, CommentAfterReview{Round: round.Number, Comment: cm, Review: *followed})
		}
	}
	return after, nil
}
