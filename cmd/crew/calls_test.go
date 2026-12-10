package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// A call past its limit is stopped with what it started: here a git commit
// whose hook leaves a sleep behind, its parent gone, as a daemon would.
func TestACallPastItsLimitIsStoppedWithWhatItStarted(t *testing.T) {
	requireCallGroups(t)
	repo := t.TempDir()
	gitOut(t, repo, "init", "-q")
	hooks := filepath.Join(repo, "hooks")
	dir := t.TempDir()
	pidsFile, sleepFile := filepath.Join(dir, "pids"), filepath.Join(dir, "sleep")
	writeScript(t, filepath.Join(hooks, "pre-commit"), `(sleep 600 & echo $! > `+sleepFile+`)
echo $PPID $$ $(cat `+sleepFile+`) > `+pidsFile+`
exec sleep 600`)
	terminal := watchTerminal(t)

	cmd := exec.Command("git", "-C", repo, "-c", "core.hooksPath="+hooks,
		"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x")
	started := time.Now()
	ran := make(chan error)
	go func() { ran <- runWithin(cmd, limit(time.Second)) }()
	pids := waitForPids(t, pidsFile) // git, its hook, the sleep it left
	t.Logf("running, %s after the start:\n%s", time.Since(started).Round(time.Millisecond), psOf(pids))
	err := <-ran
	took := time.Since(started)
	t.Logf("stopped, %s after the start:\n%s", took.Round(time.Millisecond), psOf(pids))
	said := terminal()

	if !errors.As(err, new(timedOut)) || err.Error() != "timed out after 1s" {
		t.Errorf("the call gave %v, want it timed out after 1s", err)
	}
	for _, pid := range pids {
		if processRuns(pid) {
			t.Errorf("process %d (of git, its hook, the sleep it left) still runs", pid)
		}
	}
	if took > 3*time.Second {
		t.Errorf("the call took %s to stop, want about a second", took)
	}
	if want := "crew: stopped 'git commit -q --allow-empty -m x': it ran past its 1s limit\n"; said != want {
		t.Errorf("crew said %q, want %q", said, want)
	}
}

// What a stopped call starts as it's stopped, from a TERM handler say, is
// stopped too, when what started it outlasts the grace.
func TestWhatAStoppedCallStartsAfterTERMIsStoppedToo(t *testing.T) {
	requireCallGroups(t)
	was := stopGrace
	stopGrace = 500 * time.Millisecond
	t.Cleanup(func() { stopGrace = was })
	pidsFile := filepath.Join(t.TempDir(), "pids")
	cmd := exec.Command("sh", "-c", `trap '/bin/sleep 600 & echo $! > `+pidsFile+`; wait' TERM
/bin/sleep 600 &
wait`)
	t.Cleanup(quietStops())

	err := runWithin(cmd, limit(300*time.Millisecond))
	pids, readErr := readPids(pidsFile)
	if readErr != nil {
		t.Fatalf("the TERM handler started nothing: %v", readErr)
	}
	if !errors.As(err, new(timedOut)) {
		t.Errorf("the call gave %v, want it timed out", err)
	}
	if processRuns(pids[0]) {
		syscall.Kill(pids[0], syscall.SIGKILL)
		t.Errorf("the sleep the TERM handler started still runs")
	}
}

// A fetch from a remote that never answers is stopped with the helper git
// started to read the remote.
func TestAFetchPastItsLimitIsStoppedWithItsRemoteHelper(t *testing.T) {
	requireCallGroups(t)
	repo := t.TempDir()
	gitOut(t, repo, "init", "-q")
	url := "http://" + silentServer(t) + "/r.git"
	t.Cleanup(quietStops())

	ran := make(chan error)
	go func() { ran <- runWithin(exec.Command("git", "-C", repo, "fetch", "--quiet", url), limit(time.Second)) }()
	pids := processesNaming(t, url, 2) // git fetch, and git remote-http
	err := <-ran

	if !errors.As(err, new(timedOut)) {
		t.Errorf("the fetch gave %v, want it timed out", err)
	}
	for _, pid := range pids {
		if processRuns(pid) {
			t.Errorf("process %d still runs:\n%s", pid, psOf([]int{pid}))
		}
	}
}

