// Package testrun ends what a run of Go tests started, once the run has ended.
package testrun

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// reapEnv, set to a run's process ID and its owner's, makes a test program the
// run's reaper. The reaper is a process of its own, since what has to be done
// comes after the run has gone.
const reapEnv = "CREW_TEST_REAP"

// A test program that's started as a reaper does that and nothing else: this
// runs before its TestMain.
func init() {
	var run, owner int
	if _, err := fmt.Sscan(os.Getenv(reapEnv), &run, &owner); err == nil {
		Reap(run, owner)
		os.Exit(0)
	}
}

// Start has every process the test program starts from now on killed once the
// program has gone: whether its tests passed or failed, it hit -timeout, or a
// signal killed it, none of which is sure to run a test's cleanups. It kills
// the program too, if the one that started it, go test say, goes first. A process
// that's meant to outlive the one that started it, as an agent's call is,
// still does: only the whole run's end ends it.
//
// A package's TestMain calls it before m.Run, when its tests start processes.
func Start() {
	program, err := os.Executable()
	if err != nil {
		panic("testrun: " + err.Error())
	}
	run := os.Getpid()
	cmd := exec.Command(program)
	cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%d %d", reapEnv, run, os.Getppid()))
	cmd.Dir = "/"
	// A signal to the program's process group mustn't reach it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		panic("testrun: " + err.Error())
	}
	cmd.Process.Release()
	// Set only now, so the reaper doesn't count itself.
	os.Setenv(mark(run), "1")
}

// mark is the variable that what run starts has in its environment. The run is
// in its name, so that a run inside a run, a test program under tests/lint.sh
// say, keeps both marks.
func mark(run int) string { return fmt.Sprintf("CREW_TEST_RUN_%d", run) }

// Reap waits until process run, a run of tests, has gone. Then it kills every
// process that has the run's mark. If owner, the process that started run, goes
// first, it kills run too. An owner of 1 is no owner: run had already lost it.
//
// What a run starts inherits the mark, and keeps it even if it outlives its
// parent, or moves to another session, systemd scope or directory. Only a
// process started with a cleared environment escapes. So a run sets its mark
// after it starts its reaper.
func Reap(run, owner int) {
	// What stops a run mustn't stop this too.
	signal.Ignore(syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM)
	for running(run) {
		if owner != 1 && !running(owner) {
			syscall.Kill(run, syscall.SIGKILL)
		}
		time.Sleep(time.Second)
	}
	end(func() ([]int, error) { return proc.WithEnv(mark(run) + "=1") })
}

// end kills what look finds. It looks five times, however little a look finds:
// a process started during one, or partway through an exec, is missed, and a
// look can fail.
func end(look func() ([]int, error)) {
	for range 5 {
		pids, _ := look()
		for _, pid := range pids {
			syscall.Kill(pid, syscall.SIGKILL)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func running(pid int) bool { return syscall.Kill(pid, 0) == nil }
