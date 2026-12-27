package main

// How a hand-over tells whoever asked for a pass of automated review how the pass
// ended: in a summary on the PR, or, in a project that wants none, in a reply to
// each PR comment that asked and in the lead's news.

import (
	"errors"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// reviewPasses are the task's passes of automated review, oldest first. A review
// belongs to the pass started last before it. One recorded before any pass
// started, by a worker with no driver, belongs to none.
func reviewPasses(records []Record) []reviewPass {
	reviews := map[string]AutomatedReview{} // by the review's record
	for _, r := range wholeReviews(records) {
		reviews[r.ID] = r.judged()
	}
	// A crew hand-over left no step, so it came before the task had a driver, and
	// before every pass here.
	handedOver := slices.ContainsFunc(records, func(r Record) bool { return r.Stepped() == nil && handsOver(r) })
	var passes []reviewPass
	// The first of the passes that one hand-over tells of together with the last.
	together := 0
	// The reviews and the steps so far.
	var ran []AutomatedReview
	var steps []Record
	for _, r := range inOrder(records) {
		if review, isReview := reviews[r.ID]; isReview {
			if last := len(passes) - 1; last >= 0 {
				pass := &passes[last]
				if pass.reviews == nil {
					pass.before = slices.Clone(ran)
				}
				pass.reviews = append(pass.reviews, review)
				pass.afterHandOver = handedOver
				for i := together; i < last; i++ {
					passes[i].after = append(passes[i].after, review)
				}
			}
			ran = append(ran, review)
		}
		s := r.Stepped()
		if s == nil {
			continue
		}
		if asked, starts := passStarts[s.Move]; starts {
			next := reviewPass{asked: asked}
			// A pass that ran no review gives way to the next, which takes over its
			// requests: a judge can start one before the pass the user asked for has
			// run a review.
			if last := len(passes) - 1; last >= 0 && passes[last].reviews == nil {
				next.requests = passes[last].requests
				passes = passes[:last]
			}
			if s.Move == moveReviewAsked {
				for _, round := range roundsTakenUp(records, steps, worker.Reviewing{}, s.Round) {
					next.requests = append(next.requests, round.requestComments()...)
				}
			}
			if last := len(passes) - 1; last < 0 || passes[last].isTold() {
				together = len(passes)
			}
			passes = append(passes, next)
		}
		if handsOver(r) {
			handedOver = true
			for i := range passes {
				passes[i].toldReviews, passes[i].toldAfter = len(passes[i].reviews), len(passes[i].after)
			}
		}
		steps = append(steps, r)
	}
	return passes
}

// tellOfPasses tells whoever asked for a pass how it ended, for each of the task's
// passes that ran a review since the last hand-over. What the PR says of a pass told
// of together with one of those is brought up to date too. It gives back what the
// lead is to hear once the task is handed over: how each pass ended, in a project
// that wants no summary, or else how the ones did whose summary crew gave up on.
// It's safe to repeat, as when a driver was stopped before the hand-over's move:
// crew finds its own comments by their tags, and edits them.
func (d driver) tellOfPasses(p *Project, passes []reviewPass) (news []string, err error) {
	for _, pass := range passes {
		if pass.isTold() {
			continue
		}
		var gaveUp []string
		if p.PostsReviewSummary() {
			gaveUp, err = d.postSummary(pass)
		} else if p.Settings["REPLY_TO_THREADS"] == "yes" {
			gaveUp, err = d.postAnswers(pass)
		}
		if err != nil {
			return nil, err
		}
		for _, what := range gaveUp {
			d.note("a pass of automated review", what)
		}
		leadLearnsHow := !p.PostsReviewSummary() && len(pass.reviews) > pass.toldReviews
		if len(gaveUp) > 0 || leadLearnsHow {
			news = append(news, sentences(append([]string{pass.news(d.task.ID())}, gaveUp...)...))
		}
	}
	return news, nil
}

// postSummary has the PR hold the pass's summary. gaveUp says so when GitHub will
// never take it, or an outcome recorded in words leaves crew unable to write it.
func (d driver) postSummary(pass reviewPass) (gaveUp []string, err error) {
	onPR, me, err := d.readConversation()
	if err != nil {
		return nil, err
	}
	pass.summarized = slices.ContainsFunc(pass.before, func(r AutomatedReview) bool {
		return markedComment(onPR, me, summaryMarker(r.Number)) != ""
	})
	text, err := pass.summary(d.task.Base())
	if err != nil { // the next driver would read the same records, so it's no wait
		return []string{"crew gave up on writing its summary: " + err.Error() + "."}, nil
	}
	tag := summaryMarker(pass.reviews[0].Number)
	never, err := d.tellInOneComment(pass.toldReviews > 0, markedComment(onPR, me, tag), commentBody(text, tag))
	if never != "" {
		gaveUp = append(gaveUp, "crew gave up on posting its summary: "+never+".")
	}
	return gaveUp, err
}

// postAnswers has the PR hold a reply to each comment that asked for the pass.
// gaveUp names each one GitHub will never take, or says that crew can't write them,
// as postSummary's does. A reply that has to wait holds up none after it.
func (d driver) postAnswers(pass reviewPass) (gaveUp []string, err error) {
	if len(pass.requests) == 0 {
		return nil, nil
	}
	onPR, me, err := d.readConversation()
	if err != nil {
		return nil, err
	}
	answer, err := pass.answer(d.task.Base())
	if err != nil {
		return []string{"crew gave up on writing its reply: " + err.Error() + "."}, nil
	}
	var errs []error
	for _, request := range pass.requests {
		never, err := d.postAnswer(pass, onPR, me, request, answer)
		errs = append(errs, err)
		if never != "" {
			gaveUp = append(gaveUp, "crew gave up on replying to "+request.key()+": "+never+".")
		}
	}
	return gaveUp, errors.Join(errs...)
}

// postAnswer has the PR hold answer as the reply to request, one of the comments
// onPR. never is why it can't, and an error is a wait.
func (d driver) postAnswer(pass reviewPass, onPR []ghComment, me string, request UserComment, answer string) (never string, err error) {
	i := slices.IndexFunc(onPR, func(cm ghComment) bool { return cm.ID.String() == request.ID })
	if i < 0 {
		return "the comment is no longer on the PR", nil
	}
	tag := replyTag(request.key())
	text := onPR[i].linkedQuote(convoComment) + "\n\n" + answer
	return d.tellInOneComment(pass.toldReviews > 0, markedComment(onPR, me, tag), commentBody(text, tag))
}

// tellInOneComment has the PR's conversation say body of a pass in one comment: the
// one with commentID, or a new one when that's empty. never is why it can't, and an
// error is a wait. toldBefore says whether an earlier hand-over told of the pass. If
// it did and its comment is gone, crew posts no other: someone deleted it, or GitHub
// never took it.
func (d driver) tellInOneComment(toldBefore bool, commentID, body string) (never string, err error) {
	if commentID == "" && toldBefore {
		return "its comment from an earlier hand-over isn't on the PR", nil
	}
	never, err = d.postComment(d.conversation(), commentID, body)
	if err != nil && commentID != "" && strings.Contains(err.Error(), "(HTTP 404)") { // crew just read it, so it's gone since
		return "its comment is no longer on the PR", nil
	}
	return never, err
}
