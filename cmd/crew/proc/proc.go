// Package proc finds and ends processes: those left working in a directory,
// those a process started (Tree), and every process a command run in a Group
// starts. It also waits for a child to exit without reaping it (AwaitExit).
// It says nothing itself:
// it returns what it found, and its caller reports it.
package proc

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// process is what this package needs to know about one. processes() lists
// them: proc_linux.go from /proc, proc_darwin.go from ps, lsof and
// kern.procargs2, both with the parsers below.
type process struct {
	ppid     int
	pgid     int    // its process group, on a Mac
	cwd      string // its working directory, or "" when it can't be read
	call     string // its group's marker, on a Mac, or ""
	terminal bool   // it has a controlling terminal
	zombie   bool   // it has exited, and waits for its parent to reap it
}

// worksIn reports whether p is a background process working in dir or below
// it. A process with a terminal is the user's, such as their shell in a
// worktree.
func (p process) worksIn(dir string) bool {
	return !p.terminal && p.cwd != "" && under(p.cwd, dir)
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

// Tree lists pids and every process each started that still runs, theirs too,
// down the line: pids first, then each process before the ones it started. A
// pid that has exited isn't listed. A process whose parent exited first has
// been handed to another, so Tree finds it only while that parent runs.
func Tree(pids ...int) ([]int, error) {
	procs, err := family()
	if err != nil {
		return nil, err
	}
	return tree(procs, pids...), nil
}

// tree is Tree's list, read from procs.
func tree(procs map[int]process, roots ...int) []int {
	children := map[int][]int{}
	for pid, p := range procs {
		children[p.ppid] = append(children[p.ppid], pid)
	}
	var pids []int
	for next := slices.Clone(roots); len(next) > 0; next = next[1:] {
		pid := next[0]
		if p, ok := procs[pid]; !ok || p.zombie || slices.Contains(pids, pid) {
			continue
		}
		pids = append(pids, pid)
		kids := children[pid]
		sort.Ints(kids)
		next = append(next, kids...)
	}
	return pids
}

// Term sends pids TERM and waits up to grace for them to exit. It returns those
// that ignored it.
func Term(pids []int, grace time.Duration) []int {
	return thisMachine.signalAndWait(pids, syscall.SIGTERM, grace)
}

// Kill sends pids KILL and returns those still running a second later, which
// is almost always none.
func Kill(pids []int) []int {
	return thisMachine.signalAndWait(pids, syscall.SIGKILL, time.Second)
}

// machine is what ending processes needs of the system: to send them a
// signal, and to say which of them still run. Tests stand in for it.
type machine struct {
	signal func(pids []int, sig syscall.Signal)
	alive  func(pids []int) []int
}

// thisMachine signals and looks at the real processes.
var thisMachine = machine{signal: signalEach, alive: stillRunning}

// signalAndWait sends pids sig, waits up to d for them to exit, and returns
// those still running.
func (m machine) signalAndWait(pids []int, sig syscall.Signal, d time.Duration) []int {
	m.signal(pids, sig)
	// Each look is narrowed to what the last found. alive can't fail, so
	// neither can the wait.
	left, _ := waitFor(func(last []int) ([]int, error) { return m.alive(last), nil }, pids, d)
	return left
}

// waitFor waits up to d for list to name nothing, and returns what it names
// last. Each time, list is given what it named the time before: from, at first.
// Looking only at those, as Term and Kill do, never looks again at a pid that
// has exited, which another process may have taken. A group lists itself
// afresh instead, so a process started since the last look is found.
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

// signalEach sends sig to each of pids. One that has exited since it was listed
// is no error: it's what ending it was for.
func signalEach(pids []int, sig syscall.Signal) {
	for _, pid := range pids {
		syscall.Kill(pid, sig)
	}
}

// processesToStop is which of procs WorkingIn lists: the background processes
// working in dir or below it, other than this process (self) and the processes
// that started it.
func processesToStop(procs map[int]process, self int, dir string) []int {
	return pick(procs, lineage(procs, self), func(p process) bool { return p.worksIn(dir) })
}

// lineage is self and the processes that started it.
func lineage(procs map[int]process, self int) map[int]bool {
	mine := map[int]bool{}
	for pid := self; pid > 0 && !mine[pid]; pid = procs[pid].ppid {
		mine[pid] = true
	}
	return mine
}

// pick is which of procs, in order, are neither mine nor zombies, and are
// wanted.
func pick(procs map[int]process, mine map[int]bool, wanted func(process) bool) []int {
	var pids []int
	for pid, p := range procs {
		if !mine[pid] && !p.zombie && wanted(p) {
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

// parsePs reads `ps -A -o pid=,ppid=,pgid=,tty=,stat=` on macOS, a line for
// each process: its terminal ?? when it has none, its state starting with Z
// when it's a zombie.
func parsePs(out string) map[int]process {
	procs := map[int]process{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 5 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		pgid, err3 := strconv.Atoi(f[2])
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		procs[pid] = process{ppid: ppid, pgid: pgid, terminal: f[3] != "??", zombie: strings.HasPrefix(f[4], "Z")}
	}
	return procs
}

// addCalls reads into procs each process's group, from the marker in its
// environment. procargs gives a process's arguments and environment as a Mac
// keeps them (callIn). A process it can't read, another user's or one that
// has exited, has no group.
func addCalls(procs map[int]process, procargs func(pid int) ([]byte, error)) {
	for pid, p := range procs {
		if args, err := procargs(pid); err == nil {
			p.call = callIn(args)
			procs[pid] = p
		}
	}
}

// callIn is the group that the marker in a process's environment names, or
// "". procargs is the process's kern.procargs2 on a Mac: its number of
// arguments, as a 32-bit int, then its executable's path, padded with NULs,
// then its arguments, then the entries of its environment and some strings
// the system adds (executable_path=…), each ending in a NUL. So the marker
// counts only as an entry of its own: never in an argument, nor inside another
// entry's value.
func callIn(procargs []byte) string {
	if len(procargs) < 4 {
		return ""
	}
	argc := int(binary.NativeEndian.Uint32(procargs))
	_, rest, ok := strings.Cut(string(procargs[4:]), "\x00")
	if !ok {
		return ""
	}
	words := strings.Split(strings.TrimLeft(rest, "\x00"), "\x00")
	if argc > len(words) {
		return ""
	}
	for _, entry := range words[argc:] {
		if call, ok := strings.CutPrefix(entry, marker+"="); ok {
			return call
		}
	}
	return ""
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
