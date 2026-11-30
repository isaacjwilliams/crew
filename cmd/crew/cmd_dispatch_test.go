package main

import (
	"os"
	"testing"
)

// Before crew migrate, crew can't record that a task is working, so dispatch
// refuses before it makes a worktree or starts a worker.
func TestDispatchRefusesAChangeItCantRecord(t *testing.T) {
	f := newTestCrew(t, "git")
	task := reportTask(t, f.Crew, "p", testTask, false, "project: p", "status: ready", "base: main", "branch: "+testBranch)
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	before := contents(t, task.Doc)

	err := cmdDispatch(f.Crew, []string{testTask})
	if want := "not dispatching 001-task, since crew can't record that it's working: p's ledger isn't migrated to this crew's records yet: run crew migrate"; err == nil || err.Error() != want {
		t.Errorf("dispatch before crew migrate = %v, want %q", err, want)
	}
	if launches := len(f.fakes.claude.Launches); launches != 0 {
		t.Errorf("dispatch started %d worker(s), want none", launches)
	}
	if _, err := os.Stat(f.worktree()); err == nil {
		t.Error("dispatch made the task's worktree")
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("dispatch changed the task file to\n%s\nfrom\n%s", after, before)
	}
}
