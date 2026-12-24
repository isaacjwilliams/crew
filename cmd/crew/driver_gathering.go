package main

// What the driver does with a call of GatheringEvidence, the step that runs
// each acceptance criterion's check and changes no code.

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// readGathered reads the return of step's call: what each criterion's check
// showed.
func readGathered(step worker.GatheringEvidence) reading {
	return func(b json.RawMessage) (returned, error) {
		ret, err := worker.ParseReturn[worker.Gathered](b)
		got := returned{question: strings.TrimSpace(ret.Question), commits: ret.Commits()}
		if err != nil || ret.Result == nil {
			return got, err
		}
		gathered := *ret.Result
		got.stepCheck = func(d driver, records []Record) error { return checkGathered(d, records, gathered) }
		got.next = func(d driver) (stepMove, error) { return d.afterGathering(step, gathered) }
		for _, e := range gathered.Evidence {
			got.records = append(got.records, &CriterionEvidence{
				Criterion: e.Criterion,
				Commit:    string(e.Commit),
				Ran:       e.Ran,
				Failed:    failed(e),
				Shows:     strings.TrimSpace(e.Shows),
			})
		}
		return got, nil
	}
}

// failed says whether a criterion's check ran and didn't hold. A user check
// that can't be run counts as held: it's the user's to make.
func failed(e worker.Evidence) bool { return e.Ran && !e.Held }

// headStayed checks that a call of a step that changes no code left the branch's
// head at from, where it started, and not at now. The next call is told this
// as why the return was refused.
func headStayed(from, now string) error {
	if now == "" || now == from { // driver.check refuses a head crew couldn't read
		return nil
	}
	return fmt.Errorf("the branch's head moved from %s to %s during the call, and this step changes no code. crew leaves the branch as it is now, so run every criterion's check again on that", from, now)
}

// checkGathered checks what a call says of the criteria's checks: each
// criterion is there once, says what its check showed, ran unless it's a user
// check, and ran on the branch's own work as it is here now. Whether a check
// held is the agent's to say.
func checkGathered(d driver, records []Record, r worker.Gathered) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	criteria := d.task.AcceptanceCriteria()
	if len(criteria) == 0 {
		return errors.New("the brief's ## Acceptance criteria has no '- ' items to record evidence for: return a question that asks for them to be written that way")
	}
	userChecked, _ := userChecks(criteria, records)
	given := Evidence{} // which criteria the return has, for Gaps
	var commits []worker.Commit
	ranOn := map[worker.Commit][]int{} // the criteria whose evidence names each commit
	for _, e := range r.Evidence {
		n := e.Criterion
		if n < 1 || n > len(criteria) {
			refuse("it gives evidence for criterion %d, but the brief has criteria 1 to %d", n, len(criteria))
			continue
		}
		if _, twice := given[n]; twice {
			refuse("it gives evidence for criterion %d more than once", n)
			continue
		}
		given[n] = EvidenceItem{}
		if strings.TrimSpace(e.Shows) == "" {
			refuse("it doesn't say what criterion %d's check showed, or why it can't run (shows)", n)
		}
		if _, userCheck := userChecked[n]; !e.Ran && !userCheck {
			refuse("it says criterion %d's check didn't run (ran), but only a user check may be left to the user. Run it, or return a question that says what you tried", n)
		}
		if ranOn[e.Commit] == nil {
			commits = append(commits, e.Commit)
		}
		ranOn[e.Commit] = append(ranOn[e.Commit], n)
	}
	if missing := given.Gaps(len(criteria)); len(missing) > 0 {
		refuse("it leaves out acceptance criteria %s of %d", numberList(missing), len(criteria))
	}
	for _, commit := range commits {
		if err := d.checkRanOn(commit); err != nil {
			refuse("its evidence for acceptance criteria %s ran on %s, %w", numberList(ranOn[commit]), commit, err)
		}
	}
	return errors.Join(errs...)
}

