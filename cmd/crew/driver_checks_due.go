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
// branch has now. It has to run, unless it's still to be judged and is spared.
type dueCheck struct {
	criterion int
	words     string // the criterion's, in full
	evidence  Record // the criterion's newest, or none: the zero Record
	why       string // why the check has to run, for the PR's readers, or toBeJudged
}

const toBeJudged = ""

func (c dueCheck) toJudge() bool { return c.why == toBeJudged }

// checksDue are the task's checks that are due on the branch's own work here, by
// criterion. Each one whose evidence crew hand-over would refuse here is among them. When
// that evidence is too long for the PR, the checks whose evidence takes the most room are:
// a call has to run them to return less without making anything up.
func checksDue(p *Project, t Task, records []Record) ([]dueCheck, error) {
	criteria := t.CriteriaInFull()
	if len(criteria) == 0 {
		return nil, nil
	}
	now, err := workIn(t, t.Worktree(), "refs/heads/"+t.Branch())
	if err != nil {
		return nil, err
	}
	fit, err := evidenceFitNow(p, t, records)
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
			due = append(due, dueCheck{criterion: n, words: words, why: "It has no evidence yet."})
			continue
		}
		e := r.Evidence()
		_, userCheck := userChecked[n]
		flaw := flawIn(r, userCheck, records)
		holds, err := standing.holdsFor(r, now)
		why := toBeJudged
		switch {
		case flaw != "":
			why = string(flaw)
		case e.Wording != words: // older evidence has no words, so it can't be shown to be for these
			why = "The criterion's words may have changed since its evidence."
		case err != nil:
			why = "The commit its evidence is from can't be compared with the branch."
		case slices.Contains(fit.overShare, n):
			why = fmt.Sprintf("Its evidence is too long for the PR: an equal share of the room is %d characters.", fit.share)
		case holds:
			continue
		case t.PR() == "" && t.Get("pr_mode") == "none":
			why = "There's no PR to say on that its evidence is from an earlier commit."
		default:
			if reason, rerun := standing.whyRerun(r, now); rerun {
				why = reason
			}
		}
		due = append(due, dueCheck{n, words, r, why})
	}
	return due, nil
}

// beforeGathering deals with the checks due as the task comes to step: it has the
// judge read each one it can, and records what it said. The driver then comes to
// step again, where a kept check is no longer due and any other has the judge's
// reason to run, so none is judged twice. When no check is due, it makes the move
// that the evidence on record leads to. done is false when step's call is next, to
// run the checks that are due.
func (d driver) beforeGathering(p taskPlace, step worker.GatheringEvidence) (done bool, err error) {
	head, err := branchHead(d.task) // first, so a commit made after it is new to the next step
	if err != nil {
		return false, err
	}
	project, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return false, err
	}
	due, err := checksDue(project, d.task, p.records)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(due, dueCheck.toJudge) {
		return true, d.judgeDue(due)
	}
	// Without criteria, the call asks for some. An answer to a question the step
	// asked is the call's to act on.
	if len(due) > 0 || len(d.task.AcceptanceCriteria()) == 0 || len(answersTold(p.records)) > 0 {
		return false, nil
	}
	// The call settles what's wrong with the worktree: crew asks about any edits there
	// once it returns (askAboutEdits).
	if clean(d.task.Worktree()) != nil || onBranch(d.task.Worktree(), d.task.Branch()) != nil {
		return false, nil
	}
	next, err := d.afterGathering(step, worker.Gathered{})
	if err != nil {
		return false, err
	}
	return true, d.ownMoveAt(head, step, next, "", nil)
}

// judgeDue has the judge read the evidence of each check in due that it can,
// and records in one record which are kept and which run again, with why. A stop
// ends the judging, with nothing recorded.
func (d driver) judgeDue(due []dueCheck) error {
	if err := d.lock(); err != nil {
		return err
	}
	err := d.mayCall()
	d.unlock()
	if err != nil {
		return err
	}
	head, err := git(d.task.Worktree(), "rev-parse", "refs/heads/"+d.task.Branch())
	if err != nil {
		return err
	}
	now, err := workIn(d.task, d.task.Worktree(), head) // a commit made meanwhile isn't judged
	if err != nil {
		return err
	}
	d.printf("%s: judging which checks the change can affect\n", d.task.ID())
	ctx, cancel := context.WithCancel(context.Background())
	d.onStop = cancel
	verdicts := make([]EvidenceVerdict, len(due))
	failures := make([]error, len(due))
	var judging sync.WaitGroup
	for i, c := range due {
		verdicts[i] = EvidenceVerdict{Criterion: c.criterion, Wording: c.words, Evidence: c.evidence.ID, Reason: c.why}
		if !c.toJudge() {
			continue
		}
		judging.Go(func() {
			keep, reason, err := d.judgeOne(ctx, c, now)
			if err != nil {
				failures[i], reason = err, "Whether the change affects it couldn't be judged."
			}
			verdicts[i].Kept, verdicts[i].Reason = keep, reason
		})
	}
	judged := make(chan struct{})
	go func() {
		judging.Wait()
		close(judged)
	}()
	stopped, err := d.waitUnlessStopped(judged)
	cancel()
	<-judged
	if err != nil || stopped {
		return err
	}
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

// judgeOne has the judge read c's evidence against the change to the branch's
// own work since the commit its check ran on, up to now.
func (d driver) judgeOne(ctx context.Context, c dueCheck, now branchWork) (keep bool, reason string, err error) {
	e := c.evidence.Evidence()
	then, err := workIn(d.task, d.task.Worktree(), e.Commit)
	if err != nil {
		return false, "", err
	}
	change, err := now.changeSince(d.task.Worktree(), then)
	if err != nil {
		return false, "", err
	}
	// The judge has no tools, so it writes nothing itself. But Claude Code may keep files of
	// its own for the call, and those belong with the task's too.
	temp, err := makeTempDir(d.task)
	if err != nil {
		return false, "", err
	}
	return d.judgeEvidence(ctx, temp, e.Wording, e.Shows, change)
}

// checksDueTold lists the checks a gathering call has to run, each with why.
func checksDueTold(p *Project, t Task) (string, error) {
	records, err := t.Records()
	if err != nil {
		return "", err
	}
	due, err := checksDue(p, t, records)
	if err != nil {
		return "", err
	}
	if len(due) == 0 {
		return "None: each criterion has evidence for the work the branch has now. If the answer to your question has you run a check again, return its evidence.", nil
	}
	var lines []string
	for _, c := range due {
		first, _, _ := strings.Cut(c.words, "\n")
		lines = append(lines, strings.TrimSpace(fmt.Sprintf("- Criterion %d, \"%s\". %s", c.criterion, first, c.why)))
	}
	return strings.Join(lines, "\n"), nil
}
