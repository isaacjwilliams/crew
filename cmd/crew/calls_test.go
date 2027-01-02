package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// A limit reads as a person would say it: what's left of a shared limit,
// such as statusReadLimit, reads rounded.
func TestALimitReadsRounded(t *testing.T) {
	for d, want := range map[time.Duration]string{
		712345678 * time.Nanosecond: "712ms",
		3999999 * time.Microsecond:  "4s",
		30 * time.Minute:            "30m",
	} {
		if got := (limit{after: d}).String(); got != want {
			t.Errorf("a limit of %v reads %q, want %q", d, got, want)
		}
	}
}

// A call past its limit is stopped with what it started: here a git commit
// whose hook leaves a sleep behind, its parent gone, as a daemon would.
func TestACallPastItsLimitIsStoppedWithWhatItStarted(t *testing.T) {
	allOnPath(t)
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
	c, err := startWithin(cmd, limit{after: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	pids := waitForPids(t, pidsFile) // git, its hook, the sleep it left
	t.Logf("running:\n%s", psOf(pids))
	reached := time.Now()
	reachLimit(c)
	err = c.wait()
	took := time.Since(reached)
	t.Logf("stopped, %s after its limit:\n%s", took.Round(time.Millisecond), psOf(pids))
	said := terminal()

	if !errors.As(err, new(timedOut)) || err.Error() != "timed out after 1h" {
		t.Errorf("the call gave %v, want it timed out after 1h", err)
	}
	for _, pid := range pids {
		if processRuns(pid) {
			t.Errorf("process %d (of git, its hook, the sleep it left) still runs", pid)
		}
	}
	if took >= stopGrace {
		t.Errorf("the call took %s to stop, want it stopped at once", took)
	}
	if want := "crew: stopped 'git commit -q --allow-empty -m x': it ran past its 1h limit\n"; said != want {
		t.Errorf("crew said %q, want %q", said, want)
	}
}

// What a stopped call starts as it's stopped, from a TERM handler say, is
// stopped too, when what started it outlasts the grace.
func TestWhatAStoppedCallStartsAfterTERMIsStoppedToo(t *testing.T) {
	allOnPath(t)
	was := stopGrace
	stopGrace = 500 * time.Millisecond
	t.Cleanup(func() { stopGrace = was })
	dir := t.TempDir()
	trapSet, pidsFile := filepath.Join(dir, "trap-set"), filepath.Join(dir, "pids")
	cmd := exec.Command("sh", "-c", `trap '/bin/sleep 600 & echo $! > `+pidsFile+`; wait' TERM
/bin/sleep 600 &
echo $$ > `+trapSet+`
wait`)
	t.Cleanup(quietStops())

	c, err := startWithin(cmd, limit{after: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	waitForPids(t, trapSet)
	reachLimit(c)
	err = c.wait()
	pids, readErr := readPids(pidsFile)
	if readErr != nil {
		t.Fatalf("the TERM handler started nothing: %v", readErr)
	}
	if !errors.As(err, new(timedOut)) {
		t.Errorf("the call gave %v, want it timed out", err)
	}
	killAtCleanup(t, pids[0])
	waitUntil(t, "the sleep the TERM handler started ended", func() bool { return !processRuns(pids[0]) })
}

// A call whose limit gives it a grace of its own gets the KILL that long after
// the TERM, neither sooner nor at stopGrace.
func TestACallsOwnGraceIsHowLongItHasAfterTERM(t *testing.T) {
	allOnPath(t)
	was := stopGrace
	stopGrace = 50 * time.Millisecond
	t.Cleanup(func() { stopGrace = was })
	t.Cleanup(quietStops())
	trapSet := filepath.Join(t.TempDir(), "trap-set")
	cmd := exec.Command("sh", "-c", `trap '' TERM; echo $$ > `+trapSet+`; sleep 600`)
	l := limit{after: time.Hour, grace: time.Second}

	c, err := startWithin(cmd, l)
	if err != nil {
		t.Fatal(err)
	}
	waitForPids(t, trapSet)
	reached := time.Now()
	reachLimit(c)
	err = c.wait()
	took := time.Since(reached)

	if !errors.As(err, new(timedOut)) {
		t.Errorf("the call gave %v, want it timed out", err)
	}
	if took < l.grace || took > l.grace+5*time.Second {
		t.Errorf("the call took %s to stop, want about %s", took, l.grace)
	}
}

// A fetch from a remote that never answers is stopped with the helper git
// started to read the remote.
func TestAFetchPastItsLimitIsStoppedWithItsRemoteHelper(t *testing.T) {
	allOnPath(t)
	repo := t.TempDir()
	gitOut(t, repo, "init", "-q")
	server, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	url := "http://" + server.Addr().String() + "/r.git"
	t.Cleanup(quietStops())

	c, err := startWithin(exec.Command("git", "-C", repo, "fetch", "--quiet", url), limit{after: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	// Until the helper has connected, it would end by itself once git does.
	server.SetDeadline(time.Now().Add(10 * time.Second))
	conn, err := server.Accept()
	if err != nil {
		t.Fatalf("the fetch never reached its remote: %v", err)
	}
	defer conn.Close()
	pids := processesNaming(t, url, 2) // git fetch, and git remote-http
	reachLimit(c)
	err = c.wait()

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
	allOnPath(t)
	out, err := outputWithin(exec.Command("sh", "-c", "echo said; echo oops >&2; exit 3"), limit{after: time.Minute})
	var x *exec.ExitError
	if !errors.As(err, &x) || x.ExitCode() != 3 || string(x.Stderr) != "oops\n" || string(out) != "said\n" {
		t.Errorf("got %q, %v; want stdout %q and an exit 3 holding stderr %q", out, err, "said\n", "oops\n")
	}
}

// A call's limit ends when it exits. Here what it started holds its output
// past the limit, while crew waits for that output: the call still gives its
// own result, crew says nothing, and what it started is left running.
func TestACallsLimitEndsWhenItExits(t *testing.T) {
	allOnPath(t)
	grace := stopGrace
	stopGrace = 2 * time.Second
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
		_, err := outputWithin(cmd, limit{after: time.Second})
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

// A call that's to leave nothing has what it started ended once it exits by itself, and
// still gives its own result.
func TestACallThatLeavesNothingEndsWhatItStartedAsItExits(t *testing.T) {
	allOnPath(t)
	pidsFile := filepath.Join(t.TempDir(), "pids")
	cmd := exec.Command("sh", "-c", `sleep 600 & echo $! > "$1"; exit 3`, "sh", pidsFile)
	c, err := startWithin(cmd, limit{after: time.Hour, leavesNothing: true})
	if err != nil {
		t.Fatal(err)
	}
	pids := waitForPids(t, pidsFile)
	killAtCleanup(t, pids...)
	err = c.wait()
	if x, ok := err.(*exec.ExitError); !ok || x.ExitCode() != 3 {
		t.Errorf("the call gave %v, want its own exit status 3", err)
	}
	if processRuns(pids[0]) {
		t.Errorf("the sleep the call started, process %d, still runs", pids[0])
	}
}

// Ctrl-C, a hangup or TERM ends crew's calls in flight, with what they started,
// and crew still dies of it. A terminal sends Ctrl-C and a hangup to crew's
// process group, which a call isn't in.
func TestASignalThatEndsCrewEndsItsCallsInFlight(t *testing.T) {
	allOnPath(t)
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGHUP, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			pidsFile := filepath.Join(t.TempDir(), "pids")
			crew := exec.Command(os.Args[0])
			crew.Env = append(os.Environ(), "CREW_TEST_CALL="+pidsFile)
			crew.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			if err := crew.Start(); err != nil {
				t.Fatal(err)
			}
			pids := waitForPids(t, pidsFile) // the call, and the sleep it started
			t.Cleanup(func() {
				for _, pid := range append(pids, crew.Process.Pid) {
					syscall.Kill(pid, syscall.SIGKILL)
				}
			})

			syscall.Kill(-crew.Process.Pid, sig)
			err := crew.Wait()

			if status := crew.ProcessState.Sys().(syscall.WaitStatus); !status.Signaled() || status.Signal() != sig {
				t.Errorf("crew ended with %v, want it to die of %s", err, sig)
			}
			for _, pid := range pids {
				if processRuns(pid) {
					t.Errorf("process %d (of the call, the sleep it started) still runs", pid)
				}
			}
		})
	}
}

// callUntilEnded is what this binary does when
// TestASignalThatEndsCrewEndsItsCallsInFlight runs it as crew: with crew's
// handler on, as main has it, it makes a call that runs until something ends
// it, which writes its pid and its sleep's to pidsFile.
func callUntilEnded(pidsFile string) {
	endOnSignals()
	err := runWithin(startsASleep(pidsFile), limit{after: time.Hour})
	fmt.Fprintf(os.Stderr, "the call returned %v, and crew went on\n", err)
	os.Exit(1)
}

// A call stopped alone ends, and what it started runs on, whichever way crew
// ends it: at its limit, on a signal that ends crew, or as crew exits. So the
// background-session daemon a claude --bg launch starts in its group outlives
// the launch.
func TestACallStoppedAloneLeavesWhatItStarted(t *testing.T) {
	allOnPath(t)
	t.Run("at its limit", func(t *testing.T) {
		pidsFile := filepath.Join(t.TempDir(), "pids")
		terminal := watchTerminal(t)
		c, err := startWithin(startsASleep(pidsFile), limit{after: time.Hour, stopAlone: true})
		if err != nil {
			t.Fatal(err)
		}
		pids := waitForPids(t, pidsFile) // the call, and the sleep it started
		killAtCleanup(t, pids...)
		t.Logf("running:\n%s", psOf(pids))
		reachLimit(c)
		err = c.wait()
		t.Logf("stopped:\n%s", psOf(pids))

		if !errors.As(err, new(timedOut)) {
			t.Errorf("the call gave %v, want it timed out", err)
		}
		if said, want := terminal(), "crew: stopped 'sh -c sleep 600 &"; !strings.HasPrefix(said, want) {
			t.Errorf("crew said %q, want it to say it stopped the call", said)
		}
		leftAlone(t, pids)
	})
	signals := map[string]syscall.Signal{"SIGINT": syscall.SIGINT, "SIGHUP": syscall.SIGHUP, "SIGTERM": syscall.SIGTERM}
	for _, ending := range []string{"SIGINT", "SIGHUP", "SIGTERM", "exit"} {
		t.Run("on "+ending, func(t *testing.T) {
			pidsFile := filepath.Join(t.TempDir(), "pids")
			crew := exec.Command(os.Args[0])
			crew.Env = append(os.Environ(), "CREW_TEST_ALONE_CALL="+pidsFile, "CREW_TEST_ENDS_BY="+ending)
			crew.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			started := time.Now()
			if err := crew.Start(); err != nil {
				t.Fatal(err)
			}
			pids := waitForPids(t, pidsFile)
			killAtCleanup(t, append(pids, crew.Process.Pid)...)
			t.Logf("running, %s after the start:\n%s", time.Since(started).Round(time.Millisecond), psOf(pids))

			if ending != "exit" {
				syscall.Kill(-crew.Process.Pid, signals[ending])
			}
			crew.Wait()
			t.Logf("crew ended (%s), %s after the start:\n%s", crew.ProcessState, time.Since(started).Round(time.Millisecond), psOf(pids))
			leftAlone(t, pids)
		})
	}
}

// aloneCallUntilEnded is what this binary does when
// TestACallStoppedAloneLeavesWhatItStarted runs it as crew: with crew's handler
// on, as main has it, it makes a call stopped alone that runs until something
// ends it, which writes its pid and its sleep's to pidsFile. Ended by exit, it
// exits as main does once the call has started; otherwise it waits for a
// signal.
func aloneCallUntilEnded(pidsFile, endedBy string) {
	endOnSignals()
	go runWithin(startsASleep(pidsFile), limit{after: time.Hour, stopAlone: true})
	if endedBy != "exit" {
		select {}
	}
	for {
		if _, err := readPids(pidsFile); err == nil {
			exit(0)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// startsASleep is a call that starts a sleep in its group, writes its pid and
// the sleep's to pidsFile, and runs until something ends it.
func startsASleep(pidsFile string) *exec.Cmd {
	return exec.Command("sh", "-c", `sleep 600 & echo $$ $! > "$1"; wait`, "sh", pidsFile)
}

// leftAlone fails t unless the call in pids[0] has ended and the sleep it
// started in pids[1] still runs.
func leftAlone(t *testing.T, pids []int) {
	t.Helper()
	if processRuns(pids[0]) {
		t.Errorf("the call, process %d, still runs", pids[0])
	}
	if !processRuns(pids[1]) {
		t.Errorf("the sleep the call started, process %d, was stopped with it", pids[1])
	}
}

// killAtCleanup kills pids once t ends.
func killAtCleanup(t *testing.T, pids ...int) {
	t.Cleanup(func() { killAll(pids) })
}

// killAll kills pids.
func killAll(pids []int) {
	for _, pid := range pids {
		syscall.Kill(pid, syscall.SIGKILL)
	}
}

// A call in a group past its limit is stopped with everything it started, a
// process that left the call's process group and directory included, and crew
// names the claude call, not the systemd-run that puts it in its group. All
// this with neither of the variables systemd-run finds the user's systemd by
// in crew's environment, as under cron.
func TestACallInAGroupPastItsLimitIsStoppedWithAllItStarted(t *testing.T) {
	requireGroups(t)
	allOnPath(t)
	for _, name := range []string{"XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	g := testGroup(t, "limit")
	cmd, pidsFile := claudeInGroup(t, g, "-p", "--input-format", "stream-json")
	input, err := cmd.StdinPipe() // held open, so only the limit ends the call
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	terminal := watchTerminal(t)

	c, err := startInGroup(cmd, g, limit{after: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	pids := waitForPids(t, pidsFile) // the call, and the sleep that left its process group
	killAtCleanup(t, pids...)
	running, err := g.Running()
	t.Logf("running, in the group %v (%v):\n%s", running, err, psOf(pids))
	reachLimit(c)
	err = c.wait()
	left, errLeft := g.Running()
	t.Logf("stopped, in the group %v (%v):\n%s", left, errLeft, psOf(pids))
	said := terminal()

	for _, pid := range pids {
		if !slices.Contains(running, pid) {
			t.Errorf("process %d (of the call, the sleep it started) wasn't in its group %v", pid, running)
		}
		if processRuns(pid) {
			t.Errorf("process %d (of the call, the sleep it started) still runs", pid)
		}
	}
	if errLeft != nil || len(left) > 0 {
		t.Errorf("the group holds %v after the stop (%v), want nothing", left, errLeft)
	}
	if !errors.As(err, new(timedOut)) || err.Error() != "timed out after 1h" {
		t.Errorf("the call gave %v, want it timed out after 1h", err)
	}
	if want := "crew: stopped 'claude -p --input-format stream-json': it ran past its 1h limit\n"; said != want {
		t.Errorf("crew said %q, want %q", said, want)
	}
}

// A stop that comes before systemd-run has put the call in its group's scope
// still ends the call. A call that isn't in its group stands in for that
// moment: the group lists nothing, and the call runs on.
func TestACallStoppedBeforeItIsInItsGroupStopsAllTheSame(t *testing.T) {
	requireGroups(t)
	allOnPath(t)
	g := testGroup(t, "not-yet")
	c, err := tools{}.startInGroup(exec.Command(sleepPath, "600"), g, limit{after: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	r := c.(*call)
	killAtCleanup(t, r.cmd.Process.Pid)
	defer watchTerminal(t)()

	waited := make(chan error, 1)
	go func() { waited <- c.wait() }()
	select {
	case err := <-waited:
		if !errors.As(err, new(timedOut)) {
			t.Errorf("the call gave %v, want it timed out", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the call still runs 9 seconds past its limit")
	}
}

// A call in a group has one grace after TERM before KILL, everything it
// started included. Here nothing it started heeds TERM, so the stop takes the
// grace and no more.
func TestACallInAGroupHasOneGraceForAllItStarted(t *testing.T) {
	requireGroups(t)
	allOnPath(t)
	g := testGroup(t, "grace")
	cmd, pidsFile := claudeInGroup(t, g, "-p")
	cmd.Env = append(cmd.Env, "CREW_TEST_IGNORE_TERM=1")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	defer watchTerminal(t)()

	l := limit{after: time.Hour, grace: 3 * time.Second}
	c, err := startInGroup(cmd, g, l)
	if err != nil {
		t.Fatal(err)
	}
	killAtCleanup(t, waitForPids(t, pidsFile)...)
	reached := time.Now()
	reachLimit(c)
	c.wait()
	if took := time.Since(reached); took >= 2*l.grace {
		t.Errorf("the stop took %v, want one 3s grace", took.Round(100*time.Millisecond))
	}
}

// A call in a group with no limit runs until it ends, however long that is:
// here until its input closes, three seconds on.
func TestACallInAGroupWithNoLimitRunsUntilItEnds(t *testing.T) {
	requireGroups(t)
	allOnPath(t)
	g := testGroup(t, "no-limit")
	cmd, pidsFile := claudeInGroup(t, g, "-p")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	c, err := tools{}.startInGroup(cmd, g, limit{})
	if err != nil {
		t.Fatal(err)
	}
	pids := waitForPids(t, pidsFile)
	killAtCleanup(t, pids...)

	time.Sleep(3 * time.Second)
	if !processRuns(pids[0]) {
		t.Errorf("the call stopped within 3 seconds, with no limit")
	}
	input.Close()
	if err := c.wait(); err != nil {
		t.Errorf("the call gave %v once its input closed, want it to end of its own accord", err)
	}
}

// A call in a group reads what its starter writes to it after it starts, and
// what it writes reaches its starter as it goes, not once it exits.
func TestACallInAGroupTakesInputAndGivesOutputAsItRuns(t *testing.T) {
	requireGroups(t)
	allOnPath(t)
	g := testGroup(t, "input")
	cmd, pidsFile := claudeInGroup(t, g, "-p")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, written := io.Pipe()
	cmd.Stdout = written
	c, err := tools{}.startInGroup(cmd, g, limit{})
	if err != nil {
		t.Fatal(err)
	}
	pids := waitForPids(t, pidsFile)
	killAtCleanup(t, pids...)

	lines := bufio.NewReader(output)
	for _, line := range []string{"first\n", "second\n"} {
		if _, err := io.WriteString(input, line); err != nil {
			t.Fatal(err)
		}
		got := make(chan string)
		go func() { s, _ := lines.ReadString('\n'); got <- s }()
		select {
		case s := <-got:
			if s != line {
				t.Errorf("the call wrote %q, want %q", s, line)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("the call wrote nothing in 10 seconds after %q", line)
		}
	}
	if !processRuns(pids[0]) {
		t.Errorf("the call had ended by the time its output came")
	}
	input.Close()
	if err := c.wait(); err != nil {
		t.Errorf("the call gave %v, want it to end of its own accord", err)
	}
}

// A call in a group outlives the crew process that started it, whether crew
// exits or dies of TERM, and then ends when its input closes. crew ends its
// calls in flight on both ways out, and a call in a group isn't one.
func TestACallInAGroupOutlivesTheCrewThatStartedIt(t *testing.T) {
	requireGroups(t)
	allOnPath(t)
	for _, ending := range []string{"exit", "SIGTERM"} {
		t.Run("on "+ending, func(t *testing.T) {
			g := testGroup(t, "outlives-"+ending)
			pidsFile := filepath.Join(t.TempDir(), "pids")
			input, inputEnd, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer inputEnd.Close()
			crew := exec.Command(os.Args[0])
			crew.Env = append(os.Environ(), "CREW_TEST_GROUP_CALL_STARTER="+pidsFile,
				"CREW_TEST_GROUP="+g.Name, "CREW_TEST_GROUP_DIR="+g.Dir, "CREW_TEST_ENDS_BY="+ending, "CREW_TEST_SLEEP="+sleepPath)
			crew.Stdin = input // the call's input, which the test holds open
			crew.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			if err := crew.Start(); err != nil {
				t.Fatal(err)
			}
			input.Close()
			pids := waitForPids(t, pidsFile)
			killAtCleanup(t, append(pids, crew.Process.Pid)...)

			if ending == "SIGTERM" {
				syscall.Kill(-crew.Process.Pid, syscall.SIGTERM)
			}
			crew.Wait()
			t.Logf("crew ended (%s):\n%s", crew.ProcessState, psOf(pids))
			if status := crew.ProcessState.Sys().(syscall.WaitStatus); ending == "SIGTERM" && (!status.Signaled() || status.Signal() != syscall.SIGTERM) {
				t.Errorf("crew ended with %s, want it to die of TERM", crew.ProcessState)
			}
			if !processRuns(pids[0]) {
				t.Fatalf("the call, process %d, ended with crew", pids[0])
			}

			inputEnd.Close()
			for deadline := time.Now().Add(10 * time.Second); processRuns(pids[0]); time.Sleep(50 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("the call, process %d, still runs 10 seconds after its input closed", pids[0])
				}
			}
		})
	}
}

// startsACallInAGroup is what this binary does when
// TestACallInAGroupOutlivesTheCrewThatStartedIt runs it as crew: with crew's
// handler on, as main has it, it starts a call in the group named, with no
// limit, whose input is its own. Ended by exit, it exits as main does once the
// call has written its pids to pidsFile; otherwise it waits for a signal.
func startsACallInAGroup(pidsFile, group, dir, endedBy string) {
	endOnSignals()
	g := proc.Group{Name: group, Dir: dir}
	cmd := g.Command(os.Args[0], "-p")
	cmd.Env = append(cmd.Env, "CREW_TEST_GROUP_CALL="+pidsFile, "CREW_TEST_SLEEP="+os.Getenv("CREW_TEST_SLEEP"))
	cmd.Stdin = os.Stdin
	if _, err := (tools{}).startInGroup(cmd, g, limit{}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if endedBy != "exit" {
		select {}
	}
	for {
		if _, err := readPids(pidsFile); err == nil {
			exit(0)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// standInForClaude is what this binary does in place of claude in a call in
// a group (claudeInGroup). It starts a sleep in a session of its own, working
// in /, as claude's Bash commands run, adds its pid and the sleep's as a line
// of pidsFile, then writes back what it reads, as it comes, until its input
// closes. With CREW_TEST_IGNORE_TERM set, it and its sleep ignore TERM.
func standInForClaude(pidsFile string) {
	if os.Getenv("CREW_TEST_IGNORE_TERM") != "" {
		signal.Ignore(syscall.SIGTERM) // the sleep keeps it through exec
	}
	sleep := exec.Command(os.Getenv("CREW_TEST_SLEEP"), "600")
	sleep.Args[0] = "sleep"
	sleep.Dir = "/"
	sleep.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err := sleep.Start()
	if err == nil {
		var f *os.File
		if f, err = os.OpenFile(pidsFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			_, err = fmt.Fprintln(f, os.Getpid(), sleep.Process.Pid)
			f.Close()
		}
	}
	if err == nil {
		_, err = io.Copy(os.Stdout, os.Stdin)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// claudeInGroup is a call in g, under claude's name and with args, that this
// binary stands in for (standInForClaude), and the file it writes its pids to.
func claudeInGroup(t *testing.T, g proc.Group, args ...string) (*exec.Cmd, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	claude := filepath.Join(t.TempDir(), "claude")
	if err := os.Symlink(self, claude); err != nil {
		t.Fatal(err)
	}
	pidsFile := filepath.Join(t.TempDir(), "pids")
	cmd := g.Command(claude, args...)
	cmd.Env = append(cmd.Env, "CREW_TEST_GROUP_CALL="+pidsFile, "CREW_TEST_SLEEP="+sleepPath)
	return cmd, pidsFile
}

// testGroup is a group for t, which is ended once t ends.
func testGroup(t *testing.T, what string) proc.Group {
	g := proc.Group{Name: fmt.Sprintf("crew-test-%d-%s", os.Getpid(), what), Dir: t.TempDir()}
	t.Cleanup(func() { g.End(0) })
	return g
}

// Ctrl-C and TERM are the live view's while it runs: either quits it, and crew
// exits as after any command, ending the view's calls in flight on the way.
// That neither reaches crew's own handler is
// TestTheLiveViewKeepsCtrlCAndTERMFromCrew's to show.
func TestASignalTheLiveViewTakesQuitsItAndEndsItsCalls(t *testing.T) {
	allOnPath(t)
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			pidsFile := filepath.Join(t.TempDir(), "pids")
			crew := exec.Command(os.Args[0])
			crew.Env = append(os.Environ(), "CREW_TEST_LIVE_VIEW_CALL="+pidsFile)
			if err := crew.Start(); err != nil {
				t.Fatal(err)
			}
			pids := waitForPids(t, pidsFile) // the view's call, and the sleep it started
			t.Cleanup(func() {
				for _, pid := range append(pids, crew.Process.Pid) {
					syscall.Kill(pid, syscall.SIGKILL)
				}
			})

			crew.Process.Signal(sig)
			crew.Wait()

			for _, pid := range pids {
				if processRuns(pid) {
					t.Errorf("process %d (of the view's call, the sleep it started) still runs", pid)
				}
			}
		})
	}
}

// liveViewWithACall is what this binary does when
// TestASignalTheLiveViewTakesQuitsItAndEndsItsCalls runs it as crew: with
// crew's handler on, as main has it, it runs the live view, whose ledger pull
// is a call that runs until something ends it, and writes its pid and its
// sleep's to pidsFile. Then it exits as main does.
func liveViewWithACall(pidsFile string) {
	endOnSignals()
	hang := make(chan struct{})
	feed := statusFeed{
		pullLedger: func() {
			runWithin(startsASleep(pidsFile), limit{after: time.Hour})
		},
		listSessions: func() *sessionList { <-hang; return nil },
		readBranches: func() branchReads { <-hang; return nil },
		readPRs:      func() prReads { <-hang; return nil },
		readTick:     func() *tickRead { <-hang; return nil },
		build:        func(statusReads) (statusReport, error) { <-hang; return statusReport{}, nil },
	}
	err := watchStatus(feed, tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithWindowSize(160, 40))
	if err != nil && !errors.Is(err, tea.ErrInterrupted) {
		fmt.Fprintln(os.Stderr, err)
	}
	exit(0)
}

// While the live view runs, Ctrl-C and TERM are bubbletea's, which quits the
// view on them: neither reaches crew's handler.
func TestTheLiveViewKeepsCtrlCAndTERMFromCrew(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			crewCatches := catchOnItsEndingChannel(t, sig)
			keys, typed := io.Pipe()
			t.Cleanup(func() { keys.Close(); typed.Close() })
			hang := make(chan struct{})
			t.Cleanup(func() { close(hang) })
			reached := make(chan int, 1)
			feed := statusFeed{
				pullLedger: func() {
					signalAndWait(sig)
					reached <- len(crewCatches)
					io.WriteString(typed, "q") // the view quits on sig, or on this
				},
				listSessions: func() *sessionList { <-hang; return nil },
				readBranches: func() branchReads { <-hang; return nil },
				readPRs:      func() prReads { <-hang; return nil },
				readTick:     func() *tickRead { <-hang; return nil },
				build:        func(statusReads) (statusReport, error) { <-hang; return statusReport{}, nil },
			}

			watchStatus(feed, tea.WithInput(keys), tea.WithOutput(io.Discard), tea.WithWindowSize(160, 40))

			if <-reached != 0 {
				t.Errorf("crew's handler got the %s sent while the live view ran", sig)
			}
		})
	}
}

// A signal handled while it's lent never reaches crew's handler, and one that
// comes after giveBack does. giveBack's wait for a lent signal still on its way
// has no test (see lendSignals).
func TestALentSignalReachesCrewOnlyOnceGivenBack(t *testing.T) {
	crewCatches := catchOnItsEndingChannel(t, syscall.SIGHUP)
	giveBack := lendSignals(syscall.SIGHUP)

	signalAndWait(syscall.SIGHUP)
	giveBack()
	if len(crewCatches) != 0 {
		t.Fatal("crew's handler got a hangup that came while it was lent")
	}
	signalAndWait(syscall.SIGHUP)
	if len(crewCatches) != 1 {
		t.Error("crew's handler didn't get a hangup that came after giveBack")
	}
}

// catchOnItsEndingChannel has crew catch sig on its ending channel, as
// endOnSignals does, but with nothing reading it, so a test can see whether sig
// reached crew's handler.
func catchOnItsEndingChannel(t *testing.T, sig os.Signal) chan os.Signal {
	t.Helper()
	notParallel(t)
	saved := ending
	caught := make(chan os.Signal, 1)
	ending = map[os.Signal]chan os.Signal{sig: caught}
	signal.Notify(caught, sig)
	t.Cleanup(func() {
		signal.Stop(caught)
		ending = saved
	})
	return caught
}

// signalAndWait sends this process sig, and returns once Go has handed it to
// every channel that catches it: signal.Stop returns only then.
func signalAndWait(sig syscall.Signal) {
	handled := make(chan os.Signal, 1)
	signal.Notify(handled, sig)
	syscall.Kill(os.Getpid(), sig)
	<-handled
	signal.Stop(handled)
}

func TestEndEndsTheCallsInFlight(t *testing.T) {
	allOnPath(t)
	f := newInFlight()
	pidsFile := filepath.Join(t.TempDir(), "pids")
	cmd := startsASleep(pidsFile)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := f.start(&call{cmd: cmd}); err != nil {
		t.Fatal(err)
	}
	// Reap the call as wait does: till then, its group outlives it.
	go cmd.Wait()
	pids := waitForPids(t, pidsFile) // the call, and the sleep it started
	t.Cleanup(func() {
		for _, pid := range pids {
			syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	f.end()

	for _, pid := range pids {
		if processRuns(pid) {
			t.Errorf("process %d (of the call, the sleep it started) still runs", pid)
		}
	}
}

// crew's exit ends a call in a group whose limit says it ends with crew, with
// all it started, what left its process group included.
func TestEndEndsACallInAGroupThatEndsWithCrew(t *testing.T) {
	requireGroups(t)
	allOnPath(t)
	ours := calls
	calls = newInFlight()
	t.Cleanup(func() { calls = ours })
	g := testGroup(t, "ends-with-crew")
	cmd, pidsFile := claudeInGroup(t, g, "-p")
	if _, err := cmd.StdinPipe(); err != nil { // held open, so the call doesn't end on its own
		t.Fatal(err)
	}
	if _, err := (tools{}).startInGroup(cmd, g, limit{endsWithCrew: true}); err != nil {
		t.Fatal(err)
	}
	pids := waitForPids(t, pidsFile) // the call, and the sleep it started
	killAtCleanup(t, pids...)
	go cmd.Wait() // reaps the call, as wait does

	calls.end()

	for _, pid := range pids {
		if processRuns(pid) {
			t.Errorf("process %d (of the call, the sleep it started) still runs", pid)
		}
	}
}

// A call's scratch directory goes when its caller removes it, and end removes
// those crew is still using.
func TestEndRemovesTheScratchDirectoriesLeft(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	f := newInFlight()
	removed, remove, err := f.scratchDir()
	if err != nil {
		t.Fatal(err)
	}
	left, _, err := f.scratchDir()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, &Crew{Home: left}, "an answer\n", "output")

	remove()
	if _, err := os.Stat(removed); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat of the directory removed gave %v, want it gone", err)
	}
	if _, err := os.Stat(left); err != nil {
		t.Errorf("the other call's directory went with it: %v", err)
	}
	f.end()
	if _, err := os.Stat(left); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat of the directory left as crew ended gave %v, want it gone", err)
	}
}

func TestEndNamesTheCallsItEnded(t *testing.T) {
	allOnPath(t)
	f := newInFlight()
	// Started in reverse order, so the names come out sorted only if end
	// sorts them.
	for _, n := range []string{"604", "603", "602", "601", "600"} {
		cmd := exec.Command("sleep", n)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := f.start(&call{cmd: cmd}); err != nil {
			t.Fatal(err)
		}
		go cmd.Wait()
	}

	names := f.end()

	if want := []string{"'sleep 600'", "'sleep 601'", "'sleep 602'", "'sleep 603'", "'sleep 604'"}; !slices.Equal(names, want) {
		t.Errorf("end named %q, want %q", names, want)
	}
}

// A git call that needs a password fails at once, with git's own error, rather
// than waiting out its limit for an answer.
func TestAGitCallThatNeedsAPasswordFailsAtOnce(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="r"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	// No credential helper answers for git, but a program that asks is set, as
	// a desktop session sets one.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	asked := filepath.Join(dir, "asked")
	askpass := filepath.Join(dir, "askpass")
	if err := os.WriteFile(askpass, []byte("#!/bin/sh\ntouch '"+asked+"'\necho secret\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_ASKPASS", askpass)
	t.Setenv("SSH_ASKPASS", askpass)

	started := time.Now()
	_, err := outputWithin(exec.Command("git", "ls-remote", server.URL+"/r.git"), limit{after: time.Minute})
	took := time.Since(started)

	var x *exec.ExitError
	if !errors.As(err, &x) {
		t.Fatalf("the call gave %v, want git's own error that it can't ask", err)
	}
	if !strings.Contains(string(x.Stderr), "terminal prompts disabled") {
		t.Errorf("git said %q, want its own error that it can't ask", x.Stderr)
	}
	if exists(asked) {
		t.Error("git ran the program that asks")
	}
	if took > 10*time.Second {
		t.Errorf("the call took %s, want it to fail at once", took)
	}
}

// ssh with no terminal asks through an askpass program where a desktop session
// has set one up. A call tells it never to.
func TestAGitCallOverSshTellsSshNeverToAsk(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "seen")
	t.Setenv("SSH_ASKPASS_REQUIRE", "prefer")
	// git runs this in place of ssh, with ssh's arguments after the colon.
	t.Setenv("GIT_SSH_COMMAND", `echo "$SSH_ASKPASS_REQUIRE" > '`+seen+`'; exit 255; :`)

	outputWithin(exec.Command("git", "ls-remote", "ssh://example.com/r.git"), limit{after: time.Minute})

	got, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != "never" {
		t.Errorf("ssh got SSH_ASKPASS_REQUIRE=%q, want never", strings.TrimSpace(string(got)))
	}
}

func TestCallNameIsTheToolAndItsFirstWordsOnOneLine(t *testing.T) {
	for args, want := range map[string]string{
		"git -C /some/repo fetch --quiet origin": "'git fetch --quiet origin'",
		"git -c user.name=t commit -m x":         "'git commit -m x'",
		"claude -c --resume abc":                 "'claude -c --resume abc'",
		"/usr/bin/git status --short":            "'git status --short'",
		"systemd-run --user --scope --unit crew-call-x.scope --collect --quiet --expand-environment=no -- claude -p": "'claude -p'",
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

// reachLimit makes c reach its limit now. A test calls it once c has started
// what the test looks at: with a short limit instead, a busy machine could stop
// c before then.
func reachLimit(c *call) { c.timer.Reset(0) }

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
	out, err := exec.Command(psPath, "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	stat := strings.TrimSpace(string(out))
	return err == nil && stat != "" && !strings.HasPrefix(stat, "Z")
}

// Where ps and sleep are, found on the PATH go test ran with: a test's crew
// may run with a PATH of its own (onlyOnPath).
var (
	psPath, _    = exec.LookPath("ps")
	sleepPath, _ = exec.LookPath("sleep")
)

// psOf is ps's listing of pids, for a test's log.
func psOf(pids []int) string {
	list := make([]string, len(pids))
	for i, pid := range pids {
		list[i] = strconv.Itoa(pid)
	}
	out, _ := exec.Command(psPath, "-o", "pid,ppid,stat,etime,args", "-p", strings.Join(list, ",")).CombinedOutput()
	return string(out)
}

// Every kind of git call crew makes, by the arguments it passes after -C. A
// call runs a hook when githooks(5) says git runs one for it, reference-
// transaction aside.
func TestGitLimitOfGoesByWhatTheCallDoes(t *testing.T) {
	for _, c := range []struct {
		args []string
		want limit
	}{
		{[]string{"clone", "-q", "url", "dir"}, gitCloneLimit},
		{[]string{"fetch", "-q", "origin"}, gitFetchLimit},
		{[]string{"ls-remote", "origin", "refs/heads/main"}, gitLsRemoteLimit},
		{[]string{"remote", "set-head", "origin", "--auto"}, gitLsRemoteLimit},
		// Hooks: pre-commit and the like, pre-push, post-merge, pre-rebase,
		// post-checkout.
		{[]string{"commit", "-qm", "msg"}, gitHookLimit},
		{[]string{"push", "-q", "origin", "HEAD"}, gitHookLimit},
		{[]string{"pull", "-q", "--ff-only"}, gitHookLimit},
		{[]string{"merge", "-q", "--no-edit", "refs/tags/v1"}, gitHookLimit},
		{[]string{"rebase", "-q", "--autostash"}, gitHookLimit},
		// Runs no hook, but rebase is one subcommand to gitLimitOf.
		{[]string{"rebase", "--abort"}, gitHookLimit},
		{[]string{"checkout", "--quiet", "--detach", "origin/main"}, gitHookLimit},
		{[]string{"switch", "--quiet", "branch"}, gitHookLimit},
		{[]string{"worktree", "add", "--quiet", "path", "branch"}, gitHookLimit},
		// The file system monitor, which status, diff, ls-files, clean and
		// worktree remove run, and post-index-change, which a call that
		// writes the index runs.
		{[]string{"worktree", "remove", "path"}, gitHookLimit},
		{[]string{"status", "--porcelain"}, gitHookLimit},
		{[]string{"diff", "--cached", "--quiet"}, gitHookLimit},
		{[]string{"ls-files", "--others"}, gitHookLimit},
		{[]string{"add", "-A"}, gitHookLimit},
		{[]string{"read-tree", "HEAD"}, gitHookLimit},
		{[]string{"write-tree"}, gitHookLimit},
		{[]string{"reset", "-q", "--hard", "@{u}"}, gitHookLimit},
		{[]string{"clean", "-qfdx"}, gitHookLimit},
		// Local work that runs no hook.
		{[]string{"worktree", "prune"}, gitLocalLimit},
		{[]string{"remote", "get-url", "origin"}, gitLocalLimit},
		{[]string{"rev-parse", "HEAD"}, gitLocalLimit},
		{[]string{"log", "-1"}, gitLocalLimit},
		{[]string{"commit-tree", "tree"}, gitLocalLimit},
		{[]string{"branch", "-D", "b"}, gitLocalLimit},
		{[]string{"merge-base", "--is-ancestor", "a", "b"}, gitLocalLimit},
		{[]string{"merge-tree", "--write-tree", "a", "b"}, gitLocalLimit},
	} {
		if got := gitLimitOf(c.args); got != c.want {
			t.Errorf("gitLimitOf(%v) = %s, want %s", c.args, got, c.want)
		}
	}
}

// Each of git's helpers stops a call at git's limit for it: here a fetch from
// a remote that never answers.
func TestGitsHelpersStopACallAtItsLimit(t *testing.T) {
	repo := t.TempDir()
	gitOut(t, repo, "init", "-q")
	fetch := []string{"fetch", "--quiet", "http://" + silentServer(t) + "/r.git"}
	shorten(t, &gitFetchLimit, 300*time.Millisecond)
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
	notParallel(t)
	was := *l
	l.after = d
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
