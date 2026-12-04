package main

// A task's review rounds, as their records hold them, and the user's comments
// in them. crew never reads them back from their text under ## Review rounds:
// that's what the worker reads, and ticks as it goes.

import "time"

// A ReviewRound is a round crew recorded, and when it recorded it.
type ReviewRound struct {
	Round
	At time.Time
}

// ReviewRounds is the task's review rounds, oldest first. It fails when crew
// can't read the task's records, before crew migrate say, so no reader takes
// the task for one with no rounds.
func (t Task) ReviewRounds() ([]ReviewRound, error) {
	records, err := t.Records()
	if err != nil {
		return nil, err
	}
	var rounds []ReviewRound
	for _, r := range records {
		if round := r.Round(); round != nil {
			rounds = append(rounds, ReviewRound{*round, r.At.Truncate(time.Minute)})
		}
	}
	return rounds, nil
}

// FeedbackRounds counts the review rounds that hold the user's feedback
// (Round.Feedback), which MAX_REVIEW_ROUNDS limits: every round but those that
// only report red CI or a conflict.
func (t Task) FeedbackRounds() (int, error) {
	rounds, err := t.ReviewRounds()
	n := 0
	for _, r := range rounds {
		if r.Feedback() {
			n++
		}
	}
	return n, err
}

// A comment the user made after automated review had been through the PR:
// the round it's in, and Review, the newest automated review recorded before
// that round.
type CommentAfterReview struct {
	Round   int
	Comment PRComment
	Review  AutomatedReview
}
