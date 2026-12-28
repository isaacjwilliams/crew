package main

import (
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

func TestStopHoldsTheTask(t *testing.T) {
	f := newTestCrew(t, "git")
	step := worker.Implementing{}
	task := f.taskAt(t, step)
	wantSaid(t, crewPrints(t, f.Crew, "stop", testTask), stoppedAt(task, step))
	wantMoves(t, task, moveStop)
}
