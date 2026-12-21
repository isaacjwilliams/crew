package proc

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// On Linux a group is a systemd scope of the user's, named for the group. A
// scope's cgroup holds every process started in it, whatever that process
// does, unless it asks the user's systemd to run something in a unit of its
// own: systemd-run does, and so does a tmux built with systemd support.

// Command runs name in the group's scope, working in Dir. systemd-run makes
// the scope and then becomes name, so the command's pid and pipes are name's
// own, and it passes args on as they are, with no $ expanded: that takes
// systemd 254 or later, which knows --expand-environment. It reaches the
// user's systemd as systemctl does (userSystemd). The scope goes once its last
// process exits.
//
// When systemd-run can't make the scope (the user's systemd is out of reach,
// or a scope of that name is still there), the command still starts, but
// never runs name: it exits 1, with systemd-run's reason on its stderr.
func (g Group) Command(name string, args ...string) *exec.Cmd {
	flags := []string{"--user", "--scope", "--unit", g.unit(), "--collect", "--quiet", "--expand-environment=no", "--", name}
	cmd := exec.Command("systemd-run", append(flags, args...)...)
	cmd.Dir = g.Dir
	cmd.Env = userSystemd()
	return cmd
}

// members lists which of the processes in the group's scope are the group's
// (inScope): none once the scope has gone. A scope keeps every process it
// held, so each look stands on its own.
func (g Group) members() func() ([]int, error) {
	return func() ([]int, error) {
		procs, err := processes()
		if err != nil {
			return nil, err
		}
		pids, err := readScope("/sys/fs/cgroup", g.controlGroup)
		if err != nil {
			return nil, err
		}
		return inScope(procs, os.Getpid(), pids), nil
	}
}

// controlGroup is the path of the scope's cgroup under /sys/fs/cgroup, or ""
// when the scope has gone.
func (g Group) controlGroup() (string, error) {
	var stderr bytes.Buffer
	cmd := exec.Command("systemctl", "--user", "show", "--property", "ControlGroup", "--value", g.unit())
	cmd.Env = userSystemd()
	cmd.Stderr = &stderr
	out, err := outputWithin(cmd, lookLimit)
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s", strings.Join(cmd.Args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// userSystemd is this process's environment, with what systemd-run and
// systemctl need to reach the user's systemd when it lacks both of the ways
// they look for it, XDG_RUNTIME_DIR and DBUS_SESSION_BUS_ADDRESS, as it may
// under cron or a service: XDG_RUNTIME_DIR as a login sets it, /run/user/<uid>.
func userSystemd() []string {
	env := os.Environ()
	if os.Getenv("XDG_RUNTIME_DIR") == "" && os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		env = append(env, fmt.Sprintf("XDG_RUNTIME_DIR=/run/user/%d", os.Getuid()))
	}
	return env
}

// unit is systemd's name for the group's scope.
func (g Group) unit() string {
	return g.Name + ".scope"
}
