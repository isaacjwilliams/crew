package proc

import (
	"os/exec"
	"strings"
	"testing"
)

// requireGroups skips a test on real groups where the user's systemd can't be
// reached, as on a CI runner with no user session, or is older than 254, which
// Command needs for --expand-environment. It runs systemd-run itself rather
// than Command, so a broken Command fails the tests instead of skipping them.
func requireGroups(t *testing.T) {
	t.Helper()
	if out, err := exec.Command("systemd-run", "--user", "--scope", "--collect", "--quiet", "--expand-environment=no", "--", "true").CombinedOutput(); err != nil {
		t.Skipf("the user's systemd can't be reached, or is older than 254: %v: %s", err, out)
	}
}

// withTerminal runs name with a terminal of its own, through script.
func withTerminal(name string, args ...string) *exec.Cmd {
	words := []string{quote(name)}
	for _, arg := range args {
		words = append(words, quote(arg))
	}
	return exec.Command("script", "-qfec", strings.Join(words, " "), "/dev/null")
}

// With the user's systemd out of reach, a group can't be listed, and Running
// and End say so rather than report nothing running.
func TestGroupUnreachableIsAnError(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent")
	g := Group{Name: groupName("unreachable"), Dir: t.TempDir()}
	if running, err := g.Running(); err == nil {
		t.Errorf("Running = %v with no error", running)
	}
	if left, err := g.End(0); err == nil {
		t.Errorf("End = %v with no error", left)
	}
}
