package main

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

// Under a fake, claude is the fake's to answer, and git is still the real one.
func TestToolsLookUpGitForRealUnderAFake(t *testing.T) {
	f := newTestCrew(t, "git")
	if v, ok := f.tools.version("git"); !ok || v == "" {
		t.Errorf("version(git) = %q, %v; want the installed git's version", v, ok)
	}
	if v, ok := f.tools.version("claude"); !ok || v != "2.1.300" {
		t.Errorf("version(claude) = %q, %v; want the fake's 2.1.300", v, ok)
	}
	if err := f.tools.need("curl"); err == nil {
		t.Error("need(curl) found curl, but only git is on PATH")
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
