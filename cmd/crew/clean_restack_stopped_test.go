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
	everyMove  bool // as in baseCheckStop
	awayFirst  bool // as in baseCheckStop
	stop       func(t *testing.T, f testCrew, onto string)
}

// restackKilledAtWrite is a stop just before crew restack's write that puts text
// in a ledger file, where ONTO is the commit the branch is rebased onto.
func restackKilledAtWrite(text string) func(*testing.T, testCrew, string) {
	return func(t *testing.T, f testCrew, onto string) {
		f.killAt(t, strings.ReplaceAll(text, "ONTO", onto), false).restack()
	}
}

// restackKilledAfterWrite is a stop just after that write.
func restackKilledAfterWrite(text string) func(*testing.T, testCrew, string) {
	return func(t *testing.T, f testCrew, _ string) { f.killAt(t, text, true).restack() }
}

var crewRestackStops = []crewRestackStop{
	{name: "before the rebase", pushes: 1, everyMove: true, stop: restackKilledAfterWrite(`"restack":{`)},
	{name: "during the rebase", pushes: 1, stop: func(t *testing.T, f testCrew, onto string) {
		f.stopDuringRebase(t, onto, func() { f.restack() })
	}},
	{name: "before its rebase was on record", pushes: 1, stop: restackKilledAtWrite(`"rebased":{`)},
	{name: "once its rebase was on record, before the push", pushes: 1, asksOrigin: true, stop: restackKilledAfterWrite(`"rebased":{`)},
	{name: "during the push, before origin had it", pushes: 1, asksOrigin: true, stop: func(t *testing.T, f testCrew, _ string) {
		f.stopInHook(t, filepath.Join(f.origin, "hooks", "pre-receive"), ": >LOCK; exit 1", func() { f.restack() })
	}},
	{name: "once origin had it, before the branch moved", asksOrigin: true, stop: func(t *testing.T, f testCrew, _ string) {
		f.stopInHook(t, filepath.Join(f.origin, "hooks", "post-receive"), ": >LOCK", func() { f.restack() })
	}},
	{name: "once the branch moved, before its base was recorded", everyMove: true, awayFirst: true, stop: restackKilledAtWrite("\nbase_sha: ONTO\n")},
	{name: "once its base was recorded, before the PR's retarget", stop: func(t *testing.T, f testCrew, _ string) {
		// A move that needs no retarget never gets to gh pr edit: it's stopped
		// at the next write instead.
		k := f.killAt(t, `"restack_ended"`, false)
		f.whileRuns([]string{"gh", "pr", "edit"}, k.now)
		k.restack()
	}},
	{name: "before the restack's end was recorded", stop: restackKilledAtWrite(`"restack_ended"`)},
}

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
