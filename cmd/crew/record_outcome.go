package main

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// FindingOutcome, an outcome record, is what the worker did about a finding. A
// later one for the same finding stands in its place.
//
// One made from what AddressingReview returned (returnedOutcome) holds each fact
// in a field, and the author's own judgement of the finding, which replaces the
// reviewer's wherever crew reads the finding (recordedFinding.judged).
//
// One crew outcome wrote holds no verdict. Its Text is the words the worker
// writes on the finding's Outcome line, and Kind, StillOpenFrom and
// InDescription are all that readOutcomeWords read from them.
type FindingOutcome struct {
	Finding string  `json:"finding"` // the finding record's ID
	Kind    Outcome `json:"kind"`
	worker.Handling
	Text string `json:"text,omitempty"` // only without a verdict

	// The author's verdict, and the severity it holds the finding at.
	Verdict  Verdict  `json:"verdict,omitempty"`
	Severity Severity `json:"severity,omitempty"`
	// The finding's labels that the author kept. Any of them goes with any
	// verdict.
	Flipped     bool `json:"flipped,omitempty"`
	PreExisting bool `json:"pre_existing,omitempty"`
	Repeat      bool `json:"repeat,omitempty"`

	// SameAs is the ID of the record of the finding this one is one defect with, an
	// earlier one of the same review, when the author matched them. Only an outcome
	// AddressingReview returned has it (returnedOutcome). Code that reads findings
	// joins the two (recordedReview.defects).
	SameAs string `json:"same_as,omitempty"`
}

// approaches are what the author can decide about the approach an earlier fix took.
var approaches = []string{"kept", "changed"}

func init() { registerPayload("outcome", &FindingOutcome{}) }

func (r Record) Outcome() *FindingOutcome { p, _ := r.Payload.(*FindingOutcome); return p }

// returnedOutcome is the record of o, which AddressingReview returned for a finding
// of the review whose findings' records have these ids, by number. It refuses a match
// with a number the review doesn't have, which would read as no match.
func returnedOutcome(ids map[int]string, o worker.Outcome) (*FindingOutcome, error) {
	if o.SameAs != 0 && ids[o.SameAs] == "" {
		return nil, fmt.Errorf("finding %d is matched with finding %d, which the review doesn't have", o.Finding, o.SameAs)
	}
	return &FindingOutcome{
		Finding: ids[o.Finding], SameAs: ids[o.SameAs], Kind: Outcome(o.Kind), Handling: o.Handling,
		Verdict: Verdict(o.Verdict), Severity: Severity(o.Severity),
		Flipped: o.Flipped, PreExisting: o.PreExisting, Repeat: o.Repeat,
	}, nil
}

// inWords: crew outcome recorded the outcome, in the worker's own words.
func (o FindingOutcome) inWords() bool { return o.Verdict == "" }

// fixedInCode: a commit fixed the finding, so the fix wasn't to the PR's
// description alone. A fix recorded in words lists no commits, but one that
// isn't in the description is in code.
func (o FindingOutcome) fixedInCode() bool {
	return o.Kind == OutcomeFixed && (!o.InDescription || len(o.Commits) > 0)
}

// leftForUser: the finding is the user's to decide, or what its fix left undone
// is. Only an outcome told in fields says what a fix left undone.
func (o FindingOutcome) leftForUser() bool {
	return o.Kind == OutcomeLeftForUser || o.LeftUndone.Why != "" && o.LeftUndone.Proposal == ""
}

// whollyFixed: the finding was fixed, and the fix left nothing undone. An outcome
// told in words never says so, since crew reads only its kind.
func (o FindingOutcome) whollyFixed() bool {
	return o.Kind == OutcomeFixed && !o.inWords() && o.LeftUndone == worker.LeftUndone{}
}

// fixedIn is what fixed the finding: each commit, by its short SHA, then
// description when the PR's description was fixed too.
func (o FindingOutcome) fixedIn(description string) []string {
	var in []string
	for _, c := range o.Commits {
		in = append(in, shortSHA(string(c)))
	}
	if o.InDescription {
		in = append(in, description)
	}
	return in
}

