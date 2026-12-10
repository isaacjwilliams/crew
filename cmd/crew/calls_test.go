package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A call past its limit is stopped with what it started: here a git commit
// whose hook starts a sleep of its own.
func TestACallPastItsLimitIsStoppedWithWhatItStarted(t *testing.T) {
	repo := t.TempDir()
	gitOut(t, repo, "init", "-q")
	hooks := filepath.Join(repo, "hooks")
	pidsFile := filepath.Join(t.TempDir(), "pids")
	writeScript(t, filepath.Join(hooks, "pre-commit"), `sleep 600 &
echo $$ $! > `+pidsFile+`
wait`)
	reports := reportedStops(t)

	cmd := exec.Command("git", "-C", repo, "-c", "core.hooksPath="+hooks,
		"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x")
	started := time.Now()
	c, err := startWithin(cmd, limit{after: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	pids := append([]int{cmd.Process.Pid}, waitForPids(t, pidsFile)...)
	t.Logf("running, %s after the start:\n%s", time.Since(started).Round(time.Millisecond), psOf(pids))
	err = c.wait()
	took := time.Since(started)
	t.Logf("stopped, %s after the start:\n%s", took.Round(time.Millisecond), psOf(pids))

	if !errors.As(err, new(timedOut)) || err.Error() != "timed out after 1s" {
		t.Errorf("the call gave %v, want it timed out after 1s", err)
	}
	for _, pid := range pids {
		if processRuns(pid) {
			t.Errorf("process %d (of git, its hook, the hook's sleep) still runs", pid)
		}
	}
	if took > 3*time.Second {
		t.Errorf("the call took %s to stop, want about a second", took)
	}
	if want := "crew: stopped 'git commit -q --allow-empty -m x': it ran past its 1s limit\n"; reports() != want {
		t.Errorf("crew said %q, want %q", reports(), want)
	}
}

// A call that may start the background-session daemon is stopped alone, so the
// daemon outlives it.
func TestACallThatLeavesItsChildrenIsStoppedAlone(t *testing.T) {
	pidsFile := filepath.Join(t.TempDir(), "pids")
	reportedStops(t)
	cmd := exec.Command("sh", "-c", "sleep 600 & echo $! > "+pidsFile+"; wait")
	c, err := startWithin(cmd, limit{after: 300 * time.Millisecond, leaveChildren: true})
	if err != nil {
		t.Fatal(err)
	}
	child := waitForPids(t, pidsFile)[0]
	t.Cleanup(func() { syscall.Kill(child, syscall.SIGKILL) })
	if err := c.wait(); !errors.As(err, new(timedOut)) {
		t.Errorf("the call gave %v, want it timed out", err)
	}
	if processRuns(cmd.Process.Pid) || !processRuns(child) {
		t.Errorf("after the stop, the call runs: %v, and its child: %v; want only the child running", processRuns(cmd.Process.Pid), processRuns(child))
	}
}

func TestOutputWithinKeepsAFailuresStderr(t *testing.T) {
	out, err := outputWithin(exec.Command("sh", "-c", "echo said; echo oops >&2; exit 3"), limit{after: time.Minute})
	var x *exec.ExitError
	if !errors.As(err, &x) || x.ExitCode() != 3 || string(x.Stderr) != "oops\n" || string(out) != "said\n" {
		t.Errorf("got %q, %v; want stdout %q and an exit 3 holding stderr %q", out, err, "said\n", "oops\n")
	}
}

// A call that succeeded succeeds, though what it started still holds its
// output once it has exited.
func TestACallThatSucceededSucceedsWhileWhatItStartedHoldsItsOutput(t *testing.T) {
	pidsFile := filepath.Join(t.TempDir(), "pids")
	cmd := exec.Command("sh", "-c", "sleep 600 & echo $! > "+pidsFile)
	cmd.WaitDelay = 100 * time.Millisecond
	t.Cleanup(func() {
		if pids, err := readPids(pidsFile); err == nil {
			syscall.Kill(pids[0], syscall.SIGKILL)
		}
	})
	if _, err := outputWithin(cmd, limit{after: time.Minute}); err != nil {
		t.Errorf("the call gave %v, want no error", err)
	}
}

// On SIGTERM, crew stops its calls in flight, by their rules, and dies by the
// signal. A step of crew tick shows it: under go test, a step is this binary
// running a shell line (runAsStep) through the call runner.
func TestSIGTERMStopsTheCallsInFlight(t *testing.T) {
	recordSteps(t)
	pidsFile := filepath.Join(t.TempDir(), "pids")
	stepDoes(t, "sleep 600 & echo $$ $! > "+pidsFile+"; wait")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	step := exec.Command(exe, "sync")
	if err := step.Start(); err != nil {
		t.Fatal(err)
	}
	pids := waitForPids(t, pidsFile)
	t.Cleanup(func() { syscall.Kill(pids[1], syscall.SIGKILL) })
	step.Process.Signal(syscall.SIGTERM)
	err = step.Wait()
	var x *exec.ExitError
	if !errors.As(err, &x) || x.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
		t.Errorf("the step ended with %v, want it killed by SIGTERM", err)
	}
	for _, pid := range pids {
		if processRuns(pid) {
			t.Errorf("process %d (the step's shell, its sleep) still runs", pid)
		}
	}
}

func TestCallNameIsTheToolAndItsFirstWordsOnOneLine(t *testing.T) {
	for args, want := range map[string]string{
		"git -C /some/repo fetch --quiet origin": "'git fetch --quiet origin'",
		"git -c user.name=t commit -m x":         "'git commit -m x'",
		"claude -c --resume abc":                 "'claude -c --resume abc'",
		"/usr/bin/gh pr view 12":                 "'gh pr view 12'",
	} {
		if got := callName(strings.Fields(args)); got != want {
			t.Errorf("callName(%s) = %s, want %s", args, got, want)
		}
	}
	long := callName([]string{"claude", "-p", "Read the diff\nand say " + strings.Repeat("what ", 20)})
	if !strings.HasPrefix(long, "'claude -p Read the diff and say what") || !strings.HasSuffix(long, "…'") || len([]rune(long)) != 62 {
		t.Errorf("callName of a long prompt = %s, want it on one line, cut at 60", long)
	}
}

// reportedStops has the reports of stopped calls kept, and gives back what
// they said so far.
func reportedStops(t *testing.T) func() string {
	var said strings.Builder
	t.Cleanup(reportStopsTo(&said))
	return said.String
}

// writeScript writes an executable shell script.
func writeScript(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// waitForPids waits for a process to write its pids to path, and reads them.
func waitForPids(t *testing.T, path string) []int {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if pids, err := readPids(path); err == nil {
			return pids
		}
	}
	t.Fatalf("nothing wrote its pids to %s", path)
	return nil
}

func readPids(path string) ([]int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(string(b), "\n") {
		return nil, errors.New("not written yet")
	}
	var pids []int
	for _, f := range strings.Fields(string(b)) {
		pid, err := strconv.Atoi(f)
		if err != nil {
			return nil, err
		}
		pids = append(pids, pid)
	}
	return pids, nil
}

// processRuns: pid is a process that hasn't exited.
func processRuns(pid int) bool {
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	stat := strings.TrimSpace(string(out))
	return err == nil && stat != "" && !strings.HasPrefix(stat, "Z")
}

// psOf is ps's listing of pids, for a test's log.
func psOf(pids []int) string {
	list := make([]string, len(pids))
	for i, pid := range pids {
		list[i] = strconv.Itoa(pid)
	}
	out, _ := exec.Command("ps", "-o", "pid,ppid,stat,etime,args", "-p", strings.Join(list, ",")).CombinedOutput()
	return string(out)
}

func TestGitLimitOfGoesByTheSubcommand(t *testing.T) {
	for args, want := range map[string]limit{
		"git -C /repo clone --quiet url dir":   gitCloneLimit,
		"git -C /repo fetch --quiet origin":    gitReadLimit,
		"git -c a=b pull -q --ff-only":         gitReadLimit,
		"git ls-remote origin refs/heads/main": gitReadLimit,
		"git -C /repo push -q origin HEAD":     gitLimit,
		"git -C /repo worktree add wt branch":  gitLimit,
	} {
		if got := gitLimitOf(strings.Fields(args)); got != want {
			t.Errorf("gitLimitOf(%s) = %s, want %s", args, got, want)
		}
	}
}
