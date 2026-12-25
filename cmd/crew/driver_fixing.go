package main

// What the driver does with a call of FixingEvidence, the step that fixes what
// failed when the evidence was gathered.

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// maxFailedGathers is how many times a task's evidence may show a failed check,
// since the last hand-over that passed or the last answered question, before
// crew asks the lead what to do rather than have it fixed again.
const maxFailedGathers = 3

// moveSomeFailed is the move out of GatheringEvidence that sends a task to
// FixingEvidence. No other move does.
const moveSomeFailed = "SomeFailed"

// readFixed reads the return of step's call.
func readFixed(step worker.FixingEvidence) reading {
	check := func(d driver, records []Record, r worker.Fixed) error { return checkFixed(d, step, records, r) }
	return readResult(check, func(got *returned, r worker.Fixed) {
		got.next = func(d driver) (stepMove, error) {
			records, err := d.task.Records()
			if err != nil {
				return stepMove{}, err
			}
			return d.afterFixing(step, records, r)
		}
	})
}

// checkFixed checks that a call of step names the branch's head, and that its fix
// has a move to make. Whether the fix makes the checks hold is for the next
// gathering to show.
func checkFixed(d driver, step worker.FixingEvidence, records []Record, r worker.Fixed) error {
	_, err := d.afterFixing(step, records, r)
	return errors.Join(namesHead(records, r.Head), err)
}

// afterFixing is the move out of step after the fix r. One that changed the
// branch's own work, whatever its commits, is owed a review. One that didn't has
// to say what was done instead, or it's no fix.
func (d driver) afterFixing(step worker.FixingEvidence, records []Record, r worker.Fixed) (stepMove, error) {
	unchanged, err := d.unchangedSinceFailing(records)
	if err != nil {
		return stepMove{}, fmt.Errorf("crew couldn't compare the branch's work with what the failed checks ran on: %w", err)
	}
	if !unchanged {
		return stepMove{"Fixed", step.Fixed(r)}, nil
	}
	if strings.TrimSpace(r.Summary) == "" {
		return stepMove{}, errors.New("the branch's own work is still what the failed checks ran on, and it doesn't say what was done instead of a code change (summary)")
	}
	return stepMove{"FixedOutsideCode", step.FixedOutsideCode(r)}, nil
}

// unchangedSinceFailing says whether the branch's own work here is still what the
// failed checks ran on. It compares with that and not with where the call
// started, since a call before it may have committed the fix and died.
func (d driver) unchangedSinceFailing(records []Record) (bool, error) {
	failed := checksToFix(records)
	if len(failed) == 0 {
		return false, errors.New("no failed check is on record")
	}
	// Any will do: crew takes evidence only from commits that hold the same work.
	return d.workUnchangedSince(failed[0].Commit)
}

// checksToFix are the failed checks that sent the task to FixingEvidence last.
func checksToFix(records []Record) []*CriterionEvidence {
	for _, r := range slices.Backward(steppedInOrder(records)) {
		if r.Stepped().Move == moveSomeFailed {
			return failedWith(records, r)
		}
	}
	return nil
}

// failedWith are the failed checks that made the move someFailed, by criterion.
// driver.leave wrote them together: the gathering call's end, its evidence, then
// the move, so the evidence is what lies between the end and the move.
func failedWith(records []Record, someFailed Record) []*CriterionEvidence {
	at := slices.IndexFunc(records, func(r Record) bool { return r.ID == someFailed.ID })
	var failed []*CriterionEvidence
	for _, r := range slices.Backward(records[:at]) {
		e := r.Evidence()
		if e == nil {
			break
		}
		if e.Failed {
			failed = append(failed, e)
		}
	}
	slices.SortFunc(failed, func(a, b *CriterionEvidence) int { return a.Criterion - b.Criterion })
	return failed
}

// failedChecks is what a fixing call is told of the checks it's to fix: each
// criterion, and what its check showed, as recorded.
func failedChecks(t Task) (string, error) {
	records, err := t.Records()
	if err != nil {
		return "", err
	}
	failed := checksToFix(records)
	if len(failed) == 0 {
		return "", fail("%s has no failed check on record to fix", t.ID())
	}
	criteria := t.AcceptanceCriteria()
	var told []string
	for _, e := range failed {
		told = append(told, e.heading(criteria)+"\n\n"+e.Shows)
	}
	return strings.Join(told, "\n\n"), nil
}

// askAboutFailedChecks asks the lead what to do once checks have failed
// maxFailedGathers times, whichever criteria they were for. It asks from step,
// before its call. asked is false when there's nothing to ask.
func (d driver) askAboutFailedChecks(records []Record, step worker.FixingEvidence) (asked bool, err error) {
	failures := movesSinceHandOverOrAnswer(records, func(move string) bool { return move == moveSomeFailed })
	if len(failures) < maxFailedGathers {
		return false, nil
	}
	q := Question{Kind: QuestionFailedChecks, Asker: "crew", For: leadOf(d.task)}
	q.Text = fmt.Sprintf("Checks of the acceptance criteria have failed %d times, and crew won't start the step %s until it has an answer. What should that step do?", len(failures), step.Name())
	criteria := d.task.AcceptanceCriteria()
	for _, r := range failures {
		var named []string
		for _, e := range failedWith(records, r) {
			named = append(named, e.criterion(criteria))
		}
		q.Text += "\nFailed: " + strings.Join(named, "; ")
	}
	if err := d.leave(step, nil, &q, blockedOn(step)); err != nil {
		return false, fail("%s goes no further: crew couldn't record its question about the failed checks: %v", d.task.ID(), err)
	}
	return true, nil
}
