package main

import (
	"errors"
	"slices"
	"strings"
)

// SecurityReview, a security_review record, is a high-risk task's
// /security-review: what it found, and what was done about each finding. The
// driver writes it as the review returns when it found nothing, or else once its
// findings are dealt with, and crew migrate from one typed in a task file. A later
// record replaces it.
type SecurityReview struct {
	Findings string `json:"findings"`
}

func init() { registerPayload("security_review", &SecurityReview{}) }

func (r Record) SecurityReview() *SecurityReview { p, _ := r.Payload.(*SecurityReview); return p }

func (s *SecurityReview) check() error {
	if strings.TrimSpace(s.Findings) == "" {
		return errors.New("a security_review record needs its findings")
	}
	return nil
}

// AwaitsSecurityReview: the task is high risk, and either no security review is
// recorded for it or a finding of its review is still open. It fails for a
// high-risk task whose records it can't read, before crew migrate say, rather
// than take there to be none. Its callers say there's no review yet in either
// case: one is recorded only once its findings are dealt with. The hand-over also
// refuses a finding open at any other risk itself (checkReadyForUser).
func (t Task) AwaitsSecurityReview() (bool, error) {
	if t.Risk() != RiskHigh {
		return false, nil
	}
	records, err := t.Records()
	if err != nil {
		return false, err
	}
	_, reviewed := securityReviewRecord(records)
	_, open := openSecurityFindings(records)
	return !reviewed || open, nil
}

// securityReviewRecord is the task's last security review recorded through crew,
// if there is one. It goes by the records' order once the driver has recorded
// anything of the task, and by time before that.
func securityReviewRecord(records []Record) (Record, bool) {
	isReview := func(r Record) bool { return r.SecurityReview() != nil }
	if slices.ContainsFunc(records, Record.isDrivers) {
		return lastDriverRecord(records, isReview)
	}
	return newest(records, isReview)
}
