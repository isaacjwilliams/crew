package main

// The summary of a pass of automated review: the comment
// templates/review-comment.md describes, written from its reviews' records.

import (
	"fmt"
	"slices"
	"strings"
)

// A reviewPass is a pass of automated review: its reviews so far, oldest first, the
// task's reviews before them, and what a hand-over needs to tell of it.
type reviewPass struct {
	before, reviews []AutomatedReview
	// after are the reviews of the passes that followed it. What's said of it says how
	// they ended too.
	after []AutomatedReview
	// asked: the user or a judge asked for it.
	asked bool
	// afterHandOver: the task had been handed over when the last of the reviews ran.
	afterHandOver bool
	// summarized: the PR has the summary of an earlier pass. The reviews before
	// this one's may never have had one. Only the PR tells, so tellOfPasses sets it.
	summarized bool
	// requests are the PR comments that asked for the pass.
	requests []UserComment
	// toldReviews is how many of the reviews an earlier hand-over told of.
	toldReviews int
	// unread are the commits no review has read. Only the last pass's comment says there
	// are any, so tellOfPasses sets it there.
	unread unreadWork
	// listedIn is where they're named.
	listedIn unreadPlace
}

// isTold says whether an earlier hand-over told of all the pass's reviews.
func (p reviewPass) isTold() bool { return len(p.reviews) == p.toldReviews }

// summary is the pass's summary, as templates/review-comment.md asks for it. base
// is the PR's base branch. It fails on a finding with no outcome recorded, since a
// pass ends only once each has one, and on an outcome recorded in words. It names the
// commits no review has read when it's the place for them.
func (p reviewPass) summary(base string) (string, error) {
	sentences := slices.Concat([]string{p.opening()}, p.who(), []string{p.read(), p.ending()})
	if p.unread.any() && p.listedIn == inPRBody {
		sentences = append(sentences, "The PR's description says what automated review may not have read.")
	}
	text, err := p.withFindings("## Automated review\n\n"+strings.Join(sentences, " "), base)
	if err == nil && p.unread.any() && p.listedIn == inSummary {
		text += "\n**" + unreadHeading + "**\n\n" + p.unread.markdown() + "\n"
	}
	return text, err
}

// answer is what crew replies to a comment that asked for the pass, in a project
// that wants no summary: how many reviews ran, how they ended, and what came of
// their findings. It fails as summary does.
func (p reviewPass) answer(base string) (string, error) {
	return p.withFindings(p.opening()+" "+p.ending(), base)
}

// withFindings is text, then the pass's findings under their headings.
func (p reviewPass) withFindings(text, base string) (string, error) {
	sections, err := p.findings(base)
	if err != nil {
		return "", err
	}
	text += "\n"
	for _, s := range sections {
		text += "\n**" + s.heading + "**\n- " + strings.Join(s.lines, "\n- ") + "\n"
	}
	return text, nil
}

func (p reviewPass) single() bool { return len(p.reviews) == 1 }

// each is how a sentence about every review of the pass starts: "It" for one.
func (p reviewPass) each() string {
	if p.single() {
		return "It"
	}
	return "Each"
}
func (p reviewPass) last() AutomatedReview { return p.reviews[len(p.reviews)-1] }

// numbers are the numbers of the pass's reviews that match.
func (p reviewPass) numbers(match func(AutomatedReview) bool) []int {
	var ns []int
	for _, r := range p.reviews {
		if match(r) {
			ns = append(ns, r.Number)
		}
	}
	return ns
}

func numbersOf(reviews []AutomatedReview) []int {
	var ns []int
	for _, r := range reviews {
		ns = append(ns, r.Number)
	}
	return ns
}

// in names the reviews ns among the pass's, after a verb: nothing in a pass of
// one review, all when they're all of them ("in each"), or each one ("in
// reviews 1 and 2").
func (p reviewPass) in(ns []int, all string) string {
	switch {
	case p.single():
		return ""
	case len(ns) == len(p.reviews):
		return " " + all
	}
	return " in " + reviewList(ns)
}

// opening counts the pass's reviews.
func (p reviewPass) opening() string {
	n := len(p.reviews)
	switch {
	case p.summarized:
		return plural(n, "more automated review") + " of this PR ran since the last summary."
	case p.afterHandOver || p.last().needsAnother():
		return plural(n, "automated review") + " ran on this PR."
	}
	return plural(n, "automated review") + " ran before this PR was ready for you."
}

