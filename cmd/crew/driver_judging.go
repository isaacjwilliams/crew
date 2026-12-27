package main

// What the driver does as the task comes to GatheringEvidence, before its call:
// it finds the criteria whose evidence isn't for the work the branch has now, and
// has each one judged whose evidence may still be true. The call then runs only
// the checks that are left.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A dueCheck is the check of a criterion that has no evidence for the work the
// branch has now.
type dueCheck struct {
	criterion int
	evidence  Record // the criterion's newest, or none: the zero Record
	// why the check has to run, or "" while the judge can still say that it
	// doesn't. The PR's readers see it.
	why string
}

func (c dueCheck) toJudge() bool { return c.why == "" }

// checksDue are the task's checks that are due on the branch's own work here, by
// criterion. crew hand-over refuses no other criterion's evidence.
func checksDue(t Task, records []Record) ([]dueCheck, error) {
	criteria := t.CriteriaInFull()
	if len(criteria) == 0 {
		return nil, nil
	}
	now, err := workIn(t, t.Worktree(), "refs/heads/"+t.Branch())
	if err != nil {
		return nil, err
	}
	userChecked, _ := userChecks(t.AcceptanceCriteria(), records)
	evidence := recordedEvidence(records)
	standing := newEvidenceStanding(t, t.Worktree(), records)
	var due []dueCheck
	for i, words := range criteria {
		n := i + 1
		r, recorded := evidence[n]
		if !recorded {
			due = append(due, dueCheck{criterion: n, why: "It has no evidence yet."})
			continue
		}
		run := func(why string) { due = append(due, dueCheck{n, r, why}) }
		e := r.Evidence()
		_, userCheck := userChecked[n]
		switch {
		case overruled(records, r):
			run("The user asked for its check to run again.")
			continue
		case e.Failed:
			run("Its check failed.")
			continue
		case !e.Ran && !userCheck:
			run("Its check didn't run.")
			continue
		case e.Wording != words:
			run("Its evidence isn't for the criterion as it's worded now.")
			continue
		}
		holds, err := standing.holdsFor(r, now)
		switch {
		case err != nil:
			run("The commit its check ran on can't be compared with the branch.")
		case holds:
		case !e.Ran:
			run("Its check is the user's to make, and what it says to try may have changed.")
		case t.PR() == "" && t.Get("pr_mode") == "none":
			run("There's no PR to say on that its evidence is from an earlier commit.")
		default:
			run(standing.whyRerun(r, now))
		}
	}
	return due, nil
}

// judgeChecks deals with the checks due as the task comes to step: it has the
// judge read each one it can, and records what it said. When no check is due, it
// makes the move that the evidence on record leads to. done is false when step's
// call is next, to run the checks that are due.
func (d driver) judgeChecks(p taskPlace, step worker.GatheringEvidence) (done bool, err error) {
	due, err := checksDue(d.task, p.records)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(due, dueCheck.toJudge) {
		return true, d.judgeEach(due)
	}
	// Without criteria, the call asks for some. An answer to a question the step
	// asked is the call's to act on.
	if len(due) > 0 || len(d.task.AcceptanceCriteria()) == 0 || len(answersTold(p.records)) > 0 {
		return false, nil
	}
	next, err := d.afterGathering(step, worker.Gathered{})
	if err != nil {
		return false, err
	}
	return true, d.ownMove(step, next, "")
}

// judgeEach has the judge read the evidence of each check in due that it can,
// and records in one record which are kept and which run again, with why.
func (d driver) judgeEach(due []dueCheck) error {
	if err := d.lock(); err != nil {
		return err
	}
	err := d.mayCall()
	d.unlock()
	if err != nil {
		return err
	}
	now, err := workIn(d.task, d.task.Worktree(), "refs/heads/"+d.task.Branch())
	if err != nil {
		return err
	}
	head, err := git(d.task.Worktree(), "rev-parse", now.tip)
	if err != nil {
		return err
	}
	now.tip = head // a commit made meanwhile isn't judged
	d.printf("%s: judging which checks the change can affect\n", d.task.ID())
	verdicts := make([]EvidenceVerdict, len(due))
	failures := make([]error, len(due))
	var judging sync.WaitGroup
	for i, c := range due {
		verdicts[i] = EvidenceVerdict{Criterion: c.criterion, Evidence: c.evidence.ID, Reason: c.why}
		if !c.toJudge() {
			continue
		}
		judging.Go(func() {
			keep, reason, err := d.judgeCheck(c, now)
			if err != nil {
				failures[i], reason = err, "Whether the change affects it couldn't be judged."
			}
			verdicts[i].Kept, verdicts[i].Reason = keep, reason
		})
	}
	judging.Wait()
	if err := errors.Join(failures...); err != nil {
		d.note("a check runs again, since its evidence couldn't be judged", err.Error())
	}
	return d.write("which evidence still holds", func(add func(Payload) Record) error {
		if err := d.refuseIfOver(); err != nil {
			return err
		}
		add(&EvidenceJudged{Commit: head, Verdicts: verdicts})
		return nil
	})
}

// judgeCheck has the judge read c's evidence against the change to the branch's
// own work since the commit its check ran on, up to now.
func (d driver) judgeCheck(c dueCheck, now branchWork) (keep bool, reason string, err error) {
	e := c.evidence.Evidence()
	then, err := workIn(d.task, d.task.Worktree(), e.Commit)
	if err != nil {
		return false, "", err
	}
	change, err := now.changeSince(d.task.Worktree(), then)
	if err != nil {
		return false, "", err
	}
	return d.judgeEvidence(context.Background(), e.Wording, e.Shows, change)
}

// checksDueTold lists the checks a gathering call has to run, each with why.
func checksDueTold(t Task) (string, error) {
	records, err := t.Records()
	if err != nil {
		return "", err
	}
	due, err := checksDue(t, records)
	if err != nil {
		return "", err
	}
	if len(due) == 0 {
		return "Every criterion's check is to run.", nil
	}
	criteria := t.AcceptanceCriteria()
	var lines []string
	for _, c := range due {
		lines = append(lines, strings.TrimSpace(fmt.Sprintf("- Criterion %d, \"%s\". %s", c.criterion, criteria[c.criterion-1], c.why)))
	}
	return strings.Join(lines, "\n"), nil
}
