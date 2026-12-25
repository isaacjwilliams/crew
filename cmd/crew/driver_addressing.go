package main

// What the driver does with a call of AddressingReview, the step in which the PR's
// author judges each finding of the review and fixes or settles it.

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// readReviewAddressed reads the return of step's call: the author's verdict on
// each finding, and what was done about it.
func readReviewAddressed(step worker.AddressingReview) reading {
	return readResult(checkReviewAddressed, func(got *returned, r worker.ReviewAddressed) {
		got.next = func(d driver) (stepMove, []Payload, error) {
			records, err := d.task.Records()
			if err != nil {
				return stepMove{}, nil, err
			}
			review, err := reviewInHand(records)
			if err != nil {
				return stepMove{}, nil, err
			}
			var results []Payload
			for _, o := range r.Outcomes {
				results = append(results, returnedOutcome(review.findingIDs(), o))
			}
			next, err := d.afterAddressing(step, r, reviewsWith(records, results))
			if r.PRBody != "" {
				results = append(results, &PRBody{Text: r.PRBody})
			}
			return next, results, err
		}
	})
}

// reviewInHand is the review whose findings AddressingReview works through: the
// newest, which crew recorded whole as the task came to the step.
func reviewInHand(records []Record) (recordedReview, error) {
	reviews := wholeReviews(records)
	if len(reviews) == 0 {
		return recordedReview{}, errors.New("no automated review is on record")
	}
	return reviews[len(reviews)-1], nil
}

// findingIDs are the IDs of the records of the review's findings, by number.
func (r recordedReview) findingIDs() map[int]string {
	ids := map[int]string{}
	for _, f := range r.findings {
		ids[f.Finding().Number] = f.ID
	}
	return ids
}

// reviewsWith are the task's reviews as they'll read once outcomes are on record.
func reviewsWith(records []Record, outcomes []Payload) []recordedReview {
	records = slices.Clip(records)
	for _, o := range outcomes {
		records = append(records, Record{At: time.Now(), Payload: o})
	}
	return wholeReviews(records)
}

// afterAddressing is the move out of step, given the task's reviews with the
// author's outcomes. A review whose fixes need one of their own gets it while the
// pass has one left.
func (d driver) afterAddressing(step worker.AddressingReview, r worker.ReviewAddressed, reviews []recordedReview) (stepMove, error) {
	review := reviews[len(reviews)-1].judged()
	switch {
	case review.Clean():
		return stepMove{"Clean", step.Clean(r)}, nil
	case !review.fixedMustOrShouldFix():
		return stepMove{"Incomplete", step.Incomplete(r)}, nil
	}
	_, left, err := d.nextInPass()
	if err != nil {
		return stepMove{}, err
	}
	if !left {
		return stepMove{"OutOfBudget", step.OutOfBudget(r)}, nil
	}
	return stepMove{"ReviewAgain", step.ReviewAgain(r)}, nil
}

// checkReviewAddressed checks that a return settles each of the review's findings
// once, that what it says of each fits together, and that its fixes came after the
// review. Whether a verdict is right, or a fix fixes its finding, is the agent's to
// say.
func checkReviewAddressed(d driver, records []Record, r worker.ReviewAddressed) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	review, err := reviewInHand(records)
	if err != nil {
		return err
	}
	ids, byID := review.findingIDs(), map[string]Record{}
	for _, record := range records {
		byID[record.ID] = record
	}
	given := map[int]worker.Outcome{}
	var outcomes []Payload
	for _, o := range r.Outcomes {
		n := o.Finding
		if ids[n] == "" {
			refuse("it gives an outcome for finding %d, but the review has findings 1 to %d", n, len(ids))
			continue
		}
		if _, twice := given[n]; twice {
			refuse("it gives finding %d more than one outcome", n)
			continue
		}
		given[n] = o
		if o.SameAs != 0 && ids[o.SameAs] == "" {
			refuse("finding %d: it's matched with finding %d, but the review has findings 1 to %d", n, o.SameAs, len(ids))
			continue
		}
		outcome := returnedOutcome(ids, o)
		for _, err := range []error{outcome.check(), outcome.checkAmong(byID)} {
			if err != nil {
				refuse("finding %d: %w", n, err)
			}
		}
		outcomes = append(outcomes, outcome)
	}
	for n := 1; n <= len(ids); n++ {
		o, ok := given[n]
		if !ok {
			refuse("it has no verdict and outcome for finding %d", n)
			continue
		}
		if first, ok := given[o.SameAs]; ok && !settledAlike(first, o) {
			refuse("findings %d and %d are one defect, but their outcomes differ: give both the same verdict, severity and kind, and say the same was done", o.SameAs, n)
		}
	}
	reviews := reviewsWith(records, outcomes)
	for _, err := range checkWhoSettles(reviews) {
		refuse("%w", err)
	}
	for _, err := range d.checkFixedAfter(review.AutomatedReview().Head, r) {
		refuse("%w", err)
	}
	if err := d.checkNewBody(r); err != nil {
		refuse("%w", err)
	}
	return errors.Join(errs...)
}

