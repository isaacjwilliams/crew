package main

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// mergeBase is MergingBase's work, which makes no call: it merges the task's
// base into its branch, as origin has them now, and pushes the result. The task
// moves on to the hand-over, or to the call that settles what blocks the merge.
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
	if err := d.waitIfDiverged(); err != nil {
		return err
	}
	blocker, err := d.mergeBaseHere()
	if err != nil {
		return err
	}
	if blocker != "" {
		why := fmt.Sprintf("crew couldn't bring the branch up to date with origin/%s: %s", d.task.Base(), blocker)
		return d.ownMove(step, stepMove{moveConflicted, step.Conflicted()}, why)
	}
	if err := d.pushBranch(); err != nil {
		return err
	}
	return d.ownMove(step, stepMove{"Clean", step.Clean()}, "")
}

// mergeBaseHere merges the base into the branch here, as last fetched. blocker
// is what kept crew from it, for a call to settle: the merge it blocked leaves
// nothing in the worktree.
func (d driver) mergeBaseHere() (blocker string, err error) {
	wt, branch := d.task.Worktree(), d.task.Branch()
	on, err := checkedOut(wt)
	if err != nil {
		return "", fail("crew couldn't read which branch %s is on: %v", wt, err)
	}
	// A call can settle a worktree on the wrong branch, but not one crew can't read.
	if err := wrongBranch(branch, on, nil); err != nil {
		return err.Error(), nil
	}
	if gitOK(wt, "rev-parse", "--verify", "--quiet", "MERGE_HEAD") {
		return "the worktree holds a merge that was never finished", nil
	}
	// First the commits only origin's copy of the branch has, GitHub's "Update
	// branch" say. It's a fast-forward, but catchUp would fail the step where
	// uncommitted changes are in the way, and a call can settle those.
	if d.originHolds("HEAD") {
		if blocker, err := mergeIn(wt, "origin/"+branch); blocker != "" || err != nil {
			return blocker, err
		}
	}
	return mergeIn(wt, "origin/"+d.task.Base())
}

// mergeIn merges rev into the branch checked out in the worktree wt. It does
// nothing when the branch holds rev already, and fast-forwards when rev holds
// the branch. blocker is why git couldn't make the merge on its own, which
// leaves the branch and the worktree as they were.
func mergeIn(wt, rev string) (blocker string, err error) {
	// Tried outside the worktree first: if crew is killed at a conflict, no
	// half-made merge is left there. A conflict exits with status 1, and prints
	// the tree git made, then a line for each file in conflict.
	tried, err := git(wt, "merge-tree", "--write-tree", "--name-only", "--no-messages", "HEAD", rev)
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
		_, files, _ := strings.Cut(tried, "\n")
		return fmt.Sprintf("the merge of %s conflicts in %s", rev, strings.ReplaceAll(files, "\n", ", ")), nil
	}
	if err != nil {
		return "", fail("git merge-tree couldn't try merging %s in %s: %v", rev, wt, err)
	}
	// The user's git config may say to squash merges, or to stash uncommitted
	// changes around them: crew's does neither.
	out, err := gitCombined(wt, "merge", "--quiet", "--no-edit", "--ff", "--commit", "--no-squash", "--no-autostash", rev)
	if err != nil {
		gitOK(wt, "merge", "--abort") // a hook that refuses the commit leaves the merge open
		return fmt.Sprintf("git stopped the merge of %s: %s", rev, whatGitSaid(string(out), err)), nil
	}
	return "", nil
}
