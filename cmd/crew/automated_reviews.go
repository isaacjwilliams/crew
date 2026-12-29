package main

// An automated review and its findings, as crew records them: their
// severities and outcomes, and what they say of the review.

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// AutomatedReviews is the task's automated reviews, oldest first, each with its
// findings, what the worker did about them and whether the user decided them,
// as they were recorded through crew
// (recordedReviews). It fails when crew can't read the task's records, so a
// caller never takes a task whose reviews it couldn't read for one with none.
func (t Task) AutomatedReviews() ([]AutomatedReview, error) {
	records, err := t.Records()
	if err != nil {
		return nil, err
	}
	return recordedReviews(records), nil
}

// recordedReviews are the automated reviews in records, in the order of their
// numbers, each with its findings, what the worker did about them and whether
// the user decided them. Findings the author matched are one (defects). A
// review counts once all its findings are recorded. The driver records again one
// cut short before that.
func recordedReviews(records []Record) []AutomatedReview {
	var reviews []AutomatedReview
	for _, r := range wholeReviews(records) {
		reviews = append(reviews, r.judged())
	}
	return reviews
}

// wholeReviews are the reviews on record whose findings are all recorded, in
// the order of their numbers.
func wholeReviews(records []Record) []recordedReview {
	return slices.DeleteFunc(reviewRecords(records), func(r recordedReview) bool { return !r.whole() })
}

// A recordedReview is a review's record, with its findings'.
type recordedReview struct {
	Record
	findings []recordedFinding
}

// whole: all the review's findings are recorded.
func (r recordedReview) whole() bool {
	return len(r.findings) >= r.AutomatedReview().FindingCount
}

// judged is the review with a finding for each of its defects.
func (r recordedReview) judged() AutomatedReview {
	review := *r.AutomatedReview()
	review.At = r.At
	for _, defect := range r.defects() {
		review.Findings = append(review.Findings, defect.judged())
	}
	return review
}

// defects are the review's findings, with those the author matched joined.
func (r recordedReview) defects() []recordedDefect {
	var defects []recordedDefect
	at := map[string]int{} // a finding's ID, never "" → its defect's place in defects
	for _, f := range r.findings {
		i, matched := at[f.sameAs()]
		if matched {
			defects[i].matched = append(defects[i].matched, f)
		} else {
			i = len(defects)
			defects = append(defects, recordedDefect{recordedFinding: f})
		}
		at[f.ID] = i
	}
	return defects
}

// findingRecord is the finding name, "<review>.<finding>", among the task's
// recorded reviews, with what it has recorded since. It refuses a
// finding of a review that doesn't have all its findings recorded yet: the
// next review takes that one's place, and would drop what was recorded on it.
func findingRecord(t Task, reviews []recordedReview, name string) (recordedFinding, error) {
	review, finding, _ := strings.Cut(name, ".")
	n, _ := strconv.Atoi(review) // 0 when it isn't a number
	k, _ := strconv.Atoi(finding)
	if n < 1 || k < 1 {
		return recordedFinding{}, fail("give the finding as REVIEW.FINDING, 2.1 say, not '%s'", name)
	}
	for _, r := range reviews {
		if r.AutomatedReview().Number != n {
			continue
		}
		if !r.whole() {
			count := r.AutomatedReview().FindingCount
			return recordedFinding{}, fail("review %d of %s has %d of its %d findings not recorded yet: the task's next automated review takes its place", n, t.ID(), count-len(r.findings), count)
		}
		for _, f := range r.findings {
			if f.Finding().Number == k {
				return f, nil
			}
		}
		return recordedFinding{}, fail("review %d of %s has no finding %d recorded: it has %d", n, t.ID(), k, len(r.findings))
	}
	return recordedFinding{}, fail("%s has no automated review %d recorded", t.ID(), n)
}

// A recordedDefect is a review's first finding of a defect, with the later ones
// the author matched with it.
type recordedDefect struct {
	recordedFinding
	matched []recordedFinding
}

// raised are the findings of the defect, in order.
func (d recordedDefect) raised() []recordedFinding {
	return append([]recordedFinding{d.recordedFinding}, d.matched...)
}