// settledAlike says whether the outcomes of two findings of one defect say the
// same. Each finding has labels of its own, and only one that repeats a finding is
// still open from its review.
func settledAlike(a, b worker.Outcome) bool {
	for _, o := range []*worker.Outcome{&a, &b} {
		o.Finding, o.SameAs, o.StillOpenFrom = 0, 0, 0
		o.Flipped, o.PreExisting, o.Repeat = false, false, false
	}
	return reflect.DeepEqual(a, b)
}

// checkWhoSettles checks that the newest of reviews leaves the user what's theirs to
// decide: a defect flipped since an earlier review, and one an earlier review left
// for them. Once they've decided it, the author acts on it as on any other.
func checkWhoSettles(reviews []recordedReview) []error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	defects := defectsByFinding(reviews)
	for _, defect := range reviews[len(reviews)-1].defects() {
		if defect.outcome == nil {
			continue // checkReviewAddressed says so
		}
		for _, one := range defect.ofDefect() {
			kept := one.alone()
			if one.Finding().Flipped && !kept.Flipped && kept.Repeats != "" && kept.mustOrShouldFix() {
				refuse("finding %d: it drops the label flipped, but keeps the label repeat at %s, and a repeat held there of a finding that was settled as not a defect is flipped", kept.Number, kept.Severity)
			}
		}
		f, openFrom := defect.judged(), defects.stillOpenFrom(defect)
		switch {
		case openFrom > 0 && f.Outcome.StillOpenFrom != openFrom:
			refuse("finding %d: it repeats one that review %d left for the user, who hasn't decided it, so it's still theirs: its kind is '%s', with still_open_from %d", f.Number, openFrom, OutcomeLeftForUser, openFrom)
		case openFrom == 0 && f.Outcome.StillOpenFrom > 0:
			refuse("finding %d: it gives still_open_from %d, but it repeats no finding that the user still has to decide", f.Number, f.Outcome.StillOpenFrom)
		case f.Flipped && !defects.userDecided(defect) && f.Outcome.Kind != OutcomeLeftForUser:
			refuse("finding %d: it's flipped, and the user hasn't decided it, so it's theirs: its kind is '%s'", f.Number, OutcomeLeftForUser)
		}
	}
	return errs
}

// raisedDefects are the defects of a task's reviews, by the ID of each finding of theirs.
type raisedDefects map[string]recordedFinding

func defectsByFinding(reviews []recordedReview) raisedDefects {
	defects := raisedDefects{}
	for _, r := range reviews {
		for _, defect := range r.defects() {
			for _, f := range defect.ofDefect() {
				defects[f.ID] = defect
			}
		}
	}
	return defects
}

// userDecided says whether the user has decided the defect, on it or on the one it
// repeats. When that one was only still open from a review before it, the decision
// may be on the one left for the user there.
func (defects raisedDefects) userDecided(defect recordedFinding) bool {
	f := defect.judged()
	earlier, repeats := defects[f.Repeats]
	if f.Decided || !repeats {
		return f.Decided
	}
	was := earlier.judged()
	return was.Decided || was.StillOpen() && defects.userDecided(earlier)
}

