package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// reviewerTries is how many times a review runs a reviewer that doesn't report.
const reviewerTries = 2

// review runs the reviewers of the task at p, which is at step. crew can't
// record what they return yet, so the task goes no further.
func (d driver) review(p taskPlace, step worker.Reviewing) error {
	reviewed, err := d.runReviewers(p, step, "")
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
// The Claude reviewer's calls are on record, so a report it gave is there for the
// next driver when this one stops. Codex's aren't: the next driver runs it again.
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
	// When crew fails, something may still run in the copies, so they stay. The
	// next driver replaces them.
	defer func() {
		if _, waits := errors.AsType[wait](err); err == nil || waits {
			os.RemoveAll(reviewCopies(d.task))
		}
	}()
	if err := os.MkdirAll(d.runsDir(), 0o755); err != nil {
		return nil, err
	}
	// New each time, so a Codex that outlived the driver before this one can't
	// write to this one's files.
	dir, err := os.MkdirTemp(d.runsDir(), "review-"+p.at.ID+"-")
	if err != nil {
		return nil, err
	}
	reviewers := []string{reviewerClaude}
	codexOn := project.Settings["CODEX_REVIEW"] == "yes"
	if codexOn {
		reviewers = append(reviewers, reviewerCodex)
	}
	briefs := map[string]reviewerBrief{}
	for _, reviewer := range reviewers {
		if briefs[reviewer], err = briefReviewer(project, d.task, reviewer, r, filepath.Join(dir, reviewer), earlier); err != nil {
			return nil, err
		}
	}

	ctx, stop := context.WithCancel(context.Background())
	var codex codexReview
	codexDone := make(chan struct{})
	go func() {
		defer close(codexDone)
		if codexOn {
			codex = d.codexReview(ctx, briefs[reviewerCodex], project.Settings)
		}
	}()
	defer func() { stop(); <-codexDone }()
	claude, left, err := d.claudeReport(step, briefs[reviewerClaude])
	if err != nil || left {
		return nil, err
	}
	if err := d.waitUnlessOver(codexDone); err != nil {
		return nil, err
	}

	reviewed = &worker.Reviewed{From: worker.Commit(r.From), Head: worker.Commit(r.Head), Fork: worker.Commit(r.Fork),
		Reviewers: reviewers, CodexRuns: codex.runs, Findings: []worker.Finding{}}
	reports := map[string]*worker.Report{reviewerClaude: claude, reviewerCodex: codex.report}
	for _, reviewer := range reviewers {
		if reports[reviewer] == nil {
			reviewed.Failed = append(reviewed.Failed, reviewer)
			continue
		}
		for _, f := range reports[reviewer].Findings {
			reviewed.Findings = append(reviewed.Findings, worker.Finding{Reviewer: reviewer, Reported: f})
		}
	}
	return reviewed, nil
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
// when it had its tries and gave none. left says that there's no review to go on
// with: a call of it took the task out of step, or the user ended the task.
func (d driver) claudeReport(step worker.Reviewing, given reviewerBrief) (report *worker.Report, left bool, err error) {
	d.prompt = func(Task, worker.Caller) (string, error) { return given.prompt, nil }
	for {
		p, err := d.current()
		if err != nil {
			return nil, false, err
		}
		if p.over != nil || p.step != worker.Step(step) {
			return nil, true, nil
		}
		if p.kept != nil {
			ret, err := worker.ParseReturn[worker.Report](p.kept.Result)
			if err != nil {
				return nil, false, fail("crew can't read the report of %s's call %s again: %v", d.task.ID(), p.kept.Call, err)
			}
			return ret.Result, false, nil
		}
		if triesAt(p.records, p.at).count >= reviewerTries {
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

// codexReview is what Codex's part of a review came to: its report, nil when it
// gave none, and each of its runs.
type codexReview struct {
	report *worker.Report
	runs   []worker.CodexRun
}

// codexReview runs Codex on what given has it read, until it reports, has had
// its tries, or ctx is done.
func (d driver) codexReview(ctx context.Context, given reviewerBrief, settings Settings) codexReview {
	var got codexReview
	for got.report == nil && len(got.runs) < reviewerTries && ctx.Err() == nil {
		run, report := d.codexReport(ctx, given, codexCall{
			root:  given.root(),
			out:   filepath.Join(given.dir, fmt.Sprintf("run-%d", len(got.runs)+1)),
			model: settings["CODEX_MODEL"], effort: settings["CODEX_MODEL_EFFORT"],
		})
		got.runs, got.report = append(got.runs, run), report
	}
	return got
}

// codexReport is one run of Codex, and its report, nil when it gave none.
func (d driver) codexReport(ctx context.Context, given reviewerBrief, call codexCall) (worker.CodexRun, *worker.Report) {
	call.prompt, call.schema = filepath.Join(given.dir, "prompt.md"), filepath.Join(given.dir, "schema.json")
	err := errors.Join(given.freshCopy(), os.WriteFile(call.prompt, []byte(given.prompt), 0o644), os.WriteFile(call.schema, worker.CodexSchema(), 0o644))
	var ran codexRun
	if err == nil {
		ran, err = d.tools.runCodex(ctx, call)
	}
	if err != nil {
		return worker.CodexRun{Cost: "nothing: it didn't start", Failed: "it didn't start: " + err.Error()}, nil
	}
	run := worker.CodexRun{Cost: ran.cost.String(), Failed: ran.failed}
	if ran.cost.tokens == nil {
		run.Cost += "; it finished no turn that gave its tokens, by " + call.events()
	}
	if run.Failed != "" {
		return run, nil
	}
	report, err := readCodexReport(call.message())
	if err != nil {
		run.Failed = fmt.Sprintf("crew can't take its report, %s: %v", call.message(), err)
		return run, nil
	}
	return run, report
}

// readCodexReport reads the report in Codex's final message, and fails when it's
// not one: a message crew can't read whole never passes for one with no findings.
func readCodexReport(message string) (*worker.Report, error) {
	b, err := os.ReadFile(message)
	if err != nil {
		return nil, err
	}
	got, err := worker.ParseCodexReport(b)
	if err != nil {
		return nil, err
	}
	if got.CouldNotReview != "" {
		return nil, errors.New("Codex couldn't review: " + got.CouldNotReview)
	}
	for _, f := range got.Findings {
		if !Severity(f.Severity).held() {
			return nil, fmt.Errorf("%q isn't a severity: crew takes %s", f.Severity, orList(heldSeverities))
		}
	}
	return &got.Report, nil
}