// judged is the defect's first finding, as judged, with those matched with it, as
// Finding.Matched says.
func (d recordedDefect) judged() Finding {
	defect := d.recordedFinding.judged()
	for _, m := range d.matched {
		other := m.judged()
		defect.Matched = append(defect.Matched, other)
		defect.Flipped = defect.Flipped || other.Flipped
		defect.PreExisting = defect.PreExisting || other.PreExisting
		defect.Decided = defect.Decided || other.Decided
		if defect.Outcome.Kind == OutcomeLeftForUser {
			// Only the finding that repeats the one still open can say so.
			defect.Outcome.StillOpenFrom = cmp.Or(defect.Outcome.StillOpenFrom, other.Outcome.StillOpenFrom)
		}
	}
	return defect
}

// A defectHistory is one defect across reviews: what each review raised of it, oldest
// first, so the last is how it stands. A review can hold two, when both repeat an
// earlier finding and the author didn't match them.
type defectHistory []recordedDefect

// defectHistories groups the findings of the reviews, given oldest first, by defect.
// Findings are of one defect when one repeats the other or the author matched them,
// however many steps that takes. The defects go in the order they were last raised.
func defectHistories(reviews []recordedReview) []defectHistory {
	var histories []defectHistory
	for _, review := range reviews {
		for _, defect := range review.defects() {
			var repeated []string
			for _, f := range defect.raised() {
				repeated = append(repeated, f.repeated(reviews))
			}
			var others []defectHistory
			var history defectHistory
			for _, earlier := range histories {
				if slices.ContainsFunc(repeated, earlier.has) {
					history = append(history, earlier...)
				} else {
					others = append(others, earlier)
				}
			}
			slices.SortStableFunc(history, func(a, b recordedDefect) int { return a.reviewNumber - b.reviewNumber })
			histories = append(others, append(history, defect))
		}
	}
	return histories
}

// historyOfDefect is the history of the defect that the finding with this ID, one of
// the reviews', is of.
func historyOfDefect(reviews []recordedReview, finding string) defectHistory {
	histories := defectHistories(reviews)
	return histories[slices.IndexFunc(histories, func(h defectHistory) bool { return h.has(finding) })]
}

// historyBefore is the history, in the reviews before f's own, of the defect that f's
// reviewer marked it a repeat of. It's empty for a finding with no such mark.
func (f recordedFinding) historyBefore(earlier []recordedReview) defectHistory {
	if f.Finding().Repeats == "" {
		return nil
	}
	return historyOfDefect(earlier, f.Finding().Repeats)
}

// has: the finding with this ID is of the defect.
func (h defectHistory) has(finding string) bool {
	return slices.ContainsFunc(h.findings(), func(f recordedFinding) bool { return f.ID == finding })
}

// findings are all the findings of the defect, in the order they were raised.
func (h defectHistory) findings() (all []recordedFinding) {
	for _, inReview := range h {
		all = append(all, inReview.raised()...)
	}
	return all
}

// decidable are the findings of the defect that a decision on it goes on.
func (h defectHistory) decidable() (all []recordedFinding) {
	for _, f := range h.findings() {
		if f.decidable() {
			all = append(all, f)
		}
	}
	return all
}

// awaitsUser: the last review to raise the defect left it for the user, who hasn't
// decided it yet.
func (h defectHistory) awaitsUser() bool {
	return slices.ContainsFunc(h.standing(), func(d recordedDefect) bool { return d.judged().awaitsUser() })
}

// standing is what the last review to raise the defect raised of it. How that was
// settled is what stands.
func (h defectHistory) standing() []recordedDefect {
	if len(h) == 0 {
		return nil
	}
	last := h[len(h)-1].reviewNumber
	return h[slices.IndexFunc(h, func(d recordedDefect) bool { return d.reviewNumber == last }):]
}

// latest is the last finding raised of the defect, since how that one was settled is
// what stands. When the last review to raise it has several matched findings of it,
// that's the first of them.
func (h defectHistory) latest() Finding { return h[len(h)-1].judged() }

// openFrom is the number of the last review to raise the defect, when that review
// left it for the user and they haven't decided it since, and otherwise 0. A fix that
// left something undone for them doesn't count: a repeat of it is the fix not holding.
func (h defectHistory) openFrom() int {
	for _, d := range h.standing() {
		if was := d.judged(); was.Outcome.Kind == OutcomeLeftForUser && !was.Decided {
			return d.reviewNumber
		}
	}
	return 0
}

