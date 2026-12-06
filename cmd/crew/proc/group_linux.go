package proc

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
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
		// The scope may have gone since systemd named its cgroup, and then it has
		// no processes. If systemd still names one, the cgroup isn't where cgroup
		// v2 keeps it, and its processes can't be listed.
		again, errAgain := g.controlGroup()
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

// controlGroup is the path of the scope's cgroup under /sys/fs/cgroup, or ""
// when the scope has gone.
func (g Group) controlGroup() (string, error) {
	var stderr bytes.Buffer
	cmd := exec.Command("systemctl", "--user", "show", "--property", "ControlGroup", "--value", g.unit())
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s", strings.Join(cmd.Args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// unit is systemd's name for the group's scope.
func (g Group) unit() string {
	return g.Name + ".scope"
}
