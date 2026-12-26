package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// reviewerTries is how many runs of a reviewer may give no return before the
// review goes on without it. A Claude reviewer that did return, but whose return
// crew refused, is asked again up to maxTries, as at any step. Codex has no
// session to ask again in, so a report of its that crew can't take is no return.
// The Claude reviewer's runs for one range are counted across drivers. Codex's
// start over with each driver, though the review lists them all.
const reviewerTries = 2

// review runs the reviewers of the task at p, which is at step. crew can't
// record what they return yet, so the task goes no further.
func (d driver) review(p taskPlace, step worker.Reviewing) error {
	reviewed, err := d.runReviewers(p, step, "") // the earlier reviews come with recording them
	if err != nil || reviewed == nil {
		return err
	}
	return fail("%s stays at %s: its reviewers are done, but crew can't record a review yet", d.task.ID(), step.Name())
}

// runReviewers has the task's reviewers read its next range: the Claude
// reviewer, and Codex beside it when CODEX_REVIEW is on. Neither is shown the
// other's findings. earlier is the file of the PR's earlier reviews, or "" for
// none. It gives no review when the Claude reviewer's call left the step
// instead, by asking a question say, or once the user has ended the task.
//
// The Claude reviewer's report is on record, so it's there for the next driver
// when this one stops. Codex's isn't, so the next driver runs Codex again. What
// each run of Codex cost is on record too, so the review lists every driver's.
func (d driver) runReviewers(p taskPlace, step worker.Reviewing, earlier string) (reviewed *worker.Reviewed, err error) {
	// Before anything starts. A call asks again as it goes on record.
	if err := d.mayCall(); err != nil {
		return nil, err
	}
	project, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return nil, err
	}
	r, err := nextReviewRange(d.task)
	if err != nil {
		return nil, err
	}
	running := []string{reviewerClaude}
	if project.Settings["CODEX_REVIEW"] == "yes" {
		running = append(running, reviewerCodex)
	}
	if err := os.MkdirAll(d.runsDir(), 0o755); err != nil {
		return nil, err
	}
	// New each time, so a Codex that outlived the driver before this one can't
	// write to this one's files.
	dir, err := os.MkdirTemp(d.runsDir(), "review-"+p.at.ID+"-")
	if err != nil {
		return nil, err
	}
	briefs := map[string]reviewerBrief{}
	for _, reviewer := range running {
		if briefs[reviewer], err = briefReviewer(project, d.task, reviewer, r, filepath.Join(dir, reviewer), earlier); err != nil {
			return nil, err
		}
	}

	// After any other error, something may still run in the copies, so they stay
	// until the next driver replaces them.
	defer func() {
		if _, waits := errors.AsType[wait](err); err == nil || waits {
			err = errors.Join(err, d.dropReviewCopies())
		}
	}()
	// Codex's runs go on record while the Claude reviewer's does. With d's own
	// lock, Codex's side would take the ledger as locked whenever d has it.
	codexDriver := d
	codexDriver.Crew = d.withOwnLock()
	var codex codexReview
	codexDone := make(chan struct{})
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		defer close(codexDone)
		if given, on := briefs[reviewerCodex]; on {
			codex = codexDriver.reviewWithCodex(ctx, p.at, given, project.Settings)
		}
	}()
	// Deferred after the copies' removal, so it comes before it: Codex reads one.
	// However this ends, it fails when crew couldn't record a run of Codex.
	defer func() {
		stop()
		<-codexDone
		if codex.err != nil {
			reviewed, err = nil, errors.Join(err, codex.err)
		}
	}()

	claude, noReview, err := d.claudeReport(step, briefs[reviewerClaude])
	if err != nil || noReview {
		return nil, err
	}
	if err := d.waitUnlessOver(codexDone); err != nil {
		return nil, err
	}
	records, err := d.task.Records()
	if err != nil {
		return nil, err
	}

	reviewed = &worker.Reviewed{From: worker.Commit(r.From), Head: worker.Commit(r.Head), Fork: worker.Commit(r.Fork),
		Reviewers: running, CodexRuns: codexRunsOf(records, sinceItCame(p.records), codex.takenID), Findings: []worker.Finding{}}
	reports := map[string]*worker.Report{reviewerClaude: claude, reviewerCodex: codex.report}
	for _, reviewer := range running {
		if reports[reviewer] == nil {
			reviewed.Failed = append(reviewed.Failed, reviewer)
			continue
		}
		for _, f := range reports[reviewer].Findings {
			reviewed.Findings = append(reviewed.Findings, worker.Finding{Reviewer: reviewer, ReportedFinding: f})
		}
	}
	return reviewed, nil
}

