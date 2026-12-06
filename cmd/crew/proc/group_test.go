package proc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The tests on real processes start this test binary as a helper, to do what
// sh can't do the same way on both systems: start a session of its own (a Mac
// has no setsid command), and start a group and exit.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == helperArg {
		if err := helper(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const helperArg = "proc-test-helper"

// helper runs one of:
//
//   - session DIR PIDFILE: start a session of its own, change to DIR, write its
//     pid, and sleep;
//   - start NAME DIR PIDFILE: start sh in the group NAME working in DIR, which
//     writes its pid and sleeps, and exit without waiting for it.
func helper(args []string) error {
	switch {
	case len(args) == 3 && args[0] == "session":
		if _, err := syscall.Setsid(); err != nil {
			return err
		}
		if err := os.Chdir(args[1]); err != nil {
			return err
		}
		if err := os.WriteFile(args[2], []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
			return err
		}
		time.Sleep(5 * time.Minute)
		return nil
	case len(args) == 4 && args[0] == "start":
		return Group{Name: args[1], Dir: args[2]}.Command("sh", "-c", `echo $$ > "$1"; exec sleep 300`, "sh", args[3]).Start()
	}
	return fmt.Errorf("%s: unknown %q", helperArg, args)
}

// Each case is a line of sh, run in the group's directory, that leaves one
// process running and writes its pid to $pidfile. $helper is this test binary.
var groupCases = []struct{ name, sh string }{
	{"in the background", `sleep 300 & echo $! > "$pidfile"`},
	{"a grandchild", `sh -c 'sleep 300 & echo $! > "$1"; wait' sh "$pidfile" &`},
	{"in a session of its own, in the directory", `"$helper" ` + helperArg + ` session "$PWD" "$pidfile" &`},
	{"in a session of its own, in /", `"$helper" ` + helperArg + ` session / "$pidfile" &`},
	{"with an empty environment, in a session of its own, in the directory", `env -i "$helper" ` + helperArg + ` session "$PWD" "$pidfile" &`},
	{"with an empty environment, in /", `env -i sh -c 'cd /; echo $$ > "$1"; exec sleep 300' sh "$pidfile" &`},
	{"ignoring TERM", `sh -c 'trap "" TERM; echo $$ > "$1"; exec sleep 300' sh "$pidfile" &`},
}

func TestGroupEndsEveryProcessItsCommandStarted(t *testing.T) {
	requireGroups(t)
	g := Group{Name: groupName("cases"), Dir: t.TempDir()}
	pidDir := t.TempDir()
	helperPath, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "helper=" + quote(helperPath) + "\n"
	for i, c := range groupCases {
		script += "pidfile=" + quote(filepath.Join(pidDir, strconv.Itoa(i))) + "\n" + c.sh + "\n"
	}
	script += "wait\n"
	cmd := g.Command("sh", "-c", script)
	if out, err := startLogged(cmd); err != nil {
		t.Fatalf("starting the group: %v: %s", err, out)
	}
	t.Cleanup(func() {
		g.End(0)
		cmd.Wait()
	})

	pids := make([]int, len(groupCases))
	for i := range groupCases {
		pids[i] = readPid(t, filepath.Join(pidDir, strconv.Itoa(i)))
		killAtCleanup(t, pids[i])
	}
	running, err := g.Running()
	if err != nil {
		t.Fatalf("listing the group: %v", err)
	}

	left, err := g.End(time.Second)
	if err != nil || len(left) > 0 {
		t.Errorf("End left %v running: %v", left, err)
	}
	for i, c := range groupCases {
		t.Run(c.name, func(t *testing.T) {
			if !slices.Contains(running, pids[i]) {
				t.Errorf("the group's processes %v don't include %d", running, pids[i])
			}
			if !gone(pids[i]) {
				t.Errorf("%d is still running after End: %s", pids[i], psLine(pids[i]))
			}
		})
	}
}

func TestGroupEndedByAnotherProcess(t *testing.T) {
	requireGroups(t)
	name, dir := groupName("another"), t.TempDir()
	pidfile := filepath.Join(t.TempDir(), "pid")
	if out, err := exec.Command(os.Args[0], helperArg, "start", name, dir, pidfile).CombinedOutput(); err != nil {
		t.Fatalf("the starter failed: %v: %s", err, out)
	}
	pid := readPid(t, pidfile)
	killAtCleanup(t, pid)

	// Only what the ledger will hold: the group's name and the worktree.
	g := Group{Name: name, Dir: dir}
	if running, err := g.Running(); err != nil || !slices.Contains(running, pid) {
		t.Fatalf("the group's processes are %v (%v), want %d among them", running, err, pid)
	}
	if left, err := g.End(5 * time.Second); err != nil || len(left) > 0 {
		t.Errorf("End left %v running: %v", left, err)
	}
	if !gone(pid) {
		t.Errorf("%d is still running after End: %s", pid, psLine(pid))
	}
	if running, err := g.Running(); err != nil || len(running) > 0 {
		t.Errorf("an ended group still lists %v (%v)", running, err)
	}
}

func TestEndSaysWhyWhenItCantSignal(t *testing.T) {
	running := func() ([]int, error) { return []int{42}, nil }
	refused := errors.New("not allowed")
	left, err := end(running, func([]int, syscall.Signal) error { return refused }, time.Second)
	if !slices.Equal(left, []int{42}) || !errors.Is(err, refused) {
		t.Errorf("end = %v, %v; want [42] and the refusal", left, err)
	}
}

func groupName(what string) string {
	return fmt.Sprintf("crew-proc-test-%d-%s", os.Getpid(), what)
}

// startLogged starts cmd, keeping what it says on stderr in case it fails.
func startLogged(cmd *exec.Cmd) (*strings.Builder, error) {
	var stderr strings.Builder
	cmd.Stderr = &stderr
	return &stderr, cmd.Start()
}

// readPid waits up to 10 seconds for a process to write its pid to file.
func readPid(t *testing.T, file string) int {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		b, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			return pid
		}
	}
	t.Fatalf("no pid in %s after 10 seconds", file)
	return 0
}

// gone reports whether ps stops listing pid within 2 seconds, which is long
// enough for an orphan's new parent to reap it.
func gone(pid int) bool {
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if psLine(pid) == "" {
			return true
		}
	}
	return false
}

// psLine is ps's line for pid, from the system's own list, or "" when it
// lists none.
func psLine(pid int) string {
	out, _ := exec.Command("ps", "-o", "pid=,stat=,command=", "-p", strconv.Itoa(pid)).Output()
	return strings.TrimSpace(string(out))
}

// killAtCleanup kills pid when the test ends, so a test that fails leaves
// nothing behind.
func killAtCleanup(t *testing.T, pid int) {
	t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
