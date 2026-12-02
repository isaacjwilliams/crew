package main

// An automated review and its findings, as crew records them: their
// severities and outcomes, and what they say of the review.

import (
	"slices"
	"strings"
	"time"
)

// AutomatedReviews is the task's automated reviews, oldest first, each with its
// findings, what the worker did about them and whether the user decided them,
// as the pr-review skill and the worker recorded them through crew
// (recordedReviews). It fails when crew can't read the task's records, so a
// caller never takes a task whose reviews it couldn't read for one with none.
func (t Task) AutomatedReviews() ([]AutomatedReview, error) {
	records, err := t.Records()
	if err != nil {
		return nil, err
	}
	return recordedReviews(records), nil
}

// AwaitsAutomatedReview: the task has a PR and automated review should run on
// it (project is the project's AUTO_REVIEWS), but no review is recorded yet. A
// task without a PR (pr_mode none) has nothing to review. It fails when crew
// can't read the task's reviews.
func (t Task) AwaitsAutomatedReview(project string) (bool, error) {
	if atoiOr0(t.AutoReviews(project)) == 0 || t.PR() == "" {
		return false, nil
	}
	reviews, err := t.AutomatedReviews()
	if err != nil {
		return false, err
	}
	return len(reviews) == 0, nil
}

// An automated review: its number and when it was recorded, the commits it
// reviewed, the reviewers that ran it and those that didn't report, and each
// finding. It is also the payload of an automated_review record
// (record_automated_review.go), which holds the review without its findings:
// each is a record of its own.
type AutomatedReview struct {
	Number int       `json:"number"`
	At     time.Time `json:"-"`
	// It read From..Head. Fork is the fork point of the PR it reviewed, so
	// Fork..Head is the whole PR as it was then. All three are empty for a
	// review crew migrate recorded from a Range line it couldn't read.
	From string `json:"from"`
	Fork string `json:"fork"`
	Head string `json:"head"`
	// Reviewers ran it, and Failed didn't report: one that failed only in a
	// round reported first.
	Reviewers []string `json:"reviewers"`
	Failed    []string `json:"failed,omitempty"`
	// FindingCount is how many findings the review has. Until all of them are
	// recorded, it isn't clean.
	FindingCount int `json:"finding_count"`
	// Replaces is the ID of the record of the same review, recorded again by
	// a skill that stopped before it finished recording it.
	Replaces string    `json:"replaces,omitempty"`
	Findings []Finding `json:"-"`
}

// The reviewers an automated review runs.
const (
	reviewerClaude = "claude"
	reviewerCodex  = "codex"
)

var reviewers = []string{reviewerClaude, reviewerCodex}

// ClaudeReported: the Claude reviewer didn't fail.
func (r AutomatedReview) ClaudeReported() bool { return !slices.Contains(r.Failed, reviewerClaude) }

// A finding of an automated review: its number in the review, the severity the
// review agreed on and the labels on it, then what the worker did about it. It
// is also the payload of a finding record, which holds what the review agreed
// on and names the review's record. What the worker did, and the user's
// decision, are records of their own (FindingOutcome, UserDecided).
type Finding struct {
	Review   string   `json:"review"` // the ID of its review's record
	Number   int      `json:"number"`
	Title    string   `json:"title"`
	Severity Severity `json:"severity"`
	// The labels a severity can carry: one reviewer refutes the finding (Split),
	// an earlier review settled it as not a defect (Flipped), or the same failure
	// happens at the fork point (PreExisting).
	Split       bool `json:"split,omitempty"`
	Flipped     bool `json:"flipped,omitempty"`
	PreExisting bool `json:"pre_existing,omitempty"`

	Outcome Outcome `json:"-"`
	// StillOpenFrom is the earlier review that left the finding for the user,
	// when it repeats one the user hadn't decided when this review ran.
	StillOpenFrom int `json:"-"`
	// Decided: the user has decided the finding, after it was left for them.
	Decided bool `json:"-"`
}

// The agreed severity of a finding, as pr-review's SKILL.md step 7 settles it:
// one that a reviewer holds it at, or how it stands when no reviewer does
// (withdrawn) or the user has to settle it (disputed, uncertain).
type Severity string

const (
	SeverityMustFix   Severity = "must fix"
	SeverityShouldFix Severity = "should fix"
	SeverityFixLater  Severity = "fix later"
	SeverityNitpick   Severity = "nitpick"
	SeverityWithdrawn Severity = "withdrawn"
	SeverityDisputed  Severity = "disputed"
	SeverityUncertain Severity = "uncertain"
)

