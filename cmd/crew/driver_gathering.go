package main

// What the driver does with a call of GatheringEvidence, the step that runs
// the acceptance criteria's checks that are due, and with one of any step that
// changes no code (worker.ChangesNoCode) but moved the branch or left edits.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// readGathered reads the return of step's call: what each criterion's check
// showed.
func readGathered(step worker.GatheringEvidence) reading {
	return readResult(checkGathered, func(got *returned, r worker.Gathered) {
		got.prBody = r.PRBody
		got.next = func(d driver) (stepMove, []Payload, error) {
			var records []Payload
			for _, e := range r.Evidence {
				records = append(records, evidenceToRecord(d.task, e))
			}
			next, err := d.afterGathering(step, r)
			return next, records, err
		}
	})
}

// evidenceToRecord is what crew records of e, whose criterion has to be one of t's.
func evidenceToRecord(t Task, e worker.Evidence) *CriterionEvidence {
	record := evidenceWithoutWording(e)
	record.Wording = t.CriteriaInFull()[e.Criterion-1]
	return record
}

// evidenceWithoutWording is evidenceToRecord without Wording, for reading an old
// return: the brief may have fewer criteria now, so looking the words up could
// index past its end.
func evidenceWithoutWording(e worker.Evidence) *CriterionEvidence {
	return &CriterionEvidence{
		Criterion: e.Criterion,
		Commit:    string(e.Commit),
		Ran:       e.Ran,
		Failed:    checkFailed(e),
		Shows:     strings.TrimSpace(e.Shows),
	}
}

// checkFailed says whether a criterion's check ran and didn't hold. A user check
// that can't be run counts as held: it's the user's to make.
func checkFailed(e worker.Evidence) bool { return e.Ran && !e.Held }

// headStayed checks that a call of a step that changes no code left the branch's
// head at from, where it started, and not at now. The next call is told this
// as why the return was refused.
func headStayed(from, now string) error {
	if now == "" || now == from { // driver.check refuses a head crew couldn't read
		return nil
	}
	return fmt.Errorf("the branch's head moved from %s to %s during the call, and this step changes no code. crew leaves the branch as it is now, so do this step again on that", from, now)
}

// checkGathered checks what a call says of the criteria's checks: each one that
// was due is there (checksDue). None is there twice, and each says what its check
// showed, ran unless it's a user check, and ran on the branch's own work as it is
// here now. Together with the evidence that still stands, they fit the PR's body.
// Whether a check held is the agent's to say.
func checkGathered(d driver, records []Record, r worker.Gathered) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	criteria := d.task.AcceptanceCriteria()
	if len(criteria) == 0 {
		return errors.New("the brief's ## Acceptance criteria has no '- ' items to record evidence for: return a question that asks for them to be written that way")
	}
	userChecked, _ := userChecks(criteria, records)
	given := map[int]bool{}
	var commits []worker.Commit
	ranOn := map[worker.Commit][]int{} // the criteria whose evidence names each commit
	withThese := slices.Clip(records)  // the records as they'd be with this evidence
	for _, e := range r.Evidence {
		n := e.Criterion
		if n < 1 || n > len(criteria) {
			refuse("it gives evidence for criterion %d, but the brief has criteria 1 to %d", n, len(criteria))
			continue
		}
		if given[n] {
			refuse("it gives evidence for criterion %d more than once", n)
			continue
		}
		given[n] = true
		withThese = append(withThese, Record{At: time.Now(), Payload: evidenceToRecord(d.task, e)})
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
	// These are the checks the call was told of, unless the brief changed meanwhile:
	// a call that changed the branch's own work enters the step again instead.
	p, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return err
	}
	due, err := checksDue(p, d.task, records)
	if err != nil {
		refuse("crew couldn't tell which checks are due: %w", err)
	}
	var missing []int
	for _, c := range due {
		if !given[c.criterion] {
			missing = append(missing, c.criterion)
		}
	}
	if len(missing) > 0 {
		refuse("it leaves out acceptance criteria %s of %d", numberList(missing), len(criteria))
	}
	for _, commit := range commits {
		if err := d.checkRanOn(commit); err != nil {
			refuse("its evidence for acceptance criteria %s ran on %s, %w", numberList(ranOn[commit]), commit, err)
		}
	}
	fit, err := evidenceFitNow(p, d.task, withThese)
	if err != nil {
		refuse("crew couldn't tell whether the evidence fits the PR: %w", err)
	}
	if fit.tooLong() {
		refuse("with it, %s. Return shorter evidence", fit.why())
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
		return nil // driver.check gives this as a reason already
	}
	if heldByBase(d.task, wt, string(commit)) {
		return fmt.Errorf("which holds none of the task's own work, only what its branch has from %s", d.task.Base())
	}
	same, err := d.workUnchangedSince(string(commit))
	if err != nil {
		return fmt.Errorf("which crew couldn't compare with the branch: %w", err)
	}
	if !same {
		return errors.New("which holds other work than the branch has now")
	}
	return nil
}