func TestOutputWithinKeepsAFailuresStderr(t *testing.T) {
	out, err := outputWithin(exec.Command("sh", "-c", "echo said; echo oops >&2; exit 3"), limit(time.Minute))
	var x *exec.ExitError
	if !errors.As(err, &x) || x.ExitCode() != 3 || string(x.Stderr) != "oops\n" || string(out) != "said\n" {
		t.Errorf("got %q, %v; want stdout %q and an exit 3 holding stderr %q", out, err, "said\n", "oops\n")
	}
}

// A call's limit ends when it exits. Here what it started holds its output
// past the limit, while crew waits for that output: the call still gives its
// own result, crew says nothing, and what it started is left running.
func TestACallsLimitEndsWhenItExits(t *testing.T) {
	grace := stopGrace
	stopGrace = time.Second
	t.Cleanup(func() { stopGrace = grace })
	for _, code := range []int{0, 3} {
		pidsFile := filepath.Join(t.TempDir(), "pids")
		cmd := exec.Command("sh", "-c", fmt.Sprintf("sleep 600 & echo $! > %s; exit %d", pidsFile, code))
		t.Cleanup(func() {
			if pids, err := readPids(pidsFile); err == nil {
				syscall.Kill(pids[0], syscall.SIGKILL)
			}
		})
		terminal := watchTerminal(t)
		_, err := outputWithin(cmd, limit(300*time.Millisecond))
		if x, ok := err.(*exec.ExitError); code == 0 && err != nil || code != 0 && (!ok || x.ExitCode() != code) {
			t.Errorf("a call that exited %d gave %v, want its own result", code, err)
		}
		if said := terminal(); said != "" {
			t.Errorf("crew said %q, want nothing", said)
		}
		if pids, err := readPids(pidsFile); err != nil || syscall.Kill(pids[0], 0) != nil {
			t.Errorf("what a call that exited %d started was stopped, want it left running", code)
		}
	}
}

// A call past its limit is stopped, though ending its group finds nothing to
// stop: here the call has moved into a scope of its own.
func TestACallThatLeftItsGroupIsStoppedAtItsLimit(t *testing.T) {
	requireCallGroups(t)
	t.Cleanup(quietStops())
	cmd := exec.Command("sh", "-c", "exec systemd-run --user --scope --collect --quiet -- sleep 600")
	done := make(chan error, 1)
	go func() { done <- runWithin(cmd, limit(300*time.Millisecond)) }()
	select {
	case err := <-done:
		if !errors.As(err, new(timedOut)) {
			t.Errorf("the call gave %v, want it timed out", err)
		}
	case <-time.After(10 * time.Second):
		cmd.Process.Kill()
		t.Fatal("the call still ran 10s after its limit")
	}
}

// Where groups can't be made, a call past its limit is stopped alone: TERM,
// then KILL once the grace has passed, here to a call that ignores TERM.
func TestACallInNoGroupIsStoppedAlone(t *testing.T) {
	was := checkGroups
	checkGroups = func() error { return errors.New("no user systemd") }
	t.Cleanup(func() { checkGroups = was })
	grace := stopGrace
	stopGrace = 300 * time.Millisecond
	t.Cleanup(func() { stopGrace = grace })
	t.Cleanup(quietStops())

	started := time.Now()
	err := runWithin(exec.Command("sh", "-c", `trap '' TERM; exec sleep 600`), limit(300*time.Millisecond))
	took := time.Since(started)

	if !errors.As(err, new(timedOut)) {
		t.Errorf("the call gave %v, want it timed out", err)
	}
	if took < 600*time.Millisecond || took > 3*time.Second {
		t.Errorf("the call took %s to stop, want its limit and the grace, 600ms", took)
	}
}

// requireCallGroups skips a test of what a call starts where calls can't run
// in groups, as on a CI runner with no user session. Where they should run in
// groups and a bug stops them, proc's TestCheckGroupsFindsTheScopesSystemdRunMakes
// fails.
func requireCallGroups(t *testing.T) {
	t.Helper()
	if err := checkGroups(); err != nil {
		t.Skip(err)
	}
}

