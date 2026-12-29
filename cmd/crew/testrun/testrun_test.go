package testrun

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// helperEnv makes this test binary stand in for a test run: see standIn.
const helperEnv = "TESTRUN_HELPER"

func TestMain(m *testing.M) {
	switch os.Getenv(helperEnv) {
	case "run":
		standIn()
	case "sleep":
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	Start()
	os.Exit(m.Run())
}

// standIn starts a process before Start and one after, in a session of its own,
// prints its pid and theirs, and runs until it's killed.
func standIn() {
	binary, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// Unmarked, though its arguments name the mark: it's to be left running.
	before := exec.Command(binary, fmt.Sprintf("CREW_TEST_RUN_%d=1", os.Getpid()))
	before.Env = append(os.Environ(), helperEnv+"=sleep")
	after := exec.Command("sleep", "60")
	after.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = before.Start()
	if err == nil {
		Start()
		err = after.Start()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(os.Getpid(), before.Process.Pid, after.Process.Pid)
	time.Sleep(time.Minute)
	os.Exit(1)
}

func TestWhatARunStartedEndsWithIt(t *testing.T) {
	cases := []struct {
		name string
		// sh runs the stand-in, given as "$1".
		sh string
		// stopOwner kills the sh that started the stand-in, not the stand-in.
		stopOwner bool
	}{
		{"the run is killed", `exec "$1"`, false},
		{"what started the run is killed", `"$1" & wait`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", "-c", tc.sh, "sh", binary)
			cmd.Env = append(os.Environ(), helperEnv+"=run")
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var run, before, after int
			line, _ := bufio.NewReader(out).ReadString('\n')
			if _, err := fmt.Sscan(line, &run, &before, &after); err != nil {
				t.Fatalf("the stand-in printed %q: %v", line, err)
			}
			t.Cleanup(func() {
				for _, pid := range []int{run, before, after} {
					syscall.Kill(pid, syscall.SIGKILL)
				}
			})

			stopped := run
			if tc.stopOwner {
				stopped = cmd.Process.Pid
			}
			if err := syscall.Kill(stopped, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			cmd.Wait()

			for what, pid := range map[string]int{"the run": run, "what it started": after} {
				if !ends(pid) {
					t.Errorf("%s, process %d, is still running", what, pid)
				}
			}
			if !running(before) {
				t.Error("a process the run didn't mark as its own was ended")
			}
		})
	}
}

func running(pid int) bool { return syscall.Kill(pid, 0) == nil }

// ends waits for process pid to go, for as long as a loaded machine may take.
func ends(pid int) bool {
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if !running(pid) {
			return true
		}
	}
	return false
}
