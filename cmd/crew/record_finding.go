package main

import (
	"errors"
	"fmt"
	"slices"
)

// A finding record is a Finding (automated_reviews.go) of an automated review. crew
// finding records one as its reviewers agreed on it: a finding under ## Automated
// reviews reads to the same type, with what the worker did about it. The driver
// records one as its reviewer reported it, with its Reviewer.
func init() { registerPayload("finding", &Finding{}) }

const kindFinding = "a finding"

func (r Record) Finding() *Finding { p, _ := r.Payload.(*Finding); return p }

// check says what's missing from a finding record or wrong with it. Its labels
// go only with a severity a reviewer holds it at. On a finding crew finding
// records, flipped goes alone, since a flipped finding's severity line names only
// its severity now and before (SKILL.md step 7 puts its other labels on its
// Verdict line). One a reviewer reported has no such line, and keeps every label.
func (f *Finding) check() error {
	switch {
	case f.Review == "" || f.Number < 1 || f.Title == "":
		return errors.New("a finding record needs its review, its number and its title")
	case !slices.Contains(severities, f.Severity):
		return fmt.Errorf("'%s' isn't a severity crew knows: give one of %s", f.Severity, orList(severities))
	case (f.Split || f.Flipped || f.PreExisting) && !f.Severity.held():
		return fmt.Errorf("a %s finding isn't held at a severity, so it can't be split, flipped or pre-existing", f.Severity)
	case f.Reviewer == "" && f.Place+f.Text != "":
		return errors.New("a finding record that holds a reviewer's words needs the reviewer")
	case f.Reviewer != "" && !f.Severity.held():
		return fmt.Errorf("a reviewer gives a finding one of %s, not %s", orList(heldSeverities), f.Severity)
	case f.Reviewer != "" && f.Split:
		return errors.New("a finding as one reviewer reported it can't be split")
	case f.Reviewer == "" && f.Flipped && (f.Split || f.PreExisting):
		return errors.New("a flipped finding's split or pre-existing label goes on its Verdict line, not its severity")
	case f.Flipped && !f.mustOrShouldFix():
		return fmt.Errorf("only a finding held at must fix or should fix is flipped, not one at %s", f.Severity)
	}
	return nil
}

// checkAmong says what's wrong with the reviewer that raised it, or with the
// finding it repeats, if it names any: the reviewer must have reported in its
// review, and the finding must be of an earlier one.
func (f *Finding) checkAmong(byID map[string]Record) error {
	if review := byID[f.Review].AutomatedReview(); f.Reviewer != "" && !review.reported(f.Reviewer) {
		return fmt.Errorf("'%s' raised it, but didn't report in review %d", f.Reviewer, review.Number)
	}
	if f.Repeats == "" {
		return nil
	}
	earlier := byID[f.Repeats].Finding()
	if earlier == nil {
		return fmt.Errorf("it repeats %s, which no line adds as %s", f.Repeats, kindFinding)
	}
	// readRecords has checked that each finding names a review.
	n, m := byID[f.Review].AutomatedReview().Number, byID[earlier.Review].AutomatedReview().Number
	if m >= n {
		return fmt.Errorf("finding %d.%d repeats %d.%d, but a repeat names a finding of an earlier review", n, f.Number, m, earlier.Number)
	}
	return nil
}

// adds a finding, for its outcome and the user's decision to name.
func (*Finding) adds() string { return kindFinding }

func (f *Finding) names() link { return link{f.Review, kindReview, "names"} }
