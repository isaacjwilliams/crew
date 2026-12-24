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
	defer d.unlock()
	if err := d.lock(); err != nil {
		return err
	}
	base := "origin/" + d.task.Base()
	blocker, err := d.mergeBaseHere(base)
	if err != nil {
		return err
	}
	if blocker != "" {
		why := fmt.Sprintf("crew couldn't bring the branch up to date with %s: %s", base, blocker)
		return d.ownMove(step, stepMove{moveConflicted, step.Conflicted()}, why)
	}
	d.unlock() // the push can take long, and runs the repo's hooks
	if err := d.pushBranch(); err != nil {
		return err
	}
	return d.ownMove(step, stepMove{"Clean", step.Clean()}, "")
}

// mergeBaseHere merges base, a branch of origin's as last fetched, into the
// branch here, unless the branch and origin's have diverged. blocker is what
// kept crew from it, for a call to settle: the merge it blocked leaves nothing in
// the worktree. Call it with the ledger lock held, so the task keeps its base,
// branch and worktree until the merge is made.
func (d driver) mergeBaseHere(base string) (blocker string, err error) {
	here, there, err := d.tips()
	if err != nil {
		return "", err
	}
	if err := d.waitIfDiverged(here, there); err != nil {
		return "", err
	}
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
	if d.originHolds(here) {
		if blocker, err := mergeIn(wt, branch, "origin/"+branch); blocker != "" || err != nil {
			return blocker, err
		}
	}
	return mergeIn(wt, branch, base)
}

// mergeIn merges theirs, a branch of origin's, into the branch checked out in
// the worktree wt. It does nothing when the branch holds theirs already, and
// fast-forwards when theirs holds the branch. blocker is why git couldn't make
// the merge on its own, which leaves the branch and the worktree as they were.
//
// It makes the merge commit first, outside the worktree, and then moves the
// branch to it. So crew stopped partway leaves no half-made merge there, and no
// option for git merge in the user's config, a strategy say, changes what's
// merged. As with GitHub's "Update branch", the repo's commit hooks don't run.
func mergeIn(wt, branch, theirs string) (blocker string, err error) {
	ours, err := git(wt, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", fail("crew can't read the commit %s is at in %s: %v", branch, wt, err)
	}
	// Read once: a fetch for another task can move origin's branches meanwhile.
	tip, err := git(wt, "rev-parse", "--verify", "--quiet", "refs/remotes/"+theirs)
	if err != nil {
		return "", fail("%s doesn't exist, so there's nothing to merge into %s", theirs, branch)
	}
	if gitOK(wt, "merge-base", "--is-ancestor", tip, ours) {
		return "", nil
	}
	merged := tip
	if !gitOK(wt, "merge-base", "--is-ancestor", ours, tip) {
		message := fmt.Sprintf("Merge remote-tracking branch '%s' into %s", theirs, branch)
		var conflicts string
		merged, conflicts, err = mergeCommit(wt, ours, tip, message)
		if err != nil {
			return "", err
		}
		if conflicts != "" {
			return fmt.Sprintf("the merge of %s conflicts in %s", theirs, conflicts), nil
		}
	}
	if err := moveUp(wt, branch, merged); err != nil {
		return fmt.Sprintf("git stopped the merge of %s: %v", theirs, err), nil
	}
	return "", nil
}

// mergeCommit makes the commit that merges theirs into ours, both commits in the
// repo of the worktree wt, and moves no branch to it. When the merge conflicts it
// makes none, and conflicts lists the files.
func mergeCommit(wt, ours, theirs, message string) (commit, conflicts string, err error) {
	// git prints the tree it made, then a line for each file in conflict. It
	// exits 1 at a conflict, and prints no tree when it couldn't try the merge.
	tried, err := git(wt, "merge-tree", "--write-tree", "--name-only", "--no-messages", ours, theirs)
	tree, files, _ := strings.Cut(tried, "\n")
	if tree == "" {
		return "", "", fail("git merge-tree couldn't try merging %s into %s in %s: %s", theirs, ours, wt, whatGitSaid(stderrOf(err), err))
	}
	if err != nil {
		return "", strings.ReplaceAll(files, "\n", ", "), nil
	}
	args := []string{"commit-tree", "-p", ours, "-p", theirs, "-m", message}
	// git merge goes by this setting, but commit-tree doesn't.
	if signs, _ := git(wt, "config", "--type=bool", "commit.gpgSign"); signs == "true" {
		args = append(args, "-S")
	}
	commit, err = git(wt, append(args, tree)...)
	if err != nil {
		return "", "", fail("git commit-tree couldn't commit the merge of %s into %s in %s: %s", theirs, ours, wt, whatGitSaid(stderrOf(err), err))
	}
	return commit, "", nil
}

// stderrOf is what git printed to stderr when git() failed with err.
func stderrOf(err error) string {
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return string(exit.Stderr)
	}
	return ""
}
