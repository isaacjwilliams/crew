package main

import "slices"

// A reviewRange is what an automated review reads: the new commits, From..Head,
// of the change, Fork..Head. Each is a full SHA.
type reviewRange struct {
	Fork, From, Head string
	// Since is the number of the review that read up to From, or 0 when this
	// one reads the whole change, from its fork point.
	Since int
}

// nextReviewRange is the range t's next automated review reads, by the rule in
// the pr-review skill's step 2. It starts from the head of the newest review
// the Claude reviewer reported in, when that's still on the branch, with
// commits after it and the same fork point. Otherwise it's the whole change:
// for a first review, say, or one after a rebase. The fork point is from the
// base as origin had it when crew last fetched, so it needs no origin. It fails
// when the change has no commits to review.
func nextReviewRange(t Task) (reviewRange, error) {
	wt := t.Worktree()
	head, err := git(wt, "rev-parse", "HEAD")
	if err != nil {
		return reviewRange{}, fail("crew can't read the head of %s's worktree: %v", t.ID(), err)
	}
	base := "origin/" + t.Base()
	fork, err := git(wt, "merge-base", "refs/remotes/"+base, head)
	if err != nil {
		return reviewRange{}, fail("crew can't find where %s's branch forked from %s: %v", t.ID(), base, err)
	}
	if fork == head {
		return reviewRange{}, fail("%s's branch has no commits to review since %s", t.ID(), base)
	}
	reviews, err := t.AutomatedReviews()
	if err != nil {
		return reviewRange{}, fail("%v", err)
	}
	whole := reviewRange{Fork: fork, From: fork, Head: head}
	slices.Reverse(reviews)
	i := slices.IndexFunc(reviews, func(r AutomatedReview) bool { return r.reported(reviewerClaude) })
	if i < 0 {
		return whole, nil
	}
	// commit is a recorded commit's full SHA: crew migrate recorded some short.
	// It's "" for one that's gone, or that a review was migrated without, and
	// git finds "" on no branch.
	commit := func(sha string) string {
		id, _ := git(wt, "rev-parse", "--verify", "--quiet", sha+"^{commit}")
		return id
	}
	last := commit(reviews[i].Head)
	if last == head || commit(reviews[i].Fork) != fork || !gitOK(wt, "merge-base", "--is-ancestor", last, head) {
		return whole, nil
	}
	return reviewRange{Fork: fork, From: last, Head: head, Since: reviews[i].Number}, nil
}
