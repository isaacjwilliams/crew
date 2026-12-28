package main

// What the driver does with a call of AddressingReview, the step in which the PR's
// author judges each finding of the review and fixes or settles it.

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// moveOutOfBudget is the move out of AddressingReview that ends a pass while its
// fixes still need a review.
const moveOutOfBudget = "OutOfBudget"

// readReviewAddressed reads the return of step's call: the author's verdict on
// each finding, and what was done about it.
func readReviewAddressed(step worker.AddressingReview) reading {
	return readResult(checkReviewAddressed, func(got *returned, r worker.ReviewAddressed) {
		got.next = func(d driver) (stepMove, []Payload, error) {
			records, err := d.task.Records()
			if err != nil {
				return stepMove{}, nil, err
			}
			earlier, review, err := reviewInHand(records)
			if err != nil {
				return stepMove{}, nil, err
			}
			ids := review.findingIDs()
			var outcomes []*FindingOutcome
			var results []Payload
			for _, o := range r.Outcomes {
				outcome, err := returnedOutcome(ids, o)
				if err != nil {
					return stepMove{}, nil, err
				}
				outcomes, results = append(outcomes, outcome), append(results, outcome)
			}
			settled := review.withOutcomes(outcomes)
			// The user may have decided something, or taken a decision back, since the
			// return was checked. When that changes whose a finding is, the call is left
			// with no end on record, so the next driver checks its return again, and
			// refuses it.
			if err := checkWhoSettles(earlier, settled); err != nil {
				return stepMove{}, nil, err
			}
			// So may the pass's budget have changed, which decides whether the return
			// owes a diagnosis.
			if err := d.checkDiagnosis(settled.judged(), r); err != nil {
				return stepMove{}, nil, err
			}
			next, err := d.afterAddressing(step, r, settled.judged())
			return next, append(results, newBodyRecord(records, r.PRBody)...), err
		}
	})
}

// reviewInHand is the review whose findings AddressingReview works through, and
// those before it. It's the newest, which crew recorded whole as the task came to
// the step.
func reviewInHand(records []Record) (earlier []recordedReview, review recordedReview, err error) {
	reviews := wholeReviews(records)
	if len(reviews) == 0 {
		return nil, recordedReview{}, errors.New("no automated review is on record")
	}
	last := len(reviews) - 1
	return reviews[:last], reviews[last], nil
}

// findingIDs are the IDs of the records of the review's findings, by number.
func (r recordedReview) findingIDs() map[int]string {
	ids := map[int]string{}
	for _, f := range r.findings {
		ids[f.Finding().Number] = f.ID
	}
	return ids
}

// withOutcomes is the review as it reads once outcomes are on record. Of the records
// it gives the findings, only the payload is set.
func (r recordedReview) withOutcomes(outcomes []*FindingOutcome) recordedReview {
	r.findings = slices.Clone(r.findings)
	for _, o := range outcomes {
		i := slices.IndexFunc(r.findings, func(f recordedFinding) bool { return f.ID == o.Finding })
		r.findings[i].outcome = &Record{Payload: o}
	}
	return r
}

// afterAddressing is the move out of step, given the review with the author's
// outcomes. A review whose fixes need one of their own gets it while the pass has
// one left.
func (d driver) afterAddressing(step worker.AddressingReview, r worker.ReviewAddressed, review AutomatedReview) (stepMove, error) {
	switch {
	case review.Clean():
		return stepMove{"Clean", step.Clean(r)}, nil
	case !review.needsAnother(): // so it isn't clean because the Claude reviewer failed
		return stepMove{"Incomplete", step.Incomplete(r)}, nil
	}
	_, left, err := d.nextInPass()
	if err != nil {
		return stepMove{}, err
	}
	if !left {
		return stepMove{moveOutOfBudget, step.OutOfBudget(r)}, nil
	}
	return stepMove{"ReviewAgain", step.ReviewAgain(r)}, nil
}

