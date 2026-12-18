package main

import (
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A call whose group crew can't list keeps no end on record, since crew can't
// know that nothing it started still runs. Here the user's systemd is out of
// reach.
func TestDriverRecordsNoEndForACallWhoseGroupItCantList(t *testing.T) {
	f := newTestCrew(t, "git")
	allowGroups(t)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent")
	task := f.taskAt(t, worker.Observing{})
	err := f.driveWith(task, watched(t, agenttest.EndsWith(agent.Failed{Why: "API Error: 529 Overloaded"})))
	wantNoEndKept(t, f, task, err, "systemctl --user show --property ControlGroup --value crew-call-"+testTask+"-")
}