// workUnchangedSince says whether the branch's own work here is what commit
// holds, wherever each starts.
func (d driver) workUnchangedSince(commit string) (bool, error) {
	wt := d.task.Worktree()
	now, err := workIn(d.task, wt, "refs/heads/"+d.task.Branch())
	if err != nil {
		return false, err
	}
	then, err := workIn(d.task, wt, commit)
	if err != nil {
		return false, err
	}
	return now.unchangedSince(wt, then)
}

// workChangedSince says whether the branch's own work has changed since commit. A
// change crew can't rule out counts, but a clean restack or merge of the base
// changes none of the work.
func (d driver) workChangedSince(commit string) bool {
	same, err := d.workUnchangedSince(commit)
	return err != nil || !same
}

// afterGathering is the move out of step once crew has taken what its checks
// showed. Any check that failed goes to be fixed. When all held, the task goes
// on: to open its PR; to the review it's owed, while its pass has one left; or
// to the hand-over.
func (d driver) afterGathering(step worker.GatheringEvidence, r worker.Gathered) (stepMove, error) {
	if slices.ContainsFunc(r.Evidence, checkFailed) {
		return stepMove{moveSomeFailed, step.SomeFailed(r)}, nil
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
	if err != nil {
		return stepMove{}, err
	}
	if !left {
		return handOver, nil
	}
	return stepMove{"AllHeldForReview", step.AllHeldForReview(r, review)}, nil
}

// committedAtStep says whether the branch's own work has changed since the task
// came to the step it's at: a call committed, or someone did while a question was
// open, say. A step that a refused hand-over led to counts from when that hand-over
// began, since HandingOver doesn't look for a change itself. Call it with no call
// still running.
func (d driver) committedAtStep(records []Record) bool {
	entries := entriesInOrder(records)
	at := stayBegan(records, entries)
	if isRefusal(entries[at].Stepped().Move) {
		at = stayBegan(records, entries[:at])
	}
	came := entries[at]
	for _, r := range slices.Backward(inOrder(records)) {
		if r.ID == came.ID {
			break
		}
		if r.CallEnded() != nil && r.CallEnded().Head == "" {
			return true // crew couldn't tell where the call left the branch
		}
	}
	return d.workChangedSince(came.Stepped().Head)
}

// askAboutEdits asks the lead what to do with the uncommitted changes that
// step's call left, or found, in the worktree, where crew leaves them: they may
// be work nobody else has. It records the call's end too. asked is false when
// there are none.
func (d driver) askAboutEdits(step worker.ChangesNoCode, ended CallEnded, got returned) (asked bool, err error) {
	edits, err := uncommitted(d.task.Worktree())
	if err != nil || edits == "" {
		return false, nil // ended.Why says when crew couldn't look
	}
	q := Question{Kind: QuestionEdits, Asker: "crew", For: leadOf(d.task)}
	q.Text = fmt.Sprintf("A call of the step %s, which changes no code, returned with uncommitted changes in the worktree, %s. crew left them there, and starts no other call until it has an answer. What should the next call do with them?\n%s\ncrew refused the call's return:\n%s",
		step.Name(), d.task.Worktree(), edits, ended.Why)
	if got.question != "" {
		q.Text += "\nThe call asked a question too:\n" + got.question
	}
	if err := d.leave(step, &ended, &q, blockedOn(step)); err != nil {
		return true, fail("%s goes no further: crew couldn't record its question about the uncommitted changes: %v", d.task.ID(), err)
	}
	return true, nil
}
