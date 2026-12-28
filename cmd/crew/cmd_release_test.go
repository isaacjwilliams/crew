package main

import (
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

func TestReleaseTakesANoteOrNone(t *testing.T) {
	for note, says := range map[string]string{
		testNote: "001-task is released, and goes on at implementing, with the note",
		"":       "001-task is released, and goes on at implementing",
	} {
		f := newTestCrew(t, "git")
		recordSteps(t)
		f.taskAt(t, worker.Stop(worker.Implementing{}))
		args := []string{"release", testTask}
		if note != "" {
			args = append(args, note)
		}
		wantSaid(t, crewPrints(t, f.Crew, args...), says)
	}
}
