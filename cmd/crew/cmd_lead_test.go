package main

import (
	"os"
	"strings"
	"testing"
)

// The lead runs no command of its own at a session's start, so the hook is how
// it learns that the crew is new.
func TestLeadHookSaysAtTheStartThatNoProjectIsRegistered(t *testing.T) {
	start := func(t *testing.T, f testCrew) string {
		t.Setenv("CREW_PROJECT", allProjects)
		t.Setenv("CREW_LEAD_FINGERPRINT", "started")
		said := watchTerminal(t)
		err := f.leadHook(strings.NewReader(`{"session_id":"s1","hook_event_name":"SessionStart"}`))
		out := said()
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	t.Run("no project", func(t *testing.T) {
		f := newTestCrew(t, "git")
		if err := os.RemoveAll(f.path("projects", "p")); err != nil {
			t.Fatal(err)
		}
		if out, want := start(t, f), "crew: no project is registered, so this is a new crew.\n"; out != want {
			t.Errorf("the hook printed %q, want %q", out, want)
		}
	})
	t.Run("one project", func(t *testing.T) {
		if out := start(t, newTestCrew(t, "git")); out != "" {
			t.Errorf("the hook printed %q, want nothing", out)
		}
	})
}
