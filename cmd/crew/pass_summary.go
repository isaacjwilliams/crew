package main

// The summary of a pass of automated review: the comment
// templates/review-comment.md describes, written from its reviews' records.

import (
	"fmt"
	"slices"
	"strings"
)

// passSummary is the summary of a pass of automated review, as
// templates/review-comment.md asks for it, from the task's reviews alone
// (Task.AutomatedReviews), oldest first. The pass is the reviews from number
// first on. A pass starts after the last summary posted, so one that starts
// after review 1 follows an earlier summary. base is the PR's base branch. It
// fails on a finding of the pass with no outcome recorded: a pass ends only
// once each has one.
func passSummary(reviews []AutomatedReview, first int, base string) (string, error) {
	i := slices.IndexFunc(reviews, func(r AutomatedReview) bool { return r.Number == first })
	if i < 0 {
		return "", fmt.Errorf("there's no review %d to start the pass", first)
	}
	p := reviewPass{before: reviews[:i], reviews: reviews[i:]}
	sections, err := p.findings(base)
	if err != nil {
		return "", err
	}
	sentences := slices.Concat([]string{p.opening()}, p.who(), []string{p.read(), p.ending()})
	out := "## Automated review\n\n" + strings.Join(sentences, " ") + "\n"
	for _, s := range sections {
		out += "\n**" + s.heading + "**\n- " + strings.Join(s.lines, "\n- ") + "\n"
	}
	return out, nil
}

// A reviewPass is the reviews of a pass, oldest first, and the task's reviews
// before them.
type reviewPass struct {
	before, reviews []AutomatedReview
}

func (p reviewPass) single() bool          { return len(p.reviews) == 1 }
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
	case p.reviews[0].Number > 1:
		return plural(n, "more automated review") + " of this PR ran since the last summary."
	case p.last().fixedMustOrShouldFix():
		return plural(n, "automated review") + " ran on this PR."
	}
	return plural(n, "automated review") + " ran before this PR was ready for you."
}

// who says who reviewed: with Codex or not, whether they answered each
// other's findings, and the reviews one did alone.
func (p reviewPass) who() []string {
	each := "Each was"
	if p.single() {
		each = "It was"
	}
	var out []string
	switch withCodex := p.numbers(func(r AutomatedReview) bool { return slices.Contains(r.Reviewers, reviewerCodex) }); len(withCodex) {
	case len(p.reviews):
		out = append(out, each+" by a Claude reviewer and Codex.")
	case 0:
		out = append(out, each+" by a Claude reviewer.")
	default:
		out = append(out, "Each was by a Claude reviewer, and "+reviewList(withCodex)+" by Codex too.")
	}
	if rounds := p.numbers(func(r AutomatedReview) bool { return r.Rounds > 0 }); len(rounds) > 0 {
		out = append(out, "They answered each other's findings"+p.in(rounds, "in each")+".")
	}
	for _, pair := range []struct{ failed, other string }{{reviewerCodex, reviewerClaude}, {reviewerClaude, reviewerCodex}} {
		alone := p.numbers(func(r AutomatedReview) bool { return r.failed(pair.failed) && r.reported(pair.other) })
		if len(alone) == 0 {
			continue
		}
		those := "those"
		switch {
		case p.single():
			those = "it"
		case len(alone) == len(p.reviews):
			those = "them"
		case len(alone) == 1:
			those = "that one"
		}
		out = append(out, fmt.Sprintf("%s didn't report%s, so %s did %s alone.",
			sentence(summaryNames[pair.failed]), p.in(alone, "in any of them"), summaryNames[pair.other], those))
	}
	return out
}

// summaryNames are how the summary names each reviewer mid-sentence.
var summaryNames = map[string]string{reviewerClaude: "the Claude reviewer", reviewerCodex: "Codex"}

