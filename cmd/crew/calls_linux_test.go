package main

import (
	"fmt"
	"os"
	"os/exec"
	"testing"
)

// groupTools are the commands crew runs a group with.
var groupTools = []string{"systemd-run", "systemctl"}

// requireGroups skips a test on real groups where the user's systemd can't be
// reached, as on a CI runner whose user has no systemd of their own. It runs
// systemd-run itself rather than a group's Command, so a broken Command fails
// the tests instead of skipping them. Where a login would have said where the
// user's systemd is and nothing has, it looks where a login puts it. It
// finds systemd-run on the PATH go test ran with, whatever t's holds.
func requireGroups(t *testing.T) {
	t.Helper()
	probe := exec.Command("/usr/bin/env", "systemd-run", "--user", "--scope", "--collect", "--quiet", "--expand-environment=no", "--", "true")
	probe.Env = append(os.Environ(), "PATH="+goTestPath)
	if os.Getenv("XDG_RUNTIME_DIR") == "" && os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		probe.Env = append(probe.Env, fmt.Sprintf("XDG_RUNTIME_DIR=/run/user/%d", os.Getuid()))
	}
	if out, err := probe.CombinedOutput(); err != nil {
		t.Skipf("the user's systemd can't be reached, or is older than 254: %v: %s", err, out)
	}
}
