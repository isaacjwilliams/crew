package main

// Where the observer's call runs, so that nothing it does reaches the task's
// work.

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// observersClone is where the observer's call runs: a clone of the task's
// branch, beside its worktree. Every call of the task's observer uses this
// path, since a session resumes only where it began.
func (d driver) observersClone() string {
	return filepath.Join(filepath.Dir(d.task.Worktree()), "_observer-"+d.task.ID())
}

// makeObserversClone clones the task's branch for the observer, in place of any
// clone left there. The clone has no remote to push to, and commits made in it
// stay in it. Its origin/<base> is where the task's own work starts, so
// origin/<base>...HEAD is that work alone, even when the base has gone from
// origin or was rebased there.
func (d driver) makeObserversClone() error {
	clone, wt := d.observersClone(), d.task.Worktree()
	own, err := workIn(d.task, wt, "refs/heads/"+d.task.Branch())
	if err != nil {
		return fmt.Errorf("crew can't tell where the branch's own commits start: %w", err)
	}
	if err := os.RemoveAll(clone); err != nil {
		return err
	}
	out, err := gitCombined(wt, "clone", "--quiet", "--shared", "--single-branch", "--branch", d.task.Branch(), wt, clone)
	if err == nil {
		out, err = gitCombined(clone, "remote", "remove", "origin")
	}
	if err == nil {
		out, err = gitCombined(clone, "update-ref", "refs/remotes/origin/"+d.task.Base(), own.since)
	}
	if err != nil {
		return fmt.Errorf("crew couldn't clone the branch for the observer: %w: %s", err, out)
	}
	return nil
}

// dropObserversClone removes what makeObserversClone made. It only warns when it
// can't: the next call's clone replaces it.
func (d driver) dropObserversClone() {
	if err := os.RemoveAll(d.observersClone()); err != nil {
		d.warn("crew couldn't remove the observer's clone: %v", err)
	}
}

// observes says whether call is the observer's.
func observes(call Record) bool { return call.Called().Role == agent.Observer }

// readOnlySettings are the settings a call that only reads runs with: git
// commands that read, and the web.
const readOnlySettings = `{"permissions": {
  "allow": [
    "Bash(git status)",
    "Bash(git status *)",
    "Bash(git diff *)",
    "Bash(git log *)",
    "Bash(git show *)",
    "Bash(git shortlog *)",
    "Bash(git blame *)",
    "Bash(git ls-files *)",
    "Bash(git merge-base *)",
    "Bash(git rev-parse *)",
    "Bash(git grep *)",
    "Bash(sort)",
    "Bash(sort -rn)",
    "Bash(uniq -c)",
    "Bash(head *)",
    "Bash(wc *)",
    "WebFetch(domain:*)"
  ],
  "deny": [
    "Bash(git diff *--output*)",
    "Bash(git log *--output*)",
    "Bash(git show *--output*)",
    "Bash(git shortlog *--output*)",
    "Bash(git blame *--output*)",
    "Bash(git grep -*)"
  ]
}}`