// checkRanOn checks that commit holds the branch's own work as it is here now,
// so a check that ran on it shows what the user would merge. The hand-over
// checks origin's branch too, once crew has pushed. A commit that isn't on the
// branch at all is driver.check's to refuse. Its error carries on from "ran on
// <commit>, ".
func (d driver) checkRanOn(commit worker.Commit) error {
	wt, branch := d.task.Worktree(), d.task.Branch()
	if branchHas(wt, branch, commit) != nil {
		return nil
	}
	if heldByBase(d.task, wt, string(commit)) {
		return fmt.Errorf("which holds none of the task's own work, only what its branch has from %s", d.task.Base())
	}
	same, err := sameWork(d.task, wt, "refs/heads/"+branch, string(commit))
	if err != nil {
		return fmt.Errorf("which crew couldn't compare with the branch: %w", err)
	}
	if !same {
		return errors.New("which holds other work than the branch has now")
	}
	return nil
}

// sameWork says whether the task's own work at the commit then is what it is at
// now, whatever its base has become in between.
func sameWork(t Task, wt, now, then string) (bool, error) {
	workNow, err := workIn(t, wt, now)
	if err != nil {
		return false, err
	}
	workThen, err := workIn(t, wt, then)
	if err != nil {
		return false, err
	}
	return workNow.unchangedSince(wt, workThen)
}

// afterGathering is the move out of step once crew has taken what its checks
// showed. Any check that failed goes to be fixed. When all held, the task goes
// on: to open its PR; to the review it's owed, while its pass has one left; or
// to the hand-over.
func (d driver) afterGathering(step worker.GatheringEvidence, r worker.Gathered) (stepMove, error) {
	if slices.ContainsFunc(r.Evidence, failed) {
		return stepMove{"SomeFailed", step.SomeFailed(r)}, nil
	}
	handOver := stepMove{"AllHeldNoPR", step.AllHeldNoPR(r)} // with the PR open too, when no review comes first
	switch {
	case d.task.Get("pr_mode") == "none":
		return handOver, nil
	case d.task.PR() == "":
		return stepMove{"AllHeld", step.AllHeld(r)}, nil
	case !step.ReviewOwed:
		return handOver, nil
	}
	review, left, err := d.nextInPass()
	if err != nil || !left {
		return handOver, err
	}
	return stepMove{"AllHeldForReview", step.AllHeldForReview(r, review)}, nil
}

// afterCall is step as its call leaves it, once crew has taken nothing from the
// call: it owes a review when the call committed, though the step changes no
// code. When crew can't read the branch's head either, it may have moved, so
// that counts as a commit.
func (d driver) afterCall(step worker.GatheringEvidence, call Record, ended CallEnded) worker.GatheringEvidence {
	head := ended.Head
	if head == "" { // crew couldn't read it then, or the call ran on another host
		head, _ = branchHead(d.task)
	}
	if head == call.Called().Head {
		return step
	}
	return step.Committed()
}

// askAboutEdits asks the lead what to do with the uncommitted changes that
// step's call left, or found, in the worktree, where crew leaves them: they may
// be work nobody else has. It records the call's end too. asked is false when
// there are none.
func (d driver) askAboutEdits(step worker.GatheringEvidence, call Record, ended CallEnded, got returned) (asked bool, err error) {
	edits, err := uncommitted(d.task.Worktree())
	if err != nil || edits == "" {
		return false, nil // ended.Why says when crew couldn't look
	}
	q := d.leadsQuestion(QuestionEdits)
	q.Text = fmt.Sprintf("A call of the step %s, which changes no code, returned with uncommitted changes in the worktree, %s. crew left them there, and starts no other call until it has an answer. What should the next call do with them?\n%s\ncrew refused the call's return:\n%s",
		step.Name(), d.task.Worktree(), edits, ended.Why)
	if got.question != "" {
		q.Text += "\nThe call asked a question too:\n" + got.question
	}
	step = d.afterCall(step, call, ended) // a commit is owed its review once the edits are settled too
	if err := d.leave(step, &ended, &q, blockedOn(step)); err != nil {
		return true, fail("%s goes no further: crew couldn't record its question about the uncommitted changes: %v", d.task.ID(), err)
	}
	return true, nil
}
