package proc

import (
	"os/exec"
	"testing"
)

// requireGroups does nothing on a Mac, whose groups need no service.
func requireGroups(*testing.T) {}

// withTerminal runs name with a terminal of its own, through script.
func withTerminal(name string, args ...string) *exec.Cmd {
	return exec.Command("script", append([]string{"-q", "/dev/null", name}, args...)...)
}
