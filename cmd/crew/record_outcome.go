package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// FindingOutcome, an outcome record, is what the worker did about a finding, in
// the words it writes on the finding's Outcome line (Text). crew outcome writes
// it, and a later one for the same finding stands in its place. Kind and
// StillOpenFrom are what crew decides from: the kind the words start with and,
// for a repeat of one an earlier review left for the user, that review, read
// once by outcomeKind when crew outcome records them.
type FindingOutcome struct {
	Finding       string  `json:"finding"` // the finding record's ID
	Kind          Outcome `json:"kind"`
	StillOpenFrom int     `json:"still_open_from,omitempty"`
	Text          string  `json:"text"`
}

func init() { registerPayload("outcome", &FindingOutcome{}) }

func (r Record) Outcome() *FindingOutcome { p, _ := r.Payload.(*FindingOutcome); return p }

// check says what's missing from an outcome record or wrong with it. Its text
// starts with its kind, and only a finding left for the user is still open
// from an earlier review.
func (o *FindingOutcome) check() error {
	switch {
	case o.Finding == "":
		return errors.New("an outcome record needs its finding")
	case !slices.Contains(outcomes, o.Kind):
		return fmt.Errorf("'%s' isn't an outcome crew knows: give one of %s", o.Kind, orList(outcomes))
	case !strings.HasPrefix(o.Text, string(o.Kind)):
		return fmt.Errorf("an outcome record's text starts with its kind, '%s'", o.Kind)
	case o.StillOpenFrom < 0:
		return errors.New("an outcome record can't be still open from before the first review")
	case o.StillOpenFrom > 0 && o.Kind != OutcomeLeftForUser:
		return errors.New("only a finding left for the user is still open from an earlier review")
	}
	return nil
}

func (o *FindingOutcome) names() link { return link{o.Finding, kindFinding, "names"} }
