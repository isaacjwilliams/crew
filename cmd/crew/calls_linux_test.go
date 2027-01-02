package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

// groupTools are the commands crew runs a group with.
var groupTools = []string{"systemd-run", "systemctl"}

// requireGroups skips a test on real groups where the user's systemd can't be
// reached, as on a CI runner whose user has no systemd of their own. It runs
// systemd-run itself rather than a group's Command, so a broken Command fails
// the tests instead of skipping them. Where a login would have said where the
// user's systemd is and nothing has, it looks where a login puts it.
func requireGroups(t *testing.T) {
	t.Helper()
	probe := exec.Command("systemd-run", "--user", "--scope", "--collect", "--quiet", "--expand-environment=no", "--", "true")
	if os.Getenv("XDG_RUNTIME_DIR") == "" && os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		probe.Env = append(os.Environ(), fmt.Sprintf("XDG_RUNTIME_DIR=/run/user/%d", os.Getuid()))
	}
	if out, err := probe.CombinedOutput(); err != nil {
		t.Skipf("the user's systemd can't be reached, or is older than 254: %v: %s", err, out)
	}
}

// Killed outright, crew can't end its calls in flight. The system ends a local git for
// it, so one that hangs isn't left running for good.
func TestALocalGitEndsWhenCrewIsKilled(t *testing.T) {
	pipe := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	crew := exec.Command(os.Args[0])
	crew.Env = append(os.Environ(), "CREW_TEST_HUNG_GIT="+pipe)
	if err := crew.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { crew.Process.Kill() })

	// The pipe opens only once git reads it. Then git waits for what this end doesn't give.
	var toGit *os.File
	waitUntil(t, "git read the pipe", func() bool {
		var err error
		toGit, err = os.OpenFile(pipe, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		return err == nil
	})
	defer toGit.Close()
	crew.Process.Kill()
	crew.Wait()

	waitUntil(t, "the killed crew's git ended", func() bool {
		_, err := toGit.WriteString("x")
		return errors.Is(err, syscall.EPIPE) // nothing reads the pipe any more
	})
}
