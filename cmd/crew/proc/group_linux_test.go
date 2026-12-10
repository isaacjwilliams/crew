package proc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// requireGroups skips a test on real groups where the user's systemd can't be
// reached, as on a CI runner with no user session, or is older than 254, which
// Contain needs for --expand-environment. It runs systemd-run itself rather
// than through Contain, so a broken Contain fails the tests instead of
// skipping them.
func requireGroups(t *testing.T) {
	t.Helper()
	if out, err := exec.Command("systemd-run", "--user", "--scope", "--collect", "--quiet", "--expand-environment=no", "--", "true").CombinedOutput(); err != nil {
		t.Skipf("the user's systemd can't be reached, or is older than 254: %v: %s", err, out)
	}
}

// Where systemd-run makes a scope, CheckGroups says groups can be made. A
// call runs in no group when it says they can't, so this is what fails when
// Contain breaks, rather than every test of a call's group skipping.
func TestCheckGroupsFindsTheScopesSystemdRunMakes(t *testing.T) {
	requireGroups(t)
	if err := CheckGroups(); err != nil {
		t.Errorf("CheckGroups = %v, want nil", err)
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

// With the user's systemd out of reach, a group can't be listed, and Running
// and End say so rather than report nothing running.
func TestGroupUnreachableIsAnError(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent")
	g := Group{Name: groupName("unreachable"), Dir: t.TempDir()}
	if running, err := g.Running(); err == nil {
		t.Errorf("Running = %v with no error", running)
	}
	if left, err := g.End(0); err == nil {
		t.Errorf("End = %v with no error", left)
	}
}

// A group CheckGroups said can be made is still ended once PATH no longer
// finds systemd's tools, as when a test leaves only fakes on it.
func TestGroupEndsAfterPATHChanges(t *testing.T) {
	requireGroups(t)
	if err := CheckGroups(); err != nil {
		t.Fatal(err)
	}
	pidfile := filepath.Join(t.TempDir(), "pid")
	g := Group{Name: groupName("path"), Dir: t.TempDir()}
	cmd := g.Command("sh", "-c", `echo $$ > "$1"; exec sleep 300`, "sh", pidfile)
	if out, err := startLogged(cmd); err != nil {
		t.Fatalf("starting the group: %v: %s", err, out)
	}
	pid := readPid(t, pidfile)
	killAtCleanup(t, pid)

	path := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	left, err := g.End(time.Second)
	os.Setenv("PATH", path)
	if err != nil || len(left) > 0 {
		t.Fatalf("End left %v running: %v", left, err)
	}
	cmd.Wait()
	if stillRuns(pid) {
		t.Errorf("%d is still running after End: %s", pid, psLine(pid))
	}
}
