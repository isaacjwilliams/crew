package proc

import (
	"errors"
	"os/exec"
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
	out, err := exec.Command("/usr/sbin/lsof", "-nP", "-a", "-d", "cwd", "-F", "pn").Output()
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

// family lists the processes with their parents, for Tree: ps alone, without
// the slow looks at their directories and environments.
func family() (map[int]process, error) { return ps() }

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

// AwaitExit returns once pid, a child of this process, has exited. It leaves
// pid for its parent to wait for, so till then no other process can take it.
func AwaitExit(pid int) error {
	kq, err := syscall.Kqueue()
	if err != nil {
		return err
	}
	defer syscall.Close(kq)
	var exit syscall.Kevent_t
	syscall.SetKevent(&exit, pid, syscall.EVFILT_PROC, syscall.EV_ADD|syscall.EV_ONESHOT)
	exit.Fflags = syscall.NOTE_EXIT
	// Watched with no room for events, a pid that has exited already is an
	// error, ESRCH, rather than an event.
	if _, err := syscall.Kevent(kq, []syscall.Kevent_t{exit}, nil, nil); err == syscall.ESRCH {
		return nil
	} else if err != nil {
		return err
	}
	for {
		if _, err := syscall.Kevent(kq, nil, make([]syscall.Kevent_t, 1), nil); err != syscall.EINTR {
			return err
		}
	}
}

// ps lists the processes, without their working directories or groups.
func ps() (map[int]process, error) {
	cmd := exec.Command("/bin/ps", "-A", "-o", "pid=,ppid=,pgid=,tty=,stat=")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	procs := parsePs(string(out))
	// ps lists itself, and has exited by now. Started by a process in a group,
	// it would be in that process group, and count as the group's.
	delete(procs, cmd.Process.Pid)
	return procs, nil
}

// procargs reads a process's kern.procargs2 (callIn says what it holds) into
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
