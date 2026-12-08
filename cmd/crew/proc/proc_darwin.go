package proc

import (
	"errors"
	"os/exec"
)

// The tools are named by their full paths: a launchd job's PATH may lack /usr/sbin.

// processes lists this machine's processes with ps, and their working
// directories with lsof, for WorkingIn.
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

// ps lists the processes, without their working directories: once with each
// command's environment, then with the commands alone, to tell the two apart
// (parsePs). -ww keeps a long environment whole.
func ps() (map[int]process, error) {
	cmd := exec.Command("/bin/ps", "-A", "-E", "-ww", "-o", "pid=,ppid=,pgid=,tty=,stat=,command=")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	commands, err := exec.Command("/bin/ps", "-A", "-ww", "-o", "pid=,command=").Output()
	if err != nil {
		return nil, err
	}
	procs := parsePs(string(out), string(commands))
	// ps lists itself, and has exited by now. Started by a process in a group,
	// it would carry the group's marker and count as the group's.
	delete(procs, cmd.Process.Pid)
	return procs, nil
}
