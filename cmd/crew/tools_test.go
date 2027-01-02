package main

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// Under a fake, claude is the fake's to answer, and git is still the real one.
func TestToolsLookUpGitForRealUnderAFake(t *testing.T) {
	f := newTestCrew(t, "git")
	if v, ok := f.tools.version("git"); !ok || v == "" {
		t.Errorf("version(git) = %q, %v; want the installed git's version", v, ok)
	}
	if v, ok := f.tools.version("claude"); !ok || v != "2.1.354" {
		t.Errorf("version(claude) = %q, %v; want the fake's 2.1.354", v, ok)
	}
	if err := f.tools.need("curl"); err == nil {
		t.Error("need(curl) found curl, but only git is on PATH")
	}
}

// Under a fake, a call in a group is known by the command line its group was
// given, not by what the group runs to put it there.
func TestToolsGiveTheFakeAGroupCallAsItsGroupWasGivenIt(t *testing.T) {
	f := newFakes(t)
	g := proc.Group{Name: "crew-test-fake", Dir: t.TempDir()}
	cmd := g.Command("codex", "exec")
	cmd.Stdin = strings.NewReader("")
	if _, err := (tools{toolset: f}).startInGroup(cmd, g, limit{}); err != nil {
		t.Errorf("the fake gave %v, want its codex answer", err)
	}
	if want := []string{"codex exec"}; !slices.Equal(f.ran, want) {
		t.Errorf("the fake saw %q, want %q", f.ran, want)
	}
}

// A command crew started stops when crew kills it, as crew codex kills a Codex
// that has stalled.
func TestToolsKillStopsAStartedCommand(t *testing.T) {
	stdin, held, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	cmd := exec.Command("git", "cat-file", "--batch") // reads stdin until it closes
	cmd.Stdin = stdin
	proc, err := tools{}.start(cmd, limit{after: time.Minute})
	stdin.Close()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- proc.wait() }()
	proc.kill()
	select {
	case err := <-done:
		if err == nil || cmd.ProcessState.Exited() {
			t.Errorf("the command ended on its own (%v), want it killed", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the command still runs 10s after it was killed")
	}
}

// Each way the seam runs a real command hands the runner its limit, so a
// command that never answers is stopped there.
func TestToolsStopARealCommandAtItsLimit(t *testing.T) {
	t.Parallel()
	// Every other call's reports are quiet meanwhile too. No parallel test reads them:
	// one that reads stderr swaps it, and so runs alone.
	defer quietStops()()
	l := limit{after: 50 * time.Millisecond}
	for name, run := range map[string]func(*exec.Cmd) error{
		"run":    func(cmd *exec.Cmd) error { return tools{}.run(cmd, l) },
		"output": func(cmd *exec.Cmd) error { _, err := tools{}.output(cmd, l); return err },
		"combinedOutput": func(cmd *exec.Cmd) error {
			_, err := tools{}.combinedOutput(cmd, l)
			return err
		},
		"start": func(cmd *exec.Cmd) error {
			proc, err := tools{}.start(cmd, l)
			if err != nil {
				return err
			}
			return proc.wait()
		},
	} {
		t.Run(name, func(t *testing.T) {
			began := time.Now()
			err := run(exec.Command(sleepPath, "10")) // past finishedNear's margin
			finishedNear(t, time.Since(began), l)
			if !errors.As(err, new(timedOut)) {
				t.Errorf("%s returned %v, want it timed out", name, err)
			}
		})
	}
}
