package main

// Reading a task's automated reviews and review rounds by their numbered
// headings, and pairing each round with the reviews before it.

import (
	"strings"
	"time"
)

// AutomatedReviews is the reviews under ## Automated reviews, oldest first, in
// the record's format (pr-review's SKILL.md step 8, and LEDGER.md). A review's
// "- Reviewers:" line says "Claude reviewer (failed: …)" when that reviewer
// didn't report; one that failed only in a round reported first.
func (t Task) AutomatedReviews() []AutomatedReview {
	var reviews []AutomatedReview
	var r *AutomatedReview // the review the line is in
	var f *Finding         // the finding the line is in
	for _, l := range strings.Split(t.Section("## Automated reviews"), "\n") {
		rng, isRange := strings.CutPrefix(l, "- Range: ")
		ranBy, isReviewers := strings.CutPrefix(l, "- Reviewers: ")
		severity, isSeverity := strings.CutPrefix(l, "- Agreed severity:")
		outcome, isOutcome := strings.CutPrefix(l, "- Outcome:")
		heading, isHeading := strings.CutPrefix(l, "### Automated review ")
		switch {
		case isHeading:
			n, at := numberedHeading(heading)
			reviews = append(reviews, AutomatedReview{Number: n, At: at})
			r, f = &reviews[len(reviews)-1], nil
		case r == nil:
		case isRange:
			r.From, r.Fork, r.Head = reviewedRange(rng)
		case isReviewers:
			if strings.Contains(ranBy, "Claude reviewer (failed:") {
				r.Failed = []string{reviewerClaude}
			}
		case strings.HasPrefix(l, "#### "):
			n, _, _ := strings.Cut(strings.TrimPrefix(l, "#### "), ".")
			r.Findings = append(r.Findings, Finding{Number: atoiOr0(n)})
			f = &r.Findings[len(r.Findings)-1]
		case f == nil:
		case isSeverity:
			f.readSeverity(strings.TrimSpace(severity))
		case isOutcome:
			f.readOutcome(strings.TrimSpace(outcome))
		}
	}
	return reviews
}

// numberedHeading reads what follows "### Round " or "### Automated review " in
// a heading: the number, and the time after the dash, as in "3 — 2026-11-11
// 10:00 (PR #12)". The time is zero when the heading has none.
func numberedHeading(rest string) (int, time.Time) {
	num, stamp, _ := strings.Cut(rest, " — ")
	stamp, _, _ = strings.Cut(stamp, " (")
	at, _ := time.ParseInLocation(logTime, stamp, time.Local)
	return atoiOr0(num), at
}

// CommentsAfterReview is the user's comments in the rounds recorded after an
// automated review, oldest first: each is a point that review could have
// raised first. A review or round without a time in its heading can't be
// placed, so it counts as neither.
func (t Task) CommentsAfterReview() []CommentAfterReview {
	reviews := t.AutomatedReviews()
	var after []CommentAfterReview
	for _, round := range t.ReviewRounds() {
		var followed *AutomatedReview // the last before the round: reviews are oldest first
		for i, rv := range reviews {
			if !rv.At.IsZero() && rv.At.Before(round.At) {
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
	return after
}
