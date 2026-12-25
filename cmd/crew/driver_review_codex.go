package main

// Codex's part of a review the driver runs. Codex is no agent call: crew runs it
// itself, beside the Claude reviewer's call.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// codexReview is what Codex's part of a review came to.
type codexReview struct {
	report *worker.Report // nil when Codex gave none
	runs   []worker.CodexRun
	err    error // why crew couldn't record a run, so it made no more
}

// reviewWithCodex runs Codex on what given has it read, in the step entered at
// the record at. It stops once Codex reports, has had its tries, or ctx is done.
func (d driver) reviewWithCodex(ctx context.Context, at Record, given reviewerBrief, settings Settings) (got codexReview) {
	started := CodexStarted{Step: at.ID, Host: d.Host, Model: settings["CODEX_MODEL"], Effort: settings["CODEX_MODEL_EFFORT"]}
	for got.report == nil && len(got.runs) < reviewerTries && ctx.Err() == nil {
		var run Record
		err := d.write("Codex reviews", func(add func(Payload) Record) error {
			if err := d.refuseIfOver(); err != nil {
				return err
			}
			run = add(&started)
			return nil
		})
		if err != nil {
			got.err = fail("crew didn't run Codex on %s: %v", d.task.ID(), err)
			return got
		}
		ended, report := d.runCodexOn(ctx, given, run)
		got.runs, got.report = append(got.runs, ended), report
	}
	return got
}

// runCodexOn makes the run of Codex that run records, and gives its report, nil
// when it gave none.
func (d driver) runCodexOn(ctx context.Context, given reviewerBrief, run Record) (worker.CodexRun, *worker.Report) {
	call := d.codexCallOf(run)
	call.root, call.prompt, call.schema = given.root(), filepath.Join(given.dir, "prompt.md"), filepath.Join(given.dir, "schema.json")
	err := errors.Join(given.freshCopy(), os.WriteFile(call.prompt, []byte(given.prompt), 0o644), os.WriteFile(call.schema, worker.CodexSchema(), 0o644))
	var ran codexRun
	if err == nil {
		ran, err = d.tools.runCodex(ctx, call)
	}
	if err != nil {
		return worker.CodexRun{Cost: "not reported: crew couldn't run it", Failed: "crew couldn't run it: " + err.Error()}, nil
	}
	ended := worker.CodexRun{Cost: codexCost(ran.cost, call), Failed: ran.failed}
	if ended.Failed != "" {
		return ended, nil
	}
	report, err := readCodexReport(call.message())
	if err != nil {
		ended.Failed = fmt.Sprintf("crew can't take its report, %s: %v", call.message(), err)
		return ended, nil
	}
	return ended, report
}

// codexCallOf is the run of Codex that run records, but for what it was given to
// read. The record's ID names the run's files, so a driver that didn't start it
// can find them, and no later run writes to them.
func (d driver) codexCallOf(run Record) codexCall {
	started := run.CodexStarted()
	return codexCall{out: filepath.Join(d.runsDir(), run.ID), model: started.Model, effort: started.Effort}
}

// unfinishedCodexRuns are the runs of Codex on record since the task came to its
// step, oldest first, for a review about to start. The reviews they were part of
// weren't finished, so what they cost is all that's left of them.
func (d driver) unfinishedCodexRuns(records []Record) []worker.CodexRun {
	stay := sinceItCame(records)
	var runs []worker.CodexRun
	for _, r := range records {
		started := r.CodexStarted()
		if started == nil || !slices.ContainsFunc(stay, func(entry Record) bool { return entry.ID == started.Step }) {
			continue
		}
		runs = append(runs, worker.CodexRun{Cost: d.costOnRecord(r), Failed: "the review it was part of wasn't finished"})
	}
	return runs
}

// costOnRecord is what the run of Codex that run records cost, by the files it
// left. Codex writes its last event as it ends, which says how long it took.
func (d driver) costOnRecord(run Record) string {
	call := d.codexCallOf(run)
	if host := run.CodexStarted().Host; host != d.Host {
		return "not reported: it ran on " + host
	}
	events, err := os.Stat(call.events())
	if err != nil {
		return "not reported: " + err.Error()
	}
	return codexCost(runCost{tokens: codexTokens(call.events()), took: events.ModTime().Sub(run.At),
		models: []string{call.model}, efforts: []string{call.effort}}, call)
}

// codexCost is what the run call made cost, and why its tokens are missing when
// they are.
func codexCost(cost runCost, call codexCall) string {
	if cost.tokens == nil {
		return cost.String() + "; it finished no turn that gave its tokens, by " + call.events()
	}
	return cost.String()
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