// sentence tells the outcome to a person, in the style of the forms in
// implementer.md's "Workflow: automated review" step 2: "fixed in abc1234 (2 instances);
// proposal 013-h.md: its fix would cross criterion 3", say. It's the worker's own
// words when it recorded it in words, and otherwise crew's, from the fields.
func (o FindingOutcome) sentence() string {
	if o.inWords() {
		return o.Text
	}
	told := string(o.Kind)
	switch {
	case o.Kind == OutcomeFixed:
		told += " in " + andList(o.fixedIn("the PR description"))
		if o.Instances > 1 {
			told += fmt.Sprintf(" (%d instances)", o.Instances)
		}
		if o.InTests {
			told += ", changing no code but tests"
		}
	case o.Kind == OutcomeProposal:
		told += " " + o.Proposal
	case o.StillOpenFrom > 0:
		told = fmt.Sprintf("%s %d", stillOpenFromReview, o.StillOpenFrom)
	}
	if o.Why != "" {
		told += ": " + o.Why
	}
	switch {
	case o.LeftUndone.Proposal != "":
		told += fmt.Sprintf("; %s %s: %s", OutcomeProposal, o.LeftUndone.Proposal, o.LeftUndone.Why)
	case o.LeftUndone.Why != "":
		told += fmt.Sprintf("; %s: %s", OutcomeLeftForUser, o.LeftUndone.Why)
	}
	if o.Approach.Decided != "" {
		told += fmt.Sprintf("; approach %s: %s", o.Approach.Decided, o.Approach.Why)
	}
	return told
}

// check says what's missing from an outcome record or wrong with it. Only a
// finding left for the user is still open from an earlier review.
func (o *FindingOutcome) check() error {
	switch {
	case o.Finding == "":
		return errors.New("an outcome record needs its finding")
	case !slices.Contains(outcomes, o.Kind):
		return fmt.Errorf("'%s' isn't an outcome crew knows: give one of %s", o.Kind, orList(outcomes))
	case o.inWords() && !strings.HasPrefix(o.Text, string(o.Kind)):
		return fmt.Errorf("an outcome record's text starts with its kind, '%s'", o.Kind)
	case o.StillOpenFrom < 0:
		return errors.New("an outcome record can't be still open from before the first review")
	case o.StillOpenFrom > 0 && o.Kind != OutcomeLeftForUser:
		return errors.New("only a finding left for the user is still open from an earlier review")
	case o.InDescription && o.Kind != OutcomeFixed:
		return errors.New("only a fixed finding is fixed in the PR description")
	}
	if err := o.checkVerdict(); err != nil {
		return err
	}
	if !o.inWords() {
		return o.checkHandling()
	}
	unread := o.Handling
	unread.StillOpenFrom, unread.InDescription = 0, false // readOutcomeWords reads these two
	if !reflect.ValueOf(unread).IsZero() {
		return errors.New("an outcome record says what was done in fields only with the author's verdict")
	}
	return nil
}

// checkHandling says what's wrong with the fields of an outcome a call
// returned: one its kind needs is missing, or one its kind has no use for is
// set, so sentence would leave it out.
func (o *FindingOutcome) checkHandling() error {
	fixed, proposed := o.Kind == OutcomeFixed, o.Kind == OutcomeProposal
	switch {
	case o.Text != "":
		return errors.New("an outcome record with the author's verdict says what was done in its fields, not in a text")
	case fixed && len(o.Commits) == 0 && !o.InDescription:
		return errors.New("a fixed finding names the commits that fixed it, or says the fix is in the PR description")
	case !fixed && (len(o.Commits) > 0 || o.Instances != 0 || o.LeftUndone != worker.LeftUndone{}):
		return errors.New("only a fixed finding has commits, instances or anything left undone")
	case o.InTests && len(o.Commits) == 0:
		return errors.New("only a finding fixed in a commit is fixed in tests alone")
	case o.Instances < 0:
		return errors.New("a fix can't have fewer than no instances")
	case proposed != (o.Proposal != ""):
		return errors.New("a finding whose outcome is a proposal names it, and no other does: a fix names the proposal for what it left undone in left_undone")
	case fixed && o.Why != "":
		return errors.New("a fixed finding has no why: what it left undone goes in left_undone")
	case o.Kind == OutcomeRecorded && o.Why != "":
		return errors.New("a recorded finding has no why")
	case proposed && o.Why == "":
		return errors.New("a proposal says why its fix is large")
	// A disputed or uncertain finding is left for being that, so it needs no why.
	case o.Kind == OutcomeLeftForUser && o.Verdict == VerdictAgree && o.StillOpenFrom == 0 && o.Why == "":
		return errors.New("a finding the author agrees with says why it's left for the user")
	case o.LeftUndone.Proposal != "" && o.LeftUndone.Why == "":
		return errors.New("what a fix left undone says why: what's left, or why its proposal's fix is large")
	case o.Approach != worker.Approach{} && !slices.Contains(approaches, o.Approach.Decided):
		return fmt.Errorf("'%s' isn't what crew knows an approach to be: give one of %s", o.Approach.Decided, orList(approaches))
	case o.Approach.Decided != "" && o.Approach.Why == "":
		return errors.New("an approach says why it's kept, or what it changed to")
	}
	for _, c := range o.Commits {
		if !fullSHA.MatchString(string(c)) {
			return fmt.Errorf("an outcome record names each commit by its full SHA, not '%s'", c)
		}
	}
	return nil
}

