package proc

import (
	"os"
	"path/filepath"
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
//     and the processes that started it, from procs, a listing of the machine's
//     processes.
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
	return end(g.Running, signalEach, grace)
}

// realDir is Dir with its links resolved, as ps and lsof give a directory on a
// Mac: /private/var, not /var. It's "" once Dir has gone, since nothing works in
// a directory that has gone.
func (g Group) realDir() string {
	dir, err := filepath.EvalSymlinks(g.Dir)
	if err != nil {
		return ""
	}
	return dir
}

// marker is the environment variable that names a process's group on a Mac,
// which has no cgroups: every process a group's command starts inherits it,
// unless it clears its environment.
const marker = "CREW_CALL"

// inGroup is which of procs a Mac counts as the group's: those with the group's
// marker, those in a process group with one of them, and the background
// processes working in dir (when it isn't "") or below it. This process (self)
// and the processes that started it are never in the group, even when crew runs
// inside a call, and neither are their process groups.
func inGroup(procs map[int]process, self int, name, dir string) []int {
	mine := lineage(procs, self)
	// crew may run inside the call it ends, in the call's process group, so
	// the process groups of crew and its starters are never the group's.
	myPgids := map[int]bool{}
	for pid := range mine {
		myPgids[procs[pid].pgid] = true
	}
	markedPgids := map[int]bool{}
	for pid, p := range procs {
		if !mine[pid] && p.call == name && p.pgid > 0 && !myPgids[p.pgid] {
			markedPgids[p.pgid] = true
		}
	}
	return pick(procs, mine, func(p process) bool {
		return p.call == name || markedPgids[p.pgid] || dir != "" && p.worksIn(dir)
	})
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
		if !mine[pid] && !procs[pid].zombie {
			members = append(members, pid)
		}
	}
	sort.Ints(members)
	return members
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

// end sends TERM to the processes running lists, then KILL to those it still
// lists after grace, and returns those it lists a second after that. It lists
// them afresh each time, so a process started after the TERM gets the KILL.
// When running fails, end returns its error.
func end(running func() ([]int, error), signal func([]int, syscall.Signal), grace time.Duration) ([]int, error) {
	left, err := running()
	if err != nil || len(left) == 0 {
		return left, err
	}
	signal(left, syscall.SIGTERM)
	if left, err = waitFor(running, grace); err != nil || len(left) == 0 {
		return left, err
	}
	signal(left, syscall.SIGKILL)
	return waitFor(running, time.Second)
}

// waitFor waits up to d for running to list nothing, and returns what it lists
// last.
func waitFor(running func() ([]int, error), d time.Duration) ([]int, error) {
	deadline := time.Now().Add(d)
	for {
		left, err := running()
		if err != nil || len(left) == 0 || !time.Now().Before(deadline) {
			return left, err
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// signalEach sends sig to each of pids. One that has exited since it was listed
// is no error: it's what ending it was for.
func signalEach(pids []int, sig syscall.Signal) {
	for _, pid := range pids {
		syscall.Kill(pid, sig)
	}
}
