package main

import (
	"errors"
	"slices"
	"strings"
)

// SecurityFindings, a security_findings record, is what a security review found,
// one finding an item. crew's driver writes it as the review returns, before
// anything is fixed. The findings stay open until a SecurityReview, written after
// them, says what was done about each.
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

// openSecurityFindings is the record of the task's last security findings, while
// no security review recorded since says what was done about them. It goes by the
// order the records were written in, not by their times: a review written on a
// machine whose clock is behind still settles the findings it follows.
func openSecurityFindings(records []Record) (Record, bool) {
	for _, r := range slices.Backward(records) {
		switch {
		case r.SecurityReview() != nil:
			return Record{}, false
		case r.SecurityFindings() != nil:
			return r, true
		}
	}
	return Record{}, false
}
