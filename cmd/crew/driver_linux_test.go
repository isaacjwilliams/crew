package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A crashed call whose group crew can't end keeps its record open, so no other
// call starts beside what it left running. Here crew can't list the group's
// processes, since newTestCrew leaves systemctl off PATH.
func TestDriverRecordsNoEndForACrashedCallItCantEnd(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(foundNone))
	a.crash = errors.New("signal: killed")
	err := f.driveWith(task, a)
	records := recordsAfter(t, task, 1)
	if len(records) != 1 || records[0].Called() == nil {
		t.Fatalf("the call left %+v, want only its start", records)
	}
	want := testTask + "'s call " + records[0].ID + " crashed (signal: killed), and crew couldn't end all it started: "
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("the driver says %v, want %s…", err, want)
	}
}
