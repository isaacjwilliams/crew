package main

import (
	"errors"
	"slices"
	"strings"
)

// SecurityFindings, a security_findings record, is what a security review
// found, one finding an item. crew's driver writes it as the review returns,
// before anything is fixed. The findings stay open until a later
// security_review record says what was done about each.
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

// openSecurityFindings are the findings of the task's newest security review
// that nothing on record says was dealt with: nil when there are none.
func openSecurityFindings(records []Record) []string {
	latest, ok := newest(records, func(r Record) bool { return r.SecurityFindings() != nil || r.SecurityReview() != nil })
	if !ok || latest.SecurityFindings() == nil {
		return nil
	}
	return latest.SecurityFindings().Findings
}
