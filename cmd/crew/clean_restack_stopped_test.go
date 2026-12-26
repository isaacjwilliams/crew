package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A crewRestackStop is a point crew restack can be killed at once it has begun a
// restack onto onto. stop runs crew restack up to there.
type crewRestackStop struct {
	name       string
	pushes     int  // how many pushes the restack still needs from there
	asksOrigin bool // only origin can say whether it has the rebase
	stop       func(t *testing.T, f testCrew, task Task, onto string)
}

var crewRestackStops = []crewRestackStop{
	{"before the rebase", 1, false, func(t *testing.T, f testCrew, _ Task, _ string) {
		f.killAt(t, `"restack":{`, true).restack()
	}},
	{"during the rebase", 1, false, func(t *testing.T, f testCrew, _ Task, onto string) {
		f.stopDuringRebase(t, onto, func() { f.restack() })
	}},
	{"before its rebase was on record", 1, false, func(t *testing.T, f testCrew, _ Task, _ string) {
		f.killAt(t, `"rebased":{`, false).restack()
	}},
	{"once its rebase was on record, before the push", 1, true, func(t *testing.T, f testCrew, _ Task, _ string) {
		f.killAt(t, `"rebased":{`, true).restack()
	}},
	{"during the push, before origin had it", 1, true, func(t *testing.T, f testCrew, _ Task, _ string) {
		f.stopInHook(t, filepath.Join(f.origin, "hooks", "pre-receive"), ": >LOCK; exit 1", func() { f.restack() })
	}},
	{"once origin had it, before the branch moved", 0, true, func(t *testing.T, f testCrew, _ Task, _ string) {
		f.stopInHook(t, filepath.Join(f.origin, "hooks", "post-receive"), ": >LOCK", func() { f.restack() })
	}},
	{"once the branch moved, before its base was recorded", 0, false, func(t *testing.T, f testCrew, _ Task, onto string) {
		f.killAt(t, "\nbase_sha: "+onto+"\n", false).restack()
	}},
	{"once its base was recorded, before the PR's retarget", 0, false, func(t *testing.T, f testCrew, _ Task, _ string) {
		k := f.killAt(t, `"restack_ended"`, false) // when there's no retarget to make
		f.whileRuns([]string{"gh", "pr", "edit"}, k.now)
		k.restack()
	}},
	{"before the restack's end was recorded", 0, false, func(t *testing.T, f testCrew, _ Task, _ string) {
		f.killAt(t, `"restack_ended"`, false).restack()
	}},
}

// stopDuringRebase runs run, which makes crew rebase the task's branch onto onto,
// and stops it there, once git has checked onto out.
func (f testCrew) stopDuringRebase(t *testing.T, onto string, run func()) {
	t.Helper()
	gitHook(t, f.repo, "post-checkout", "") // so that hooks run
	f.stopInHook(t, filepath.Join(f.repo, ".git", "hooks", "post-checkout"), `if [ "$2" = `+onto+` ]; then : >LOCK; fi`, run)
}

// stopInHook runs run, and stops the crew in it at the git hook at path. The hook
// runs script, where LOCK is git's lock on the task's worktree: with it there,
// crew can neither go on with the restack nor undo it, so it leaves the worktree
// and the records as a crew killed at the hook does.
func (f testCrew) stopInHook(t *testing.T, path, script string, run func()) {
	t.Helper()
	lock := indexLock(gitRepo{t, f.worktree()})
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+strings.ReplaceAll(script, "LOCK", "'"+lock+"'")+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run()
	for _, left := range []string{lock, path} {
		if err := os.Remove(left); err != nil {
			t.Fatalf("crew wasn't stopped at the hook: %v", err)
		}
	}
}
