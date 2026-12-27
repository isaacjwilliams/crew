package main

// What crew does with the text OpeningPR's call returns: it opens the task's PR
// with it, as a draft, and records it as the PR's body. It opens the PR once:
// where its records can't say whether it did, it asks.

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// maxPRTitle is the longest title GitHub takes, in characters.
const maxPRTitle = 256

// moveWorkChanged goes back to the evidence step from a PR that waited to open.
const moveWorkChanged = "WorkChanged"

// readPRText reads the return of step's call: the PR's title and text. Opening
// the PR and recording its URL is the step's work, which may have to wait or ask.
// The body goes on record with the move, once that work is done.
func readPRText(step worker.OpeningPR) reading {
	return readResult(checkPRText, func(got *returned, r worker.PRText) {
		got.work = func(d driver, ended CallEnded) error {
			if step.TextOnly {
				return nil // the PR is open: the next hand-over writes its body
			}
			return d.openThePR(r, ended.Head)
		}
		got.next = func(d driver) (stepMove, []Payload, error) {
			next, err := d.afterOpening(step, r)
			return next, []Payload{prBodyOf(r, d.task.Risk())}, err
		}
	})
}

// prStateTold tells OpeningPR's call whether the PR is open yet, which decides
// what becomes of the title and text it returns.
func prStateTold(t Task) (string, error) {
	if t.PR() == "" {
		return "The PR isn't open yet. Every check of the task's acceptance criteria held, and crew opens the PR against the task's base with the title and text you return.", nil
	}
	return fmt.Sprintf("The PR is open already, at %s, but crew has no body on record for it. crew records the text you return, and the next hand-over writes it over the body the PR has now. crew leaves the PR's title as it is, so return the one it has. `gh pr view %[1]s` shows both.", t.PR()), nil
}

// afterOpening is the move out of step once the PR is open: to its first pass of
// automated review, when the task has one, or to the hand-over.
func (d driver) afterOpening(step worker.OpeningPR, r worker.PRText) (stepMove, error) {
	if step.TextOnly {
		return stepMove{"TextRecorded", step.TextRecorded(r)}, nil
	}
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return stepMove{}, err
	}
	if atoiOr0(d.task.AutoReviews(p.Settings["AUTO_REVIEWS"])) > 0 {
		return stepMove{moveOpened, step.Opened(r)}, nil
	}
	return stepMove{moveNoReview, step.NoReview(r)}, nil
}

// checkPRText refuses a title GitHub wouldn't take, and text that isn't what the
// project's PR conventions ask for: the parts of crew's body, or the repo's whole
// one.
func checkPRText(d driver, records []Record, r worker.PRText) error {
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	var whys []error
	refuse := func(format string, args ...any) { whys = append(whys, fmt.Errorf(format, args...)) }
	switch title := strings.TrimSpace(r.Title); {
	case title == "":
		refuse("the PR has no title (title)")
	case strings.ContainsAny(title, "\r\n"):
		refuse("the PR's title (title) is more than one line")
	case utf8.RuneCountInString(title) > maxPRTitle:
		refuse("the PR's title (title) is longer than the %d characters GitHub takes", maxPRTitle)
	}
	repos := p.FollowsRepoPRConventions()
	for _, f := range []struct {
		name, text         string
		hasPlace, required bool // whether the project's PRs have a place for the field, and need it
	}{
		{"objective", r.Objective, !repos, true},
		{"risk", r.Risk, !repos, true},
		{"revert", r.Revert, !repos, true},
		{"notes", r.Notes, !repos, false},
		{"body", r.Body, repos, true},
	} {
		empty := strings.TrimSpace(f.text) == ""
		switch {
		case f.hasPlace && f.required && empty:
			refuse("the PR's text leaves out %s", f.name)
		case !f.hasPlace && !empty:
			refuse("the PR's text gives %s, which this project's PRs have no place for: leave it out", f.name)
		}
		if !repos && f.hasPlace && endsInFence(f.text) {
			refuse("the PR's text never closes a code block in %s: what crew writes below it would show as code", f.name)
		}
	}
	if !repos && hasHeading(r.Objective, riskHeading) {
		refuse("the PR's objective has a Risk heading: crew writes the Risk section below it")
	}
	return errors.Join(append(whys, d.checkReturnedBody(p, "the PR's text", prBodyOf(r, d.task.Risk()), records))...)
}

