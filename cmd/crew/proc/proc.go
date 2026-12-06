// Package proc finds and ends the processes crew's sessions leave running. It
// says nothing itself: it returns what it found, and its caller reports it.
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

// process is what this package needs to know about one. processes() lists
// them: proc_linux.go from /proc, proc_darwin.go from ps and lsof, both with the
// parsers below.
type process struct {
	ppid     int
	cwd      string // its working directory, or "" when it can't be read
	terminal bool   // it has a controlling terminal
	zombie   bool   // it has exited, and waits for its parent to reap it
}

// WorkingIn lists, for each of dirs, the background processes working in it or
// below it, such as a dev server a worker started in a background shell:
// stopping the worker leaves those running. It lists the machine's processes
// once, for all the directories, and leaves out a directory that doesn't exist.
// The map is keyed by the directory as passed.
func WorkingIn(dirs ...string) (map[string][]int, error) {
	procs, err := processes()
	if err != nil {
		return nil, err
	}
	in := map[string][]int{}
	for _, dir := range dirs {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			continue
		}
		if pids := processesToStop(procs, os.Getpid(), real); len(pids) > 0 {
			in[dir] = pids
		}
	}
	return in, nil
}

// Term sends pids TERM and waits up to grace for them to exit. It returns those
// that ignored it.
func Term(pids []int, grace time.Duration) []int {
	signal(pids, syscall.SIGTERM)
	return waitFor(pids, grace)
}

// Kill sends pids KILL and returns those still running a second later, which
// is almost always none.
func Kill(pids []int) []int {
	signal(pids, syscall.SIGKILL)
	return waitFor(pids, time.Second)
}

// waitFor waits up to d for pids to exit, and returns those still running.
func waitFor(pids []int, d time.Duration) []int {
	left := stillRunning(pids)
	for deadline := time.Now().Add(d); len(left) > 0 && time.Now().Before(deadline); {
		time.Sleep(250 * time.Millisecond)
		left = stillRunning(left)
	}
	return left
}

// signal sends sig to each of pids. One that has exited since it was listed is
// no error: it's what stopping it was for.
func signal(pids []int, sig syscall.Signal) {
	for _, pid := range pids {
		syscall.Kill(pid, sig)
	}
}

// processesToStop is which of procs WorkingIn lists: those working in dir or
// below it. A process with a terminal is the user's, such as their shell in a
// worktree, so it's left alone, and so are this process (self) and the
// processes that started it.
func processesToStop(procs map[int]process, self int, dir string) []int {
	mine := map[int]bool{}
	for pid := self; pid > 0 && !mine[pid]; pid = procs[pid].ppid {
		mine[pid] = true
	}
	var pids []int
	for pid, p := range procs {
		if !mine[pid] && !p.terminal && !p.zombie && p.cwd != "" && under(p.cwd, dir) {
			pids = append(pids, pid)
		}
	}
	sort.Ints(pids)
	return pids
}

// under reports whether path is root or inside it. Both must be canonical.
func under(path, root string) bool {
	return path == root || strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/")
}

// parseProcStat reads a Linux /proc/<pid>/stat. The 2nd field, the command
// name, is in parentheses and may hold spaces, so the fields are counted from
// its end: the state (Z for a zombie), the parent, the process group, the
// session, and the terminal (0 for none).
func parseProcStat(stat string) (process, bool) {
	i := strings.LastIndex(stat, ") ")
	if i < 0 {
		return process{}, false
	}
	f := strings.Fields(stat[i+2:])
	if len(f) < 5 {
		return process{}, false
	}
	ppid, err := strconv.Atoi(f[1])
	if err != nil {
		return process{}, false
	}
	return process{ppid: ppid, terminal: f[4] != "0", zombie: f[0] == "Z"}, true
}

// parsePs reads `ps -A -o pid=,ppid=,tty=,stat=` on macOS: one process a line,
// its terminal ?? when it has none, and its state starting with Z when it's a
// zombie.
func parsePs(out string) map[int]process {
	procs := map[int]process{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 4 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil {
			continue
		}
		procs[pid] = process{ppid: ppid, terminal: f[2] != "??", zombie: strings.HasPrefix(f[3], "Z")}
	}
	return procs
}

// addLsofCwds reads `lsof -a -d cwd -F pn` into procs: a line p<pid> starts a
// process, and n<path> names its working directory. lsof writes other fields
// too (f, the descriptor, always), which are skipped. A process ps didn't list
// has started since, and is skipped too.
func addLsofCwds(procs map[int]process, out string) {
	pid := 0
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			pid, _ = strconv.Atoi(line[1:])
		case 'n':
			if p, ok := procs[pid]; ok {
				p.cwd = line[1:]
				procs[pid] = p
			}
		}
	}
}
