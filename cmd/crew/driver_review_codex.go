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

// codexReview is what Codex's part of a review came to. Its runs are on record,
// for codexRunsOf to list.
type codexReview struct {
	report  *worker.Report // nil when Codex gave none
	takenID string         // the codex_started record of the run that gave the report
	err     error          // why crew couldn't put a run on record
}

// driverStopped is why no report was taken from a run whose driver stopped before
// the review was done: the next driver runs Codex again.
const driverStopped = "its driver stopped before the review was done"

// reviewWithCodex runs Codex on what given has it read, until it reports, has had
// its tries, or ctx is done. Each run goes on record against at, the review's
// stepped record, as it starts and again as it ends.
func (d driver) reviewWithCodex(ctx context.Context, at Record, given reviewerBrief, settings Settings) codexReview {
	for try := 1; try <= reviewerTries && ctx.Err() == nil; try++ {
		call := codexCall{root: given.root(), model: settings["CODEX_MODEL"], effort: settings["CODEX_MODEL_EFFORT"],
			prompt: filepath.Join(given.dir, "prompt.md"), schema: filepath.Join(given.dir, "schema.json"),
			out: filepath.Join(given.dir, fmt.Sprintf("run-%d", try))}
		started, err := d.recordCodex("Codex started", &CodexStarted{Step: at.ID})
		if err != nil {
			return codexReview{err: err}
		}
		ended, report := d.runCodexOn(ctx, given, call)
		if ctx.Err() != nil { // the driver is leaving the review, so it takes no report
			ended.Failed = driverStopped
		}
		if _, err := d.recordCodex("Codex ended", &CodexEnded{Run: started.ID, CodexRun: ended}); err != nil {
			return codexReview{err: err}
		}
		if report != nil {
			return codexReview{report: report, takenID: started.ID}
		}
	}
	return codexReview{}
}

// recordCodex records p, the start or the end of a run of Codex.
func (d driver) recordCodex(msg string, p Payload) (r Record, err error) {
	err = d.write(msg, func(add func(Payload) Record) error {
		r = add(p)
		return nil
	})
	if err != nil {
		return Record{}, fail("%s goes no further: crew couldn't record a run of Codex: %v", d.task.ID(), err)
	}
	return r, nil
}

// codexRunsOf are the runs of Codex made for the review entered by the stepped
// records review, oldest first, whichever driver made them. takenID is the run whose
// report the review holds, or "" when it holds none.
func codexRunsOf(records, review []Record, takenID string) []worker.CodexRun {
	var runs []worker.CodexRun
	for _, i := range items(records, kindCodexRun) {
		if !slices.ContainsFunc(review, func(r Record) bool { return r.ID == i.CodexStarted().Step }) {
			continue
		}
		// A run with no end on record: its driver died.
		run := worker.CodexRun{Cost: "not reported: its driver stopped before crew recorded what it cost"}
		if ends := i.Settled(); len(ends) > 0 {
			run = ends[0].CodexEnded().CodexRun
		}
		// Codex's report is never on record, so one an earlier driver had went with it.
		if run.Failed == "" && i.ID != takenID {
			run.Failed = driverStopped
		}
		runs = append(runs, run)
	}
	return runs
}

// runCodexOn makes call, which runs Codex on given, and gives its report, nil when
// it gave none.
func (d driver) runCodexOn(ctx context.Context, given reviewerBrief, call codexCall) (worker.CodexRun, *worker.Report) {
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
