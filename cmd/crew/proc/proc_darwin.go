package proc

import (
	"errors"
	"os/exec"
	"slices"
	"syscall"
	_ "unsafe" // for go:linkname
)

// The tools are named by their full paths: a launchd job's PATH may lack /usr/sbin.

// processes lists this machine's processes with ps, their working directories
// with lsof, for WorkingIn, and their groups from their environments.
func processes() (map[int]process, error) {
	procs, err := ps()
	if err != nil {
		return nil, err
	}
	// lsof exits 1 when it couldn't look at every process, another user's say, and
	// still lists the rest.
	out, err := outputWithin(exec.Command("/usr/sbin/lsof", "-nP", "-a", "-d", "cwd", "-F", "pn"), lookLimit)
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return nil, err
	}
	addLsofCwds(procs, string(out))
	argmax, err := syscall.SysctlUint32("kern.argmax")
	if err != nil {
		return nil, err
	}
	addCalls(procs, procargs(make([]byte, argmax)))
	return procs, nil
}

// stillRunning is which of pids haven't exited: ps still lists them, and not as
// zombies. When ps fails, they all count as running.
func stillRunning(pids []int) []int {
	procs, err := ps()
	if err != nil {
		return pids
	}
	var left []int
	for _, pid := range pids {
		if p, ok := procs[pid]; ok && !p.zombie {
			left = append(left, pid)
		}
	}
	return left
}

// ps lists the processes, without their working directories or groups.
func ps() (map[int]process, error) {
	cmd := exec.Command("/bin/ps", "-A", "-o", "pid=,ppid=,pgid=,tty=,stat=")
	out, err := outputWithin(cmd, lookLimit)
	if err != nil {
		return nil, err
	}
	procs := parsePs(string(out))
	// ps lists itself, and has exited by now. Started by a process in a group,
	// it would be in that process group, and count as the group's.
	delete(procs, cmd.Process.Pid)
	return procs, nil
}

// WithEnv is the processes that have entry, a NAME=value, in their environment.
// One it can't read, another user's say, is left out.
func WithEnv(entry string) ([]int, error) {
	procs, err := ps()
	if err != nil {
		return nil, err
	}
	argmax, err := syscall.SysctlUint32("kern.argmax")
	if err != nil {
		return nil, err
	}
	read := procargs(make([]byte, argmax))
	var pids []int
	for pid := range procs {
		if args, err := read(pid); err == nil && slices.Contains(environment(args), entry) {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

// procargs reads a process's kern.procargs2 (environment says what it holds) into
// buf, which must hold kern.argmax bytes.
func procargs(buf []byte) func(pid int) ([]byte, error) {
	return func(pid int) ([]byte, error) {
		const ctlKern, kernProcargs2 = 1, 49 // from <sys/sysctl.h>
		size := uintptr(len(buf))
		if err := sysctl([]int32{ctlKern, kernProcargs2, int32(pid)}, &buf[0], &size, nil, 0); err != nil {
			return nil, err
		}
		return buf[:size], nil
	}
}

// sysctl is the standard library's, which reads a sysctl named by numbers, as
// kern.procargs2 for a process is. Go doesn't export it, but keeps its
// signature for golang.org/x/net, which links to it the same way
// (syscall/linkname_bsd.go). golang.org/x/sys exports one, but crew takes no
// modules but Charm's.
//
//go:linkname sysctl syscall.sysctl
//go:noescape
func sysctl(mib []int32, old *byte, oldlen *uintptr, new *byte, newlen uintptr) error
