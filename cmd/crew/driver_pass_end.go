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
				for i := range last {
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
			passes = append(passes, next)
		}
		if handsOver(r) {
			handedOver = true
			for i := range passes {
				passes[i].toldReviews = len(passes[i].reviews)
			}
		}
		steps = append(steps, r)
	}
	return passes
}

// tellOfPasses tells whoever asked for a pass how it ended, for each of the task's
// passes that ran a review since the last hand-over. What the PR says of an earlier
// pass is brought up to date too, since later reviews and fixes change what's true of
// it. It gives back what the lead is to hear once the task is handed over: how each
// pass ended, in a project that wants no summary, or else how the ones did whose
// summary crew gave up on; and the unread commits, when the PR doesn't name them
// (unreadPlaceFor).
//
// It's safe to repeat, as when a driver was stopped before the hand-over's move:
// crew finds its own comments by their tags, and edits those that say something else.
func (d driver) tellOfPasses(p *Project, passes []reviewPass, unread unreadWork) (news []string, err error) {
	if last := len(passes) - 1; last >= 0 && passes[last].reviews == nil {
		passes = passes[:last] // only the last can have run no review yet
	}
	onPR, me, err := d.conversationFor(p, passes)
	if err != nil {
		return nil, err
	}
	place := unreadPlaceFor(p)
	prNamesUnread := place == inPRBody
	earlierSummary := false // whether the PR now has the summary of an earlier pass
	for i, pass := range passes {
		isLast := i == len(passes)-1
		pass.summarized = earlierSummary
		if isLast {
			pass.unread, pass.listedIn = unread, place
		}
		gaveUp, err := d.tellOnPR(p, pass, onPR, me)
		if err != nil {
			return nil, err
		}
		if p.PostsReviewSummary() && len(gaveUp) == 0 {
			earlierSummary = true
			// The last pass's summary names them when the body doesn't.
			prNamesUnread = prNamesUnread || isLast
		}
		if pass.isTold() {
			continue
		}
		for _, what := range gaveUp {
			d.note("a pass of automated review", what)
		}
		if len(gaveUp) > 0 || !p.PostsReviewSummary() {
			news = append(news, sentences(append([]string{pass.news(d.task.ID())}, gaveUp...)...))
		}
	}
	if unread.any() && !prNamesUnread {
		news = append(news, d.task.ID()+": "+unread.news())
	}
	return news, nil
}

// tellOnPR has the PR say how the pass ended, in the project's way: a summary, a reply
// to each comment that asked for it, or nothing. gaveUp is what GitHub will never take.
func (d driver) tellOnPR(p *Project, pass reviewPass, onPR []ghComment, me string) (gaveUp []string, err error) {
	switch {
	case p.PostsReviewSummary():
		return d.postSummary(pass, onPR, me)
	case p.Settings["REPLY_TO_THREADS"] == "yes":
		return d.postAnswers(pass, onPR, me)
	}
	return nil, nil
}

// conversationFor reads the comments on the PR, when there's one crew may have to
// write or edit to tell of passes there. me is this GitHub account.
func (d driver) conversationFor(p *Project, passes []reviewPass) (onPR []ghComment, me string, err error) {
	hasReplies := p.Settings["REPLY_TO_THREADS"] == "yes" &&
		slices.ContainsFunc(passes, func(pass reviewPass) bool { return len(pass.requests) > 0 })
	if len(passes) == 0 || !p.PostsReviewSummary() && !hasReplies {
		return nil, "", nil
	}
	return d.readConversation()
}

// postSummary has the PR hold the pass's summary. onPR are the comments from before
// this hand-over told of any pass. gaveUp says so when GitHub will never take the
// summary, or an outcome recorded in words leaves crew unable to write it.
func (d driver) postSummary(pass reviewPass, onPR []ghComment, me string) (gaveUp []string, err error) {
	pass.summarized = pass.summarized || slices.ContainsFunc(pass.before, func(r AutomatedReview) bool {
		return markedComment(onPR, me, summaryMarker(r.Number)) != ""
	})
	text, err := pass.summary(d.task.Base())
	if err != nil { // the next driver would read the same records, so it's no wait
		return []string{"crew gave up on writing its summary: " + err.Error() + "."}, nil
	}
	never, err := d.tellInOneComment(pass, onPR, me, text, summaryMarker(pass.reviews[0].Number))
	if never != "" {
		gaveUp = append(gaveUp, "crew gave up on posting its summary: "+never+".")
	}
	return gaveUp, err
}

// postAnswers has the PR hold a reply to each comment that asked for the pass.
// gaveUp names each one GitHub will never take, or says that crew can't write them,
// as postSummary's does. A reply that has to wait holds up none after it.
func (d driver) postAnswers(pass reviewPass, onPR []ghComment, me string) (gaveUp []string, err error) {
	if len(pass.requests) == 0 {
		return nil, nil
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
	text := onPR[i].linkedQuote(convoComment) + "\n\n" + answer
	return d.tellInOneComment(pass, onPR, me, text, replyTag(request.key()))
}

// tellInOneComment has the PR's conversation, whose comments are onPR, say text of a
// pass in one comment, the one with tag. never is why it can't, and an error is a wait.
// Once an earlier hand-over told of the pass, crew posts no comment in place of one
// that's gone: someone deleted it, or GitHub never took it.
func (d driver) tellInOneComment(pass reviewPass, onPR []ghComment, me, text, tag string) (never string, err error) {
	body, commentID := commentBody(text, tag), markedComment(onPR, me, tag)
	if commentID == "" && pass.toldReviews > 0 {
		return "its comment from an earlier hand-over isn't on the PR", nil
	}
	if slices.ContainsFunc(onPR, func(cm ghComment) bool { return cm.ID.String() == commentID && cm.Body == body }) {
		return "", nil
	}
	never, err = d.postComment(d.conversation(), commentID, body)
	if err != nil && commentID != "" && strings.Contains(err.Error(), "(HTTP 404)") { // crew just read it, so it's gone since
		return "its comment is no longer on the PR", nil
	}
	return never, err
}
