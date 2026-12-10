package proc

import (
	"fmt"
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

// processes lists this machine's processes from /proc, for WorkingIn.
func processes() (map[int]process, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	procs := map[int]process{}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		if p, ok := parseProcStat(string(stat)); ok {
			p.cwd, _ = os.Readlink("/proc/" + e.Name() + "/cwd")
			procs[pid] = p
		}
	}
	return procs, nil
}

// family lists the processes with their parents, for Tree. On Linux that's
// processes: /proc is cheap to read in full, where a Mac's full listing is slow.
func family() (map[int]process, error) { return processes() }

// stillRunning is which of pids haven't exited. One that has exited has no cwd,
// even before its parent reaps it.
func stillRunning(pids []int) []int {
	var left []int
	for _, pid := range pids {
		if _, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid)); err == nil {
			left = append(left, pid)
		}
	}
	return left
}

// AwaitExit returns once pid, a child of this process, has exited. It leaves
// pid for its parent to wait for, so till then no other process can take it.
func AwaitExit(pid int) error {
	const pPID = 1     // waitid's P_PID: wait for the one process
	var info [128]byte // a siginfo_t, which nothing reads
	for {
		_, _, errno := syscall.Syscall6(syscall.SYS_WAITID, pPID, uintptr(pid),
			uintptr(unsafe.Pointer(&info)), syscall.WEXITED|syscall.WNOWAIT, 0, 0)
		switch errno {
		case 0:
			return nil
		case syscall.EINTR:
			continue
		default:
			return errno
		}
	}
}