// checkReviewAddressed checks that a return settles each of the review's findings
// once, that what it says of each fits together, that it accounts for every commit
// made since the review, and that it gives a new PR body when a fix needs one, and a
// diagnosis when the pass ends on it.
// Whether a verdict is right, or a fix fixes its finding, is the agent's to say.
func checkReviewAddressed(d driver, records []Record, r worker.ReviewAddressed) error {
	earlier, review, err := reviewInHand(records)
	if err != nil {
		return err
	}
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	ids, byID := review.findingIDs(), map[string]Record{}
	for _, record := range records {
		byID[record.ID] = record
	}
	var named []int
	var outcomes []*FindingOutcome
	for _, o := range r.Outcomes {
		n := o.Finding
		named = append(named, n)
		if ids[n] == "" {
			continue // checkNamedOnce refuses it
		}
		outcome, err := returnedOutcome(ids, o)
		if err != nil {
			refuse("%w", err)
			continue
		}
		outcomes = append(outcomes, outcome)
		for _, err := range []error{outcome.check(), outcome.checkAmong(byID)} {
			if err != nil {
				refuse("finding %d: %w", n, err)
			}
		}
	}
	errs = append(errs, checkNamedOnce(len(ids), named))

	settled := review.withOutcomes(outcomes)
	errs = append(errs, checkWhoSettles(earlier, settled))
	for _, defect := range settled.defects() {
		if defect.outcome == nil {
			continue // it's left out, or refused above
		}
		for _, f := range defect.matched {
			if apart := settledApart(*defect.outcome.Outcome(), *f.outcome.Outcome()); len(apart) > 0 {
				refuse("findings %d and %d are one defect, but they're settled apart in %s: give both the same there, word for word", defect.Finding().Number, f.Finding().Number, strings.Join(apart, ", "))
			}
		}
	}
	return errors.Join(append(errs, d.checkCommitsSince(review.AutomatedReview().Head, r), d.checkBodyFixes(records, r), d.checkDiagnosis(settled.judged(), r))...)
}

// checkBodyFixes checks that r gives the PR a new body when it fixes a finding in the
// PR's description, and only then.
func (d driver) checkBodyFixes(records []Record, r worker.ReviewAddressed) error {
	fixes := slices.ContainsFunc(r.Outcomes, func(o worker.Outcome) bool { return o.InDescription })
	switch {
	case !fixes && r.PRBody != "":
		return errors.New("it gives the PR a new body (pr_body), but no outcome says a finding was fixed there (in_description)")
	case fixes && strings.TrimSpace(r.PRBody) == "":
		return errors.New("it fixes a finding in the PR's description (in_description), but doesn't give the PR's new body (pr_body)")
	}
	return d.checkNewBody(records, r.PRBody)
}

// checkNewBody checks the new body a return gives the open PR, or "" when it gives
// none. The body has to change what's on record, and be one crew pr-body would take.
func (d driver) checkNewBody(records []Record, text string) error {
	if text == "" {
		return nil
	}
	if strings.TrimSpace(text) == "" {
		return errors.New("the PR's new body (pr_body) is blank: give the whole body, or leave it out")
	}
	on, tier := recordedPRBody(records), d.task.Risk()
	body := on.replacedBy(text)
	if on.workersPart(tier) == body.workersPart(tier) {
		return errors.New("the PR's new body (pr_body) is the one already on record, so it fixes nothing: change it, or settle what it was for without one")
	}
	if on.TierLine != "" && body.TierLine == "" {
		return fmt.Errorf("the PR's new body (pr_body) leaves out crew's sentence on the task's risk tier: open its Risk section with %q", tier.PRLine())
	}
	p, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return err
	}
	return d.checkReturnedBody(p, "the PR's new body (pr_body)", body, records)
}

// newBodyRecord records text, which checkNewBody has passed, as the PR's body, for the next
// hand-over to write to the PR. A return that gives none records nothing.
func newBodyRecord(records []Record, text string) []Payload {
	if text == "" {
		return nil
	}
	return []Payload{recordedPRBody(records).replacedBy(text)}
}

// recordedPRBody is the body on record for the PR, an empty one when there's none.
func recordedPRBody(records []Record) *PRBody {
	if on, ok := prBodyRecord(records); ok {
		return on.PRBody()
	}
	return &PRBody{}
}

