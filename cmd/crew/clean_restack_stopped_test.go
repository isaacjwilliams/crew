package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stopDuringRebase runs run, which makes crew rebase the task's branch onto onto,
// and stops it there, once git has checked onto out.
func (f testCrew) stopDuringRebase(t *testing.T, onto string, run func()) {
	t.Helper()
	gitHook(t, f.repo, "post-checkout", "") // turns on hooks, which TestMain turns off
	f.stopInHook(t, filepath.Join(f.repo, ".git", "hooks", "post-checkout"), `if [ "$2" = `+onto+` ]; then : >LOCK; fi`, run)
}

// stopInHook runs run, and stops the crew in it at the git hook at path. The hook
// runs script, where LOCK is git's lock on the task's worktree: with it there,
// crew can neither go on with the restack nor undo it, so it leaves the worktree
// and the records as a crew killed at the hook does.
func (f testCrew) stopInHook(t *testing.T, path, script string, run func()) {
	t.Helper()
	lock := indexLock(gitRepo{t, f.worktree()})
	writeScript(t, path, strings.ReplaceAll(script, "LOCK", "'"+lock+"'"))
	run()
	for _, left := range []string{lock, path} {
		if err := os.Remove(left); err != nil {
			t.Fatalf("crew wasn't stopped at the hook: %v", err)
		}
	}
}