// checkReturnedBody refuses body, which a call returned and the refusal calls name,
// when crew pr-body would refuse it, or when GitHub wouldn't take what crew makes of
// it. No later try would put that right. It doesn't count what a hand-over adds on the
// commits no review has read, which only the hand-over knows.
func (d driver) checkReturnedBody(p *Project, name string, body *PRBody, records []Record) error {
	err := p.checkPRBody(name, body.Text)
	if long := tooLong(body.whole(unreadWork{}, p, d.task, records)); long != "" {
		err = errors.Join(err, fmt.Errorf("with what crew adds to it, %s makes a body %s: shorten it, or ask a question when the recorded evidence leaves it too little room", name, long))
	}
	return err
}

// prBodyOf is the PR body r makes: the one it gives whole, as the repo's own PR
// conventions have it, or crew's, with r's parts under the headings of
// templates/pr-body.md. crew writes the tier there itself.
// checkPRText lets through only the shape the project's PRs have.
func prBodyOf(r worker.PRText, risk Risk) *PRBody {
	if strings.TrimSpace(r.Body) != "" {
		return &PRBody{Text: r.Body}
	}
	parts := []string{r.Objective, riskHeading, risk.PRLine(), r.Risk, "## How to revert", r.Revert}
	if strings.TrimSpace(r.Notes) != "" {
		parts = append(parts, "## Notes for reviewers", r.Notes)
	}
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return &PRBody{Text: strings.Join(parts, "\n\n") + "\n", TierLine: risk.PRLine()}
}

// openThePR opens the task's PR with r's title and body, and records its URL, unless
// the branch has an open one already. r is about the work as it was at the commit
// writtenAt. The PR holds every commit the branch here has, and what its evidence
// links to is published before it.
//
// Whatever origin or GitHub can't do for now is a wait, and so is work that has
// changed since writtenAt. When crew can't tell whether an earlier request opened a
// PR, or where this one belongs, it asks. It also asks when the recorded evidence
// has outgrown the PR.
func (d driver) openThePR(r worker.PRText, writtenAt string) error {
	p, held, err := d.holdWorktree()
	if err != nil {
		return err
	}
	defer held.Close()
	if d.task.PR() != "" {
		return nil
	}
	if open, err := d.recordOpenPR(); err != nil || open {
		return err
	}
	records, err := d.task.Records()
	if err != nil {
		return fail("%v", err)
	}
	if mayHaveOpened(records) {
		return d.openingQuestion("crew asked GitHub to open this task's PR, and doesn't know whether it did: one may be open. Look for one from the branch %s. If it's there, record it with `crew set %s pr <url>` before you answer. If you answer with none recorded, crew opens one.",
			d.task.Branch(), d.task.ID())
	}
	base, err := d.baseToOpenOn(p)
	if err != nil {
		return err
	}
	// The branch comes last, so that the PR's text is checked against the commits
	// the PR will hold.
	if err := errors.Join(d.evidenceOnOrigin(), d.branchOnOrigin()); err != nil {
		return err
	}
	// The next driver finds the work changed, and makes the move (crewsMove).
	if d.workChangedSince(writtenAt) {
		return wait{"new evidence and text", "the branch has commits that the PR's text was written without"}
	}
	body := prBodyOf(r, d.task.Risk()).whole(unreadWork{}, p, d.task, records)
	// It fitted when the call returned it, but this may be a later try, with longer
	// evidence recorded since.
	if long := tooLong(body); long != "" {
		return d.openingQuestion("crew can't open the task's PR: with the evidence recorded for it, its body is %s. Record shorter evidence with `crew record-evidence %s` before you answer.", long, d.task.ID())
	}
	return d.requestPR(base, strings.TrimSpace(r.Title), body)
}

