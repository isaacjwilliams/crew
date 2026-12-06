package proc

import (
	"syscall"
	"time"
)

// A Group holds every process a command starts, so crew can end them all at
// once, whatever they do: run in the background, start a session of their own,
// or leave the directory. Any process can find a group again from its Name and
// Dir alone, after the one that started it has exited.
//
// group_linux.go and group_darwin.go each define its methods:
//
//   - Command(name, args...) is an *exec.Cmd that runs name in the group,
//     working in Dir.
//   - Running() lists the group's processes still running.
//   - End(grace) sends them TERM, then KILL to any still running after grace,
//     and returns those still running after that.
type Group struct {
	Name string // unique on this machine, such as crew-call-<task>-<call>
	Dir  string // the directory its command works in: the task's worktree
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
	pgids := map[int]bool{}
	for pid, p := range procs {
		if !mine[pid] && p.call == name && p.pgid > 0 {
			pgids[p.pgid] = true
		}
	}
	for pid := range mine {
		delete(pgids, procs[pid].pgid)
	}
	return pick(procs, mine, func(p process) bool {
		return p.call == name || pgids[p.pgid] || dir != "" && p.worksIn(dir)
	})
}

// end sends TERM to the processes running lists, then KILL to those it still
// lists after grace, and returns those it lists a second after that. It lists
// them afresh each time, so a process started after the TERM gets the KILL. When
// signal fails and something still runs, end returns what runs and why.
func end(running func() ([]int, error), signal func([]int, syscall.Signal) error, grace time.Duration) ([]int, error) {
	left, err := running()
	for _, step := range []struct {
		sig  syscall.Signal
		wait time.Duration
	}{{syscall.SIGTERM, grace}, {syscall.SIGKILL, time.Second}} {
		if err != nil || len(left) == 0 {
			return left, err
		}
		if serr := signal(left, step.sig); serr != nil {
			if left, err = running(); err == nil && len(left) > 0 {
				err = serr
			}
			return left, err
		}
		left, err = waitFor(running, step.wait)
	}
	return left, err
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
func signalEach(pids []int, sig syscall.Signal) error {
	for _, pid := range pids {
		syscall.Kill(pid, sig)
	}
	return nil
}