// read says what the pass's reviews read: the whole PR, or only the commits
// since the review before.
func (p reviewPass) read() string {
	whole := p.numbers(func(r AutomatedReview) bool { return r.From == r.Fork })
	switch {
	case len(whole) == len(p.reviews) && p.single():
		return "It read the whole PR."
	case len(whole) == len(p.reviews):
		return "Each read the whole PR."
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

// ending says how the last review ended. When more than one way fits, the
// first wins.
func (p reviewPass) ending() string {
	last, theLast := p.last(), "The last"
	if p.single() {
		theLast = "It"
	}
	improvements := 0
	for _, f := range last.Findings {
		if f.Outcome.Kind == OutcomeFixed {
			improvements++
		}
	}
	switch {
	case last.Clean() && improvements == 1:
		return theLast + " came back clean; the small improvement made after it hasn't been reviewed again."
	case last.Clean() && improvements > 1:
		return fmt.Sprintf("%s came back clean; the %d small improvements made after it haven't been reviewed again.", theLast, improvements)
	case last.Clean():
		return theLast + " came back clean."
	case last.fixedMustOrShouldFix():
		return fmt.Sprintf("Review didn't settle after %s, so this PR isn't ready yet. The latest fixes haven't been reviewed again.", plural(len(p.reviews), "review"))
	case p.noneReported():
		return "None could finish, so this PR hasn't had an automated review."
	case last.reported(reviewerCodex):
		return "The Claude reviewer couldn't finish " + strings.ToLower(theLast) + ", so only Codex has seen the latest fixes."
	}
	return theLast + " couldn't finish, so the latest fixes haven't been reviewed again."
}

// noneReported: no reviewer reported in any of the PR's reviews.
func (p reviewPass) noneReported() bool {
	return !slices.ContainsFunc(slices.Concat(p.before, p.reviews), AutomatedReview.anyReported)
}

func (r AutomatedReview) failed(reviewer string) bool { return slices.Contains(r.Failed, reviewer) }

// reported: the reviewer ran the review and reported.
func (r AutomatedReview) reported(reviewer string) bool {
	return slices.Contains(r.Reviewers, reviewer) && !r.failed(reviewer)
}

// anyReported: some reviewer ran the review and reported.
func (r AutomatedReview) anyReported() bool { return len(r.Failed) < len(r.Reviewers) }

// A summarySection is a heading of a summary and its findings' lines.
type summarySection struct {
	heading string
	lines   []string
}

// findings are the pass's findings under the headings of their outcomes, in
// the order the template gives them. A finding a later one of the pass
// repeats is left out, so the repeat shows its latest outcome, and so is a
// withdrawn one.
func (p reviewPass) findings(base string) ([]summarySection, error) {
	sections := []summarySection{headingFixed: {heading: "Fixed"}, headingSetAside: {heading: "Set aside"},
		headingLeftForLater: {heading: "Left for later"}, headingAlreadyOnBase: {heading: "Already on " + base},
		headingLeftForYou: {heading: "Left for you"}}
	repeated := map[string]bool{}
	for _, r := range p.reviews {
		for _, f := range r.Findings {
			if f.Repeats != "" {
				repeated[f.Repeats] = true
			}
		}
	}
	for _, r := range p.reviews {
		for _, f := range r.Findings {
			switch {
			case f.Outcome.Kind == OutcomeOpen:
				return nil, fmt.Errorf("finding %d.%d has no outcome recorded yet", r.Number, f.Number)
			case repeated[f.ID] || f.Outcome.Kind == OutcomeWithdrawn:
				continue
			}
			heading, line := f.summaryLine()
			sections[heading].lines = append(sections[heading].lines, line)
		}
	}
	return slices.DeleteFunc(sections, func(s summarySection) bool { return len(s.lines) == 0 }), nil
}

// The headings of a summary, in the order its sections list them.
const (
	headingFixed = iota
	headingSetAside
	headingLeftForLater
	headingAlreadyOnBase
	headingLeftForYou
)

// summaryLine is the line in a summary of a finding with an outcome, and the
// heading it goes under.
func (f Finding) summaryLine() (heading int, line string) {
	o := f.Outcome
	switch {
	case o.Kind == OutcomeFixed:
		in, _, _ := strings.Cut(strings.TrimPrefix(o.words(), "in "), ";")
		return headingFixed, fmt.Sprintf("[%s] %s (%s)", f.Severity, f.Title, in)
	case o.Kind == OutcomeNotADefect:
		return headingSetAside, withWhy(f.Title, o.words())
	case o.Kind == OutcomeLeftForUser && f.PreExisting:
		return headingAlreadyOnBase, withWhy(fmt.Sprintf("[%s] %s", f.Severity, f.Title), f.whyLeft())
	case o.Kind == OutcomeLeftForUser:
		return headingLeftForYou, withWhy(f.Title, f.whyLeft())
	}
	return headingLeftForLater, f.Title // a proposal, or recorded
}

// whyLeft is why the finding was left for the user, in a few words.
func (f Finding) whyLeft() string {
	words := f.Outcome.words()
	switch {
	case f.StillOpen():
		return "still open from an earlier review"
	case f.PreExisting:
		return strings.TrimPrefix(words, "pre-existing, ") // the size of its fix
	case f.Flipped:
		return "reviews disagreed about it"
	case f.Severity == SeverityDisputed:
		return strings.TrimSuffix("disputed, "+words, ", ")
	case f.Severity == SeverityUncertain:
		return "couldn't be settled"
	}
	return words
}

// words are what the outcome says after its kind, up to a proposal it names,
// which a summary leaves out: "a day's work" of "left for the user: a day's
// work; proposal 013-d.md".
func (o FindingOutcome) words() string {
	words := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(o.Text, string(o.Kind)), ":"))
	words, _, _ = strings.Cut(words, "; proposal ")
	return words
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
