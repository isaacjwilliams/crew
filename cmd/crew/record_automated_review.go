package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// An automated_review record is an AutomatedReview (ledger.go), as crew
// automated-review records it: the text under ## Automated reviews reads to
// the same type. Replaces names the record of the same review that a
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
	case r.Number < 1 || r.From == "" || r.Fork == "" || r.Head == "":
		return errors.New("an automated_review record needs its number and the commits it read")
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
		if reviews := reviewRecords(records); len(reviews) > 0 {
			shown = append([]string{"Recorded through crew:"}, reviewLines(reviews)...)
		}
	}
	return withRecordedAbove(ls, reviewsHeading, shown)
}

// reviewLines are the reviews as Markdown: each review, the commits it read
// and its reviewers, and under it each finding with its severity and outcome,
// and the user's decision.
func reviewLines(reviews []recordedReview) []string {
	var out []string
	for _, rr := range reviews {
		r := rr.AutomatedReview()
		who := strings.Join(r.Reviewers, " and ")
		if len(r.Failed) > 0 {
			who += " (" + strings.Join(r.Failed, " and ") + " didn't report)"
		}
		out = append(out, fmt.Sprintf("- Review %d, %s: `%s..%s` (fork point `%s`), by %s",
			r.Number, rr.At.Local().Format(logTime), cut(r.From, 12), cut(r.Head, 12), cut(r.Fork, 12), who))
		for _, f := range rr.findings {
			outcome := "no outcome yet"
			if f.outcome != nil {
				outcome = f.outcome.Outcome().Text
			}
			out = append(out, fmt.Sprintf("  - %d.%d [%s] %s: %s", r.Number, f.Finding().Number, f.Finding().agreed(), f.Finding().Title, outcome))
			if f.decided != nil {
				out = append(out, "    - decided by the user: "+f.decided.UserDecided().Decision)
			}
		}
		switch missing := r.FindingCount - len(rr.findings); {
		case r.FindingCount == 0:
			out = append(out, "  - no findings")
		case missing > 0:
			out = append(out, fmt.Sprintf("  - %d of its %d findings not recorded yet", missing, r.FindingCount))
		}
	}
	return out
}

// agreed is the finding's severity with its labels, as its Agreed severity
// line starts (Finding.readSeverity).
func (f Finding) agreed() string {
	s := string(f.Severity)
	if f.PreExisting {
		s = "pre-existing: " + s
	}
	switch {
	case f.Split:
		s = "split: held at " + s
	case f.Flipped:
		s = "flipped: " + s
	}
	return s
}
