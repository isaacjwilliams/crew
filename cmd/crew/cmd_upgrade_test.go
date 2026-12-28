package main

import (
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// Before it pauses anything, crew upgrade names the work it would cut short: the
// goal leads that are busy, and the tasks with a call running.
func TestUpgradeNamesTheWorkUnderWay(t *testing.T) {
	f, p := upgradeLedger(t)
	said := watchTerminal(t)
	err := f.confirmUpgrade([]*Project{p}, "9.9.9", false, true)
	out := said()
	if err != nil {
		t.Fatal(err)
	}
	if want := "Working now: goal 001-launch, 001-task. They'll be asked to wrap up"; !strings.Contains(out, want) {
		t.Errorf("crew upgrade said\n%s\nwant it to say %q", out, want)
	}
}

// Work that started once the projects were paused stops the upgrade before it merges.
func TestUpgradeStopsForATaskThatStartedWorking(t *testing.T) {
	f, p := upgradeLedger(t)
	fakesOf(f.Crew).claude.Jobs = nil
	writeFile(t, f.Crew, "---\nby: "+pausedByUpgrade+"\n---\n", "projects", "p", "paused")
	err := f.stillPaused([]*Project{p})
	if want := "001-task started working while sessions wrapped up, so crew upgrade stopped before merging; run it again"; err == nil || err.Error() != want {
		t.Errorf("the upgrade's pause check = %v, want %q", err, want)
	}
}

// upgradeLedger is a ledger with a busy goal lead, a task with a call running and
// one between calls.
func upgradeLedger(t *testing.T) (testCrew, *Project) {
	t.Helper()
	f := newTestCrew(t, "git")
	fakesOf(f.Crew).claude.Jobs = []fakeJob{{ID: "g1", State: "working", Open: true}}
	writeFile(t, f.Crew, "---\nid: 001-launch\nstatus: running\nlead_job: g1\n---\n# launch\n\n## Log\n", "projects", "p", "goals", "001-launch.md")
	runsACall(t, f.Crew, f.taskAt(t, worker.Implementing{}), worker.Implementing{})
	f.moves(t, reportTask(t, f.Crew, "p", "002-between-calls", false, "project: p"), "dispatch", worker.Implementing{})
	p, err := f.ledgerProject("p")
	if err != nil {
		t.Fatal(err)
	}
	return f, p
}