var severities = []Severity{SeverityMustFix, SeverityShouldFix, SeverityFixLater, SeverityNitpick, SeverityWithdrawn, SeverityDisputed, SeverityUncertain}

// held: a reviewer holds the finding at the severity, so it can carry labels.
func (s Severity) held() bool {
	return slices.Contains([]Severity{SeverityMustFix, SeverityShouldFix, SeverityFixLater, SeverityNitpick}, s)
}

// agreed is the finding's severity with its labels, as its Agreed severity
// line starts: what crew migrate read from that line.
func (f Finding) agreed() string {
	s := string(f.Severity)
	if f.PreExisting {
		s = "pre-existing: " + s
	}
	switch {
	case f.Split:
		s = "split: held at " + s
	case f.Flipped:
		s = "flipped: " + s
	}
	return s
}

// outcomeKind reads an outcome as the worker words it. Its kind is the first
// words ("left for the user: pre-existing, …" is OutcomeLeftForUser, say), and
// a repeat names the review it's still open from ("left for the user: still
// open from review <N>"); stillOpenFrom is 0 for any other.
func outcomeKind(text string) (kind Outcome, stillOpenFrom int) {
	if from, ok := strings.CutPrefix(text, stillOpenFromReview+" "); ok {
		stillOpenFrom = atoiOr0(from)
	}
	if text == "" {
		return OutcomeOpen, 0
	}
	for _, o := range outcomes {
		if strings.HasPrefix(text, string(o)) {
			return o, stillOpenFrom
		}
	}
	return OutcomeOther, stillOpenFrom
}

// stillOpenFromReview starts the outcome of a repeat of a finding an earlier
// review left for the user, before that review's number.
const stillOpenFromReview = string(OutcomeLeftForUser) + ": still open from review"

// Clean is the rule for a review that ends a pass, as implementer.md's
// "Workflow: automated review" step 3 states it: the worker fixed nothing at
// must fix or should fix for it, and the Claude reviewer reported. A recorded
// review whose findings aren't all recorded yet isn't clean: what's missing
// might be one.
func (r AutomatedReview) Clean() bool {
	if len(r.Findings) < r.FindingCount {
		return false
	}
	for _, f := range r.Findings {
		if f.Outcome == OutcomeFixed && f.mustOrShouldFix() {
			return false
		}
	}
	return r.ClaudeReported()
}

// AwaitingUser counts the review's findings left for the user that the user
// hasn't decided yet.
func (r AutomatedReview) AwaitingUser() int {
	n := 0
	for _, f := range r.Findings {
		if f.Outcome == OutcomeLeftForUser && !f.Decided {
			n++
		}
	}
	return n
}

// mustOrShouldFix: the finding is held at must fix or should fix, whatever its
// labels.
func (f Finding) mustOrShouldFix() bool {
	return f.Severity == SeverityMustFix || f.Severity == SeverityShouldFix
}

// What the worker did about a finding. The record gives it as the first words
// of the finding's outcome.
type Outcome string

const (
	OutcomeFixed       Outcome = "fixed"             // fixed in <sha>
	OutcomeProposal    Outcome = "proposal"          // proposal <file>
	OutcomeRecorded    Outcome = "recorded"          // a nitpick outside the PR's lines
	OutcomeWithdrawn   Outcome = "withdrawn"         // withdrawn in round <n>
	OutcomeNotADefect  Outcome = "not a defect"      // not a defect: <evidence>
	OutcomeLeftForUser Outcome = "left for the user" // left for the user[: <reason>]
	OutcomeOpen        Outcome = ""                  // nothing yet: the zero value, so a finding with no outcome recorded is open
	OutcomeOther       Outcome = "other"             // a form crew doesn't know (not a prefix)
)

// outcomes are the outcomes a worker gives.
var outcomes = []Outcome{OutcomeFixed, OutcomeProposal, OutcomeRecorded, OutcomeWithdrawn, OutcomeNotADefect, OutcomeLeftForUser}

// StillOpen: the finding repeats one an earlier review left for the user,
// which the user hadn't decided when this review ran (StillOpenFrom names it).
// It stays true once the user decides it: that's Decided.
func (f Finding) StillOpen() bool { return f.StillOpenFrom > 0 }

// SetAside: the worker judged the finding not a defect, either settling a
// split that way or disputing a finding no reviewer refuted.
func (f Finding) SetAside() bool {
	return f.Outcome == OutcomeNotADefect || f.Severity == SeverityDisputed
}