// checkVerdict says what's wrong with the author's part of an outcome record:
// it gives all of it or none, its severity goes with its verdict, and the
// outcome goes with its severity.
func (o *FindingOutcome) checkVerdict() error {
	switch {
	case (o.Verdict == "") != (o.Severity == ""):
		return errors.New("an outcome record has both the author's verdict and its severity, or neither")
	case o.Verdict == "" && (o.Flipped || o.PreExisting || o.Repeat):
		return errors.New("an outcome record keeps its finding's labels only with a verdict")
	case o.Verdict == "" && o.SameAs != "":
		return errors.New("an outcome record says its finding is one defect with another only with a verdict")
	case o.Verdict == "":
		return nil
	case !slices.Contains(verdicts, o.Verdict):
		return fmt.Errorf("'%s' isn't a verdict crew knows: give one of %s", o.Verdict, orList(verdicts))
	case !slices.Contains(severities, o.Severity):
		return fmt.Errorf("'%s' isn't a severity crew knows: give one of %s", o.Severity, orList(severities))
	case !slices.Contains(o.Verdict.severities(), o.Severity):
		return fmt.Errorf("the verdict '%s' goes with the severity %s, not %s", o.Verdict, orList(o.Verdict.severities()), o.Severity)
	case !slices.Contains(o.fitting(), o.Kind):
		return fmt.Errorf("with the author's severity %s, the outcome is %s, not '%s'", o.Severity, orList(o.fitting()), o.Kind)
	}
	return nil
}

// fitting are the outcomes that go with the author's severity, by the rules in
// implementer.md's "Workflow: automated review", step 2. A must fix or should
// fix is fixed or left for the user, or proposed when it's pre-existing: any
// other outcome would close it with nobody fixing it or deciding on it. None is
// "not a defect", since a finding the author disputes is the user's to decide.
func (o *FindingOutcome) fitting() []Outcome {
	switch {
	case o.Severity == SeverityDisputed || o.Severity == SeverityUncertain:
		return []Outcome{OutcomeLeftForUser}
	case o.Severity == SeverityNitpick:
		return []Outcome{OutcomeFixed, OutcomeLeftForUser, OutcomeProposal, OutcomeRecorded}
	case o.Severity == SeverityFixLater || o.PreExisting:
		return []Outcome{OutcomeFixed, OutcomeLeftForUser, OutcomeProposal}
	}
	return []Outcome{OutcomeFixed, OutcomeLeftForUser}
}

// checkAmong says which label the author kept that its finding doesn't carry, and
// that a finding it's matched with isn't an earlier one of the same review.
// Of a finding still open from an earlier review, it says that the review named
// isn't earlier than the finding's own, or that the author dropped its repeat
// label. An outcome in words isn't held to those two: crew migrate records what
// a task file says as it stands.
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
	if o.SameAs != "" {
		if first := byID[o.SameAs].Finding(); first == nil || first.Review != f.Review || first.Number >= f.Number {
			return fmt.Errorf("it says its finding, %s, is one defect with %s, which isn't an earlier finding of the same review", o.Finding, o.SameAs)
		}
	}
	if o.Verdict == "" || o.StillOpenFrom == 0 {
		return nil
	}
	// readRecords has checked that each finding names a review.
	if n := byID[f.Review].AutomatedReview().Number; o.StillOpenFrom >= n {
		return fmt.Errorf("it's still open from review %d, but its finding, %s, is in review %d, and only one from an earlier review is still open", o.StillOpenFrom, o.Finding, n)
	}
	if f.Repeats != "" && !o.Repeat {
		return fmt.Errorf("it's still open from an earlier review, but doesn't keep the label repeat, which its finding, %s, carries", o.Finding)
	}
	return nil
}

func (o *FindingOutcome) names() link { return link{o.Finding, kindFinding, "names"} }
