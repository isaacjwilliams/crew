package proc

import (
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