// who says who reviewed, in a sentence or more: "Each was by a Claude reviewer
// and Codex.", then "They answered each other's findings in review 2." when
// they did, "Codex didn't report in review 3, so the Claude reviewer did
// that one alone." for a review one did alone, and "No reviewer reported in
// review 1." for one before the last that nobody did: the ending tells of the
// last.
func (p reviewPass) who() []string {
	var out []string
	switch withCodex := p.numbers(func(r AutomatedReview) bool { return slices.Contains(r.Reviewers, reviewerCodex) }); len(withCodex) {
	case len(p.reviews):
		out = append(out, p.each()+" was by a Claude reviewer and Codex.")
	case 0:
		out = append(out, p.each()+" was by a Claude reviewer.")
	default:
		out = append(out, "Each was by a Claude reviewer, and "+reviewList(withCodex)+" by Codex too.")
	}
	if rounds := p.numbers(func(r AutomatedReview) bool { return r.Rounds > 0 }); len(rounds) > 0 {
		out = append(out, "They answered each other's findings"+p.in(rounds, "in each")+".")
	}
	for _, pair := range []struct{ failed, other, failedName, otherName string }{
		{reviewerCodex, reviewerClaude, "Codex", "the Claude reviewer"},
		{reviewerClaude, reviewerCodex, "The Claude reviewer", "Codex"},
	} {
		alone := p.numbers(func(r AutomatedReview) bool { return r.failed(pair.failed) && r.reported(pair.other) })
		if len(alone) == 0 {
			continue
		}
		out = append(out, fmt.Sprintf("%s didn't report%s, so %s did %s alone.",
			pair.failedName, p.in(alone, "in any of them"), pair.otherName, p.those(alone)))
	}
	if silent := p.numbers(func(r AutomatedReview) bool { return r.noneReported() && r.Number != p.last().Number }); len(silent) > 0 {
		out = append(out, "No reviewer reported in "+reviewList(silent)+".")
	}
	return out
}

// those names the reviews ns among the pass's, after "did": "it" in a pass
// of one review, "them" when they're all of them, "that one" or "those".
func (p reviewPass) those(ns []int) string {
	switch {
	case p.single():
		return "it"
	case len(ns) == len(p.reviews):
		return "them"
	case len(ns) == 1:
		return "that one"
	}
	return "those"
}

// read says what the pass's reviews read: the whole PR, or only the commits
// since the review before.
func (p reviewPass) read() string {
	whole := p.numbers(AutomatedReview.readWholeChange)
	switch {
	case len(whole) == len(p.reviews):
		return p.each() + " read the whole PR."
	case len(whole) == 0 && p.single():
		return "It read only the commits since " + p.since() + "."
	case len(whole) == 0:
		return "Each read only the commits since the last finished review."
	}
	others := "others"
	if len(p.reviews)-len(whole) == 1 {
		others = "other"
	}
	return sentence(reviewList(whole)) + " read the whole PR, and the " + others + " only the commits since the last finished review."
}

// since names the review whose head the pass's one review read on from, as
// its Range line does: the latest with that head.
func (p reviewPass) since() string {
	for _, e := range slices.Backward(p.before) {
		if e.Head == p.last().From {
			return fmt.Sprint("review ", e.Number)
		}
	}
	return "the last finished review"
}

// ending says how the pass ended, and what that leaves unread. Once other reviews
// followed it, they may have read that, so ending says how they ended instead: what's
// unread now is for the last pass's comment to say.
func (p reviewPass) ending() string {
	ended, leaving := p.ended()
	if len(p.after) == 0 {
		return ended + leaving + "."
	}
	since := reviewPass{before: slices.Concat(p.before, p.reviews), reviews: p.after}
	sinceEnded, _ := since.ended()
	return ended + ". " + sentence(reviewList(numbersOf(p.after))) + " ran since. " + sinceEnded + "."
}

// ended is how the pass's last review ended, and what that leaves unread, to follow
// it in the same sentence. When more than one way fits, the first wins. Only the PR's
// last pass has unread commits to count (unread).
func (p reviewPass) ended() (how, leaving string) {
	last, theLast := p.last(), "the last"
	if p.single() {
		theLast = "it"
	}
	switch {
	case last.Clean():
		return sentence(theLast) + " came back clean", p.leftUnread() + p.testFixesUnread()
	case last.needsAnother():
		return "Review didn't settle after " + plural(len(p.reviews), "review"), ". The latest fixes haven't been reviewed again"
	case p.noneReported():
		return "None could finish", ", so this PR hasn't had an automated review"
	case last.reported(reviewerCodex) && p.unread.any(): // so Codex hasn't seen all of the latest fixes
		return "The Claude reviewer couldn't finish " + theLast, ", so only Codex did" + p.leftUnread()
	case last.reported(reviewerCodex):
		return "The Claude reviewer couldn't finish " + theLast, ", so only Codex has seen the latest fixes"
	}
	return sentence(theLast) + " couldn't finish", ", so the latest fixes haven't been reviewed again"
}