// settledApart names the fields of the return in which two findings of one defect
// differ and mustn't, as "How matched findings agree" in
// plans/worker-state-machine.md has it. Each keeps labels of its own.
func settledApart(a, b FindingOutcome) []string {
	var apart []string
	compare := func(field string, same bool) {
		if !same {
			apart = append(apart, field)
		}
	}
	compare("verdict", a.Verdict == b.Verdict)
	compare("severity", a.Severity == b.Severity)
	compare("kind", a.Kind == b.Kind)
	compare("commits", slices.Equal(slices.Sorted(slices.Values(a.Commits)), slices.Sorted(slices.Values(b.Commits))))
	compare("in_tests", a.InTests == b.InTests)
	compare("in_description", a.InDescription == b.InDescription)
	compare("instances", a.Instances == b.Instances)
	compare("left_undone", a.LeftUndone == b.LeftUndone)
	compare("proposal", a.Proposal == b.Proposal)
	// Only a finding that repeats one still with the user says it's still open from
	// there. The other says why it's left for them instead.
	oneStillOpen := (a.StillOpenFrom > 0) != (b.StillOpenFrom > 0)
	compare("why", oneStillOpen || a.Why == b.Why)
	compare("approach", a.Approach == b.Approach)
	return apart
}

// checkWhoSettles checks that the author's outcomes, which settled has, leave the
// user the findings that are theirs to decide.
func checkWhoSettles(earlier []recordedReview, settled recordedReview) error {
	var errs []error
	for _, f := range settled.findings {
		if f.outcome == nil {
			continue // the return leaves it out, or crew refused its outcome
		}
		if err := checkLeftToUser(earlier, f); err != nil {
			errs = append(errs, fmt.Errorf("finding %d: %w", f.Finding().Number, err))
		}
	}
	return errors.Join(errs...)
}

// checkLeftToUser checks that f, with the author's outcome, leaves the user what's
// theirs to decide: a repeat of a finding an earlier review left for them, and one
// that an earlier review settled as not a defect. Once they've decided it, the author
// acts on it as on any other.
func checkLeftToUser(earlier []recordedReview, f recordedFinding) error {
	raised, held := f.Finding(), f.judged() // as its reviewer raised it, and as the author holds it
	var was Finding                         // the earlier finding it repeats
	openFrom := 0                           // the review that left was for the user, while they haven't decided it
	flips := false                          // whether crew would flip it at the severity the author holds
	if before := f.historyBefore(earlier); len(before) > 0 {
		was = before.latest()
		if held.Repeats != "" { // the author keeps the mark
			openFrom, flips = before.openFrom(), held.repeating(was).Flipped
		}
	}
	switch did := held.Outcome; {
	case raised.Flipped && !held.Flipped && flips:
		return fmt.Errorf("it drops the label flipped, but keeps the label repeat at %s, and a repeat held there of a finding that was settled as not a defect is flipped", held.Severity)
	case openFrom > 0 && did.StillOpenFrom != openFrom:
		return fmt.Errorf("it repeats one that review %d left for the user, who hasn't decided it, so it's still theirs: its kind is '%s', with still_open_from %d", openFrom, OutcomeLeftForUser, openFrom)
	case openFrom == 0 && did.StillOpenFrom > 0:
		return fmt.Errorf("it gives still_open_from %d, but it repeats no finding that the user still has to decide", did.StillOpenFrom)
	case (held.Flipped || flips) && !was.Decided && did.Kind != OutcomeLeftForUser:
		return fmt.Errorf("an earlier review settled it as not a defect, and the user hasn't decided it since, so it's theirs: its kind is '%s'", OutcomeLeftForUser)
	}
	return nil
}

