package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A refusal goes on record before the next call, so a driver that stops between
// the two leaves the next driver to make that call: in the refused call's
// session, a side call's too, and told every reason.
func TestDriverMakesTheCallAfterAnotherDriversRefusal(t *testing.T) {
	for _, step := range []worker.Step{worker.AddressingObserver{}, worker.Observing{}} {
		t.Run(step.Name(), func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, step)
			a := watched(t, agenttest.GivesUp(""), agenttest.Returns(asks))
			// crew refuses the first return, since this file is left in the worktree.
			left := filepath.Join(task.Worktree(), "left.txt")
			a.starting = func(agent.Spec) error { return os.WriteFile(left, nil, 0o644) }
			// The writes are the first call, its end, then the next call.
			failWrite(t, task.RecordsPath(), 3)
			if err := f.driveWith(task, a); err == nil || len(a.started) != 1 {
				t.Fatalf("the first driver made %d calls and says %v, want it stopped after one", len(a.started), err)
			}
			a.starting = func(agent.Spec) error { return os.Remove(left) }
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{
				{"a", callRefused, told(step)},
				{"a", callReturned, refusalTold(noResultDirty)},
			})
		})
	}
}
