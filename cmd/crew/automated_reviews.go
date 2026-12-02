package main

// An automated review and its findings, as a task's ## Automated reviews
// records them: their severities and outcomes, and what they say of the review.

import (
	"slices"
	"strings"
	"time"
)

// NewestReview is the number of the newest automated review the task records,
// or 0 when it records none.
func (t Task) NewestReview() int {
	reviews := t.AutomatedReviews()
	if len(reviews) == 0 {
		return 0
	}
	return reviews[len(reviews)-1].Number
}

// AwaitsAutomatedReview: the task has a PR and automated review should run on
// it (project is the project's AUTO_REVIEWS), but no review is recorded yet. A
// task without a PR (pr_mode none) has nothing to review.
func (t Task) AwaitsAutomatedReview(project string) bool {
	return atoiOr0(t.AutoReviews(project)) > 0 && t.PR() != "" && t.NewestReview() == 0
}

// An automated review in the task's record: its number and when it was
// recorded, from its heading, the commits it reviewed, the reviewers that ran it
// and those that didn't report, and each finding. It is also the payload of an
// automated_review record (record_automated_review.go), which holds the review
// without its findings: each is a record of its own. The text gives fewer
// facts than the records: no reviewers but a failed Claude reviewer, and no
// finding count.
type AutomatedReview struct {
	Number int       `json:"number"`
	At     time.Time `json:"-"`
	// It read From..Head. Fork is the fork point of the PR it reviewed, so
	// Fork..Head is the whole PR as it was then. All three are empty when the
	// review has no Range line crew can read.
	From string `json:"from"`
	Fork string `json:"fork"`
	Head string `json:"head"`
	// Reviewers ran it, and Failed didn't report: one that failed only in a
	// round reported first. The text names only the Claude reviewer, and only
	// when it failed.
	Reviewers []string `json:"reviewers"`
	Failed    []string `json:"failed,omitempty"`
	// FindingCount is how many findings a recorded review has. Until all of
	// them are recorded, it isn't clean. The text doesn't give it: 0.
	FindingCount int `json:"finding_count"`
	// Replaces is the ID of the record of the same review, recorded again by
	// a skill that stopped before writing its text.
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
// (withdrawn) or the user has to settle it (disputed, uncertain). It's empty
// when the record gives none crew knows.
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

// readSeverity takes the finding's severity and its labels from the rest of
// its "- Agreed severity:" line, which reads "[flipped: ][split: held at ]
// [pre-existing: ]<severity>[<notes>]": each label is optional, but they come
// in that order. Notes may follow the severity ("should fix (lowered from must
// fix: …)"). A later line replaces what an earlier one read.
func (f *Finding) readSeverity(line string) {
	line, f.Flipped = strings.CutPrefix(line, "flipped: ")
	line, f.Split = strings.CutPrefix(line, "split: held at ")
	line, f.PreExisting = strings.CutPrefix(line, "pre-existing: ")
	f.Severity = ""
	for _, s := range severities {
		if strings.HasPrefix(line, string(s)) {
			f.Severity = s
			return
		}
	}
}

// agreed is the finding's severity with its labels, as its Agreed severity
// line starts: what readSeverity reads.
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

// readOutcome takes what the worker did about the finding from the rest of its
// "- Outcome:" line, as outcomeKind reads it. The worker adds the user's
// decision after what it first wrote, and may add what it did next ("left for
// the user: …; decided by the user: take it, fixed in <sha>"), so the decision
// can be anywhere after the kind. A later line replaces what an earlier one
// read.
func (f *Finding) readOutcome(line string) {
	f.Outcome, f.StillOpenFrom = outcomeKind(line)
	f.Decided = strings.Contains(line, decidedByTheUser)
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

// decidedByTheUser follows a finding's outcome on its Outcome line, before
// the user's decision, once they decide a finding left for them.
const decidedByTheUser = "; decided by the user"

// reviewedRange reads the rest of a review's Range line: the range it read,
// from..head, and the fork point of the PR it reviewed. A review that read only
// the commits since an earlier one starts its range there and names its fork
// point at the end, "`<from>..<head>`, 2 commits on `b` since review 1 (fork
// point `<fork>`)"; one that read the whole PR starts its range at the fork
// point, and older records don't name it again. All three are empty for a line
// that has no range in backticks.
func reviewedRange(line string) (from, fork, head string) {
	_, rest, _ := strings.Cut(line, "`")
	rng, _, _ := strings.Cut(rest, "`")
	from, head, ok := strings.Cut(rng, "..")
	if !ok || from == "" || head == "" {
		return "", "", ""
	}
	if _, named, ok := strings.Cut(line, "(fork point `"); ok {
		fork, _, _ = strings.Cut(named, "`")
		return from, fork, head
	}
	return from, from, head
}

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
	OutcomeOpen        Outcome = ""                  // nothing yet: the zero value, so a finding with no Outcome line is open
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
