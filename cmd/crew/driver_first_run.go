package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// checkImplemented checks an implementing call's result against the branch
// here: it names the branch's head; it says which commit, before the change,
// pins behaviour, or why none does; and a fix's test comes before the fix.
// Whether the tests it names pass or fail is the agent's to say.
func checkImplemented(d driver, records []Record, r worker.Implemented) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if err := namesHead(records, r.Head); err != nil {
		errs = append(errs, err)
	}

	// ownBefore says whether commit is one of the branch's own, not its base's,
	// and at was built on it.
	ownBefore := func(commit, at worker.Commit) bool {
		wt := d.task.Worktree()
		return commit != at && gitOK(wt, "merge-base", "--is-ancestor", string(commit), string(at)) && !heldByBase(d.task, wt, string(commit))
	}
	// change is the commit that changes behaviour: a fix's fix, or else the head,
	// since only the agent knows which of the others do.
	change := r.Head
	switch {
	case r.Proven != nil:
		change = r.Proven.Fix
		if !ownBefore(r.Proven.Test, change) {
			refuse("its test commit, %s, isn't one of the branch's own commits before its fix commit, %s", r.Proven.Test, change)
		}
	case d.task.Kind() == KindFix:
		refuse("the task is a fix, and it doesn't name the commit whose test fails on the defect and the one that fixes it (proven)")
	}
	noPin := strings.TrimSpace(r.NoPin) != ""
	switch {
	case r.Pinned != nil && noPin:
		refuse("it gives both a commit that pins behaviour (pinned) and why there's none (no_pin)")
	case r.Pinned == nil && !noPin:
		refuse("it gives neither a commit that pins behaviour (pinned) nor why there's none (no_pin)")
	case r.Pinned != nil:
		if !ownBefore(r.Pinned.Commit, change) {
			refuse("its pin commit, %s, isn't one of the branch's own commits before the change, %s", r.Pinned.Commit, change)
		}
		if strings.TrimSpace(r.Pinned.What) == "" {
			refuse("it doesn't say what its pin commit pins")
		}
	}
	if strings.TrimSpace(r.Purpose) == "" {
		refuse("it doesn't say what the change is for (purpose)")
	}
	return errors.Join(errs...)
}

// namesHead checks that head, which a call gives as the branch's, is where the
// call left it. The last record is the call's end: it has no head when crew
// couldn't read it, and driver.check refuses the return for that.
func namesHead(records []Record, head worker.Commit) error {
	if left := records[len(records)-1].CallEnded().Head; left != "" && string(head) != left {
		return fmt.Errorf("it gives %s as the branch's head, which is %s", head, left)
	}
	return nil
}

// checkExhaled checks an exhale's counts: it takes no more findings than it
// raised, says what became of them, and takes some only if a call of the exhale
// made a commit.
func checkExhaled(d driver, records []Record, r worker.Exhaled) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if r.Taken > r.Raised {
		refuse("it says it took %s, but raised only %d", plural(r.Taken, "finding"), r.Raised)
	}
	if r.Raised > 0 && strings.TrimSpace(r.Kept) == "" {
		refuse("it says it raised %s, but not what it kept and what it reverted (kept)", plural(r.Raised, "finding"))
	}
	if r.Taken > 0 && !exhaleCommitted(d.task.Worktree(), records) {
		refuse("it says it took %s, but the exhale committed nothing", plural(r.Taken, "finding"))
	}
	return errors.Join(errs...)
}

// exhaleCommitted says whether a call of the exhale made a commit, the call
// that returned or one before it: one crew refused, or one that asked a
// question.
func exhaleCommitted(wt string, records []Record) bool {
	return slices.ContainsFunc(headsMoved(records, callsOfStep(records, worker.Exhaling{})), func(m headMove) bool {
		// A head that only went back added nothing. git can't say so of commits
		// this clone lacks, which another machine's may have made: those count.
		return !gitOK(wt, "merge-base", "--is-ancestor", m.to, m.from)
	})
}

// A headMove is a call that moved the branch's head: where the head was as the
// call started, and where as it ended.
type headMove struct{ from, to string }

// headsMoved are the moves of the branch's head that calls made. Each compares
// the heads at one call's start and end, so a rebase between two calls is never
// taken for a call's work. A call whose end has no head, since crew couldn't tell
// it, counts for nothing.
func headsMoved(records []Record, calls map[string]bool) []headMove {
	var moves []headMove
	for _, r := range records {
		if !calls[r.ID] {
			continue
		}
		end, ok := endOf(records, r.ID)
		if ok && end.CallEnded().Head != "" && end.CallEnded().Head != r.Called().Head {
			moves = append(moves, headMove{r.Called().Head, end.CallEnded().Head})
		}
	}
	return moves
}

// moveSkipped leaves a pass before the PR that the task doesn't run.
// moveRiskRaised goes back to the ones it skipped, and moveSecurityOwed to its
// security review.
const (
	moveSkipped      = "Skipped"
	moveRiskRaised   = "RiskRaised"
	moveSecurityOwed = "SecurityOwed"
)

// passesTurnedBackOn says whether the task skipped its exhale or its observer,
// and has to run them now that its risk is high. Both come before a review by
// anyone else, so it never does once the PR is open or the task has come to its
// first hand-over: with pr_mode none there's no PR to go by.
func (d driver) passesTurnedBackOn(records []Record) bool {
	if d.task.Risk() != RiskHigh || d.task.PR() != "" {
		return false
	}
	skipped := false
	left := "" // the step each move left
	for _, r := range steppedInOrder(records) {
		move := r.Stepped().Move
		switch left {
		case worker.Exhaling{}.Name(): // the first of the two, so it starts them again
			skipped = move == moveSkipped
		case worker.Observing{}.Name():
			skipped = skipped || move == moveSkipped
		case worker.HandingOver{}.Name():
			return false
		}
		left = r.Stepped().Step
	}
	return skipped
}

// owesSecurity says whether the task has to go to its security review before it
// goes on to its PR: a finding is still open, or it's high risk with no review on
// record, as when it was raised since. With its PR open, the hand-over asks for a
// missing review.
func (d driver) owesSecurity(records []Record) bool {
	if len(openFindings(records)) > 0 {
		return true
	}
	_, reviewed := securityReviewRecord(records)
	return !reviewed && d.task.Risk() == RiskHigh && d.task.PR() == ""
}