// news is how the pass ended, as the lead hears it of the task with this ID. Its
// cases are ended's, with the ones where the Claude reviewer didn't report as one.
func (p reviewPass) news(task string) string {
	var ended string
	switch last := p.last(); {
	case last.Clean():
		ended = "ended clean"
	case last.needsAnother() && len(p.after) > 0:
		ended = "ended while still fixing, and " + reviewList(numbersOf(p.after)) + " ran since"
	case last.needsAnother():
		ended = "ended while still fixing, so no review read the last fixes"
	case !last.ClaudeReported():
		ended = "ended incomplete, since the Claude reviewer couldn't finish the last review"
	}
	return fmt.Sprintf("%s: a pass of automated review (%s) %s. crew show %s gives each finding, and what's left for the user.", task, reviewList(numbersOf(p.reviews)), ended, task)
}

// leftUnread counts the commits no review has read, to follow how the last one ended.
func (p reviewPass) leftUnread() string {
	switch n := len(p.unread.commits); n {
	case 0:
		return ""
	case 1:
		return "; one commit hasn't been reviewed as it is now"
	default:
		return fmt.Sprintf("; %d commits haven't been reviewed as they are now", n)
	}
}

// testFixesUnread says that the last review's fixes in tests alone, for a must fix or
// should fix, have had no review, to follow how a clean one ended. It names their commits,
// which may hold other fixes too, but not once a rebase has replaced them: the unread
// commits then name what each one fixed.
func (p reviewPass) testFixesUnread() string {
	var commits []string
	for _, f := range p.last().fixedMustOrShouldFix() {
		if !f.Outcome.InTests {
			continue
		}
		for _, c := range f.Outcome.Commits {
			if sha := shortSHA(string(c)); !slices.Contains(commits, sha) {
				commits = append(commits, sha)
			}
		}
	}
	if len(commits) == 0 {
		return ""
	}
	named := " (" + strings.Join(commits, ", ") + ")"
	if p.unread.rebased {
		named = ""
	}
	return ". Fixes made in tests alone for must fix or should fix findings" + named + " haven't been reviewed again"
}

// noneReported: no reviewer reported in any of the PR's reviews.
func (p reviewPass) noneReported() bool {
	return !slices.ContainsFunc(slices.Concat(p.before, p.reviews), func(r AutomatedReview) bool { return !r.noneReported() })
}

// A summarySection is a heading of a summary and its findings' lines.
type summarySection struct {
	heading string
	lines   []string
}

// findings are the pass's findings under the headings of their outcomes, in
// the order the template gives them. A recorded one, a nitpick about a commit
// message or the history, is left out, and so is one whose defect has another line
// (withoutLines).
//
// It refuses an outcome recorded in words. So none it lists is withdrawn or not
// a defect: no severity an author gives goes with either (fitting).
func (p reviewPass) findings(base string) ([]summarySection, error) {
	hidden := p.withoutLines()
	lines := map[string][]string{}
	for _, r := range p.reviews {
		for _, f := range r.Findings {
			switch {
			case f.Outcome.Kind == OutcomeOpen:
				return nil, fmt.Errorf("finding %d.%d has no outcome recorded yet", r.Number, f.Number)
			case f.Outcome.inWords():
				return nil, fmt.Errorf("finding %d.%d has its outcome recorded only in words", r.Number, f.Number)
			case f.Outcome.Kind == OutcomeRecorded || hidden[f.ID]:
				continue
			}
			heading, line := f.summaryLine(base)
			lines[heading] = append(lines[heading], line)
			if f.Outcome.Kind == OutcomeFixed && f.Outcome.leftForUser() {
				lines["Left for you"] = append(lines["Left for you"], withWhy(f.summaryTitle(), f.Outcome.LeftUndone.Why))
			}
		}
	}
	var sections []summarySection
	for _, heading := range []string{"Fixed", "Left for later", "Already on " + base, "Left for you"} {
		if lines[heading] != nil {
			sections = append(sections, summarySection{heading, lines[heading]})
		}
	}
	return sections, nil
}

