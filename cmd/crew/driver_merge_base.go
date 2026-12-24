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
	err = d.mergeCurrentBase(p, step)
	for errors.Is(err, errPlacementChanged) || errors.Is(err, errBranchMoved) {
		err = d.mergeCurrentBase(p, step)
	}
	return err
}

// errBranchMoved is a merge of the base during which someone committed on the
// branch: it has to start over, with their commit.
var errBranchMoved = errors.New("the branch moved while crew merged its base")

// mergeCurrentBase is mergeBase's work with the base, branch and worktree the
// task has now. It fails with errPlacementChanged when another command changed
// where the branch belongs meanwhile. A merge not pushed by then is taken back.
func (d driver) mergeCurrentBase(p *Project, step worker.MergingBase) error {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return err
	}
	placement, base := d.branchPlacement(p), "origin/"+d.task.Base()
	here, there, err := d.tips()
	if err != nil {
		return err
	}
	if err := d.waitIfDiverged(here, there); err != nil {
		return err
	}

	d.unlock() // git runs the repo's hooks
	merged, blocker, err := mergeHere(placement, here, there, base)
	if err != nil {
		return err
	}
	if err := d.lock(); err != nil {
		return err
	}
	if d.branchPlacement(p) != placement {
		d.unlock()
		if err := takeBack(placement, merged, here); err != nil {
			return fail("where %s's branch belongs changed while crew merged %s into it, and crew couldn't take the merge back: %v", d.task.ID(), base, err)
		}
		return errPlacementChanged
	}
	if blocker != "" {
		why := fmt.Sprintf("crew couldn't bring the branch up to date with %s: %s", base, blocker)
		return d.ownMove(step, stepMove{moveConflicted, step.Conflicted()}, why)
	}

	d.unlock() // the push can take long, and runs the repo's hooks too
	if err := d.pushBranch(); err != nil {
		return err
	}
	if err := d.lock(); err != nil {
		return err
	}
	if d.branchPlacement(p) != placement {
		return errPlacementChanged
	}
	return d.ownMove(step, stepMove{"Clean", step.Clean()}, "")
}

// mergeHere merges base, a branch of origin's as last fetched, into the branch
// here. here and there are the commits the branch is at here and on origin,
// which haven't diverged. merged is the commit it leaves the branch at. blocker
// is what kept crew from the merge, for a call to settle: the merge it blocked
// leaves nothing in the worktree. Call it without the ledger lock.
func mergeHere(placement branchPlacement, here, there, base string) (merged, blocker string, err error) {
	wt, branch := placement.worktree, placement.branch
	on, err := checkedOut(wt)
	if err != nil {
		return here, "", fail("crew couldn't read which branch %s is on: %v", wt, err)
	}
	// A call can settle a worktree on the wrong branch, but not one crew can't read.
	if err := wrongBranch(branch, on, nil); err != nil {
		return here, err.Error(), nil
	}
	if gitOK(wt, "rev-parse", "--verify", "--quiet", "MERGE_HEAD") {
		return here, "the worktree holds a merge that was never finished", nil
	}
	// First the commits only origin's copy of the branch has, GitHub's "Update
	// branch" say. catchUp would fail the step where uncommitted changes are in
	// the way, and a call can settle those.
	if there != here && holds(wt, there, here) {
		if blocker, err := moveToMerge(wt, branch, "origin/"+branch, here, there); blocker != "" || err != nil {
			return here, blocker, err
		}
		here = there
	}
	return mergeIn(wt, branch, here, base)
}

