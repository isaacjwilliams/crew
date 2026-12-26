package main

import (
	"errors"
	"slices"
	"strings"
)

// SecurityFindings, a security_findings record, is what a security review found,
// one finding an item. crew's driver writes it as the review returns, before
// anything is fixed. The findings stay open until a SecurityReview written after
// them says what was done about each.
type SecurityFindings struct {
	Findings []string `json:"findings"`
}

func init() { registerPayload("security_findings", &SecurityFindings{}) }

func (r Record) SecurityFindings() *SecurityFindings {
	p, _ := r.Payload.(*SecurityFindings)
	return p
}

func (s *SecurityFindings) check() error {
	if len(s.Findings) == 0 {
		return errors.New("a security_findings record needs at least one finding")
	}
	if slices.ContainsFunc(s.Findings, func(f string) bool { return strings.TrimSpace(f) == "" }) {
		return errors.New("a security_findings record has an empty finding")
	}
	return nil
}

// lastSecurityFindings is the record of what the task's last security review to
// find something found, if there is one.
func lastSecurityFindings(records []Record) (Record, bool) {
	return lastDriverRecord(records, func(r Record) bool { return r.SecurityFindings() != nil })
}

// openSecurityFindings is the record of the task's last security findings, while
// no security review settles them.
func openSecurityFindings(records []Record) (Record, bool) {
	last, found := lastSecurityFindings(records)
	return last, found && !slices.ContainsFunc(records, last.settledBy)
}

// settledBy says whether review is a security review written after r's findings,
// which says what was done about them. It goes by what the review says it comes
// after (setAfter), so neither a clock nor a merge of two clones' records
// changes the answer.
func (r Record) settledBy(review Record) bool {
	return review.SecurityReview() != nil && slices.Contains(review.After, r.ID)
}
