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
// started with until it's compacted, though its new process has today's. That
// process reads the settings afresh, so a change to those alone is nothing to
// tell.
func TestLeadHookTellsAContinuedLeadOnlyThatItsInstructionsChanged(t *testing.T) {
	// began is a crew in which conversation s1 has started, and hook, which runs the
	// lead's hook for s1 in a process that has just loaded what's current.
	began := func(t *testing.T) (f testCrew, hook func(event, source string) string) {
		f = newTestCrew(t, "git")
		writeFile(t, f.Crew, "{}", "lead/.claude/settings.json")
		writeFile(t, f.Crew, "# Goals", "procedures/goals.md")
		hook = func(event, source string) string {
			_, today, err := f.leadLaunch("p")
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("CREW_PROJECT", "p")
			t.Setenv("CREW_LEAD_FINGERPRINT", today)
			t.Setenv("CREW_LEAD_INSTRUCTIONS", f.leadInstructions())
			said := watchTerminal(t)
			err = f.leadHook(strings.NewReader(`{"session_id":"s1","hook_event_name":"` + event + `","source":"` + source + `"}`))
			out := said()
			if err != nil {
				t.Fatal(err)
			}
			return out
		}
		hook("SessionStart", "startup")
		return f, hook
	}
	const changed = "crew's lead instructions or settings changed since this session started"

	t.Run("a procedure changed", func(t *testing.T) {
		f, hook := began(t)
		if out := hook("UserPromptSubmit", ""); out != "" {
			t.Errorf("before the change, the hook printed %q, want nothing", out)
		}
		writeFile(t, f.Crew, "# Goals, changed", "procedures/goals.md")
		hook("SessionStart", "resume")
		if out := hook("UserPromptSubmit", ""); !strings.HasPrefix(out, changed) {
			t.Errorf("continued after the change, the hook printed %q, want it to say the instructions changed", out)
		}
		hook("SessionStart", "compact")
		if out := hook("UserPromptSubmit", ""); out != "" {
			t.Errorf("once compacted, the hook printed %q, want nothing", out)
		}
	})
	t.Run("only the settings changed", func(t *testing.T) {
		f, hook := began(t)
		writeFile(t, f.Crew, `{"model":"opus"}`, "lead/.claude/settings.json")
		hook("SessionStart", "resume")
		if out := hook("UserPromptSubmit", ""); out != "" {
			t.Errorf("the hook printed %q, want nothing", out)
		}
	})
	// A resumed conversation's record may have been pruned, and a fork's never existed.
	for _, source := range []string{"resume", "fork"} {
		t.Run("no record, on a "+source, func(t *testing.T) {
			f, hook := began(t)
			if err := os.Remove(f.path("news", "sessions", "s1")); err != nil {
				t.Fatal(err)
			}
			hook("SessionStart", source)
			if out := hook("UserPromptSubmit", ""); !strings.HasPrefix(out, changed) {
				t.Errorf("the hook printed %q, want it to count instructions crew can't tell as changed", out)
			}
		})
	}
}
