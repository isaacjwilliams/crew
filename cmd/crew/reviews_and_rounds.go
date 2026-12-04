package main

// Pairing each of a task's review rounds with the automated reviews before it.

// CommentsAfterReview is the user's comments in the rounds recorded after one
// of reviews, the task's automated reviews, oldest first: each is a point that
// review could have raised first. A round recorded before every review follows
// none, so its comments aren't among them. It fails when crew can't read the
// task's rounds (ReviewRounds).
func (t Task) CommentsAfterReview(reviews []AutomatedReview) ([]CommentAfterReview, error) {
	rounds, err := t.ReviewRounds()
	if err != nil {
		return nil, err
	}
	var after []CommentAfterReview
	for _, round := range rounds {
		var followed *AutomatedReview // the last before the round: reviews are oldest first
		for i, rv := range reviews {
			if round.after(rv) {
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
