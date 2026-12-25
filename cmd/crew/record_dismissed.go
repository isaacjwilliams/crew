package main

import "fmt"

// Dismissed, a dismissed record, says a lead is through with a spike's report:
// it has been talked over with the user, or used to settle its draft's item. It
// takes the spike off crew status. crew dismiss writes it, for a reported
// spike with the move from WithReader to Delivered, and crew migrate writes one
// for each spike that was done before crew kept them.
type Dismissed struct{}

func init() { registerPayload("dismissed", &Dismissed{}) }

func (r Record) Dismissed() *Dismissed { p, _ := r.Payload.(*Dismissed); return p }

func (*Dismissed) check() error { return nil }

// AwaitsDismissal: the task is a done or reported spike no lead has dismissed
// yet, so crew status keeps it as waiting on the user. It reads the records
// again on each call, as OpenQuestions does: status asks a few times for each
// one, which costs a few small reads.
func (t Task) AwaitsDismissal() (bool, error) {
	if t.Kind() != KindSpike {
		return false, nil
	}
	if st := t.Status(); st != Done && st != Reported {
		return false, nil
	}
	records, err := t.Records()
	if err != nil {
		return false, fmt.Errorf("can't tell whether %s was dismissed: %w", t.ID(), err)
	}
	_, dismissed := dismissal(records)
	return !dismissed, nil
}

// dismissal is the task's dismissed record, if it has one.
func dismissal(records []Record) (Record, bool) {
	for _, r := range records {
		if r.Dismissed() != nil {
			return r, true
		}
	}
	return Record{}, false
}
