package proc

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// On Linux a group is a systemd scope of the user's, named for the group. A
// scope's cgroup holds every process started in it, whatever that process
// does, and a process that isn't the scope's can't leave it.

// Command runs name in the group's scope, working in Dir. systemd-run makes
// the scope and then becomes name, so the command's pid and pipes are name's
// own, and it passes args on as they are, with no $ expanded. systemd-run
// needs XDG_RUNTIME_DIR and DBUS_SESSION_BUS_ADDRESS from the environment, to
// reach the user's systemd. The scope goes once its last process exits.
func (g Group) Command(name string, args ...string) *exec.Cmd {
	scope := []string{"--user", "--scope", "--unit", g.unit(), "--collect", "--quiet", "--expand-environment=no", "--", name}
	cmd := exec.Command("systemd-run", append(scope, args...)...)
	cmd.Dir = g.Dir
	return cmd
}

// members is which of the processes in the group's scope are the group's
// (inScope): none once the scope has gone.
func (g Group) members(procs map[int]process, self int) ([]int, error) {
	pids, err := g.scopeProcs()
	if err != nil {
		return nil, err
	}
	return inScope(procs, self, pids), nil
}

// scopeProcs lists the processes in the group's scope, from its cgroup's
// cgroup.procs: none once the scope has gone.
func (g Group) scopeProcs() ([]int, error) {
	cgroup, err := g.controlGroup()
	if err != nil || cgroup == "" {
		return nil, err
	}
	procs, err := os.ReadFile("/sys/fs/cgroup" + cgroup + "/cgroup.procs")
	if errors.Is(err, fs.ErrNotExist) {
		// The scope may have gone since systemd named its cgroup. If it's still
		// there, its cgroup isn't where cgroup v2 keeps it, and its processes
		// can't be listed.
		if again, errAgain := g.controlGroup(); errAgain != nil || again != "" {
			return nil, errors.Join(err, errAgain)
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var pids []int
	for _, line := range strings.Fields(string(procs)) {
		if pid, err := strconv.Atoi(line); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

// controlGroup is the path of the scope's cgroup under /sys/fs/cgroup, or ""
// when the scope has gone.
func (g Group) controlGroup() (string, error) {
	return systemctl("show", "--property", "ControlGroup", "--value", g.unit())
}

func (g Group) unit() string {
	return g.Name + ".scope"
}

// systemctl runs systemctl --user with args, and returns what it printed, or
// what it said on stderr when it failed.
func systemctl(args ...string) (string, error) {
	var stderr bytes.Buffer
	cmd := exec.Command("systemctl", append([]string{"--user"}, args...)...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("systemctl --user %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}
