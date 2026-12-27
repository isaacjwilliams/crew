package main

// How a hand-over tells whoever asked for a pass of automated review how the pass
// ended: in a summary on the PR, or, in a project that wants none, in a reply to
// each PR comment that asked and in the lead's news.

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// reviewPasses are the task's passes of automated review, oldest first. A review
// belongs to the pass started last before it. One recorded before any pass
// started, by a worker with no driver, belongs to none.
func reviewPasses(records []Record) []reviewPass {
	reviews := recordedReviews(records)
	place := map[string]int{} // a review's record → its place in reviews
	for i, r := range wholeReviews(records) {
		place[r.ID] = i
	}
	// crew hand-over, before the task had a driver, left a status and no step.
	handedOver := slices.ContainsFunc(records, func(r Record) bool { return r.Stepped() == nil && handsOver(r) })
	var passes []reviewPass
	var steps []Record // so far
	for _, r := range inOrder(records) {
		if i, isReview := place[r.ID]; isReview && len(passes) > 0 {
			pass := &passes[len(passes)-1]
			if pass.reviews == nil {
				pass.before = reviews[:i]
			}
			pass.reviews = append(pass.reviews, reviews[i])
			pass.afterHandOver = handedOver
		}
		s := r.Stepped()
		if s == nil {
			continue
		}
		if _, starts := passStarts[s.Move]; starts {
			var next reviewPass
			// A judge can start a pass before the one the user asked for has run a
			// review. The judge's then answers the user.
			if last := len(passes) - 1; last >= 0 && passes[last].reviews == nil {
				next.requests = passes[last].requests
				passes = passes[:last]
			}
			if s.Move == moveReviewAsked {
				for _, round := range roundsBetween(records, worker.Reviewing{}, takenUpThrough(steps, worker.Reviewing{}), s.Round) {
					next.requests = append(next.requests, round.requestComments()...)
				}
			}
			passes = append(passes, next)
		}
		if handsOver(r) {
			handedOver = true
			for i := range passes {
				passes[i].told = len(passes[i].reviews)
			}
		}
		steps = append(steps, r)
	}
	return passes
}

// tellOfPasses tells whoever asked for a pass how it ended, for each that ran a
// review since the last hand-over. It gives back what the lead is to hear once the
// task is handed over: how each pass ended, in a project that wants no summary, or
// else how the ones did whose summary crew gave up on. It's safe to repeat, as when
// a driver was stopped before the hand-over's move: crew finds its own comments by
// their tags, and edits them.
func (d driver) tellOfPasses(p *Project) (news []string, err error) {
	records, err := d.task.Records()
	if err != nil {
		return nil, err
	}
	for _, pass := range reviewPasses(records) {
		if len(pass.reviews) == pass.told {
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
		if len(gaveUp) > 0 || !p.PostsReviewSummary() {
			news = append(news, sentences(append([]string{pass.news(d.task)}, gaveUp...)...))
		}
	}
	return news, nil
}

// news is what the lead hears of the pass.
func (p reviewPass) news(t Task) string {
	ended := "ended incomplete, since the Claude reviewer couldn't finish the last one"
	switch last := p.last(); {
	case last.Clean():
		ended = "ended clean"
	case last.fixedMustOrShouldFix():
		ended = "ended while still fixing, and none of them read the last fixes"
	}
	all := p.numbers(func(AutomatedReview) bool { return true })
	return fmt.Sprintf("%s: a pass of automated review (%s) %s. crew show %s gives each finding, and what's left for the user.", t.ID(), reviewList(all), ended, t.ID())
}

// postSummary has the PR hold the pass's summary. gaveUp says so when GitHub will
// never take it.
func (d driver) postSummary(pass reviewPass) (gaveUp []string, err error) {
	if d.task.PR() == "" {
		return []string{"Its summary has no PR to go on."}, nil
	}
	onPR, err := d.readPRComments()
	if err != nil {
		return nil, err
	}
	pass.summarized = slices.ContainsFunc(pass.before, func(r AutomatedReview) bool {
		_, there := onPR.crewsOwn(summaryMarker(r.Number))
		return there
	})
	text, err := pass.summary(d.task.Base())
	if err != nil {
		return nil, err
	}
	why, err := d.postOnce(onPR, pass, summaryMarker(pass.reviews[0].Number), text)
	if why != "" {
		gaveUp = append(gaveUp, "crew gave up on posting its summary: "+why+".")
	}
	return gaveUp, err
}

// postAnswers has the PR hold a reply to each comment that asked for the pass.
// gaveUp names each one GitHub will never take. A reply that has to wait holds up
// none after it.
func (d driver) postAnswers(pass reviewPass) (gaveUp []string, err error) {
	if len(pass.requests) == 0 {
		return nil, nil
	}
	onPR, err := d.readPRComments()
	if err != nil {
		return nil, err
	}
	answer, err := pass.answer(d.task.Base())
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, request := range pass.requests {
		why := "the comment is no longer on the PR"
		if cm, there := onPR.byKey[request.key()]; there {
			why, err = d.postOnce(onPR, pass, replyTag(request.key()), cm.linkedQuote(cm.kind)+"\n\n"+answer)
			errs = append(errs, err)
		}
		if why != "" {
			gaveUp = append(gaveUp, "crew gave up on replying to "+request.key()+": "+why+".")
		}
	}
	return gaveUp, errors.Join(errs...)
}

// postOnce has the PR's conversation hold text in one comment of crew's with this
// tag, which it edits when it's there already. never is why GitHub will never take
// it, and any other failure is a wait. A pass told of at an earlier hand-over whose
// comment is gone isn't told of again: someone deleted it, or GitHub never took it.
func (d driver) postOnce(onPR prComments, pass reviewPass, tag, text string) (never string, err error) {
	body, endpoint := commentBody(text, tag), "repos/{owner}/{repo}/issues/"
	mine, there := onPR.crewsOwn(tag)
	switch {
	case there:
		_, err = d.ghWithStdin(body, "api", "--silent", "--method", "PATCH", endpoint+"comments/"+mine.ID.String(), "-F", "body=@-")
	case pass.told > 0:
		return "its comment from an earlier hand-over isn't on the PR", nil
	default:
		_, err = d.ghWithStdin(body, "api", "--silent", endpoint+d.task.PRNumber()+"/comments", "-F", "body=@-")
	}
	switch {
	case err == nil:
		return "", nil
	case there && strings.Contains(err.Error(), "(HTTP 404)"): // crew just read it, so it's gone since
		return "its comment is no longer on the PR", nil
	}
	if never = neverTaken(body, err); never != "" {
		return never, nil
	}
	return "", err
}
