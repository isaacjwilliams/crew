package main

// Whether evidence from before a change to a branch still shows its criterion
// holds, which a model judges from the criterion, the evidence and the change.

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// judgedDiffLimit is how many bytes of diff the judge is given. It can't judge
// part of a change, so past this the check runs again.
const judgedDiffLimit = 400_000

// shortestReason is how many bytes a reason needs to say anything. The judge has
// given "placeholder" as one, which would tell the user nothing.
const shortestReason = 20

// What a workChange's diff compares, in a sentence for the judge.
const (
	diffOnSameBase           = "The branch is on the same base at A and at B."
	diffIncludingBaseChanges = "The branch's base moved between A and B, and the diff holds what the base changed too."
	diffWithoutBaseChanges   = "The branch's base moved between A and B. The diff holds only what the branch itself changed, and leaves out what its base did."
)

// workChange is how a branch's own work changed from one of its commits to a
// later one.
type workChange struct {
	commits string // the later commit's own that the earlier one lacks, one a line
	diff    string
	diffIs  string // what diff compares: one of the sentences above
}

// changeSince is how the branch's own work changed from then to w.
func (w branchWork) changeSince(repo string, then branchWork) (workChange, error) {
	commits, err := git(repo, "log", "--oneline", "--no-decorate", "--no-color", then.tip+".."+w.tip, "^"+w.since)
	if err != nil {
		return workChange{}, fmt.Errorf("git couldn't list the commits from %s to %s: %w", then.tip, w.tip, err)
	}
	// What the base changed is no change to the branch's own work, so the diff
	// starts from the earlier work as it would be on the base the branch has now.
	replayed, err := then.replayOnto(repo, w.since)
	if err != nil {
		return workChange{}, err
	}
	from, diffIs := replayed.tree, diffOnSameBase
	switch {
	case replayed.conflicted:
		from, diffIs = then.tip, diffIncludingBaseChanges
	case then.since != w.since:
		diffIs = diffWithoutBaseChanges
	}
	diff, err := git(repo, "diff", "--no-color", "--no-ext-diff", "--no-textconv", from, w.tip)
	if err != nil {
		return workChange{}, fmt.Errorf("git couldn't compare %s with %s: %w", then.tip, w.tip, err)
	}
	return workChange{commits, diff, diffIs}, nil
}

// judgeEvidence asks whether evidence, from before change, is still true of
// criterion after it, so its check needn't run again. reason says why, in the
// judge's words. Its call keeps its temporary files in temp. An error means there's no
// judgement to go by.
func (c *Crew) judgeEvidence(ctx context.Context, temp, criterion, evidence string, change workChange) (keep bool, reason string, err error) {
	if len(change.diff) > judgedDiffLimit {
		return false, "", fmt.Errorf("the diff is %d bytes long, and the judge is given at most %d", len(change.diff), judgedDiffLimit)
	}
	prompt, err := prompts.ReadFile("prompts/judge-evidence.md")
	if err != nil {
		return false, "", err
	}
	answer, err := c.answer(ctx, question{role: agent.EvidenceJudge, temp: temp, schema: worker.JudgementSchema(), prompt: fillIn(string(prompt), map[string]string{
		"CRITERION": criterion, "EVIDENCE": evidence, "COMMITS": change.commits, "DIFF_IS": change.diffIs, "DIFF": change.diff,
	})}, evidenceJudgeLimit)
	if err != nil {
		return false, "", err
	}
	var said worker.Judgement
	if err := json.Unmarshal([]byte(answer), &said); err != nil {
		return false, "", err
	}
	reason = oneLine(said.Reason)
	if len(reason) < shortestReason {
		return false, "", fmt.Errorf("the judge gave no reason, only %q", reason)
	}
	return said.Decision == "SKIP", reason, nil
}