// mergeIn merges theirs, a branch of origin's, into the branch checked out in
// the worktree wt, which is at ours. It does nothing when the branch holds
// theirs already, and fast-forwards when theirs holds the branch. merged is the
// commit it leaves the branch at. blocker is why git couldn't make the merge on
// its own, which leaves the branch and the worktree as they were.
//
// It makes the merge commit first, outside the worktree, and then moves the
// branch to it. So crew stopped partway leaves no half-made merge there, and no
// option for git merge in the user's config, a strategy say, changes what's
// merged. As with GitHub's "Update branch", the repo's commit hooks don't run.
func mergeIn(wt, branch, ours, theirs string) (merged, blocker string, err error) {
	// Read once: a fetch for another task can move origin's branches meanwhile.
	tip, err := git(wt, "rev-parse", "--verify", "--quiet", "refs/remotes/"+theirs)
	if err != nil {
		return ours, "", fail("%s doesn't exist, so there's nothing to merge into %s", theirs, branch)
	}
	if holds(wt, ours, tip) {
		return ours, "", nil
	}
	merged = tip
	if !holds(wt, tip, ours) {
		var conflict string
		merged, conflict, err = mergeCommit(wt, ours, tip, fmt.Sprintf("Merge remote-tracking branch '%s' into %s", theirs, branch))
		if err != nil {
			return ours, "", err
		}
		if conflict != "" {
			return ours, fmt.Sprintf("the merge of %s conflicts %s", theirs, conflict), nil
		}
	}
	if blocker, err := moveToMerge(wt, branch, theirs, ours, merged); blocker != "" || err != nil {
		return ours, blocker, err
	}
	return merged, "", nil
}

// moveToMerge fast-forwards the branch checked out in the worktree wt from one
// commit to another, which merges theirs into it. blocker is what git says is in
// the way there. It fails with errBranchMoved, and leaves the branch where it is,
// when that's no longer at from.
func moveToMerge(wt, branch, theirs, from, to string) (blocker string, err error) {
	refused := moveUp(wt, branch, to)
	if refused == nil {
		return "", nil
	}
	switch at, _ := git(wt, "rev-parse", "HEAD"); at {
	case to:
		return "", nil // a post-merge hook took too long, once git had moved the branch
	case from:
		return fmt.Sprintf("git stopped the merge of %s: %v", theirs, refused), nil
	}
	return "", errBranchMoved
}

// takeBack takes a merge crew hasn't pushed off the branch again, which returns
// from merged to before, and the worktree with it. Uncommitted changes stay as
// they are. It fails, and leaves the merge, when they're in the way, or when
// someone has committed on the branch since.
func takeBack(placement branchPlacement, merged, before string) error {
	wt, branch := placement.worktree, "refs/heads/"+placement.branch
	if merged == before {
		return nil
	}
	// git reset would drop a commit made on the branch since. update-ref moves
	// the branch only while it's still at merged.
	if out, err := gitCombined(wt, "update-ref", branch, before, merged); err != nil {
		return errors.New(whatGitSaid(string(out), err))
	}
	gitOK(wt, "update-index", "-q", "--refresh") // read-tree refuses files the index is behind on
	if out, err := gitCombined(wt, "read-tree", "-m", "-u", merged, before); err != nil {
		gitOK(wt, "update-ref", branch, merged, before)
		return errors.New(whatGitSaid(string(out), err))
	}
	return nil
}

// mergeCommit makes the commit that merges theirs into ours, both commits in the
// repo of the worktree wt, and moves no branch to it. When the merge conflicts it
// makes none, and conflict says where, or what git said when it names no file.
func mergeCommit(wt, ours, theirs, message string) (commit, conflict string, err error) {
	// git prints the tree it made and a line for each file in conflict, then an
	// empty line and what it did. It exits 1 at a conflict, and prints no tree
	// when it couldn't try the merge.
	tried, err := git(wt, "merge-tree", "--write-tree", "--name-only", ours, theirs)
	result, said, _ := strings.Cut(tried, "\n\n")
	tree, files, _ := strings.Cut(result, "\n")
	switch {
	case tree == "":
		return "", "", fail("git merge-tree couldn't try merging %s into %s in %s: %s", theirs, ours, wt, whatGitSaid(stderrOf(err), err))
	case err != nil && files == "":
		return "", "in no one file: " + whatGitSaid(said, err), nil // a directory both sides renamed, say
	case err != nil:
		return "", "in " + strings.ReplaceAll(files, "\n", ", "), nil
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
