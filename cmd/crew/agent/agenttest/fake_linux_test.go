package agenttest_test

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
)

// A reader may end a call's group as soon as the output shows the call's
// command, so the call reports a command only once the process that runs its
// commands is in the group. On Linux that process can't join a group whose
// name another scope still holds, so a call in that group never reports one.
func TestACallReportsNoCommandBeforeItsGroupHoldsIt(t *testing.T) {
	requireGroups(t)
	dir := t.TempDir()
	taken := group(dir)
	holder := taken.Command("sh", "-c", "echo up && exec sleep 30")
	out, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		taken.End(5 * time.Second)
		holder.Wait()
	})
	if !bufio.NewScanner(out).Scan() {
		t.Fatal("the scope that takes the group's name didn't start")
	}
	f := agenttest.New()
	spec := agent.Spec{Session: "a-session", Prompt: "- Run this command in the foreground: true\n", Schema: []byte(schema),
		Output: filepath.Join(dir, "call.out"), Group: taken}
	call, err := f.Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := call.Wait(); err == nil {
		t.Error("Wait returned no error for a call that couldn't run its command")
	}
	if showsACommand(t, f, spec) {
		t.Error("the call reported a command its group never ran")
	}
}

// A test's PATH may be links in its temporary directory. A loop that looked
// there for sleep would spin once the directory had gone, so Holds runs it
// whatever PATH says.
func TestHoldsSleepsWithoutSleepOnPath(t *testing.T) {
	requireGroups(t)
	bin := t.TempDir()
	for _, name := range []string{"sh", "perl", "systemd-run", "systemctl"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	f := agenttest.New()
	f.Then(agenttest.Holds())
	spec, call := start(t, f)
	t.Cleanup(func() {
		spec.Group.End(5 * time.Second)
		call.Wait()
	})
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		pids, err := spec.Group.Running()
		if err != nil {
			t.Fatal(err)
		}
		for _, pid := range pids {
			args, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
			if bytes.HasPrefix(args, []byte("/bin/sleep\x00")) {
				return
			}
		}
	}
	t.Error("the call that holds isn't sleeping")
}
