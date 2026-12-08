package proc

import (
	"errors"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// A Group holds every process a command starts, so crew can end them all at
// once, whatever they do: run in the background, start a session of their own,
// or leave the directory. Any process can find a group again from its Name and
// Dir alone, after the one that started it has exited.
//
// group_linux.go and group_darwin.go each define how a group is made and found:
//
//   - Command(name, args...) is an *exec.Cmd that runs name in the group,
//     working in Dir.
//   - members(procs, self) is which processes are the group's, other than self
//     and the processes that started it, given procs, a listing of the
//     machine's processes.
type Group struct {
	Name string // unique on this machine, such as crew-call-<task>-<call>
	Dir  string // the directory its command works in: the task's worktree
}

// Running lists the group's processes still running. This process and the
// processes that started it are never among them, even when they run inside
// the group. When the processes can't be listed, Running returns an error, never
// an empty list.
func (g Group) Running() ([]int, error) {
	procs, err := processes()
	if err != nil {
		return nil, err
	}
	return g.members(procs, os.Getpid())
}

// End sends TERM to the group's processes, then KILL to those still running
// after grace, and returns those still running after that: almost always none.
func (g Group) End(grace time.Duration) ([]int, error) {
	return thisMachine.end(g.Running, grace)
}

// marker is the environment variable that names a process's group on a Mac,
// which has no cgroups: every process a group's command starts inherits it,
// unless it clears its environment.
const marker = "CREW_CALL"

// end sends TERM to the processes running lists, then KILL to those still
// running after grace, and returns those still running a second after that.
// running is asked afresh each time, so a process started after the TERM gets
// the KILL. When running fails, end returns its error.
func (m machine) end(running func() ([]int, error), grace time.Duration) ([]int, error) {
	left, err := running()
	if err != nil || len(left) == 0 {
		return left, err
	}
	// The group is listed afresh, not narrowed to what the last look found.
	relist := func([]int) ([]int, error) { return running() }
	m.signal(left, syscall.SIGTERM)
	if left, err = waitFor(relist, left, grace); err != nil || len(left) == 0 {
		return left, err
	}
	m.signal(left, syscall.SIGKILL)
	return waitFor(relist, left, time.Second)
}

// inScope is which of pids, the processes in a Linux group's scope, are the
// group's: all of them but this process (self), the processes that started it,
// and zombies. procs lists the machine's processes a moment before the scope
// was read, so a process in the scope that procs doesn't list has just started,
// and is the group's.
func inScope(procs map[int]process, self int, pids []int) []int {
	mine := lineage(procs, self)
	var members []int
	for _, pid := range pids {
		// A pid procs doesn't list reads as no zombie, so it's kept.
		if !mine[pid] && !procs[pid].zombie {
			members = append(members, pid)
		}
	}
	sort.Ints(members)
	return members
}

// readScope lists the processes in a Linux group's scope, from cgroup.procs in
// the cgroup controlGroup names under root: none when it names none, since the
// scope has gone. When that cgroup.procs is missing, the scope may have gone
// since controlGroup named it, and then it has no processes. If controlGroup
// still names it, the cgroup isn't where cgroup v2 keeps it, and its processes
// can't be listed.
func readScope(root string, controlGroup func() (string, error)) ([]int, error) {
	cgroup, err := controlGroup()
	if err != nil || cgroup == "" {
		return nil, err
	}
	procs, err := os.ReadFile(root + cgroup + "/cgroup.procs")
	if errors.Is(err, fs.ErrNotExist) {
		if still, errAgain := controlGroup(); errAgain != nil || still == "" {
			return nil, errAgain // the scope has gone, or systemd can't say
		}
	}
	if err != nil {
		return nil, err
	}
	return parseCgroupProcs(string(procs)), nil
}

// parseCgroupProcs reads a cgroup's cgroup.procs: a pid a line.
func parseCgroupProcs(procs string) []int {
	var pids []int
	for _, line := range strings.Fields(procs) {
		if pid, err := strconv.Atoi(line); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}
