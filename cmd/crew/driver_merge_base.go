package main

import (
	"fmt"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// mergeBase is MergingBase's work, which makes no call: it merges the task's
// base into its branch, as origin has them now, and pushes the result. The task
// moves on to the hand-over, or to the call that settles what stopped the merge.
//
// It waits, with no move made, when crew can't reach origin, and when the branch
// here and origin's have diverged. It's safe to run again wherever crew was
// stopped: git merges and pushes only what's missing.
func (d driver) mergeBase(step worker.MergingBase) error {
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	held, err := d.worktreeLock(p, d.task)
	if err != nil {
		return err
	}
	defer held.Close()
	if err := d.settleRestack(p); err != nil {
		return err
	}
	if err := d.fetch(); err != nil {
		return err
	}
	if err := d.diverged(); err != nil {
		return err
	}
	stopped, err := d.mergeBaseHere()
	if err != nil {
		return err
	}
	if stopped != "" {
		why := fmt.Sprintf("crew couldn't merge origin/%s into the branch: %s", d.task.Base(), stopped)
		return d.ownMove(step, stepMove{moveConflicted, step.Conflicted()}, why)
	}
	if err := d.pushBranch(); err != nil {
		return err
	}
	return d.ownMove(step, stepMove{"Clean", step.Clean()}, "")
}

// mergeBaseHere merges the base into the branch here, as last fetched, once the
// branch has the commits that only origin's copy of it had. stopped is what kept
// crew from it, for a call to settle: nothing of the merge that stopped is left
// in the worktree.
func (d driver) mergeBaseHere() (stopped string, err error) {
	wt, branch := d.task.Worktree(), d.task.Branch()
	on, err := checkedOut(wt)
	if err != nil {
		return "", fail("crew couldn't read which branch %s is on: %v", wt, err)
	}
	if on != branch {
		return "the worktree isn't on the task's branch, " + branch, nil
	}
	if gitOK(wt, "rev-parse", "--verify", "--quiet", "MERGE_HEAD") {
		return "the worktree holds a merge that was never finished", nil
	}
	here, _, err := d.tips()
	if err != nil {
		return "", err
	}
	if d.originHolds(here) {
		if stopped, err := mergeIn(wt, "origin/"+branch); stopped != "" || err != nil {
			return stopped, err
		}
	}
	return mergeIn(wt, "origin/"+d.task.Base())
}

// mergeIn merges rev into the branch checked out in the worktree wt. It does
// nothing when the branch holds rev already, and fast-forwards when rev holds
// the branch. stopped is why git couldn't make the merge on its own, which
// leaves the branch and the worktree as they were.
func mergeIn(wt, rev string) (stopped string, err error) {
	// Tried outside the worktree first, so that a crew stopped at a conflict
	// leaves no merge half-made there. The first line is the tree git made, and
	// the rest are the files in conflict.
	tried, err := git(wt, "merge-tree", "--write-tree", "--name-only", "--no-messages", "HEAD", rev)
	if _, files, conflicts := strings.Cut(tried, "\n"); conflicts {
		return "it conflicts in " + strings.ReplaceAll(files, "\n", ", "), nil
	}
	if err != nil {
		return "", fail("git merge-tree couldn't try merging %s in %s: %v", rev, wt, err)
	}
	// The user's git config may say to squash merges, or to stash uncommitted
	// changes around them: crew's does neither.
	out, err := gitCombined(wt, "merge", "--quiet", "--no-edit", "--ff", "--commit", "--no-squash", "--no-autostash", rev)
	if err != nil {
		gitOK(wt, "merge", "--abort") // a hook that refuses the commit leaves the merge open
		return "git stopped the merge of " + rev + ": " + whatGitSaid(string(out), err), nil
	}
	return "", nil
}