// dropReviewCopies removes the copies of the branch the task's reviewers read.
// They sit beside its worktree, which a task crew has cleaned up no longer has.
func (d driver) dropReviewCopies() error {
	if d.task.Worktree() == "" {
		return nil
	}
	if err := os.RemoveAll(reviewCopies(d.task)); err != nil {
		return fail("crew can't remove the copies %s's reviewers read: %v", d.task.ID(), err)
	}
	return nil
}

// waitUnlessOver waits until done is closed, and fails once the task is over.
func (d driver) waitUnlessOver(done <-chan struct{}) error {
	for {
		select {
		case <-done:
			return nil
		case <-time.After(readEvery):
			if err := d.refuseIfOver(); err != nil {
				return err
			}
		}
	}
}

// claudeReport is the Claude reviewer's report on what given has it read, or nil
// when reviewerTries of its runs gave no return. noReview says that there's no
// review to go on with: a call of it took the task out of step, or the user ended
// the task. A report on record for the same range is returned without a new run.
func (d driver) claudeReport(step worker.Reviewing, given reviewerBrief) (report *worker.Report, noReview bool, err error) {
	// Each call here is asked for its brief, not the step's prompt.
	d.prompt = func(Task, worker.Caller) (string, error) { return given.prompt, nil }
	d.reads = given.reads
	for {
		p, err := d.current()
		if err != nil {
			return nil, false, err
		}
		if p.over != nil || p.step != worker.Step(step) {
			return nil, true, nil
		}
		if p.kept != nil && rangeOfCall(p.records, p.kept.Call) == given.reads {
			ret, err := worker.ParseReturn[worker.Report](p.kept.Result)
			if err != nil {
				return nil, false, fail("crew can't read the report of %s's call %s again: %v", d.task.ID(), p.kept.Call, err)
			}
			return ret.Result, false, nil
		}
		if triesAt(p.records, p.at, d.reads).noReturn >= reviewerTries {
			return nil, false, nil
		}
		if err := given.freshCopy(); err != nil {
			return nil, false, err
		}
		if err := d.call(p, step, readingOf(step)); err != nil {
			return nil, false, err
		}
	}
}

// rangeOfCall is what the call with the ID id was asked to review.
func rangeOfCall(records []Record, id string) reviewRange {
	i := slices.IndexFunc(records, func(r Record) bool { return r.ID == id })
	return records[i].Called().Range // readRecords refuses an end that names no call
}

// finishReviewer records how the Claude reviewer's call ended, for claudeReport
// to go on from. A report makes no move, since the review may wait on Codex's.
// The worktree isn't checked, as after a step's other calls: the reviewer worked
// in a copy. What it left running ends here, before the copy goes.
func (d driver) finishReviewer(step worker.Reviewing, call Record, ended CallEnded, got returned) error {
	if err := endAll(d.spec(call).Group); err != nil {
		return d.noEnd(step, call, err)
	}
	ended.Head, _ = branchHead(d.task)
	switch {
	case ended.Outcome != callReturned:
		return d.stay(step, ended)
	case got.question != "":
		return d.move(step, ended, got, false)
	}
	if err := d.recordEnd(step.Name()+"'s call reported", ended); err != nil {
		return fail("%s stays at %s: crew couldn't record the report of its call %s: %v", d.task.ID(), step.Name(), call.ID, err)
	}
	return nil
}
