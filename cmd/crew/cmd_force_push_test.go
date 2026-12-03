package main

import "testing"

// crew force-push moves origin's copy of the task's branch to the rebased one,
// only while origin still has it where the worker last saw it.
func TestForcePushMovesTheTasksBranchWithALease(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	wt := gitRepo{t, f.worktree()}
	seen := wt.git("rev-parse", "origin/"+testBranch)
	wt.commit("work", "a.txt", "one")
	rebased := wt.amend("a.txt", "two")

	// Someone else moved origin's branch since: the lease stops the push.
	f.pushFromElsewhere(t, testBranch, "b.txt", "theirs")
	moved := gitOut(t, f.origin, "rev-parse", testBranch)
	want := "git push refused to move origin's " + testBranch + "; see above for why"
	if err := cmdForcePush(f.Crew, []string{testTask, seen}); err == nil || err.Error() != want {
		t.Errorf("a push over a branch that moved = %v; want %q", err, want)
	}
	if got := gitOut(t, f.origin, "rev-parse", testBranch); got != moved {
		t.Errorf("origin's branch is at %s; want it left at %s", got, moved)
	}
	// No SHA means origin mustn't have the branch yet, and it has.
	if err := cmdForcePush(f.Crew, []string{testTask}); err == nil || err.Error() != want {
		t.Errorf("a push with an empty lease over an existing branch = %v; want %q", err, want)
	}

	if err := cmdForcePush(f.Crew, []string{testTask, moved}); err != nil {
		t.Fatalf("a push with the lease origin has: %v", err)
	}
	if got := gitOut(t, f.origin, "rev-parse", testBranch); got != rebased {
		t.Errorf("origin's branch is at %s; want the rebased %s", got, rebased)
	}
	if got := gitOut(t, f.origin, "rev-parse", "main"); got != seen {
		t.Errorf("origin's main moved to %s; want it left at %s", got, seen)
	}
}

// crew force-push pushes a branch origin doesn't have yet when it's given no
// SHA, as git's empty lease says.
func TestForcePushWithoutASHAPushesANewBranch(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t, "branch: agent/new")
	wt := gitRepo{t, f.worktree()}
	wt.git("switch", "-q", "-c", "agent/new")
	tip := wt.commit("work", "a.txt", "one")
	if err := cmdForcePush(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("a push of a new branch: %v", err)
	}
	if got := gitOut(t, f.origin, "rev-parse", "agent/new"); got != tip {
		t.Errorf("origin's agent/new is at %s; want %s", got, tip)
	}
}

// crew force-push refuses any ref but the task's own branch, and a task that
// isn't in flight, before it pushes anything.
func TestForcePushRefusesAnyRefButTheTasksOwnBranch(t *testing.T) {
	f := newTestCrew(t, "git")
	reportTask(t, f.Crew, "p", "002-other", false, "project: p", "status: working", "base: main", "branch: agent/other")
	main := gitOut(t, f.origin, "rev-parse", "main")
	for _, c := range []struct {
		fields []string
		args   []string
		want   string
	}{
		{nil, []string{testTask, "abc123"}, "abc123 isn't a full commit SHA: give the 40 characters 'git rev-parse origin/" + testBranch + "' printed"},
		{nil, []string{testTask, main, "main"}, "usage: crew force-push TASK [SHA]"},
		{[]string{"worktree: "}, []string{testTask, main}, testTask + " has no worktree, so it isn't in flight and has no branch to push"},
		{[]string{"branch: "}, []string{testTask, main}, testTask + " has no branch"},
		{[]string{"branch: main"}, []string{testTask, main}, "main is p's default branch; crew force-push only pushes a task's own branch"},
		{[]string{"branch: agent/other"}, []string{testTask, main}, "agent/other is 002-other's branch too; crew force-push only pushes a branch no other task has"},
		{[]string{"branch: HEAD:main"}, []string{testTask, main}, "HEAD:main isn't a branch name git accepts"},
		{[]string{"branch: --mirror"}, []string{testTask, main}, "--mirror isn't a branch name git accepts"},
	} {
		f.task(t, c.fields...)
		if err := cmdForcePush(f.Crew, c.args); err == nil || err.Error() != c.want {
			t.Errorf("crew force-push %v with %v = %v; want %q", c.args, c.fields, err, c.want)
		}
	}
	if got := gitOut(t, f.origin, "rev-parse", "main"); got != main {
		t.Errorf("origin's main moved to %s; want it left at %s", got, main)
	}
}
