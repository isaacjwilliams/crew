package proc

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// A Group holds every process a command starts, so crew can end them all at
// once, whatever they do: run in the background, start a session of their own,
// or leave the directory. Any process can find a group again from its Name and
// Dir alone, after the one that started it has exited. What a group can miss,
// or hold besides, differs between the systems: see group_linux.go and
// group_darwin.go.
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
	return thisMachine.end(g.Running, grace)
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
// inside a call: then their process groups are the call's too, but they aren't.
func inGroup(procs map[int]process, self int, name, dir string) []int {
	markedPgids := map[int]bool{}
	for _, p := range procs {
		if p.call == name && p.pgid > 0 {
			markedPgids[p.pgid] = true
		}
	}
	return pick(procs, lineage(procs, self), func(p process) bool {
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
		again, errAgain := controlGroup()
		if errAgain != nil {
			return nil, errAgain
		}
		if again != "" {
			return nil, err
		}
		return nil, nil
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

// machine is what ending processes needs of the system: to send them a
// signal, and to say which of them still run. Tests stand in for it.
type machine struct {
	signal func(pids []int, sig syscall.Signal)
	alive  func(pids []int) []int
}

// thisMachine signals and looks at the real processes.
var thisMachine = machine{signal: signalEach, alive: stillRunning}

// end sends TERM to the processes running lists, then KILL to those still
// running after grace, and returns those still running a second after that.
// A process stays on the list until it exits, even once running no longer
// finds it: on a Mac, say, once the marked process it shared a process group
// with has exited. running is asked afresh each time too, so a process started
// after the TERM gets the KILL. When running fails, end returns its error.
func (m machine) end(running func() ([]int, error), grace time.Duration) ([]int, error) {
	left, err := running()
	if err != nil || len(left) == 0 {
		return left, err
	}
	stillTheGroups := func(last []int) ([]int, error) {
		now, err := running()
		if err != nil {
			return nil, err
		}
		return union(now, m.alive(last)), nil
	}
	m.signal(left, syscall.SIGTERM)
	if left, err = waitFor(stillTheGroups, left, grace); err != nil || len(left) == 0 {
		return left, err
	}
	m.signal(left, syscall.SIGKILL)
	return waitFor(stillTheGroups, left, time.Second)
}

// signalAndWait sends pids sig, waits up to d for them to exit, and returns
// those still running. A pid it has seen exit it never looks at again, since
// another process may have taken it.
func (m machine) signalAndWait(pids []int, sig syscall.Signal, d time.Duration) []int {
	m.signal(pids, sig)
	// alive can't fail, so neither can the wait.
	left, _ := waitFor(func(last []int) ([]int, error) { return m.alive(last), nil }, pids, d)
	return left
}

// waitFor waits up to d for list to name nothing, and returns what it names
// last. Each time, list is given what it named the time before: from, at first.
func waitFor(list func(last []int) ([]int, error), from []int, d time.Duration) ([]int, error) {
	deadline := time.Now().Add(d)
	left := from
	for {
		var err error
		if left, err = list(left); err != nil || len(left) == 0 || !time.Now().Before(deadline) {
			return left, err
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// union is the pids in a or b, in order, each once.
func union(a, b []int) []int {
	all := slices.Concat(a, b)
	slices.Sort(all)
	return slices.Compact(all)
}

// signalEach sends sig to each of pids. One that has exited since it was listed
// is no error: it's what ending it was for.
func signalEach(pids []int, sig syscall.Signal) {
	for _, pid := range pids {
		syscall.Kill(pid, sig)
	}
}
