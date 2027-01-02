package main

import (
	"bufio"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A process that ignores TERM is ended with KILL, and the user is told so. Which
// processes are selected, and the timing of TERM and KILL, are tested in package
// proc and in the e2e suite.
func TestStopProcessesInSaysWhatItStopsAndKills(t *testing.T) {
	shortGrace(t)
	worktree, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", `trap "" TERM; echo ready; exec sleep 60`)
	cmd.Dir = worktree
	// Its own session, so it has no terminal: a process with one is left alone.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() {
		cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() { cmd.Process.Kill() })
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatalf("the process didn't say it was ready: %q, %v", line, err)
	}

	read := watchTerminal(t)
	stopProcessesIn(worktree)
	output := read()

	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Error("the process that ignores TERM is still running")
	}
	for _, want := range []string{"stopping 1 process(es) still running in " + worktree, "killing 1 process(es) that ignored TERM"} {
		if !strings.Contains(output, want) {
			t.Errorf("output %q lacks %q", output, want)
		}
	}
}

// shortGrace has crew wait only a moment after a TERM before it sends KILL.
func shortGrace(t *testing.T) {
	t.Helper()
	before := termGrace
	t.Cleanup(func() { termGrace = before })
	termGrace = 300 * time.Millisecond
}
