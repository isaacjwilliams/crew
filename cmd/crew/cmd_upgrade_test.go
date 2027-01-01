package main

import (
	"strings"
	"testing"
	"time"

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

// crew upgrade gives a goal lead that's mid-turn time to wrap up: it merges the release
// once the turn ends, not when the time is up, and stops no session.
func TestAnUpgradeMergesOnceAGoalLeadEndsItsTurn(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	f.goalLed(t, "001-g", GoalRunning, busyLead("g1"))
	f.releaseToUpgradeTo(t)
	f.Settings["WRAP_UP_SECONDS"] = "30" // crew looks every 5 seconds
	f.duringTheWait(func() {
		f.fakes.change(func() { f.fakes.claude.Jobs[0] = idleLead("g1") })
	})

	started := time.Now()
	if err := upgrades("v99.0.0")(f.Crew); err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(started); waited > 20*time.Second {
		t.Errorf("the upgrade waited %s for a turn that had ended", waited)
	}
	f.sessionsLeftAlone(t)
	if !isFile(f.path("new.md")) {
		t.Error("the upgrade merged no release")
	}
}

// A project resumed or added while crew upgrade waits for a goal lead to wrap up isn't
// paused, so the upgrade stops before it merges.
func TestUpgradeStopsForAProjectNoLongerPaused(t *testing.T) {
	t.Parallel()
	for what, meanwhile := range map[string]func(t *testing.T, f testCrew){
		"p was resumed":  func(t *testing.T, f testCrew) { unpause(t, f, "p") },
		"late was added": func(t *testing.T, f testCrew) { writeFile(t, f.Crew, "", "projects", "late", "project.env") },
	} {
		t.Run(what, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.goalLed(t, "001-g", GoalRunning, busyLead("g1"))
			f.releaseToUpgradeTo(t)
			f.duringTheWait(func() { meanwhile(t, f); f.commitHome(t) })

			err := upgrades("v99.0.0")(f.Crew)
			if want := what + " while sessions wrapped up, so crew upgrade stopped before merging; run it again"; err == nil || err.Error() != want {
				t.Errorf("the upgrade = %v, want %q", err, want)
			}
			if isFile(f.path("new.md")) {
				t.Error("the upgrade merged the release")
			}
		})
	}
}

// An upgrade that stops before its merge, here for a goal lead that won't stop, lifts the
// pause it made. It keeps one an earlier run left, whose release may still need installing.
func TestAnUpgradeThatStopsKeepsAnEarlierRunsPause(t *testing.T) {
	f := newTestCrew(t, "git")
	f.Settings["WRAP_UP_SECONDS"] = "0"
	stuck := busyLead("g1")
	stuck.Stuck = true
	f.goalLed(t, "001-g", GoalRunning, stuck)
	writeFile(t, f.Crew, "", "projects", "earlier", "project.env")
	writeFile(t, f.Crew, "---\nby: "+pausedByUpgrade+"\n---\n", "projects", "earlier", "paused")

	if err, want := upgrades("v99.0.0")(f.Crew), "1 session(s) didn't stop: goal 001-g; stop them in claude agents"; err == nil || err.Error() != want {
		t.Errorf("the upgrade = %v, want %q", err, want)
	}
	for project, want := range map[string]bool{"p": false, "earlier": true} {
		if paused := isFile(f.path("projects", project, "paused")); paused != want {
			t.Errorf("%s is paused: %v, want %v", project, paused, want)
		}
	}
}

// releaseToUpgradeTo has upstream hold the release v99.0.0, and commits the home's files,
// since crew upgrade refuses a home with changes. Its wait for sessions is 1 second.
func (f testCrew) releaseToUpgradeTo(t *testing.T) {
	t.Helper()
	f.Settings["WRAP_UP_SECONDS"] = "1"
	f.release(t, "v99.0.0")
	f.commitHome(t)
}

func (f testCrew) commitHome(t *testing.T) {
	t.Helper()
	runIn(t, f.Home, "git", "add", "-A")
	runIn(t, f.Home, "git", "commit", "-qm", "ledger")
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