// recordOpenPR records the open PR of the task's branch as the task's, when the
// branch has one. A closed one isn't it, nor is a fork's from a branch of the same
// name.
func (d driver) recordOpenPR() (open bool, err error) {
	url, err := d.gh("pr", "list", "--head", d.task.Branch(), "--state", "open", "--json", "url,isCrossRepository",
		"--jq", "map(select(.isCrossRepository | not)) | .[0].url // empty")
	if err != nil || url == "" {
		return false, err
	}
	return true, d.setKey("pr", url, "its PR is open")
}

// baseToOpenOn is the branch the task's PR targets: its base, or, once the parent
// it's stacked on has merged, the branch the parent went to. While origin lacks that
// branch, it waits for the task whose branch it is to push it. It asks when that task
// was abandoned, or when the branch is no task's.
func (d driver) baseToOpenOn(p *Project) (string, error) {
	unread, unfetched, err := d.readBases(p)
	if err := errors.Join(err, unread, unfetched); err != nil {
		return "", err
	}
	idx, id := d.branches(p.Name), d.task.ID()
	if parent, abandoned := idx.abandonedParent(d.task); abandoned {
		return "", d.openingQuestion("%s, the task this branch is stacked on, was abandoned, so crew can't open the task's PR on it. "+askForBase, parent.ID(), id)
	}
	base := idx.effectiveBase(d.task)
	if idx.restackTarget(d.task, p.Repo()) == "" {
		if _, live := idx.liveParent(d.task); live {
			return "", originWait(fmt.Sprintf("origin has no branch %s, the task's base", base))
		}
		return "", d.openingQuestion("crew can't open the task's PR: origin has no branch %s, its base. "+askForBase, base, id)
	}
	return base, nil
}

// openingQuestion asks the lead what crew needs before it can open the PR.
func (d driver) openingQuestion(format string, args ...any) error {
	return needsAnswer{Question{Kind: QuestionOpening, Asker: "crew", For: leadOf(d.task), Text: fmt.Sprintf(format, args...)}}
}

// requestPR asks GitHub to open the PR, and records the one it opened. It records
// the request before it's made (PROpening), and GitHub's refusal of it. A request
// whose outcome is unknown stays on record as it is: the next driver looks for
// the PR, and asks when it finds none.
func (d driver) requestPR(base, title, body string) error {
	note := func(o PROpening) error {
		err := d.write("asks GitHub to open its PR", func(add func(Payload) Record) error {
			// GitHub's refusal goes on record even once the task is over.
			if o.Refused == "" {
				if err := d.refuseIfOver(); err != nil {
					return err
				}
			}
			add(&o)
			return nil
		})
		if err != nil {
			return fail("%s goes no further: crew couldn't record its request to open the PR: %v", d.task.ID(), err)
		}
		return nil
	}
	if err := note(PROpening{}); err != nil {
		return err
	}
	url, err := d.ghWithStdin(body, "pr", "create", "--draft", "--head", d.task.Branch(), "--base", base, "--title", title, "--body-file", "-")
	switch {
	case err != nil && githubRefused(err):
		return errors.Join(err, note(PROpening{Refused: err.Error()}))
	case err != nil:
		return err
	case !strings.Contains(url, "/pull/"):
		return originWait(fmt.Sprintf("gh pr create gave no PR's URL, but %q", url))
	}
	return d.setKey("pr", url, "its PR is open")
}

// refusedRequest matches gh's words for a request GitHub turned down: an error
// GraphQL gave, or an HTTP status that finds fault with the request. gaveUp
// matches the GraphQL error of a request GitHub stopped partway, which may have
// done its work.
var (
	refusedRequest = regexp.MustCompile(`(?m)(^|: )(GraphQL: |HTTP 4\d\d\b)`)
	gaveUp         = regexp.MustCompile(`GraphQL: Something went wrong`)
)

// githubRefused says whether err, from a gh command, is GitHub's refusal, so that
// nothing came of the request. Of any other failure, a timeout or a lost
// connection say, crew can't tell.
func githubRefused(err error) bool {
	return refusedRequest.MatchString(err.Error()) && !gaveUp.MatchString(err.Error())
}
