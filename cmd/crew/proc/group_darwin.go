package proc

import (
	"os"
	"os/exec"
	"syscall"
)

// A Mac has no cgroups, so its group is what three looks find (inGroup): the
// marker in a process's environment, the process groups of the processes that
// carry it, and the directory the command works in. They miss:
//
//   - a process that clears its environment, starts a session of its own and
//     leaves the directory;
//   - one that clears its environment and leaves the directory, when no process
//     that carries the marker is left in its process group as Running or End
//     begins: a look learns of a process group only from a marked process in
//     it, and only an End keeps what its looks learned;
//   - work handed to a daemon.
//
// The directory look also finds what the command didn't start: every
// background process working in the directory is the group's, another group's
// in the same directory included. A group with a SharedDir does without it.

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

// members lists what the three looks find (inGroup), carrying the group's
// process groups from each look to the next.
func (g Group) members() func() ([]int, error) {
	var pgids map[int]bool
	return func() ([]int, error) {
		procs, err := processes()
		if err != nil {
			return nil, err
		}
		var pids []int
		pids, pgids = inGroup(procs, os.Getpid(), g.Name, g.ownDir(), pgids)
		return pids, nil
	}
}
