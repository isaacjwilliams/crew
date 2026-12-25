package main

// Codex's part of a review the driver runs. Codex is no agent call: crew runs it
// itself, beside the Claude reviewer's call.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// codexReview is what Codex's part of a review came to.
type codexReview struct {
	report *worker.Report // nil when Codex gave none
	runs   []worker.CodexRun
}

// reviewWithCodex runs Codex on what given has it read, until it reports, has had
// its tries, or ctx is done. Codex has no session to ask again in, so the run after
// one whose report crew couldn't take is told why in its prompt. records are the
// task's.
func (d driver) reviewWithCodex(ctx context.Context, given reviewerBrief, settings Settings, records []Record) (got codexReview) {
	basePrompt := given.prompt
	for got.report == nil && len(got.runs) < reviewerTries && ctx.Err() == nil {
		call := codexCall{root: given.root(), model: settings["CODEX_MODEL"], effort: settings["CODEX_MODEL_EFFORT"],
			prompt: filepath.Join(given.dir, "prompt.md"), schema: filepath.Join(given.dir, "schema.json"),
			out: filepath.Join(given.dir, fmt.Sprintf("run-%d", len(got.runs)+1))}
		ended, report, refused := d.runCodexOn(ctx, given, call, records)
		got.runs, got.report = append(got.runs, ended), report
		given.prompt = basePrompt
		if refused != nil {
			given.prompt += "\n\ncrew refused the report of this review's last run:\n" + refused.Error() + "\n\nPut that right in yours."
		}
	}
	return got
}

// runCodexOn makes call, which runs Codex on given, and gives its report, nil when
// it gave none. refused is why crew didn't take the report of a run that ended
// well.
func (d driver) runCodexOn(ctx context.Context, given reviewerBrief, call codexCall, records []Record) (ended worker.CodexRun, report *worker.Report, refused error) {
	err := errors.Join(given.freshCopy(), os.WriteFile(call.prompt, []byte(given.prompt), 0o644), os.WriteFile(call.schema, worker.CodexSchema(), 0o644))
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
	report, refused = d.readCodexReport(call.message(), records)
	if refused != nil {
		ended.Failed = fmt.Sprintf("crew can't take its report, %s: %v", call.message(), refused)
	}
	return ended, report, refused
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
// not one, or one crew can't record (checkReport): a message crew can't read whole
// never passes for one with no findings. records are the task's.
func (d driver) readCodexReport(message string, records []Record) (*worker.Report, error) {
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
	if err := checkReport(d, records, got.Report); err != nil {
		return nil, err
	}
	return &got.Report, nil
}
