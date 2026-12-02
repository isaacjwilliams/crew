package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// An automated_review record is an AutomatedReview (automated_reviews.go), as crew
// automated-review records it: the text under ## Automated reviews reads to
// the same type. Replaces names the record of the same review that a
// pr-review step 8 cut short recorded first.
func init() { registerPayload("automated_review", &AutomatedReview{}) }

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