// A recordedFinding is a finding's record, with its review's number and the
// records of its outcome and the user's decision, when it has them.
type recordedFinding struct {
	Record
	reviewNumber     int
	outcome, decided *Record
}

// sameAs is the ID of the earlier finding the author matched this one with, or "".
func (f recordedFinding) sameAs() string {
	if f.outcome == nil {
		return ""
	}
	return f.outcome.Outcome().SameAs
}

// name is what people and agents call the finding: "2.1", say.
func (f recordedFinding) name() string {
	return fmt.Sprintf("%d.%d", f.reviewNumber, f.Finding().Number)
}

// repeated is the ID of the earlier finding this one repeats, or "". A mark the
// author rejected doesn't count. A finding that names none, but whose outcome says
// it's still open from a review, repeats what that review left wholly for the user.
// When that review left several, crew can't tell which one is meant.
func (f recordedFinding) repeated(reviews []recordedReview) string {
	finding := f.judged()
	from := finding.Outcome.StillOpenFrom
	if finding.Repeats != "" || from == 0 {
		return finding.Repeats
	}
	var leftForUser []string
	for _, r := range reviews {
		for _, earlier := range r.findings {
			if earlier.reviewNumber == from && earlier.judged().Outcome.Kind == OutcomeLeftForUser {
				leftForUser = append(leftForUser, earlier.ID)
			}
		}
	}
	if len(leftForUser) != 1 {
		return ""
	}
	return leftForUser[0]
}

// decidable: the user can still decide something of the finding. It has an
// outcome, which doesn't show that the finding was wholly fixed.
func (f recordedFinding) decidable() bool {
	return f.outcome != nil && !f.outcome.Outcome().whollyFixed()
}

// judged is the finding with what followed it: its outcome, and whether the
// user decided it. When the outcome has the author's verdict, the author's
// severity and the labels it kept replace the reviewer's, so code that reads a
// finding from here needs no rule of its own for whose to take.
func (f recordedFinding) judged() Finding {
	finding := *f.Finding()
	finding.ID, finding.ReviewerSeverity, finding.Decided = f.ID, finding.Severity, f.decided != nil
	if f.outcome == nil {
		return finding
	}
	o := *f.outcome.Outcome()
	finding.Outcome = o
	if o.Verdict == "" {
		return finding
	}
	finding.Severity, finding.Flipped, finding.PreExisting = o.Severity, o.Flipped, o.PreExisting
	if !o.Repeat {
		finding.Repeats = "" // the author says it isn't a repeat of that one
	}
	finding.Split = false // the author's verdict settles what the reviewers split on
	return finding
}

