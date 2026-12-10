package main

import (
	"errors"
	"testing"
)

// When claude agents can't list the sessions, crew can't tell whether the
// worker is still running in the worktree, so cleanup leaves the worktree and
// the task as they are, saying why.
func TestCleanupLeavesTheWorktreeWhileClaudeCantListTheSessions(t *testing.T) {
	for _, b := range brokenListings {
		t.Run(b.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t, "status: merged")
			b.breaks(f.fakes)
			before := contents(t, task.Doc)

			said := watchTerminal(t)
			err := cmdCleanup(f.Crew, []string{testTask})
			out := said()
			var held *exitError
			if !errors.As(err, &held) || held.code != exitNotYet {
				t.Errorf("cleanup = %v, want it to exit %d", err, exitNotYet)
			}
			if want := "crew: 001-task: worktree stays: crew can't tell whether worker w1 is still running: " + b.says + "\n"; out != want {
				t.Errorf("cleanup said %q, want %q", out, want)
			}
			f.sessionsLeftAlone(t)
			if !isDir(f.worktree()) {
				t.Error("cleanup removed the worktree")
			}
			if after := contents(t, task.Doc); after != before {
				t.Errorf("cleanup changed the task file to\n%s\nfrom\n%s", after, before)
			}
		})
	}
}

// While another crew command works in the task's worktree, a restack say,
// cleanup leaves the worktree, saying why.
func TestCleanupLeavesTheWorktreeWhileAnotherCrewCommandWorksInIt(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t, "status: merged")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	held, err := f.worktreeLock(p, task)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	said := watchTerminal(t)
	err = cmdCleanup(f.Crew, []string{testTask})
	out := said()
	var stays *exitError
	if !errors.As(err, &stays) || stays.code != exitNotYet {
		t.Errorf("cleanup = %v, want it to exit %d", err, exitNotYet)
	}
	if want := "crew: 001-task: worktree stays: another crew command is working in 001-task's worktree\n"; out != want {
		t.Errorf("cleanup said %q, want %q", out, want)
	}
	if !isDir(f.worktree()) {
		t.Error("cleanup removed the worktree")
	}
}
