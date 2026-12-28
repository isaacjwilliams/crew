package main

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// When claude agents can't list the sessions, crew host down can't stop crew's
// sessions here, which would carry on beside the next host's, so it doesn't
// hand over: the services and the lease stay as they are.
func TestHostDownRefusesWhileClaudeCantListTheSessions(t *testing.T) {
	for _, b := range brokenListings {
		t.Run(b.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.fakes.services.enabled = slices.Clone(crewServices)
			f.fakes.claude.Jobs = []fakeJob{{ID: "w1", Name: "crew-p-001-task", State: "working", Status: "busy", Open: true, SessionID: "w1-session"}}
			b.breaks(f.fakes)

			said := watchTerminal(t)
			err := f.hostDown(true)
			out := said()
			if want := "not handing over, since crew can't stop its sessions here: " + b.says; err == nil || err.Error() != want {
				t.Errorf("host down said %v, want %q", err, want)
			}
			if out != "" {
				t.Errorf("host down said %q before it refused, want nothing", out)
			}
			if !slices.Equal(f.fakes.services.enabled, crewServices) {
				t.Errorf("host down left the services %q on, want %q", f.fakes.services.enabled, crewServices)
			}
			f.sessionsLeftAlone(t)
			if host, err := os.ReadFile(f.path("host")); err != nil || string(host) != "here\n" {
				t.Errorf("host down left the host file %q (%v), want here", host, err)
			}
		})
	}
}

// A goal lead that another command starts while crew host down waits for the drivers is
// stopped too.
func TestHostDownStopsASessionThatStartedMeanwhile(t *testing.T) {
	f := newTestCrew(t, "git")
	allowGroups(t)
	task := f.taskAt(t, worker.AddressingObserver{}, drivenTask)
	f.homeOrigin(t)
	a := watched(t, agenttest.Exits())
	f.leaveACall(t, task, a, func() { <-a.exited })
	ends := endCallGroup // testCrewIn puts it back
	endCallGroup = func(g proc.Group, grace time.Duration) ([]int, error) {
		f.fakes.change(func() {
			f.fakes.claude.Jobs = []fakeJob{{ID: "g1", Name: "crew-p-goal-001", State: "working", Status: "idle", Open: true, SessionID: "g1-session"}}
		})
		return ends(g, grace)
	}
	if err := f.hostDown(true); err != nil {
		t.Fatal(err)
	}
	if jobs := f.fakes.claude.Jobs; len(jobs) != 1 || jobs[0].Open {
		t.Errorf("the sessions are %+v, want the goal lead's stopped", jobs)
	}
}

// When claude agents stops listing the sessions while crew host down waits for the drivers,
// the lease stays: what still runs here can't be stopped.
func TestHostDownKeepsTheLeaseWhenTheSessionsCantBeListedAnyMore(t *testing.T) {
	f := newTestCrew(t, "git")
	allowGroups(t)
	task := f.taskAt(t, worker.AddressingObserver{}, drivenTask)
	f.homeOrigin(t)
	a := watched(t, agenttest.Exits())
	f.leaveACall(t, task, a, func() { <-a.exited })
	broken := brokenListings[0]
	ends := endCallGroup // testCrewIn puts it back
	endCallGroup = func(g proc.Group, grace time.Duration) ([]int, error) {
		broken.breaks(f.fakes)
		return ends(g, grace)
	}
	want := "crew can't stop its sessions here: " + broken.says + "\ncrew still runs here, with its services off: run crew host down again, or crew host up to go on here"
	if err := f.hostDown(true); err == nil || err.Error() != want {
		t.Errorf("host down = %v, want %q", err, want)
	}
	if f.holder() != f.Host {
		t.Errorf("the home's host file names %q, want %q", f.holder(), f.Host)
	}
}
