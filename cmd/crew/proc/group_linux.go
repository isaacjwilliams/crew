package proc

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// On Linux a group is a systemd scope of the user's, named for the group. A
// scope's cgroup holds every process started in it, whatever that process
// does, unless it asks the user's systemd to run something in a unit of its
// own: systemd-run does, and so does a tmux built with systemd support.

// Command runs name in the group's scope, working in Dir. systemd-run makes
// the scope and then becomes name, so the command's pid and pipes are name's
// own, and it passes args on as they are, with no $ expanded: that takes
// systemd 254 or later, which knows --expand-environment. systemd-run needs
// XDG_RUNTIME_DIR and DBUS_SESSION_BUS_ADDRESS from the environment, to reach
// the user's systemd. The scope goes once its last process exits.
//
// When systemd-run can't make the scope (the user's systemd is out of reach,
// or a scope of that name is still there), the command still starts, but
// never runs name: it exits 1, with systemd-run's reason on its stderr.
func (g Group) Command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Dir = g.Dir
	g.Contain(cmd)
	return cmd
}

// Contain makes cmd, not yet started, run in the group's scope, as Command
// does. It keeps cmd's terminal and process group: Ctrl-C reaches it as it
// reaches crew. systemd-run looks cmd's tool up itself.
func (g Group) Contain(cmd *exec.Cmd) {
	flags := []string{"--user", "--scope", "--unit", g.unit(), "--collect", "--quiet", "--expand-environment=no", "--"}
	args := append([]string{"systemd-run"}, append(flags, cmd.Args...)...)
	path, err := systemdRun()
	cmd.Path, cmd.Args, cmd.Err = path, args, err
}

// systemdRun and systemctl are where those tools are, each found on the first
// PATH crew looks in, so a later change to PATH doesn't take them away from
// groups CheckGroups said can be made.
var (
	systemdRun = foundOnce("systemd-run")
	systemctl  = foundOnce("systemctl")
)

func foundOnce(tool string) func() (string, error) {
	return sync.OnceValues(func() (string, error) { return exec.LookPath(tool) })
}

// CheckGroups says why commands can't run in groups here, or nil when they
// can: whether systemd-run can make a scope, and systemctl is there to find
// what's in it. It checks once.
func CheckGroups() error { return makesScopes() }

var makesScopes = sync.OnceValue(func() error {
	if _, err := systemctl(); err != nil {
		return fmt.Errorf("a group's processes can't be listed: %w", err)
	}
	cmd := exec.Command("true")
	Group{Name: "crew-check-" + rand.Text()}.Contain(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("systemd-run can't make a scope: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
})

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
	cmd.Path, cmd.Err = systemctl()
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
