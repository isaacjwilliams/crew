package main

import (
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A mistake in the settings calls start with fails the task's next call. It keeps nobody
// from stopping the task.
func TestStopNeedsNoSettingsForCalls(t *testing.T) {
	f := newTestCrew(t, "git")
	step := worker.Implementing{}
	task := f.taskAt(t, step)
	breakMCPServers(t, f)
	wantSaid(t, crewPrints(t, f.Crew, "stop", testTask), stoppedAt(task, step))
	wantMoves(t, task, moveStop)
}
