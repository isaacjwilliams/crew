package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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

// crew force-push says when it couldn't reach origin, which isn't origin refusing the push.
func TestForcePushSaysWhenOriginIsOutOfReach(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	seen := gitRepo{t, f.worktree()}.git("rev-parse", "origin/"+testBranch)
	f.goAway(t)
	want := "crew couldn't push " + testBranch + ": origin is out of reach; see above for why"
	if err := cmdForcePush(f.Crew, []string{testTask, seen}); err == nil || err.Error() != want {
		t.Errorf("a push with origin away = %v; want %q", err, want)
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

// forcePush moves origin's branch to the commit it's given, which needn't be
// the branch here. It pushes the branch it's given, from the worktree it's
// given, whatever the task file says by then: a clean restack reads them
// under the ledger lock and pushes without it.
func TestForcePushPushesWhatItsGiven(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	wt := gitRepo{t, f.worktree()}
	seen := wt.git("rev-parse", "origin/"+testBranch)
	wt.commit("work", "a.txt", "one")
	wt.git("switch", "-q", "--detach")
	rebased := wt.amend("a.txt", "two")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	if err := task.Set("branch", "agent/other"); err != nil {
		t.Fatal(err)
	}
	if err := task.Set("worktree", t.TempDir()); err != nil {
		t.Fatal(err)
	}

	if err := f.forcePush(p, task, wt.repo, testBranch, rebased, seen, os.Stderr); err != nil {
		t.Fatalf("a push of a commit off the branch: %v", err)
	}
	if got := gitOut(t, f.origin, "rev-parse", testBranch); got != rebased {
		t.Errorf("origin's branch is at %s; want the commit pushed, %s", got, rebased)
	}
}

// forcePush writes what the push said to the writer it's given: a pre-push
// hook's output, on stdout and stderr, and git's own words.
func TestForcePushWritesWhatThePushSaid(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	wt := gitRepo{t, f.worktree()}
	seen := wt.git("rev-parse", "origin/"+testBranch)
	rebased := wt.amend("a.txt", "rebased")
	gitHook(t, f.repo, "pre-push", "echo 'pre-push: running the tests'; echo 'pre-push: the build is broken' >&2; exit 1")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	var said strings.Builder
	if err := f.forcePush(p, task, wt.repo, testBranch, rebased, seen, &said); err == nil {
		t.Fatal("a push the pre-push hook refuses went through")
	}
	for _, want := range []string{"pre-push: running the tests\n", "pre-push: the build is broken\n", "error: failed to push some refs"} {
		if !strings.Contains(said.String(), want) {
			t.Errorf("forcePush wrote\n%s\nwant %q in it", said.String(), want)
		}
	}
}

// crew force-push pushes from the task's worktree, so the repo's pre-push
// hook checks the branch being pushed rather than the main checkout.
func TestForcePushRunsTheHooksInTheTasksWorktree(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	wt := gitRepo{t, f.worktree()}
	seen := wt.git("rev-parse", "origin/"+testBranch)
	wt.amend("a.txt", "rebased")
	ranIn := filepath.Join(t.TempDir(), "ran-in")
	gitHook(t, f.repo, "pre-push", "pwd >"+ranIn)
	if err := cmdForcePush(f.Crew, []string{testTask, seen}); err != nil {
		t.Fatalf("crew force-push: %v", err)
	}
	got, err := os.ReadFile(ranIn)
	if err != nil {
		t.Fatalf("the pre-push hook didn't run: %v", err)
	}
	if dir := strings.TrimSpace(string(got)); !sameFile(dir, f.worktree()) {
		t.Errorf("the pre-push hook ran in %s; want the task's worktree %s", dir, f.worktree())
	}
}

// crew force-push refuses any ref but the task's own branch, and a task that
// isn't in flight, before it pushes anything.
func TestForcePushRefusesAnyRefButTheTasksOwnBranch(t *testing.T) {
	f := newTestCrew(t, "git")
	reportTask(t, f.Crew, "p", "002-other", false, "project: p", "status: working", "base: main", "branch: agent/other")
	main := gitOut(t, f.origin, "rev-parse", "main")
	elsewhere := t.TempDir()
	runIn(t, elsewhere, "git", "init", "-q")
	for _, c := range []struct {
		fields []string
		args   []string
		want   string
	}{
		{nil, []string{testTask, "abc123"}, "abc123 isn't a full commit SHA: give the 40 characters 'git rev-parse origin/" + testBranch + "' printed"},
		{nil, []string{testTask, main, "main"}, "usage: crew force-push TASK [SHA]"},
		{[]string{"worktree: "}, []string{testTask, main}, testTask + " has no worktree, so it isn't in flight and has no branch to push"},
		{[]string{"branch: "}, []string{testTask, main}, testTask + " has no branch"},
		{[]string{"branch: main"}, []string{testTask, main}, "main is p's default branch; crew only force-pushes a task's own branch"},
		{[]string{"branch: agent/other"}, []string{testTask, main}, "agent/other is 002-other's branch too; crew only force-pushes a branch no other task has"},
		{[]string{"branch: HEAD:main"}, []string{testTask, main}, "HEAD:main isn't a branch name git accepts"},
		{[]string{"branch: --mirror"}, []string{testTask, main}, "--mirror isn't a branch name git accepts"},
		{[]string{"worktree: " + elsewhere}, []string{testTask, main}, elsewhere + " isn't a worktree of p's repo " + f.repo},
		{[]string{"pr: " + testPR}, []string{testTask}, "origin no longer has " + testBranch + ", which " + testPR + " was opened from, so crew doesn't push it again"},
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
