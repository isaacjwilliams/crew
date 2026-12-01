package main

import (
	"strings"
	"testing"
)

// crew user-decided refuses a finding with no outcome recorded, naming crew
// outcome, and a finding crew hasn't recorded.
func TestUserDecidedRefusals(t *testing.T) {
	f, task, c := reviewCrew(t)
	crewPrints(t, f.Crew, "automated-review", testTask, "1", c[0]+".."+c[1], "--fork", c[0], "--reviewers", "claude", "--findings", "2")
	crewPrints(t, f.Crew, "finding", testTask, "disputed", "a")
	crewPrints(t, f.Crew, "finding", testTask, "nitpick", "b")

	refuses(t, f, task, "finding 1.1 has no outcome recorded: record the one on its Outcome line first, with crew outcome "+testTask+" 1.1",
		"user-decided", testTask, "1.1", "no change")
	refuses(t, f, task, "review 1 of "+testTask+" has no finding 3 recorded", "user-decided", testTask, "1.3", "no change")
	refuses(t, f, task, "usage: crew user-decided TASK REVIEW.FINDING \"<the user's decision>\" | crew user-decided --undo TASK REVIEW.FINDING", "user-decided", "--undo", testTask, "1.1", "no change")
}

// The user's decision recorded again in other words replaces the one before
// it, and the same words again record nothing. A decision goes on any outcome,
// one that leaves only part of the finding for the user too, and an undo takes
// it back. Each time, crew prints the line the text reader reads as the
// records do.
func TestUserDecidedRecordedAgain(t *testing.T) {
	f, task, c := reviewCrew(t)
	crewPrints(t, f.Crew, "automated-review", testTask, "1", c[0]+".."+c[1], "--fork", c[0], "--reviewers", "claude", "--findings", "1")
	crewPrints(t, f.Crew, "finding", testTask, "should fix", "a")
	const partly = "fixed in abc1234 (2 instances); left for the user: also at the fork point, a.go:3"
	crewPrints(t, f.Crew, "outcome", testTask, "1.1", partly)
	for _, step := range []struct{ command, decision, line string }{
		{"user-decided", "no change", "- Outcome: " + partly + "; decided by the user: no change"},
		{"user-decided", "no change", "- Outcome: " + partly + "; decided by the user: no change"},
		{"user-decided", "take it, fixed in def5678", "- Outcome: " + partly + "; decided by the user: take it, fixed in def5678"},
		{"user-decided --undo", "", "- Outcome: " + partly},
		{"user-decided --undo", "", "- Outcome: " + partly},
		{"user-decided", "no change", "- Outcome: " + partly + "; decided by the user: no change"},
	} {
		args := append(strings.Fields(step.command), testTask, "1.1")
		if step.decision != "" {
			args = append(args, step.decision)
		}
		if got := crewPrints(t, f.Crew, args...); got != step.line {
			t.Errorf("crew %s %q printed %q, want %q", step.command, step.decision, got, step.line)
		}
		recordsReadAsTheLine(t, task, step.line)
	}
	if records, _ := task.Records(); len(records) != 3+4 {
		t.Errorf("%d records, want the review, its finding, its outcome, 3 decisions and an undo", len(records))
	}
}
