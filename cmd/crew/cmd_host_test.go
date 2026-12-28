package main

import (
	"os"
	"slices"
	"testing"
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
