package main

// Format 9 of the ledger: crew decides from automated reviews' records alone,
// so crew migrate records the reviews, findings, outcomes and the user's
// decisions that a task's ## Automated reviews holds only as text. This is the
// only reader of that text left.

import (
	"fmt"
	"strings"
	"time"
)

// migrateReviews records what the task's ## Automated reviews says that its
// records don't hold yet, and returns the records it added:
//   - a review with no record of its number, at the time in its heading, and
//     each of its findings, at the same time;
//   - a finding of a recorded review with no record of its number;
//   - a finding's outcome, when the text gives one crew knows and its records
//     hold none, or other words: the text was what crew read until now;
//   - the user's decision on a finding, when the text gives one and its
//     records hold none that stands.
//
// The records only ever gain what the text says, so a review or decision
// recorded through crew that the text doesn't have stays. An outcome in words
// crew doesn't know gets no record: the finding stays open, which crew decided
// on the same way.
//
// It writes the task's records in one go, so a run cut short has added all of
// them or none. A second run finds the text and the records agree, and adds
// nothing.
func migrateReviews(t Task, now time.Time) ([]Record, error) {
	ls, err := t.read()
	if err != nil {
		return nil, err
	}
	prose, err := proseReviews(sectionLines(ls, reviewsHeading))
	if err != nil || len(prose) == 0 {
		return nil, err
	}
	records, err := t.readRecords()
	if err != nil {
		return nil, err
	}
	recorded := map[int]recordedReview{}
	for _, r := range reviewRecords(records) {
		recorded[r.AutomatedReview().Number] = r
	}
	var added []Record
	add := func(at time.Time, p Payload) string {
		r := newRecord("crew migrate", records)
		r.At, r.Payload = at, p
		records, added = append(records, r), append(added, r)
		return r.ID
	}
	for _, review := range prose {
		// A review with no record yet is the zero recordedReview: no ID and
		// no findings, so each of its findings is recorded below.
		r, ok := recorded[review.Number]
		reviewID := r.ID
		if !ok {
			reviewID = add(review.At, &review.AutomatedReview)
		}
		findings := map[int]recordedFinding{}
		for _, f := range r.findings {
			findings[f.Finding().Number] = f
		}
		for _, pf := range review.findings {
			f, ok := findings[pf.Number]
			findingID := f.ID
			if !ok {
				pf.Review = reviewID
				findingID = add(review.At, &pf.Finding)
			}
			// An outcome in words crew knows, that the finding's latest
			// outcome record doesn't already say.
			if pf.outcome.Kind != OutcomeOpen && pf.outcome.Kind != OutcomeOther && (f.outcome == nil || f.outcome.Outcome().Text != pf.outcome.Text) {
				pf.outcome.Finding = findingID
				add(now, &pf.outcome)
			}
			if pf.decision != "" && f.decided == nil {
				add(now, &UserDecided{Finding: findingID, Decision: pf.decision})
			}
		}
	}
	if len(added) == 0 {
		return nil, nil
	}
	return added, t.AddRecords(added...)
}

// A proseReview is an automated review as the text under ## Automated reviews
// gives it, in the form pr-review's SKILL.md step 8 wrote it: its heading
// "### Automated review N — <time>", its "- Range:" and "- Reviewers:" lines,
// and a "#### N. [<severity>] <title> — `<place>`" heading for each finding.
type proseReview struct {
	AutomatedReview
	findings []proseFinding
}

// A proseFinding is a finding as its text gives it: its heading, its
// "- Agreed severity:" line, and its "- Outcome:" line, which ends with the
// user's decision once they made one.
type proseFinding struct {
	Finding
	outcome  FindingOutcome // Kind is OutcomeOpen when there's none, OutcomeOther in words crew doesn't know
	decision string
}

// proseReviews reads the reviews in the lines of a task's ## Automated reviews.
// A line that only quotes a review's line, under a finding, starts with
// something else, and a block that starts with "<!--" isn't read until the
// line that ends it. A heading with no time is refused: a review's record
// needs one.
func proseReviews(section []string) ([]proseReview, error) {
	var reviews []proseReview
	var r *proseReview  // the review the line is in
	var f *proseFinding // the finding the line is in
	inComment := false
	for _, l := range section {
		if inComment || strings.HasPrefix(strings.TrimSpace(l), "<!--") {
			inComment = !strings.Contains(l, "-->")
			continue
		}
		rng, isRange := strings.CutPrefix(l, "- Range: ")
		ranBy, isReviewers := strings.CutPrefix(l, "- Reviewers: ")
		severity, isSeverity := strings.CutPrefix(l, "- Agreed severity:")
		outcome, isOutcome := strings.CutPrefix(l, "- Outcome:")
		heading, isHeading := strings.CutPrefix(l, "### Automated review ")
		finding, isFinding := strings.CutPrefix(l, "#### ")
		switch {
		case isHeading:
			n, at, err := readReviewHeading(heading)
			if err != nil {
				return nil, err
			}
			reviews = append(reviews, proseReview{AutomatedReview: AutomatedReview{Number: n, Reviewers: []string{reviewerClaude}}})
			r, f = &reviews[len(reviews)-1], nil
			r.At = at
		case r == nil:
		case isRange:
			r.From, r.Fork, r.Head = reviewedRange(rng)
		case isReviewers:
			r.Reviewers, r.Failed = proseReviewers(ranBy)
		case isFinding:
			r.findings = append(r.findings, proseFinding{Finding: proseFindingHeading(finding, len(r.findings)+1)})
			r.FindingCount = len(r.findings)
			f = &r.findings[len(r.findings)-1]
		case f == nil:
		case isSeverity:
			f.readSeverity(strings.TrimSpace(severity))
		case isOutcome:
			f.readOutcome(strings.TrimSpace(outcome))
		}
	}
	return reviews, nil
}