// checkCommitsSince checks r against the branch's own commits since head, the last
// commit the review read: each fix is one of them, and r accounts for them all. Any
// call of the step may have left one, however that call ended, and the call
// returning now may not know of it. driver.check refuses a commit that isn't on the
// branch.
func (d driver) checkCommitsSince(head string, r worker.ReviewAddressed) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	wt, branch := d.task.Worktree(), d.task.Branch()
	listed, err := git(wt, "rev-list", "--reverse", head+"..refs/heads/"+branch)
	if err != nil {
		return fmt.Errorf("crew couldn't list the commits made since the review: %w", err)
	}
	since := slices.DeleteFunc(strings.Fields(listed), func(sha string) bool { return heldByBase(d.task, wt, sha) })

	var named []string
	for _, o := range r.Outcomes {
		for _, c := range o.Commits {
			named = append(named, string(c))
			if !slices.Contains(since, string(c)) && branchHas(wt, branch, c) == nil {
				refuse("finding %d: it names commit %s as its fix, which isn't one of the branch's own commits since %s, the last commit the review read", o.Finding, c, head)
			}
		}
	}
	for _, other := range r.OtherCommits {
		named = append(named, string(other.Commit))
		if strings.TrimSpace(other.Why) == "" {
			refuse("it names commit %s in other_commits without saying why", other.Commit)
		}
	}
	for _, sha := range since {
		if !slices.Contains(named, sha) {
			refuse("it doesn't account for commit %s, made since the review: name it in the outcome of the finding it fixed, or in other_commits", sha)
		}
	}
	return errors.Join(errs...)
}

// prBodyTold gives a call that may return a new body for the PR the one it starts
// from, and what a new one has to keep.
func prBodyTold(t Task) (string, error) {
	if t.PR() == "" {
		return "The PR isn't open yet, so leave `pr_body` out.", nil
	}
	rules, err := prompts.ReadFile("prompts/shared/pr-body.md")
	if err != nil {
		return "", err
	}
	records, err := t.Records()
	if err != nil {
		return "", err
	}
	body := "None is on record. Start from the PR's own, without the parts named below."
	if r, ok := prBodyRecord(records); ok {
		body = blockquote(r.PRBody().workersPart(t.Risk()))
	}
	return fillIn(strings.TrimSpace(string(rules)), map[string]string{"BODY": body, "TASK": t.ID()}), nil
}

// reviewFindingsTold gives AddressingReview's call the review it works through: the
// commits it read, and each finding in its reviewer's words. Of a repeat it says how
// the earlier finding was settled, since that decides whose this one is.
func reviewFindingsTold(t Task) (string, error) {
	records, err := t.Records()
	if err != nil {
		return "", err
	}
	earlier, review, err := reviewInHand(records)
	if err != nil {
		return "", err
	}
	r := review.AutomatedReview()
	told := fmt.Sprintf("Automated review %d read `%s..%s`. The PR's fork point is `%s`.\n", r.Number, r.From, r.Head, r.Fork)
	if !r.ClaudeReported() { // so a fix in tests alone needs another review too, as addressing-review.md and diagnosing.md say
		told += "The Claude reviewer didn't report in it.\n"
	}
	for _, f := range review.findings {
		finding, before := f.Finding(), f.historyBefore(earlier)
		told += "\n" + f.asRaised() + "- Raised by: " + finding.Reviewer + "\n"
		if labels := finding.labels(); len(labels) > 0 {
			told += "- Labels: " + strings.Join(labels, ", ") + "\n"
		}
		for _, was := range before.standing() {
			told += "- Repeats: " + was.settledAs() + "\n"
		}
		if openFrom := before.openFrom(); openFrom > 0 {
			told += fmt.Sprintf("- Still with the user, who hasn't decided it: `still_open_from` is %d.\n", openFrom)
		}
	}
	return strings.TrimRight(told, "\n"), nil
}

// settledAs says which finding of an earlier review raised the defect, how it was
// settled, and what the user has decided about it.
func (d recordedDefect) settledAs() string {
	was := d.judged()
	told := fmt.Sprintf("finding %s, \"%s\", held at %s.", d.name(), was.Title, was.agreed())
	if d.outcome != nil {
		told += " Its outcome: " + strings.TrimSuffix(was.Outcome.sentence(), ".") + "."
	}
	for _, f := range d.raised() {
		if f.decided != nil {
			told += " The user decided: " + strings.TrimSuffix(f.decided.UserDecided().Decision, ".") + "."
		}
	}
	return told
}
