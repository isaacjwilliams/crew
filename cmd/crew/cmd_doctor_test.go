package main

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

// doctor refuses what it doesn't know before it checks anything, so a
// mistyped --with-agents never ends in "Required checks passed.".
func TestDoctorRefusesAnOptionItDoesntKnow(t *testing.T) {
	f := newTestCrew(t, "git")
	for arg, want := range map[string]string{
		"--with-agent": "'--with-agent' isn't an option here; usage: crew doctor [--with-agents]",
		"agents":       "usage: crew doctor [--with-agents]",
	} {
		printed := watchTerminal(t)
		err := cmdDoctor(f.Crew, []string{arg})
		if out := printed(); out != "" {
			t.Errorf("crew doctor %s printed %q, want nothing", arg, out)
		}
		if err == nil || err.Error() != want {
			t.Errorf("crew doctor %s returned %v, want %q", arg, err, want)
		}
	}
}

// With the flag, doctor checks its setup, then runs each of Claude Code's
// checks, in order, with calls on Haiku that end with crew, and prints a line
// for each. Their calls fail here, so doctor fails.
func TestDoctorWithAgentsRunsEachOfClaudeCodesChecks(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.claude.StreamWontStart = errors.New("no Claude Code here")
	printed := watchTerminal(t)
	f.checkSetup()
	setup := printed()

	printed = watchTerminal(t)
	err := cmdDoctor(f.Crew, []string{"--with-agents"})
	out, found := strings.CutPrefix(printed(), setup+"Claude Code, in calls on Haiku (done within 2 minutes)\n")
	if !found {
		t.Fatalf("crew doctor --with-agents printed:\n%s\nwant its setup checks' lines, then the live checks'", out)
	}

	checks := claudecode.Checks()
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != len(checks)+1 || lines[len(checks)] != "Some of Claude Code's checks failed." {
		t.Fatalf("the live checks printed:\n%s\nwant a line for each of the %d checks, then that some failed", out, len(checks))
	}
	for i, check := range checks {
		if want := "  FAIL " + check.Name + " — "; !strings.HasPrefix(lines[i], want) {
			t.Errorf("line %d is %q, want %q and why", i+1, lines[i], want)
		}
	}
	if exitCode(err) != 1 {
		t.Errorf("crew doctor --with-agents exited %d (%v), want 1", exitCode(err), err)
	}
	if len(f.fakes.claude.Prints) < len(checks) {
		t.Errorf("the checks started %d calls, want one for each of %d checks", len(f.fakes.claude.Prints), len(checks))
	}
	for i, args := range f.fakes.claude.Prints {
		if model := args[slices.Index(args, "--model")+1]; model != "haiku" {
			t.Errorf("a call ran on %q: %q", model, args)
		}
		if l := f.fakes.claude.PrintLimits[i]; l != (limit{endsWithCrew: true}) {
			t.Errorf("a call ran with the limit %+v, want one that ends it with crew", l)
		}
	}
}

// Plain doctor starts no call. It prints and exits as its setup checks do, and
// then reminds you of the live checks unless they last all passed on the
// version of Claude Code installed now.
func TestPlainDoctorRemindsOfTheLiveChecksUntilTheyPassOnThisVersion(t *testing.T) {
	never := "Claude Code's checks have never all passed on this machine.\n"
	run := "Run crew doctor --with-agents to check, in calls on Haiku, what crew relies on it for.\n"
	for _, tc := range []struct {
		name, passedOn, reminder string
	}{
		{"never run", "", never + run},
		{"passed on this version", "2.1.333", ""},
		{"passed on another", "2.1.300", "Claude Code's checks last all passed on 2.1.300, not on 2.1.333.\n" + run},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.fakes.claude.Version = "2.1.333"
			if tc.passedOn != "" {
				if err := rememberPassedOn(tc.passedOn); err != nil {
					t.Fatal(err)
				}
			}
			printed := watchTerminal(t)
			setupErr := f.checkSetup()
			setup := printed()

			printed = watchTerminal(t)
			err := cmdDoctor(f.Crew, nil)
			out := printed()

			if out != setup+tc.reminder {
				t.Errorf("crew doctor printed:\n%s\nwant its setup checks' lines, then:\n%s", out, tc.reminder)
			}
			if exitCode(err) != exitCode(setupErr) {
				t.Errorf("crew doctor exited %d, want %d as its setup checks do", exitCode(err), exitCode(setupErr))
			}
			if len(f.fakes.claude.Prints) > 0 {
				t.Errorf("crew doctor ran claude: %q", f.fakes.claude.Prints)
			}
		})
	}
}

// Only a run in which every live check passed quiets the reminder: a run with
// a failure leaves it as it was.
func TestTheLiveChecksRememberOnlyAVersionTheyAllPassedOn(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.claude.Version = "2.1.333"

	printed := watchTerminal(t)
	f.checkAgents([]liveCheck{passingCheck, failingCheck})
	printed()
	if _, err := os.Stat(passedOnFile()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a run with a failure kept a version: %v", err)
	}

	printed = watchTerminal(t)
	f.checkAgents([]liveCheck{passingCheck})
	printed()
	if b, err := os.ReadFile(passedOnFile()); string(b) != "2.1.333\n" {
		t.Errorf("a run that passed kept %q (%v), want 2.1.333", b, err)
	}
}
