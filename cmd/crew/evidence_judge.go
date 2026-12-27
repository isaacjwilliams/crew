package main

// Whether evidence from before a change to a branch still shows its criterion
// holds, which a model judges from the criterion, the evidence and the change.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// judgedDiffLimit is how many bytes of diff the judge is given. It can't judge
// part of a change, so past this the check runs again.
const judgedDiffLimit = 400_000

// workChange is how a branch's own work changed from one of its commits to a
// later one.
type workChange struct {
	commits string // the later commit's own that the earlier one lacks, one a line
	diff    string
	diffIs  string // what diff compares, in a sentence for the judge
}

// changeSince is how the branch's own work changed from then to w.
func (w branchWork) changeSince(repo string, then branchWork) (workChange, error) {
	commits, err := git(repo, "log", "--oneline", "--no-decorate", "--no-color", then.tip+".."+w.tip, "^"+w.since)
	if err != nil {
		return workChange{}, fmt.Errorf("git couldn't list the commits from %s to %s: %w", then.tip, w.tip, err)
	}
	// What the base changed is no change to the branch's own work, so the diff
	// starts from the earlier work as it would be on the base the branch has now.
	from, clean, err := w.replay(repo, then)
	if err != nil {
		return workChange{}, err
	}
	diffIs := "The branch is on the same base at A and at B."
	switch {
	case !clean:
		from, diffIs = then.tip, "The branch's base moved between A and B, and the diff holds what the base changed too."
	case then.since != w.since:
		diffIs = "The branch's base moved between A and B. The diff holds only what the branch itself changed, and leaves out what its base did."
	}
	diff, err := git(repo, "diff", "--no-color", "--no-ext-diff", "--no-textconv", from, w.tip)
	if err != nil {
		return workChange{}, fmt.Errorf("git couldn't compare %s with %s: %w", then.tip, w.tip, err)
	}
	return workChange{commits, diff, diffIs}, nil
}

// judgeEvidence asks whether evidence, from before change, is still true of
// criterion after it, so its check needn't run again. reason says why, in the
// judge's words. An error means there's no judgement to go by.
func (c *Crew) judgeEvidence(ctx context.Context, criterion, evidence string, change workChange) (keep bool, reason string, err error) {
	if len(change.diff) > judgedDiffLimit {
		return false, "", fmt.Errorf("the diff is %d bytes long, and the judge is given at most %d", len(change.diff), judgedDiffLimit)
	}
	prompt, err := prompts.ReadFile("prompts/judge-evidence.md")
	if err != nil {
		return false, "", err
	}
	answer, err := c.answer(ctx, question{role: agent.EvidenceJudge, prompt: fillIn(string(prompt), map[string]string{
		"CRITERION": criterion, "EVIDENCE": evidence, "COMMITS": change.commits, "DIFF_IS": change.diffIs, "DIFF": change.diff,
	})}, evidenceJudgeLimit)
	if err != nil {
		return false, "", err
	}
	return readJudgement(answer)
}

// readJudgement reads the judge's answer: one JSON object, whatever is around it.
func readJudgement(answer string) (keep bool, reason string, err error) {
	var said struct{ Decision, Reason string }
	object := answer
	if from, to := strings.Index(answer, "{"), strings.LastIndex(answer, "}"); from >= 0 && from < to {
		object = answer[from : to+1]
	}
	if err := json.Unmarshal([]byte(object), &said); err != nil {
		return false, "", fmt.Errorf("the judge answered %q: %w", cut(answer, 200), err)
	}
	reason = oneLine(said.Reason)
	if said.Decision != "SKIP" && said.Decision != "RERUN" || reason == "" {
		return false, "", fmt.Errorf("the judge answered %q, which lacks a decision or a reason", cut(answer, 200))
	}
	return said.Decision == "SKIP", reason, nil
}
