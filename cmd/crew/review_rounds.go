package main

// A task's review rounds, as their records hold them, and the user's comments
// in them. crew counts the rounds and reads the comments from the records,
// never from their text under ## Review rounds: that's what the worker reads,
// and ticks as it goes.

import (
	"cmp"
	"slices"
	"time"
)

// A ReviewRound is a round crew recorded, and when it recorded it.
type ReviewRound struct {
	Round
	At time.Time
	// toTheMinute: At is only the minute in the round's heading, as crew
	// migrate recorded it from the text.
	toTheMinute bool
}

// after: the round was recorded in the same second as automated review rv, or
// later. The misses run places a round by this rule. A round crew migrate recorded
// knows only its minute, so it counts as after a review in that minute.
func (r ReviewRound) after(rv AutomatedReview) bool {
	reviewed := rv.At
	if r.toTheMinute {
		reviewed = reviewed.Truncate(time.Minute)
	}
	return !r.At.Before(reviewed)
}

// ReviewRounds is the task's review rounds, in round order: crew migrate
// records a task's older rounds after any crew recorded before it ran. It
// fails when crew can't read the task's records (the home isn't migrated yet,
// say), so no reader takes the task for one with no rounds.
func (t Task) ReviewRounds() ([]ReviewRound, error) {
	records, err := t.Records()
	if err != nil {
		return nil, err
	}
	return reviewRounds(records), nil
}

// reviewRounds are the review rounds in records, a task's, in round order.
func reviewRounds(records []Record) []ReviewRound {
	var rounds []ReviewRound
	for _, r := range records {
		if round := r.Round(); round != nil {
			rounds = append(rounds, ReviewRound{*round, r.At, r.By == "crew migrate"})
		}
	}
	slices.SortStableFunc(rounds, func(a, b ReviewRound) int { return cmp.Compare(a.Number, b.Number) })
	return rounds
}

// FeedbackRounds counts the review rounds that hold the user's feedback
// (Round.Feedback), which MAX_REVIEW_ROUNDS limits: every round but those that
// only report red CI or a conflict.
func (t Task) FeedbackRounds() (int, error) {
	rounds, err := t.ReviewRounds()
	if err != nil {
		return 0, err
	}
	return feedbackRounds(rounds), nil
}

// feedbackRounds counts the rounds that hold the user's feedback.
func feedbackRounds(rounds []ReviewRound) int {
	n := 0
	for _, r := range rounds {
		if r.Feedback() {
			n++
		}
	}
	return n
}

// A comment the user made after automated review had been through the PR:
// the round it's in, and Review, the newest automated review recorded before
// that round.
type CommentAfterReview struct {
	Round   int
	Comment UserComment
	Review  AutomatedReview
}
