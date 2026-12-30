package main

import (
	"errors"
	"fmt"
	"strings"
)

// EvidenceShortened, an evidence_shortened record, is what the PR says a check showed,
// in place of all that its evidence record holds. The driver writes one for each
// criterion that ShorteningEvidence returned. A later one for the same evidence
// replaces it, and evidence gathered again has none.
type EvidenceShortened struct {
	Evidence string `json:"evidence"` // the evidence record's ID
	Shows    string `json:"shows"`
}

func init() { registerPayload("evidence_shortened", &EvidenceShortened{}) }

func (r Record) EvidenceShortened() *EvidenceShortened {
	p, _ := r.Payload.(*EvidenceShortened)
	return p
}

func (s *EvidenceShortened) check() error {
	if s.Evidence == "" || strings.TrimSpace(s.Shows) == "" {
		return errors.New("an evidence_shortened record needs its evidence and what it shows")
	}
	return nil
}

func (s *EvidenceShortened) checkAmong(byID map[string]Record) error {
	if byID[s.Evidence].Evidence() == nil {
		return fmt.Errorf("it shortens %s, which isn't evidence", s.Evidence)
	}
	return nil
}

// shownOnPR is what the PR says evidence showed: the newest shorter text recorded for
// it, or else all that it holds.
func shownOnPR(records []Record, evidence Record) string {
	r, shortened := newest(records, func(r Record) bool {
		s := r.EvidenceShortened()
		return s != nil && s.Evidence == evidence.ID
	})
	if shortened {
		return r.EvidenceShortened().Shows
	}
	return evidence.Evidence().Shows
}
