package main

import (
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// With no driver running, the command does it itself, and prints only its reply.
func TestReleaseTakesANoteOrNone(t *testing.T) {
	for note, says := range map[string]string{
		testNote: "001-task is released, and goes on at implementing, with the note",
		"":       "001-task is released, and goes on at implementing",
	} {
		f := newTestCrew(t, "git")
		recordSteps(t)
		f.taskAt(t, worker.Stop(worker.Implementing{}))
		f.inProcess = false // as from a shell, so what a driver would log shows if it's printed
		args := []string{"release", testTask}
		if note != "" {
			args = append(args, note)
		}
		wantSaid(t, crewPrints(t, f.Crew, args...), says)
	}
}