func TestCallNameIsTheToolAndItsFirstWordsOnOneLine(t *testing.T) {
	for args, want := range map[string]string{
		"git -C /some/repo fetch --quiet origin": "'git fetch --quiet origin'",
		"git -c user.name=t commit -m x":         "'git commit -m x'",
		"claude -c --resume abc":                 "'claude -c --resume abc'",
		"/usr/bin/git status --short":            "'git status --short'",
	} {
		if got := callName(strings.Fields(args)); got != want {
			t.Errorf("callName(%s) = %s, want %s", args, got, want)
		}
	}
	long := callName([]string{"git", "commit", "-m", "Say what\nand " + strings.Repeat("why ", 20)})
	if !strings.HasPrefix(long, "'git commit -m Say what and why") || !strings.HasSuffix(long, "…'") || len([]rune(long)) != 62 {
		t.Errorf("callName of a long message = %s, want it on one line, cut at 60", long)
	}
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

// processesNaming waits for n processes to hold word in their arguments, and
// gives their pids.
func processesNaming(t *testing.T, word string, n int) []int {
	t.Helper()
	var pids []int
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		out, err := exec.Command("ps", "-eo", "pid=,args=").Output()
		if err != nil {
			t.Fatal(err)
		}
		pids = nil
		for _, line := range strings.Split(string(out), "\n") {
			if f := strings.Fields(line); len(f) > 0 && strings.Contains(line, word) {
				if pid, err := strconv.Atoi(f[0]); err == nil {
					pids = append(pids, pid)
				}
			}
		}
		if len(pids) >= n {
			return pids
		}
	}
	t.Fatalf("%d processes hold %s, want %d", len(pids), word, n)
	return nil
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
	for subcommand, want := range map[string]limit{
		"clone":     gitCloneLimit,
		"fetch":     gitReadLimit,
		"pull":      gitReadLimit,
		"ls-remote": gitReadLimit,
		"push":      gitLimit,
		"worktree":  gitLimit,
	} {
		if got := gitLimitOf(subcommand); got != want {
			t.Errorf("gitLimitOf(%s) = %s, want %s", subcommand, got, want)
		}
	}
}

// Each of git's helpers stops a call at git's limit for it: here a fetch from
// a remote that never answers.
func TestGitsHelpersStopACallAtItsLimit(t *testing.T) {
	repo := t.TempDir()
	gitOut(t, repo, "init", "-q")
	fetch := []string{"fetch", "--quiet", "http://" + silentServer(t) + "/r.git"}
	shorten(t, &gitReadLimit, 300*time.Millisecond)
	t.Cleanup(quietStops())

	for name, failed := range map[string]func() bool{
		"git":    func() bool { _, err := git(repo, fetch...); return err != nil },
		"gitOK":  func() bool { return !gitOK(repo, fetch...) },
		"gitRun": func() bool { return gitRun(repo, fetch...) != nil },
		"gitDo":  func() bool { return gitDo(repo, fetch...) != nil },
		"gitTo":  func() bool { return !gitTo(io.Discard, repo, fetch...) },
	} {
		started := time.Now()
		done := make(chan bool, 1)
		go func() { done <- failed() }()
		select {
		case ok := <-done:
			if took := time.Since(started); !ok || took < 300*time.Millisecond {
				t.Errorf("%s's fetch ended after %s, failed %v; want it to fail at its 300ms limit", name, took, ok)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("%s's fetch still runs, past its 300ms limit", name)
		}
	}
}

// shorten sets the limit *l to d for this test, so a call that hangs is
// stopped without waiting the real limit.
func shorten(t *testing.T, l *limit, d time.Duration) {
	was := *l
	*l = limit(d)
	t.Cleanup(func() { *l = was })
}

// silentServer listens on a local port, takes each connection and never
// answers it. It gives back its address.
func silentServer(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var held []net.Conn
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, conn)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		l.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range held {
			conn.Close()
		}
	})
	return l.Addr().String()
}
