package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// An automated_review record is an AutomatedReview (automated_reviews.go), as crew
// automated-review and the driver record it: the text under ## Automated reviews
// reads to the same type. Replaces names the record of the same review that a
// pr-review step 8 cut short recorded first.
func init() {
	registerPayload("automated_review", &AutomatedReview{})
	registerView(reviewsHeading, withReviews)
}

const kindReview = "an automated review"

func (r Record) AutomatedReview() *AutomatedReview { p, _ := r.Payload.(*AutomatedReview); return p }

// check says what's missing from a review record or wrong with it.
func (r *AutomatedReview) check() error {
	switch {
	case r.Number < 1:
		return errors.New("an automated_review record needs its number")
	case (r.From == "" || r.Fork == "" || r.Head == "") && r.From+r.Fork+r.Head != "":
		// crew migrate records a review whose Range line it couldn't read
		// with none of the three.
		return errors.New("an automated_review record needs the commits it read: from, fork point and head")
	case len(r.Reviewers) == 0:
		return errors.New("an automated_review record needs the reviewers that ran it")
	case r.FindingCount < 0:
		return errors.New("an automated_review record can't have fewer than no findings")
	}
	for _, name := range slices.Concat(r.Reviewers, r.Failed) {
		if !slices.Contains(reviewers, name) {
			return fmt.Errorf("'%s' isn't a reviewer crew knows: give %s", name, orList(reviewers))
		}
	}
	for _, name := range r.Failed {
		if !slices.Contains(r.Reviewers, name) {
			return fmt.Errorf("'%s' failed but isn't among the reviewers that ran it (%s)", name, strings.Join(r.Reviewers, ", "))
		}
	}
	switch {
	case r.Rounds < 0:
		return errors.New("an automated_review record can't have fewer than no rounds")
	case r.Rounds > 0 && !(r.reported(reviewerCodex) && r.reported(reviewerClaude)):
		return errors.New("an automated_review record has rounds only when both reviewers ran it and reported")
	case len(r.CodexRuns) > 0 && !slices.Contains(r.Reviewers, reviewerCodex):
		return errors.New("an automated_review record has runs of Codex only when Codex ran it")
	}
	return nil
}

func (*AutomatedReview) adds() string { return kindReview }

// names is the review this one replaces, if any.
func (r *AutomatedReview) names() link {
	if r.Replaces == "" {
		return link{}
	}
	return link{r.Replaces, kindReview, "names"}
}

const reviewsHeading = "## Automated reviews"

// withReviews is the task file's lines with the automated reviews recorded
// through crew under Automated reviews, above the reviews' text
// (withRecordedAbove), which keeps the reasoning the records don't. When crew
// can't read the records, the section says why; before crew migrate, there are
// none to show.
func withReviews(t Task, ls []string) []string {
	records, unread := t.Records()
	var shown []string
	switch {
	case errors.Is(unread, errNotMigrated):
	case unread != nil:
		shown = []string{"crew can't read the automated reviews recorded through crew: " + unread.Error()}
	default:
		// The text below tells of a review the pr-review skill recorded again, so
		// the records' view says where it comes from.
		if reviews := reviewRecords(records); len(reviews) > 0 {
			shown = append([]string{"Recorded through crew:"}, reviewLines(reviews)...)
		}
	}
	return withRecordedAbove(ls, reviewsHeading, shown)
}

// reviewLines are the reviews as Markdown: each review, the commits it read
// and its reviewers, and under it each finding with its severity and outcome,
// and the user's decision. The severity is the author's once it has given a
// verdict, with the reviewer's beside it when they or their labels differ. A
// defect several findings are about shows once, with each reviewer's words. A
// review the driver ran has no text in the task file, so what Codex's runs cost
// and each finding's words are shown too.
func reviewLines(reviews []recordedReview) []string {
	var out []string
	for _, review := range reviews {
		r := review.AutomatedReview()
		who := andList(r.Reviewers)
		if len(r.Failed) > 0 {
			who += " (" + andList(r.Failed) + " didn't report)"
		}
		out = append(out, fmt.Sprintf("- Review %d, %s: `%s..%s` (fork point `%s`), by %s",
			r.Number, review.At.Local().Format(logTime), cut(r.From, 12), cut(r.Head, 12), cut(r.Fork, 12), who))
		for _, run := range r.CodexRuns {
			cost := "  - a run of Codex cost: " + run.Cost
			if run.Failed != "" {
				cost += "; its report wasn't taken: " + oneLine(run.Failed)
			}
			out = append(out, cost)
		}
		for _, defect := range review.defects() {
			finding, raised := defect.judged(), defect.ofDefect()
			outcome := "no outcome yet"
			if defect.outcome != nil {
				outcome = finding.Outcome.sentence()
			}
			var given []string
			for _, f := range raised {
				given = append(given, f.Finding().agreed())
			}
			out = append(out, fmt.Sprintf("  - %d.%d [%s] %s: %s", r.Number, finding.Number, besideReviewers(finding.agreed(), given...), finding.Title, outcome))
			for i, f := range raised {
				if f.Finding().Reviewer == "" {
					continue // its words are in the task file
				}
				as := ""
				if i > 0 {
					as = fmt.Sprintf(", as %d.%d [%s] %s", r.Number, f.Finding().Number, given[i], f.Finding().Title)
				}
				out = append(out, f.Finding().raisedLines(as)...)
			}
			for _, f := range raised {
				if f.decided != nil {
					out = append(out, "    - the user decided: "+f.decided.UserDecided().Decision)
				}
			}
		}
		// The review's record says how many findings it has; the skill records
		// each one after it.
		missing := r.FindingCount - len(review.findings)
		if r.FindingCount == 0 {
			out = append(out, "  - no findings")
		} else if missing > 0 {
			out = append(out, fmt.Sprintf("  - %d of its %d findings not recorded yet", missing, r.FindingCount))
		}
	}
	return out
}

// raisedLines are who raised the finding and where it points, then as, which says
// how it's listed when that's under another finding, and its reviewer's words.
func (f *Finding) raisedLines(as string) []string {
	raised := "    - " + f.Reviewer
	if f.Place != "" {
		raised += ", at " + oneLine(f.Place)
	}
	out := []string{raised + as + ":"}
	for l := range strings.SplitSeq(blockquote(f.Text), "\n") {
		out = append(out, "      "+l)
	}
	return out
}
