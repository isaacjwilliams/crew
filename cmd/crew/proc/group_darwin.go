package proc

import (
	"errors"
	"os/exec"
)

// A Mac has no groups yet. Its command never starts, and Running and End say
// so, rather than report nothing running.
var errNoGroups = errors.New("process groups aren't built for macOS yet")

// Command is name, working in Dir, that fails to start: its Start and Run
// return its Err, errNoGroups.
func (g Group) Command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Dir = g.Dir
	cmd.Err = errNoGroups
	return cmd
}

// members fails: a Mac can't tell a group's processes yet.
func (g Group) members(map[int]process, int) ([]int, error) {
	return nil, errNoGroups
}
