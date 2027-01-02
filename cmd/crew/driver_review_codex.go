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
// for codexRunsHeld to list.
type codexReview struct {
	report  *worker.Report // nil when Codex gave none
	takenID string         // the codex_started record of the run that gave the report
	err     error          // why crew couldn't put a run on record
}

// reviewBrokenOff is why no report was taken from a run when the reviewers stopped
// before the review was done: its driver stopped, or the range to review moved.
// Codex runs again when they start over.
const reviewBrokenOff = "the reviewers stopped before the review was done"

// reviewWithCodex runs Codex on what given has it read, until it reports, has had
// its tries, or ctx is done. Each run goes on record against p.entry, the review's
// stepped record, as it starts and again as it ends. Codex has no session to ask
// again in, so the run after one whose report crew refused is told why in its prompt.
func (d driver) reviewWithCodex(ctx context.Context, p taskPlace, given reviewerBrief, settings Settings) codexReview {
	basePrompt := given.prompt
	for try := 1; try <= reviewerTries && ctx.Err() == nil; try++ {
		call := codexCall{root: given.root(), model: settings["CODEX_MODEL"], effort: settings["CODEX_MODEL_EFFORT"],
			prompt: filepath.Join(given.dir, "prompt.md"), schema: filepath.Join(given.dir, "schema.json"),
			out: filepath.Join(given.dir, fmt.Sprintf("run-%d", try)),
			// The copy it reads goes once the review ends. And its end on record says
			// that its process group has ended, which a stop's reply goes by.
			leavesNothing: true}
		started, err := d.recordCodex(d.write, "Codex started", &CodexStarted{Step: p.entry.ID})
		if err != nil {
			return codexReview{err: err}
		}
		ended, report, refused := d.runCodexOn(ctx, given, call, p.records)
		if ctx.Err() != nil { // the review is broken off, so it takes no report
			ended.Failed = reviewBrokenOff
		}
		if _, err := d.recordCodex(d.writeEnd, "Codex ended", &CodexEnded{Run: started.ID, CodexRun: ended}); err != nil {
			return codexReview{err: err}
		}
		if report != nil {
			return codexReview{report: report, takenID: started.ID}
		}
		given.prompt = basePrompt
		if refused != nil {
			given.prompt += "\n\ncrew refused the report of this review's last run:\n" + refused.Error() + "\n\nPut that right in yours."
		}
	}
	return codexReview{}
}

// recordCodex records p, the start or the end of a run of Codex, with write: d.write or
// d.writeEnd.
func (d driver) recordCodex(write func(string, func(func(Payload) Record) error) error, msg string, p Payload) (r Record, err error) {
	err = write(msg, func(add func(Payload) Record) error {
		r = add(p)
		return nil
	})
	if err != nil {
		return Record{}, fail("%s goes no further: crew couldn't record a run of Codex: %v", d.task.ID(), err)
	}
	return r, nil
}

// codexRunsHere are the runs of Codex made for the review the task is at, oldest
// first, whichever driver made them. There are none once the task has left it.
func codexRunsHere(records []Record) []Item {
	review := sinceItCame(records)
	return slices.DeleteFunc(items(records, kindCodexRun), func(i Item) bool {
		return !slices.ContainsFunc(review, func(r Record) bool { return r.ID == i.CodexStarted().Step })
	})
}

// codexRunsHeld are the runs of Codex that the review the task is at lists. takenID
// is the run whose report it holds, or "" when it holds none.
func codexRunsHeld(records []Record, takenID string) []worker.CodexRun {
	var runs []worker.CodexRun
	for _, i := range codexRunsHere(records) {
		// A run with no end on record: its driver died.
		run := worker.CodexRun{Cost: "not reported: its driver stopped before crew recorded what it cost"}
		if ends := i.Settled(); len(ends) > 0 {
			run = ends[0].CodexEnded().CodexRun
		}
		// Codex's report is never on record, so it's lost when the review is broken off.
		if run.Failed == "" && i.ID != takenID {
			run.Failed = reviewBrokenOff
		}
		runs = append(runs, run)
	}
	return runs
}

// runCodexOn makes call, which runs Codex on given, and gives its report, nil when
// it gave none. refused is why crew can't record the report it did give
// (checkReport).
func (d driver) runCodexOn(ctx context.Context, given reviewerBrief, call codexCall, records []Record) (ended worker.CodexRun, report *worker.Report, refused error) {
	var err error
	call.temp, err = makeTempDir(d.task)
	err = errors.Join(err, given.freshCopy(), os.WriteFile(call.prompt, []byte(given.prompt), 0o644), os.WriteFile(call.schema, worker.CodexSchema(), 0o644))
	var ran codexRun
	if err == nil {
		ran, err = d.tools.runCodex(ctx, call)
	}
	if err != nil {
		return worker.CodexRun{Cost: "not reported: crew couldn't run it", Failed: "crew couldn't run it: " + err.Error()}, nil, nil
	}
	ended = worker.CodexRun{Cost: codexCost(ran.cost, call), Failed: ran.failed}
	if ended.Failed != "" {
		return ended, nil, nil
	}
	report, err = readCodexReport(call.message())
	if err == nil {
		refused = checkReport(d, records, *report)
		err = refused
	}
	if err != nil {
		ended.Failed = fmt.Sprintf("crew can't take its report, %s: %v", call.message(), err)
		return ended, nil, refused
	}
	return ended, report, nil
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
	return &got.Report, nil
}
