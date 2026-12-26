package main

import (
	"fmt"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// observersCopy is the copy of t's branch that its observer works in, so nothing
// it does reaches the task's work. Every call of the observer uses this path,
// since a session resumes only where it began.
func observersCopy(t Task) string { return reviewCopy(t, string(agent.Observer)) }

// freshObserversCopy makes the observer's copy, in place of one that a call
// before it may have changed. Its origin/<base> is where the task's own work
// starts, so origin/<base>...HEAD is that work alone, even when the base has gone
// from origin or was rebased there.
func (d driver) freshObserversCopy() error {
	wt, dir := d.task.Worktree(), observersCopy(d.task)
	head, err := branchHead(d.task)
	if err != nil {
		return fmt.Errorf("crew couldn't read the branch's head: %w", err)
	}
	own, err := workIn(d.task, wt, head)
	if err != nil {
		return fmt.Errorf("crew can't tell where the branch's own commits start: %w", err)
	}
	err = copyForReview(wt, dir, head)
	if err == nil {
		_, err = git(dir, "update-ref", "refs/remotes/origin/"+d.task.Base(), own.since)
	}
	if err != nil {
		return fmt.Errorf("crew can't make the observer's copy of the branch: %w", err)
	}
	return nil
}

// readOnlySettings are what the observer may do: run git commands that read, and
// cut what they print. With nobody to ask, Claude Code refuses any command they
// don't allow. They deny what would change the task's work or GitHub too, since
// the user's own settings, or the repo's, may allow it: a deny rule wins.
//
// Some forms of a reading command do more, so they're left out:
//   - git's options before its command (-C, -c, --git-dir) can reach the task's
//     worktree, or name a program to run;
//   - --output writes a file, as sort -o and uniq's second argument do;
//   - git grep's -O runs a program, and can hide among its other short options, so
//     git grep takes a pattern and paths alone.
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
    "Bash(wc *)"
  ],
  "deny": [
    "Edit",
    "Write",
    "NotebookEdit",
    "Bash(git commit *)",
    "Bash(git push *)",
    "Bash(git -C *)",
    "Bash(git -c *)",
    "Bash(git --*)",
    "Bash(gh *)",
    "Bash(crew *)",
    "Bash(git diff *--output*)",
    "Bash(git log *--output*)",
    "Bash(git show *--output*)",
    "Bash(git shortlog *--output*)",
    "Bash(git blame *--output*)",
    "Bash(git grep -*)"
  ]
}}`
