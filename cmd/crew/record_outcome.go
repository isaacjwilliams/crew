package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// FindingOutcome, an outcome record, is what the worker did about a finding, in
// the words it writes on the finding's Outcome line (Text). crew outcome writes
// it, and a later one for the same finding stands in its place. Kind,
// StillOpenFrom and InDescription are what crew decides from: the kind the words
// start with; for a repeat of one an earlier review left for the user, that
// review; and whether a fix was to the PR's description, which no commit holds.
// readOutcomeWords reads them once, when crew outcome records the words.
//
// It can also hold the author's own judgement of the finding, which replaces
// the reviewer's wherever crew reads the finding (recordedFinding.judged). crew
// outcome records none.
type FindingOutcome struct {
	Finding       string  `json:"finding"` // the finding record's ID
	Kind          Outcome `json:"kind"`
	StillOpenFrom int     `json:"still_open_from,omitempty"`
	InDescription bool    `json:"in_description,omitempty"`
	Text          string  `json:"text"`

	// The author's verdict, and the severity it holds the finding at.
	Verdict  Verdict  `json:"verdict,omitempty"`
	Severity Severity `json:"severity,omitempty"`
	// The finding's labels that the author kept. Any of them goes with any
	// verdict.
	Flipped     bool `json:"flipped,omitempty"`
	PreExisting bool `json:"pre_existing,omitempty"`
	Repeat      bool `json:"repeat,omitempty"`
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
	case o.InDescription && o.Kind != OutcomeFixed:
		return errors.New("only a fixed finding is fixed in the PR description")
	}
	return o.checkVerdict()
}

// checkVerdict says what's wrong with the author's part of an outcome record:
// it gives all of it or none, and the severity and the outcome both go with the
// verdict. AutomatedReview.Clean rests on that: a must fix the author agrees
// with but settles as not a defect would leave the review clean, and so would a
// fix to one it disputes.
func (o *FindingOutcome) checkVerdict() error {
	switch {
	case (o.Verdict == "") != (o.Severity == ""):
		return errors.New("an outcome record has both the author's verdict and its severity, or neither")
	case o.Verdict == "" && (o.Flipped || o.PreExisting || o.Repeat):
		return errors.New("an outcome record keeps its finding's labels only with a verdict")
	case o.Verdict == "":
		return nil
	case !slices.Contains(verdicts, o.Verdict):
		return fmt.Errorf("'%s' isn't a verdict crew knows: give one of %s", o.Verdict, orList(verdicts))
	case !slices.Contains(severities, o.Severity):
		return fmt.Errorf("'%s' isn't a severity crew knows: give one of %s", o.Severity, orList(severities))
	case !slices.Contains(o.Verdict.severities(), o.Severity):
		return fmt.Errorf("the verdict '%s' goes with the severity %s, not %s", o.Verdict, orList(o.Verdict.severities()), o.Severity)
	case !slices.Contains(o.Verdict.outcomes(), o.Kind):
		return fmt.Errorf("the verdict '%s' goes with the outcome %s, not '%s'", o.Verdict, orList(o.Verdict.outcomes()), o.Kind)
	}
	return nil
}

// checkAmong says which label the author kept that its finding doesn't carry,
// or that it dropped the repeat label of a finding still open from an earlier
// review.
func (o *FindingOutcome) checkAmong(byID map[string]Record) error {
	f := byID[o.Finding].Finding() // readRecords has checked that it's there
	for _, label := range []struct {
		name          string
		kept, carried bool
	}{
		{"flipped", o.Flipped, f.Flipped},
		{"pre-existing", o.PreExisting, f.PreExisting},
		{"repeat", o.Repeat, f.Repeats != ""},
	} {
		if label.kept && !label.carried {
			return fmt.Errorf("it keeps the label %s, which its finding, %s, doesn't carry", label.name, o.Finding)
		}
	}
	if o.Verdict != "" && o.StillOpenFrom > 0 && f.Repeats != "" && !o.Repeat {
		return fmt.Errorf("it's still open from an earlier review, but doesn't keep the label repeat, which its finding, %s, carries", o.Finding)
	}
	return nil
}

func (o *FindingOutcome) names() link { return link{o.Finding, kindFinding, "names"} }
