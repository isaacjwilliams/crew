package main

import (
	"errors"
	"fmt"
)

// EvidenceOverruled, an evidence_overruled record, says that the user wants a
// criterion's check run again, whatever crew kept its evidence for. The evidence
// it names counts for nothing from then on. The driver writes one for each
// criterion that Answering returned in check_again. It holds for good, so it needs
// no place in the driver's order.
type EvidenceOverruled struct {
	Evidence string `json:"evidence"` // the evidence record's ID
}

func init() { registerPayload("evidence_overruled", &EvidenceOverruled{}) }

func (r Record) EvidenceOverruled() *EvidenceOverruled {
	p, _ := r.Payload.(*EvidenceOverruled)
	return p
}

func (o *EvidenceOverruled) check() error {
	if o.Evidence == "" {
		return errors.New("an evidence_overruled record needs its evidence")
	}
	return nil
}

func (o *EvidenceOverruled) checkAmong(byID map[string]Record) error {
	if byID[o.Evidence].Evidence() == nil {
		return fmt.Errorf("it overrules %s, which isn't evidence", o.Evidence)
	}
	return nil
}

// overruled says whether the user has asked for the check that gave evidence to
// run again.
func overruled(records []Record, evidence Record) bool {
	for _, r := range records {
		if o := r.EvidenceOverruled(); o != nil && o.Evidence == evidence.ID {
			return true
		}
	}
	return false
}