// reviewRecords pairs each review record in records with its findings', and
// each finding's with its outcome and the user's decision, in the order of
// their numbers: crew migrate records a review from the text after the ones
// recorded since, which may have later numbers. A review recorded
// anew stands in for the one it replaces. A finding's outcome and decision are
// the last ones recorded for it, by when each was made, as lastConclusion reads
// a spike's conclusion; when the last decision is undone, it has none. A merge
// may put a record before the one it names, or a later record first, so each
// kind is read in a pass of its own.
func reviewRecords(records []Record) []recordedReview {
	replaced := map[string]bool{}
	for _, r := range records {
		if r.AutomatedReview() != nil {
			replaced[r.AutomatedReview().Replaces] = true
		}
	}
	var reviews []recordedReview
	at := map[string]int{} // a review record's ID → the review's place in reviews
	for _, r := range records {
		if r.AutomatedReview() != nil && !replaced[r.ID] {
			at[r.ID] = len(reviews)
			reviews = append(reviews, recordedReview{Record: r})
		}
	}
	var findings []*recordedFinding
	byID := map[string]*recordedFinding{} // a finding record's ID → the finding
	for _, r := range records {
		if r.Finding() == nil {
			continue
		}
		if i, ok := at[r.Finding().Review]; ok {
			f := &recordedFinding{Record: r, reviewNumber: reviews[i].AutomatedReview().Number}
			findings = append(findings, f)
			byID[r.ID] = f
		}
	}
	for _, r := range records {
		switch {
		case r.Outcome() != nil:
			if f := byID[r.Outcome().Finding]; f != nil && (f.outcome == nil || !r.At.Before(f.outcome.At)) {
				f.outcome = &r
			}
		case r.UserDecided() != nil:
			if f := byID[r.UserDecided().Finding]; f != nil && (f.decided == nil || !r.At.Before(f.decided.At)) {
				f.decided = &r
			}
		}
	}
	for _, f := range findings {
		if f.decided != nil && f.decided.UserDecided().Undone {
			f.decided = nil
		}
		i := at[f.Finding().Review]
		reviews[i].findings = append(reviews[i].findings, *f)
	}
	slices.SortStableFunc(reviews, func(a, b recordedReview) int {
		return cmp.Compare(a.AutomatedReview().Number, b.AutomatedReview().Number)
	})
	for _, r := range reviews {
		slices.SortStableFunc(r.findings, func(a, b recordedFinding) int {
			return cmp.Compare(a.Finding().Number, b.Finding().Number)
		})
	}
	return reviews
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
	// Read is what those commits change, the base's left out, in a review the driver ran.
	// It's nil in any other, and in one recorded before crew kept it: what that review
	// read isn't known (patchesRead).
	Read []Patch `json:"read,omitzero"`
	// Reviewers ran it, and Failed didn't report: one that failed only in a
	// round reported first.
	Reviewers []string `json:"reviewers"`
	Failed    []string `json:"failed,omitempty"`
	// Rounds is how many rounds the reviewers ran, answering each other's
	// findings. Only a review both reviewers reported in has any.
	Rounds int `json:"rounds,omitempty"`
	// CodexRuns is what each run of Codex cost, in a review the driver ran. No
	// call_ended record says it, since Codex is no agent call.
	CodexRuns []worker.CodexRun `json:"codex_runs,omitempty"`
	// FindingCount is how many findings the review has. Until all of them are
	// recorded, the review doesn't count (recordedReviews).
	FindingCount int `json:"finding_count"`
	// Replaces is the ID of the record of the same review, which was cut
	// short before all its findings were recorded.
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
func (r AutomatedReview) ClaudeReported() bool { return !r.failed(reviewerClaude) }

func (r AutomatedReview) failed(reviewer string) bool { return slices.Contains(r.Failed, reviewer) }

// reported: the reviewer ran the review and reported.
func (r AutomatedReview) reported(reviewer string) bool {
	return slices.Contains(r.Reviewers, reviewer) && !r.failed(reviewer)
}

// noneReported: no reviewer that ran the review reported.
func (r AutomatedReview) noneReported() bool { return len(r.Failed) == len(r.Reviewers) }

// readWholeChange: it read the PR from its fork point on, not only the commits since the
// review before.
func (r AutomatedReview) readWholeChange() bool { return r.From == r.Fork }

// A finding of an automated review: its number in the review, the severity the
// review gave it and the labels on it, then what the worker did about it. It
// is also the payload of a finding record, which holds what the review gave
// and names the review's record. What the worker did, and the user's
// decision, are records of their own (FindingOutcome, UserDecided). Read with
// them (recordedFinding.judged), its severity and labels are the author's once
// the author has given a verdict.
type Finding struct {
	ID       string   `json:"-"`      // the ID of its own record, which recordedReviews sets
	Review   string   `json:"review"` // the ID of its review's record
	Number   int      `json:"number"`
	Title    string   `json:"title"`
	Severity Severity `json:"severity"`
	// Reviewer raised it, in a review the driver ran, whose record keeps what the
	// reviewer wrote: Place is where the finding points, and Text its words. An
	// older finding, from a review the driver didn't run, has none of them: its
	// words are in the task file, and its severity is what its reviewers agreed on.
	Reviewer string `json:"reviewer,omitempty"`
	Place    string `json:"place,omitempty"`
	Text     string `json:"text,omitempty"`
	// The labels a severity can carry: one reviewer refutes the finding (Split),
	// an earlier review settled it as not a defect (Flipped), or the same failure
	// happens at the fork point (PreExisting).
	Split       bool `json:"split,omitempty"`
	Flipped     bool `json:"flipped,omitempty"`
	PreExisting bool `json:"pre_existing,omitempty"`
	// Repeats is the ID of the record of the finding this one repeats, of an
	// earlier review: the latest finding of the same defect, whose settlement
	// stands.
	Repeats string `json:"repeats,omitempty"`

	// ReviewerSeverity is the severity the review gave it, even when Severity
	// is the author's. recordedFinding.judged sets it: it's empty on a record's
	// own Finding, whose Severity is the reviewer's.
	ReviewerSeverity Severity `json:"-"`
	// Outcome is what the worker did about it. Until it's recorded, its Kind
	// is OutcomeOpen.
	Outcome FindingOutcome `json:"-"`
	// Decided: the user has decided the finding.
	Decided bool `json:"-"`
	// Matched are the review's later findings of the same defect, when the author
	// matched any (recordedDefect.judged). The finding then stands for the defect:
	//   - Flipped, PreExisting and Decided are true when they are for any of them.
	//   - Severity and Outcome are the first finding's, but a defect left for the user
	//     is still open from an earlier review when any of them is. Any other
	//     difference is lost. No record is refused for one: AddressingReview's check of
	//     its return refuses it ("How matched findings agree" in
	//     plans/worker-state-machine.md).
	//   - The rest is the first finding's alone. For the others' reviewers, words
	//     and Repeats, go over ofDefect.
	Matched []Finding `json:"-"`
}

// ofDefect are the review's findings of f's defect: f, and those matched with it.
func (f Finding) ofDefect() []Finding { return append([]Finding{f}, f.Matched...) }

// The severity of a finding: one that a reviewer holds it at or, once settled,
// how it stands when no reviewer does (withdrawn) or the user has to settle it
// (disputed, uncertain).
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

// heldSeverities are those a finding can be held at.
var heldSeverities = []Severity{SeverityMustFix, SeverityShouldFix, SeverityFixLater, SeverityNitpick}

// held: a reviewer holds the finding at the severity, so it can carry labels.
func (s Severity) held() bool { return slices.Contains(heldSeverities, s) }

// besideReviewers is a finding's severity in force, with those its reviewers gave
// beside it when any differs.
func besideReviewers(inForce string, given ...string) string {
	if !slices.ContainsFunc(given, func(g string) bool { return g != inForce }) {
		return inForce
	}
	who := "its reviewer"
	if len(given) > 1 {
		who += "s"
	}
	return inForce + "; " + who + " said " + andList(slices.Compact(slices.Sorted(slices.Values(given))))
}

// A Verdict is what the author makes of a finding, having checked it against
// the code.
type Verdict string

const (
	VerdictAgree     Verdict = "agree"
	VerdictDisagree  Verdict = "disagree"
	VerdictUncertain Verdict = "uncertain"
)

var verdicts = []Verdict{VerdictAgree, VerdictDisagree, VerdictUncertain}

// severities are those the author can give a finding with the verdict.
func (v Verdict) severities() []Severity {
	switch v {
	case VerdictAgree:
		return heldSeverities
	case VerdictDisagree:
		return []Severity{SeverityDisputed}
	case VerdictUncertain:
		return []Severity{SeverityUncertain}
	}
	return nil
}

// labels are the names of the labels the finding carries.
func (f Finding) labels() []string {
	var labels []string
	if f.Flipped {
		labels = append(labels, "flipped")
	}
	if f.PreExisting {
		labels = append(labels, "pre-existing")
	}
	if f.Repeats != "" {
		labels = append(labels, "repeat")
	}
	return labels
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

// readOutcomeWords reads an outcome as the worker words it. Its kind is the
// first words ("left for the user: its fix would cross …" is
// OutcomeLeftForUser, say), a repeat names the review it's still open from
// ("left for the user: still open from review <N>"), and a fix to the PR's
// description says so.
func readOutcomeWords(text string) FindingOutcome {
	o := FindingOutcome{Kind: OutcomeOther, Text: text}
	if text == "" {
		o.Kind = OutcomeOpen
		return o
	}
	if from, ok := strings.CutPrefix(text, stillOpenFromReview+" "); ok {
		o.StillOpenFrom = atoiOr0(from)
	}
	o.InDescription = strings.HasPrefix(text, fixedInDescription)
	if i := slices.IndexFunc(outcomes, func(k Outcome) bool { return strings.HasPrefix(text, string(k)) }); i >= 0 {
		o.Kind = outcomes[i]
	}
	return o
}

// stillOpenFromReview starts the outcome of a repeat of a finding an earlier
// review left for the user, before that review's number.
const stillOpenFromReview = string(OutcomeLeftForUser) + ": still open from review"

// fixedInDescription starts the outcome of a fix to the PR's description.
const fixedInDescription = string(OutcomeFixed) + " in the PR description"

// Clean is the rule for a review that ends a pass: the Claude reviewer reported,
// and the worker fixed nothing at must fix or should fix for it, except in tests alone
// or in the PR's description. The worker says which fixes were in tests alone.
//
// An outcome recorded with crew outcome can't set InTests, so any commit it names needs
// another review.
func (r AutomatedReview) Clean() bool {
	return r.ClaudeReported() && !slices.ContainsFunc(r.fixedMustOrShouldFix(), func(f Finding) bool { return !f.Outcome.InTests })
}

// needsAnother: the review isn't clean, and what was fixed for it needs a review of
// its own.
func (r AutomatedReview) needsAnother() bool { return !r.Clean() && len(r.fixedMustOrShouldFix()) > 0 }

// fixedMustOrShouldFix are the findings held at must fix or should fix that the
// worker fixed in a commit, for the review.
func (r AutomatedReview) fixedMustOrShouldFix() []Finding {
	var fixed []Finding
	for _, f := range r.Findings {
		if f.Outcome.fixedInCode() && f.mustOrShouldFix() {
			fixed = append(fixed, f)
		}
	}
	return fixed
}

// AwaitingUser counts the review's findings left for the user, in whole or in
// part, that the user hasn't decided yet.
func (r AutomatedReview) AwaitingUser() int {
	n := 0
	for _, f := range r.Findings {
		if f.awaitsUser() {
			n++
		}
	}
	return n
}

// awaitsUser: the finding is left for the user, in whole or in part, and the user
// hasn't decided it yet.
func (f Finding) awaitsUser() bool { return f.Outcome.leftForUser() && !f.Decided }

// mustOrShouldFix: the finding is held at must fix or should fix, whatever its
// labels.
func (f Finding) mustOrShouldFix() bool {
	return f.Severity == SeverityMustFix || f.Severity == SeverityShouldFix
}

// What kind of thing the worker did about a finding. An outcome told in words
// starts with it.
type Outcome string

const (
	OutcomeFixed       Outcome = "fixed"             // fixed in <sha>
	OutcomeProposal    Outcome = "proposal"          // proposal <file>
	OutcomeRecorded    Outcome = "recorded"          // a nitpick about a commit message or the history
	OutcomeWithdrawn   Outcome = "withdrawn"         // withdrawn in round <n>
	OutcomeNotADefect  Outcome = "not a defect"      // not a defect: <evidence>
	OutcomeLeftForUser Outcome = "left for the user" // left for the user[: <reason>]
	OutcomeOpen        Outcome = ""                  // nothing yet: the zero value, so a finding with no outcome recorded is open
	OutcomeOther       Outcome = "other"             // a form crew doesn't know (not a prefix)
)

// outcomes are the outcomes a worker gives. tests/crew-e2e.sh's finding_at
// copies this list.
var outcomes = []Outcome{OutcomeFixed, OutcomeProposal, OutcomeRecorded, OutcomeWithdrawn, OutcomeNotADefect, OutcomeLeftForUser}

// StillOpen: the finding repeats one an earlier review left for the user,
// which the user hadn't decided when this review ran (its outcome's
// StillOpenFrom names it). It stays true once the user decides it: that's
// Decided.
func (f Finding) StillOpen() bool { return f.Outcome.StillOpenFrom > 0 }

// SetAside: the worker judged the finding not a defect, either settling a
// split that way or disputing a finding no reviewer refuted.
func (f Finding) SetAside() bool {
	return f.Outcome.Kind == OutcomeNotADefect || f.Severity == SeverityDisputed
}
