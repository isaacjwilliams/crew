package main

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// startIn starts sh -c script with dir as its working directory, once the
// script has said it's ready. The process is ended and reaped when the test
// ends, if the test hasn't ended it. It returns the process's id and a channel
// that closes when the process has exited.
func startIn(t *testing.T, dir, script string) (int, <-chan struct{}) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = dir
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
		t.Fatalf("the process in %s didn't say it was ready: %q, %v", dir, line, err)
	}
	return cmd.Process.Pid, exited
}

func hasExited(exited <-chan struct{}) bool {
	select {
	case <-exited:
		return true
	case <-time.After(time.Second):
		return false
	}
}

func TestStopProcessesInEndsWhatWorksInTheDirectoryAndNothingElse(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	worktree, elsewhere := filepath.Join(root, "worktree"), filepath.Join(root, "elsewhere")
	for _, dir := range []string{worktree, elsewhere} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_, inExited := startIn(t, worktree, "echo ready; exec sleep 60")
	_, elsewhereExited := startIn(t, elsewhere, "echo ready; exec sleep 60")

	read := watchTerminal(t)
	stopProcessesIn(worktree)
	output := read()

	if !hasExited(inExited) {
		t.Error("the process working in the directory is still running")
	}
	if hasExited(elsewhereExited) {
		t.Error("the process working elsewhere was ended")
	}
	if want := "stopping 1 process(es) still running in " + worktree + "\n"; output != want {
		t.Errorf("output = %q, want %q", output, want)
	}
}

// Its grace is the real 10 seconds, so this test takes that long.
func TestStopProcessesInKillsAProcessThatIgnoresTERM(t *testing.T) {
	worktree, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pid, exited := startIn(t, worktree, `trap "" TERM; echo ready; exec sleep 60`)

	read := watchTerminal(t)
	start := time.Now()
	stopProcessesIn(worktree)
	took := time.Since(start)
	output := read()

	if !hasExited(exited) {
		t.Errorf("process %d, which ignores TERM, is still running", pid)
	}
	if took < 10*time.Second {
		t.Errorf("KILL came after %v, before the 10 seconds' grace", took)
	}
	for _, want := range []string{"stopping 1 process(es) still running in " + worktree, "killing 1 process(es) that ignored TERM"} {
		if !strings.Contains(output, want) {
			t.Errorf("output %q lacks %q", output, want)
		}
	}
	if strings.Contains(output, "even after KILL") {
		t.Errorf("output %q says a process outlived KILL", output)
	}
}