// stillOpenFrom is the number of the earlier review that left the defect for the
// user, who hasn't decided it since, or 0.
func (defects raisedDefects) stillOpenFrom(defect recordedFinding) int {
	earlier, repeats := defects[defect.judged().Repeats]
	if !repeats || earlier.judged().Outcome.Kind != OutcomeLeftForUser || defects.userDecided(defect) {
		return 0
	}
	return earlier.reviewNumber
}

// findingsTold gives AddressingReview's call the review it works through: the
// commits it read, and each finding in its reviewer's words. Of a repeat it says
// how the earlier finding was settled, since that decides whose this one is.
func findingsTold(records []Record) (string, error) {
	review, err := reviewInHand(records)
	if err != nil {
		return "", err
	}
	defects := defectsByFinding(wholeReviews(records))
	r := review.AutomatedReview()
	told := fmt.Sprintf("Automated review %d read `%s..%s`. The PR's fork point is `%s`.\n", r.Number, r.From, r.Head, r.Fork)
	for _, f := range review.findings {
		finding := f.Finding()
		told += "\n" + finding.asRaised() + "- Raised by: " + finding.Reviewer + "\n"
		if labels := finding.labels(); len(labels) > 0 {
			told += "- Labels: " + strings.Join(labels, ", ") + "\n"
		}
		if earlier, repeats := defects[finding.Repeats]; repeats {
			told += "- Repeats: " + earlier.settledAs()
			switch openFrom := defects.stillOpenFrom(f); {
			case openFrom > 0:
				told += fmt.Sprintf(" The user hasn't decided it, so this one is still theirs: `still_open_from` is %d.", openFrom)
			case defects.userDecided(f):
				told += " The user has decided it."
			}
			told += "\n"
		}
	}
	return strings.TrimRight(told, "\n"), nil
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

// settledAs says which finding of an earlier review this is, and how it was settled.
func (f recordedFinding) settledAs() string {
	was := f.judged()
	told := fmt.Sprintf("finding %d of review %d, \"%s\", held at %s.", was.Number, f.reviewNumber, was.Title, was.agreed())
	if f.outcome != nil {
		told += " Its outcome: " + strings.TrimSuffix(was.Outcome.sentence(), ".") + "."
	}
	for _, one := range f.ofDefect() {
		if one.decided != nil {
			told += " The user decided: " + strings.TrimSuffix(one.decided.UserDecided().Decision, ".") + "."
		}
	}
	return told
}

// checkFixedAfter checks that every commit r names as a fix comes after head, the last
// commit the review read. One that isn't on the branch is driver.check's to refuse.
func (d driver) checkFixedAfter(head string, r worker.ReviewAddressed) []error {
	var errs []error
	wt, branch := d.task.Worktree(), d.task.Branch()
	for _, o := range r.Outcomes {
		for _, c := range o.Commits {
			if branchHas(wt, branch, c) == nil && (string(c) == head || !gitOK(wt, "merge-base", "--is-ancestor", head, string(c))) {
				errs = append(errs, fmt.Errorf("finding %d: it names commit %s as its fix, which doesn't come after %s, the last commit the review read", o.Finding, c, head))
			}
		}
	}
	return errs
}

// checkNewBody checks that r gives the PR a new body when a finding is fixed there,
// and only then, and that crew can take it as crew pr-body would.
func (d driver) checkNewBody(r worker.ReviewAddressed) error {
	inBody := slices.ContainsFunc(r.Outcomes, func(o worker.Outcome) bool { return o.InDescription })
	given := strings.TrimSpace(r.PRBody) != ""
	switch {
	case inBody && !given:
		return errors.New("it fixes a finding in the PR's description (in_description), but doesn't give the PR's new body (pr_body)")
	case !inBody && r.PRBody != "":
		return errors.New("it gives the PR a new body (pr_body), but no outcome says a finding was fixed there (in_description)")
	case !given:
		return nil
	}
	p, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return err
	}
	return p.checkPRBody("the PR's new body (pr_body)", r.PRBody)
}
