package proc

import (
	"os/exec"
	"strings"
	"testing"
)

// requireGroups skips a test on real groups where a group's command can't
// run, as on a CI runner with no user session.
func requireGroups(t *testing.T) {
	t.Helper()
	probe := Group{Name: groupName("probe-" + t.Name()), Dir: t.TempDir()}
	if out, err := probe.Command("true").CombinedOutput(); err != nil {
		t.Skipf("a group's command can't run here: %v: %s", err, out)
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
