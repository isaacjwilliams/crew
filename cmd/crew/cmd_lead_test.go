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

// A compaction takes the text of the procedures a session loaded, and its
// summary can read as if the text were still there.
func TestLeadHookTellsACompactedLeadOrGoalLeadToLoadItsProceduresAgain(t *testing.T) {
	for _, tt := range []struct{ session, fingerprint string }{{"lead", "started"}, {"goal lead", ""}} {
		t.Run(tt.session, func(t *testing.T) {
			f := newTestCrew(t, "git")
			t.Setenv("CREW_PROJECT", "p")
			t.Setenv("CREW_LEAD_FINGERPRINT", tt.fingerprint)
			said := watchTerminal(t)
			err := f.leadHook(strings.NewReader(`{"session_id":"s1","hook_event_name":"SessionStart","source":"compact"}`))
			if out := said(); err != nil || out != loadAgain {
				t.Errorf("the hook printed %q, %v; want %q", out, err, loadAgain)
			}
		})
	}
}

// A conversation the user continues (lead -c) runs on the instructions it
// started with until it's compacted, though crew lead gives its new process
// today's fingerprint.
func TestLeadHookTellsAContinuedLeadThatItsInstructionsChanged(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "{}", "lead/.claude/settings.json")
	writeFile(t, f.Crew, "# Goals", "procedures/goals.md")
	hook := func(event, source string) string {
		_, today, err := f.leadLaunch("p")
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("CREW_PROJECT", "p")
		t.Setenv("CREW_LEAD_FINGERPRINT", today)
		said := watchTerminal(t)
		err = f.leadHook(strings.NewReader(`{"session_id":"s1","hook_event_name":"` + event + `","source":"` + source + `"}`))
		out := said()
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	hook("SessionStart", "startup")
	if out := hook("UserPromptSubmit", ""); out != "" {
		t.Errorf("before a change, the hook printed %q, want nothing", out)
	}
	writeFile(t, f.Crew, "# Goals, changed", "procedures/goals.md")
	hook("SessionStart", "resume")
	if out := hook("UserPromptSubmit", ""); !strings.HasPrefix(out, "crew's lead instructions or settings changed since this session started") {
		t.Errorf("continued after a change, the hook printed %q, want it to say the instructions changed", out)
	}
	hook("SessionStart", "compact")
	if out := hook("UserPromptSubmit", ""); out != "" {
		t.Errorf("once compacted, the hook printed %q, want nothing", out)
	}
}
