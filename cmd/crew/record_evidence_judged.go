package main

import (
	"errors"
	"fmt"
	"strings"
)

// EvidenceJudged, an evidence_judged record, says which of a task's acceptance
// criteria crew kept the evidence of after the branch's own work changed, and
// which have their checks run again. The driver writes it before the call that
// runs them (judgeDue). Evidence it keeps counts for Commit too, as well as
// for the commit its check ran on (evidenceStanding).
type EvidenceJudged struct {
	Commit   string            `json:"commit"` // the branch's head the evidence was judged for, in full
	Verdicts []EvidenceVerdict `json:"verdicts"`
}

// EvidenceVerdict is what crew decided about one criterion.
type EvidenceVerdict struct {
	Criterion int    `json:"criterion"`
	Wording   string `json:"wording"`            // the criterion's words then, in full
	Evidence  string `json:"evidence,omitempty"` // its evidence record's ID, unless it has none
	Kept      bool   `json:"kept,omitempty"`     // or else its check runs again
	Reason    string `json:"reason"`
}

func init() { registerPayload("evidence_judged", &EvidenceJudged{}) }

func (r Record) EvidenceJudged() *EvidenceJudged {
	p, _ := r.Payload.(*EvidenceJudged)
	return p
}

func (j *EvidenceJudged) check() error {
	if !fullSHA.MatchString(j.Commit) || len(j.Verdicts) == 0 {
		return errors.New("an evidence_judged record needs its commit in full and its verdicts")
	}
	for _, v := range j.Verdicts {
		if v.Criterion < 1 || strings.TrimSpace(v.Wording) == "" || strings.TrimSpace(v.Reason) == "" {
			return errors.New("an evidence_judged record's verdict needs its criterion, its words and its reason")
		}
		if v.Kept && v.Evidence == "" {
			return fmt.Errorf("an evidence_judged record keeps criterion %d's evidence without naming it", v.Criterion)
		}
	}
	return nil
}

// checkAmong refuses a verdict on evidence that isn't on record for its criterion.
func (j *EvidenceJudged) checkAmong(byID map[string]Record) error {
	for _, v := range j.Verdicts {
		if v.Evidence == "" {
			continue
		}
		if e := byID[v.Evidence].Evidence(); e == nil || e.Criterion != v.Criterion {
			return fmt.Errorf("it judges %s, which isn't evidence for criterion %d", v.Evidence, v.Criterion)
		}
	}
	return nil
}

// verdictOn is the verdict on the evidence record with the ID evidence, if any.
func (j *EvidenceJudged) verdictOn(evidence string) (EvidenceVerdict, bool) {
	if j != nil {
		for _, v := range j.Verdicts {
			if v.Evidence == evidence {
				return v, true
			}
		}
	}
	return EvidenceVerdict{}, false
}
