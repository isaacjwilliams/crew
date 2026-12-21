package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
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
		{"passed on this version", "2.1.333\n", ""},
		{"passed on another", "2.1.300\n", "Claude Code's checks last all passed on 2.1.300, not on 2.1.333.\n" + run},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.fakes.claude.Version = "2.1.333"
			if tc.passedOn != "" {
				if err := os.MkdirAll(filepath.Dir(passedOn()), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(passedOn(), []byte(tc.passedOn), 0o644); err != nil {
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
	passes := liveCheck{"passes", func(context.Context, string) error { return nil }}
	fails := liveCheck{"fails", func(context.Context, string) error { return errors.New("it broke") }}

	printed := watchTerminal(t)
	f.checkAgents([]liveCheck{passes, fails})
	printed()
	if _, err := os.Stat(passedOn()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a run with a failure kept a version: %v", err)
	}

	printed = watchTerminal(t)
	f.checkAgents([]liveCheck{passes})
	printed()
	if b, err := os.ReadFile(passedOn()); string(b) != "2.1.333\n" {
		t.Errorf("a run that passed kept %q (%v), want 2.1.333", b, err)
	}
}
