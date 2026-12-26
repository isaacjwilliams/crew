package main

import (
	"fmt"
	"strconv"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// pickingUpTold tells a fresh call in the task's worker session of the work the
// task already holds, with its branch at head. It's empty when there's none: a
// dispatched task's first call starts on its base, or on its parent's work. A
// step with review rounds in hand starts from those, which costs less than
// reading the whole task file and branch. Any other carries on from the two.
func (d driver) pickingUpTold(records []Record, step worker.Caller, head string) (string, error) {
	wt := d.task.Worktree()
	own, err := workIn(d.task, wt, head)
	if err != nil {
		return "", fail("crew can't tell where %s's own commits start: %v", d.task.ID(), err)
	}
	left, err := uncommitted(wt)
	if err != nil {
		return "", fail("crew can't tell whether %s's worktree has uncommitted changes: %v", d.task.ID(), err)
	}
	if own.since == own.tip && left == "" {
		return "", nil
	}
	told := carryOnTaskTold(d.task)
	if rounds := roundsInHand(records, step); len(rounds) > 0 {
		told = startFromRoundsTold(d.task, rounds)
	}
	if left != "" {
		told += "\n" + uncommittedChanges
	}
	return told, nil
}

// carryOnTaskTold has a fresh call carry on with the task.
func carryOnTaskTold(t Task) string {
	return fmt.Sprintf("You are picking up task %s in project %s, which already has work on its branch. Carry on from its task file (crew show %s) and its branch: don't start it over.",
		t.ID(), t.Project(), t.ID())
}

// startFromRoundsTold has a fresh call start from rounds, which its step has in
// hand. The rest of the call's prompt lists what the step settles in them. Keep
// its first words: agents/implementer.md has a session whose first message starts
// with them skip reading the whole task file.
func startFromRoundsTold(t Task, rounds []ReviewRound) string {
	var numbers []string
	for _, r := range rounds {
		numbers = append(numbers, strconv.Itoa(r.Number))
	}
	return fmt.Sprintf("You are picking up review rounds on task %s in project %s, which already has work on its branch. This step works on what's listed below, from these rounds: %s. Start from that, and from the task file's Goal, Acceptance criteria, Out of scope and Decisions, which you judge it against (crew show %s). Don't read the whole task file or review the branch first: read the rest only as far as this step needs.",
		t.ID(), t.Project(), andList(numbers), t.ID())
}
