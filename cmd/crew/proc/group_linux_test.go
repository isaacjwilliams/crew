package proc

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// requireGroups skips a test on real groups where the user's systemd can't be
// reached, as on a CI runner with no user session, or is older than 254, which
// Command needs for --expand-environment. It runs systemd-run itself rather
// than Command, so a broken Command fails the tests instead of skipping them.
// Where a login would have said where the user's systemd is and nothing has,
// it looks where a login puts it.
func requireGroups(t *testing.T) {
	t.Helper()
	probe := exec.Command("systemd-run", "--user", "--scope", "--collect", "--quiet", "--expand-environment=no", "--", "true")
	if os.Getenv("XDG_RUNTIME_DIR") == "" && os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		probe.Env = append(os.Environ(), fmt.Sprintf("XDG_RUNTIME_DIR=/run/user/%d", os.Getuid()))
	}
	if out, err := probe.CombinedOutput(); err != nil {
		t.Skipf("the user's systemd can't be reached, or is older than 254: %v: %s", err, out)
	}
}

// withTerminal runs name with a terminal of its own, through script.
func withTerminal(name string, args ...string) *exec.Cmd {
	words := []string{quote(name)}
	for _, arg := range args {
		words = append(words, quote(arg))
	}
	return exec.Command("script", "-qfec", strings.Join(words, " "), "/dev/null")
}

// A group gives systemd-run and systemctl XDG_RUNTIME_DIR where a login puts
// it only when crew's environment has neither of the ways they find the
// user's systemd by. With either, it leaves the environment as it is.
func TestUserSystemdGivesARuntimeDirOnlyWithNoWayToTheUsersSystemd(t *testing.T) {
	runtimeDir := fmt.Sprintf("XDG_RUNTIME_DIR=/run/user/%d", os.Getuid())
	for _, c := range []struct {
		name, xdg, dbus string
		gives           bool
	}{
		{"neither", "", "", true},
		{"XDG_RUNTIME_DIR alone", "/run/elsewhere", "", false},
		{"DBUS_SESSION_BUS_ADDRESS alone", "", "unix:path=/run/elsewhere/bus", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			for name, value := range map[string]string{"XDG_RUNTIME_DIR": c.xdg, "DBUS_SESSION_BUS_ADDRESS": c.dbus} {
				t.Setenv(name, value)
				if value == "" {
					os.Unsetenv(name)
				}
			}
			env := userSystemd()
			if gives := slices.Contains(env, runtimeDir); gives != c.gives {
				t.Errorf("userSystemd gives %s: %v, want %v", runtimeDir, gives, c.gives)
			}
			if added := len(env) - len(os.Environ()); added != 0 && !c.gives {
				t.Errorf("userSystemd added %d variables, want none", added)
			}
		})
	}
}

// With the user's systemd out of reach, a group can't be listed, and Running
// and End say so rather than report nothing running.
func TestGroupUnreachableIsAnError(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent")
	g := Group{Name: groupName("unreachable"), Dir: t.TempDir()}
	if running, err := g.Running(); err == nil {
		t.Errorf("Running = %v with no error", running)
	}
	if left, _, err := g.End(0); err == nil {
		t.Errorf("End = %v with no error", left)
	}
}
