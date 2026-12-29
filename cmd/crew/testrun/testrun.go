// Package testrun ends what a run of Go tests started, once the run has ended.
package testrun

import (
	_ "embed"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// reap is a script that outlives the test program, since what has to be done
// comes after it has gone. tests/lint.sh runs it too.
//
//go:embed reap.sh
var reap string

// Start has every process the test program starts from now on killed once the
// program has gone: whether its tests passed or failed, it hit -timeout, or a
// signal killed it, none of which is sure to run a test's cleanups. It kills
// the program too, if the one that started it, go test say, goes first. A process
// that's meant to outlive the one that started it, as an agent's call is,
// still does: only the whole run's end ends it.
//
// A package's TestMain calls it before m.Run, when its tests start processes.
func Start() {
	pid := strconv.Itoa(os.Getpid())
	cmd := exec.Command("sh", "-c", reap, "reap.sh", pid, strconv.Itoa(os.Getppid()))
	cmd.Dir = "/"
	// A signal to the program's process group mustn't reach it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		panic("testrun: " + err.Error())
	}
	cmd.Process.Release()
	// Set only now, so the script doesn't count itself.
	os.Setenv("CREW_TEST_RUN_"+pid, "1")
}
