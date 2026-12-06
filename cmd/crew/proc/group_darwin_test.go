package proc

import (
	"errors"
	"os/exec"
	"testing"
)

// requireGroups skips a test on real groups: a Mac has none yet.
func requireGroups(t *testing.T) {
	t.Helper()
	t.Skip(errNoGroups)
}

// withTerminal runs name with a terminal of its own, through script.
func withTerminal(name string, args ...string) *exec.Cmd {
	return exec.Command("script", append([]string{"-q", "/dev/null", name}, args...)...)
}

// A Mac has no groups yet: a group's command never starts, and Running and End
// say so rather than report nothing running.
func TestGroupRefusedOnAMac(t *testing.T) {
	g := Group{Name: groupName("mac"), Dir: t.TempDir()}
	if err := g.Command("true").Run(); !errors.Is(err, errNoGroups) {
		t.Errorf("running a group's command = %v, want %v", err, errNoGroups)
	}
	if running, err := g.Running(); !errors.Is(err, errNoGroups) {
		t.Errorf("Running = %v, %v; want %v", running, err, errNoGroups)
	}
	if left, err := g.End(0); !errors.Is(err, errNoGroups) {
		t.Errorf("End = %v, %v; want %v", left, err, errNoGroups)
	}
}