// readReviewHeading reads what follows "### Automated review " in a heading: the
// number, and the time after the dash. A heading that gives only the day is
// taken as written at its start.
func readReviewHeading(rest string) (int, time.Time, error) {
	n, at := numberedHeading(rest)
	if at.IsZero() {
		_, stamp, _ := strings.Cut(rest, " — ")
		at, _ = time.ParseInLocation(time.DateOnly, strings.TrimSpace(stamp), time.Local)
	}
	if n < 1 || at.IsZero() {
		return 0, time.Time{}, fmt.Errorf("the heading '### Automated review %s' has no number and time crew can read: write it as '### Automated review N — YYYY-MM-DD HH:MM', then run crew migrate again", rest)
	}
	return n, at, nil
}

// numberedHeading reads what follows "### Automated review " in a heading: the
// number, and the time after the dash, as in "3 — 2026-11-11 10:00". The time
// is zero when the heading has none.
func numberedHeading(rest string) (int, time.Time) {
	num, stamp, _ := strings.Cut(rest, " — ")
	stamp, _, _ = strings.Cut(stamp, " (")
	at, _ := time.ParseInLocation(logTime, stamp, time.Local)
	return atoiOr0(num), at
}

// proseReviewers reads the rest of a review's Reviewers line, "Claude
// reviewer and Codex", where a reviewer that didn't report says "(failed: …)"
// after its name. One that failed only in a round reported first. A line that
// says Codex didn't run names it after "Claude reviewer", not after "and".
func proseReviewers(line string) (ran, failed []string) {
	ran = []string{reviewerClaude}
	if strings.Contains(line, "Claude reviewer (failed:") {
		failed = append(failed, reviewerClaude)
	}
	if strings.Contains(line, " and Codex") {
		ran = append(ran, reviewerCodex)
		if strings.Contains(line, "Codex (failed:") {
			failed = append(failed, reviewerCodex)
		}
	}
	return ran, failed
}

// proseFindingHeading is the finding a heading "N. [<severity>] <title> —
// `<place>`" names: its number, or n when it gives none, and its title. Its
// severity is uncertain until its Agreed severity line says otherwise.
func proseFindingHeading(heading string, n int) Finding {
	num, title, _ := strings.Cut(heading, ". ")
	if number := atoiOr0(num); number > 0 {
		n = number
	} else {
		title = heading
	}
	if _, rest, ok := strings.Cut(title, "] "); ok && strings.HasPrefix(title, "[") {
		title = rest
	}
	if at := strings.LastIndex(title, " — `"); at > 0 {
		title = title[:at]
	}
	if title = strings.TrimSpace(title); title == "" {
		title = fmt.Sprint("finding ", n)
	}
	return Finding{Number: n, Title: title, Severity: SeverityUncertain}
}

// readSeverity takes the finding's severity and its labels from the rest of
// its "- Agreed severity:" line, which reads "[flipped: ][split: held at ]
// [pre-existing: ]<severity>[<notes>]": each label is optional, but they come
// in that order. Notes may follow the severity ("should fix (lowered from must
// fix: …)"). A later line replaces what an earlier one read.
//
// A severity crew doesn't know reads as uncertain, with no labels: the
// severity of a finding the user has to settle. Like an unknown severity, it
// counts as neither must fix nor should fix, nor as set aside.
func (f *proseFinding) readSeverity(line string) {
	line, f.Flipped = strings.CutPrefix(line, "flipped: ")
	line, f.Split = strings.CutPrefix(line, "split: held at ")
	line, f.PreExisting = strings.CutPrefix(line, "pre-existing: ")
	for _, s := range severities {
		if strings.HasPrefix(line, string(s)) {
			f.Severity = s
			return
		}
	}
	f.Severity, f.Split, f.Flipped, f.PreExisting = SeverityUncertain, false, false, false
}

// readOutcome takes what the worker did about the finding from the rest of
// its "- Outcome:" line, and the user's decision, which the worker wrote after
// it ("left for the user: …; decided by the user: take it, fixed in <sha>"). A
// later line replaces what an earlier one read.
func (f *proseFinding) readOutcome(line string) {
	text, decision, _ := strings.Cut(line, decidedByTheUser)
	f.decision = strings.TrimSpace(strings.TrimPrefix(decision, ":"))
	f.outcome = FindingOutcome{Text: strings.TrimSpace(text)}
	f.outcome.Kind, f.outcome.StillOpenFrom = outcomeKind(f.outcome.Text)
}

// decidedByTheUser follows a finding's outcome on its Outcome line, before
// the user's decision, in the text the worker wrote until crew recorded it.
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
