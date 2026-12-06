package proc

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// A Mac has no cgroups, so its group is what three looks find (inGroup): the
// marker in a process's environment, the process group the command starts in,
// and the directory it works in. None of them finds a process that clears its
// environment, starts a session of its own and leaves the directory, nor work
// handed to a daemon.

// Command runs name in the group: in a session and process group of its own,
// working in Dir, with the group's name in its environment as CREW_CALL, which
// every process it starts inherits. A caller that adds to the environment
// appends to cmd.Env, so the marker stays.
func (g Group) Command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Dir = g.Dir
	cmd.Env = append(os.Environ(), marker+"="+g.Name)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}

// members is which of procs the three looks find (inGroup).
func (g Group) members(procs map[int]process, self int) ([]int, error) {
	// ps and lsof give a directory with its links resolved: /private/var, not
	// /var. A directory that has gone has nothing working in it.
	dir, err := filepath.EvalSymlinks(g.Dir)
	if err != nil {
		dir = ""
	}
	return inGroup(procs, self, g.Name, dir), nil
}
