package proc

import (
	"errors"
	"io/fs"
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
// Dir alone, after the one that started it has exited. What a group can miss,
// or hold besides, differs between the systems: see group_linux.go and
// group_darwin.go.
//
// group_linux.go and group_darwin.go each define how a group is made and found:
//
//   - Command(name, args...) is an *exec.Cmd that runs name in the group,
//     working in Dir.
//   - Contain(cmd) makes an *exec.Cmd, not yet started, run in the group,
//     keeping its own directory, and crew's terminal and process group.
//   - CheckGroups() says why commands can't run in groups here, if they can't.
//   - members() is a function that lists the group's processes, other than this
//     process and the processes that started it, each time it's called. On a
//     Mac each call builds on what the earlier ones found (inGroup), so Running
//     looks once with a new one, and End keeps one for all its looks.
type Group struct {
	Name string // unique on this machine, such as crew-call-<task>-<call>
	Dir  string // the directory its command works in: the task's worktree, or "" for none of its own
}

// Running lists the group's processes still running. This process and the
// processes that started it are never among them, even when they run inside
// the group. When the processes can't be listed, Running returns an error, never
// an empty list.
func (g Group) Running() ([]int, error) {
	running := g.members()
	return running()
}

// End sends TERM to the group's processes, then KILL to those still running
// after grace, and returns those still running after that: almost always none.
func (g Group) End(grace time.Duration) ([]int, error) {
	return thisMachine.end(g.members(), grace)
}

// end sends TERM to the processes running lists, then KILL to those still
// running after grace, and returns those still running a second after that.
// running is asked afresh each time, so a process started after the TERM gets
// the KILL. When running fails, end returns its error.
func (m machine) end(running func() ([]int, error), grace time.Duration) ([]int, error) {
	// The group is listed afresh, not narrowed to what the last look found.
	relist := func([]int) ([]int, error) { return running() }
	left, err := m.signalGroup(running, syscall.SIGTERM)
	if err != nil || len(left) == 0 {
		return left, err
	}
	if left, err = waitFor(relist, left, grace); err != nil || len(left) == 0 {
		return left, err
	}
	if left, err = m.signalGroup(running, syscall.SIGKILL); err != nil || len(left) == 0 {
		return left, err
	}
	return waitFor(relist, left, time.Second)
}

// signalGroup sends sig to the processes running lists, and returns them. A
// member that exits after it's listed may have its number taken by a process
// outside the group, so each is held first, the group is listed again, and
// only those it still lists get sig, through what holds them. On Linux that
// reaches the very process the group lists, or none.
func (m machine) signalGroup(running func() ([]int, error), sig syscall.Signal) ([]int, error) {
	listed, err := running()
	if err != nil || len(listed) == 0 {
		return listed, err
	}
	h := m.hold(listed)
	defer h.release()
	if listed, err = running(); err == nil {
		h.signal(listed, sig)
	}
	return listed, err
}

// The Mac's choices are here, not in group_darwin.go, so the tests run on Linux
// too.

// marker is the environment variable that names a process's group on a Mac,
// which has no cgroups: every process a group's command starts inherits it,
// unless it clears its environment.
const marker = "CREW_CALL"

// inGroup is which of procs a Mac counts as the group's: those with the group's
// marker, those in one of its process groups, and the background processes
// working in dir (when it isn't "") or below it. This process (self) and the
// processes that started it are never in the group, even when crew runs inside
// a call: then their process groups are the call's too, but they aren't.
//
// The group's process groups are those of its marked processes, and those of
// earlier, the ones the last look returned, that a process in procs is still
// in. So a process group stays the group's until its last process has exited.
// A process found only in dir never brings its process group in. Nor does a
// call Contain started in crew's own process group: that one is the call's only
// when crew runs inside the call. inGroup returns the group's process groups,
// for the next look.
func inGroup(procs map[int]process, self int, name, dir string, earlier map[int]bool) ([]int, map[int]bool) {
	mine := procs[self]
	// A call Contain started stays in crew's process group, which holds crew
	// and whatever runs beside it (the rest of a shell pipeline, say).
	crewsOwn := func(pgid int) bool { return pgid == mine.pgid && mine.call != name }
	pgids := map[int]bool{}
	for _, p := range procs {
		if p.pgid > 0 && (p.call == name || earlier[p.pgid]) && !crewsOwn(p.pgid) {
			pgids[p.pgid] = true
		}
	}
	return pick(procs, lineage(procs, self), func(p process) bool {
		return p.call == name || pgids[p.pgid] || dir != "" && p.worksIn(dir)
	}), pgids
}

// realDir is Dir with its links resolved, as ps and lsof give a directory on a
// Mac: /private/var, not /var. It's "" once Dir has gone, since nothing works in
// a directory that has gone, and for a group with no directory of its own.
func (g Group) realDir() string {
	if g.Dir == "" {
		return ""
	}
	dir, err := filepath.EvalSymlinks(g.Dir)
	if err != nil {
		return ""
	}
	return dir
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
