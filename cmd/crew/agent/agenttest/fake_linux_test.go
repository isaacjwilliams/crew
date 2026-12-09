package agenttest_test

import (
	"bufio"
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
	if showsACommand(t, f, spec.Output) {
		t.Error("the call reported a command its group never ran")
	}
}
