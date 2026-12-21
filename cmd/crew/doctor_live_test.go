package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// doctor starts every live check at once: one that can't finish until the
// check after it has started passes.
func TestLiveChecksRunAtOnce(t *testing.T) {
	newTestCrew(t, "git")
	started := make(chan struct{})
	waits := liveCheck{"waits for the next", func(ctx context.Context, _ string) error {
		select {
		case <-started:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	starts := liveCheck{"starts", func(context.Context, string) error { close(started); return nil }}

	printed := watchTerminal(t)
	(&doctor{}).runLive([]liveCheck{waits, starts}, 5*time.Second)
	if out, want := printed(), "  ok   waits for the next\n  ok   starts\n"; out != want {
		t.Errorf("doctor printed:\n%s\nwant:\n%s", out, want)
	}
}

// A check that fails and one whose call hangs, started as doctor starts its
// calls, leave the others to finish. The one that hangs fails at the checks'
// time limit, and nothing is left of any: no process, no scratch directory.
func TestLiveChecksFinishWhenOneFailsAndOneHangs(t *testing.T) {
	requireGroups(t)
	path := os.Getenv("PATH")
	f := newTestCrew(t, "git")
	t.Setenv("PATH", path) // for systemd-run, which puts a call in its group
	pidsFile := filepath.Join(t.TempDir(), "pids")
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("CREW_TEST_SLEEP", sleepPath)
	// This binary stands in for claude: it starts a sleep that gets away from
	// the call, and echoes the prompt but never ends its turn.
	f.tools = tools{toolset: claudeStoodIn{pidsFile: pidsFile}}
	hangs := f.liveChecks()[slices.IndexFunc(agent.Contract, func(c agent.Check) bool { return c.Obligation == "A14" })]
	checks := []liveCheck{failingCheck, hangs, passingCheck}

	printed := watchTerminal(t)
	began := time.Now()
	(&doctor{}).runLive(checks, 3*time.Second)
	took := time.Since(began)
	out := printed()

	// The hung check's line says it timed out, then what its call said.
	lines := strings.SplitAfter(out, "\n")
	timedOut := "  FAIL " + hangs.name + " — timed out after 3s: "
	if len(lines) != 4 || lines[0] != "  FAIL fails — it broke\n" || lines[2] != "  ok   passes\n" ||
		!strings.HasPrefix(lines[1], timedOut) || len(lines[1]) <= len(timedOut)+1 {
		t.Errorf("doctor printed:\n%s\nwant the failing check's line, then %q and its call's error, then the passing check's", out, timedOut)
	}
	// The limit, and the moments it takes to end the hung call's group.
	if took > 10*time.Second {
		t.Errorf("the checks took %s", took)
	}
	pids, err := readPids(pidsFile)
	if err != nil {
		t.Fatalf("the hung call didn't start: %v", err)
	}
	killAtCleanup(t, pids...)
	for _, pid := range pids {
		if processRuns(pid) {
			t.Errorf("process %d of the hung call still runs:\n%s", pid, psOf(pids))
		}
	}
	nothingLeftIn(t, temp)
	nothingLeftIn(t, os.Getenv("HOME"))
	if changed := gitOut(t, f.Home, "status", "--porcelain", "--ignored"); changed != "" {
		t.Errorf("the crew home changed:\n%s", changed)
	}
}

// Two live checks that settle at once, for tests of what doctor does with
// their results.
var (
	passingCheck = liveCheck{"passes", func(context.Context, string) error { return nil }}
	failingCheck = liveCheck{"fails", func(context.Context, string) error { return errors.New("it broke") }}
)

// With the flag, doctor fails when any live check fails, and passes as plain
// doctor does when none does.
func TestDoctorFailsWhenALiveCheckFails(t *testing.T) {
	f := newTestCrew(t, "git")
	for _, tc := range []struct {
		name   string
		checks []liveCheck
		last   string
		exit   int
	}{
		{"none fails", []liveCheck{passingCheck}, "Claude Code's checks passed.", 0},
		{"one fails", []liveCheck{passingCheck, failingCheck}, "Some of Claude Code's checks failed.", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			printed := watchTerminal(t)
			err := f.checkAgents(tc.checks)
			out := printed()
			if exitCode(err) != tc.exit {
				t.Errorf("it exited %d (%v), want %d", exitCode(err), err, tc.exit)
			}
			if lines := strings.Split(strings.TrimSpace(out), "\n"); lines[len(lines)-1] != tc.last {
				t.Errorf("doctor printed:\n%s\nwant it to end %q", out, tc.last)
			}
		})
	}
}