// withoutLines are the pass's findings that have no line in its summary, by ID. A
// defect raised again in the pass has one line, for the latest finding of it that
// settled something. A finding still open from a review of the pass settled
// nothing, so the line stays with the finding that was left for the user there: the
// latest, when it repeats several. When another finding settled that one, the open
// one has a line of its own.
func (p reviewPass) withoutLines() map[string]bool {
	// In order, but with a review's findings still open last: another finding of the
	// review may have settled the one they repeat.
	var raised []Finding
	for _, r := range p.reviews {
		for _, stillOpen := range []bool{false, true} {
			for _, f := range r.Findings {
				if f.StillOpen() == stillOpen {
					raised = append(raised, f)
				}
			}
		}
	}
	hidden := map[string]bool{}
	keeperOf := map[string]int{} // a finding's ID → which of raised has the line of its defect
	for i, f := range raised {
		var earlier []int // which of raised have had the lines of the defects f repeats
		for _, one := range f.ofDefect() {
			if e, inPass := keeperOf[one.Repeats]; inPass {
				earlier = append(earlier, e)
			}
		}
		slices.Sort(earlier)
		keeper := i
		if f.StillOpen() {
			for _, e := range earlier {
				if raised[e].Outcome.leftForUser() && !hidden[raised[e].ID] {
					keeper = e
				}
			}
		}
		if keeper != i { // the lines of the defects f repeats become one, but for any already settled
			for id, e := range keeperOf {
				if slices.Contains(earlier, e) && !hidden[raised[e].ID] {
					keeperOf[id] = keeper
				}
			}
		}
		for _, other := range append(earlier, i) {
			if other != keeper {
				hidden[raised[other].ID] = true
			}
		}
		for _, one := range f.ofDefect() {
			keeperOf[one.ID] = keeper
		}
	}
	return hidden
}

// summaryLine is the line in a summary of a finding with an outcome the
// summary lists, and the heading it goes under. Under Fixed and Already on
// <base> it starts with the finding's severity; under the others it starts with
// summaryTitle.
func (f Finding) summaryLine(base string) (heading, line string) {
	o := f.Outcome
	switch {
	case o.Kind == OutcomeFixed:
		return "Fixed", fmt.Sprintf("%s (%s)", f.titleWithSeverity(), strings.Join(o.fixedIn("PR description"), ", "))
	case o.Kind == OutcomeLeftForUser:
		return "Left for you", withWhy(f.summaryTitle(), f.whyLeft())
	}
	// The one kind left: a proposal.
	if f.PreExisting {
		return "Already on " + base, withWhy(f.titleWithSeverity(), o.Why)
	}
	return "Left for later", withWhy(f.summaryTitle(), o.Why)
}

// summaryTitle is the finding's title, after its severity only when a reviewer
// gave another.
func (f Finding) summaryTitle() string {
	if slices.ContainsFunc(f.ofDefect(), func(one Finding) bool { return one.ReviewerSeverity != f.Severity }) {
		return f.titleWithSeverity()
	}
	return f.titleWithReviewers()
}

func (f Finding) titleWithSeverity() string {
	var given []string
	for _, one := range f.ofDefect() {
		given = append(given, string(one.ReviewerSeverity))
	}
	return fmt.Sprintf("[%s] %s", besideReviewers(string(f.Severity), given...), f.titleWithReviewers())
}

// titleWithReviewers is the finding's title, with both reviewers when each raised
// the defect.
func (f Finding) titleWithReviewers() string {
	raisedBy := func(reviewer string) bool {
		return slices.ContainsFunc(f.ofDefect(), func(one Finding) bool { return one.Reviewer == reviewer })
	}
	if raisedBy(reviewerClaude) && raisedBy(reviewerCodex) {
		return f.Title + ", raised by the Claude reviewer and Codex"
	}
	return f.Title
}

// whyLeft is why the finding was left for the user, in a few words. What the
// author made of it comes before whether the reviews disagreed about it.
func (f Finding) whyLeft() string {
	why := f.Outcome.Why
	if f.Flipped {
		why = "reviews disagreed about it"
	}
	switch {
	case f.StillOpen():
		return "still open from an earlier review"
	case f.Severity == SeverityDisputed:
		return strings.TrimSuffix("disputed, "+why, ", ")
	case f.Severity == SeverityUncertain:
		return "couldn't be settled"
	}
	return why
}

// withWhy is a finding's line, with why after a dash when there's a why.
func withWhy(finding, why string) string {
	if why == "" {
		return finding
	}
	return finding + " — " + why
}

// reviewList names reviews as a sentence does: "review 2", "reviews 1 and 3".
func reviewList(ns []int) string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = fmt.Sprint(n)
	}
	if len(ns) == 1 {
		return "review " + s[0]
	}
	return "reviews " + andList(s)
}

// sentence starts s with a capital, to start a sentence.
func sentence(s string) string { return strings.ToUpper(s[:1]) + s[1:] }
