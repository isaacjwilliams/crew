package main

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// Merged, never rebased: the user may have reviewed the branch's commits, so
// they stay as they were.
//
// mergeBase is MergingBase's work, which makes no call: it merges the task's
// base into its branch, as origin has them now, and pushes the result. The task
// moves on to the hand-over, or to the call that settles what blocks the merge.
//
// It waits, with no move made, when crew can't reach origin, and when the branch
// here and origin's have diverged. It's safe to run again wherever crew was
// stopped: the branch here moves to the merge only once origin has it, so until
// then there's nothing to undo, and from then on origin's is just ahead. A
// commit made here during the push makes the two diverge instead.
func (d driver) mergeBase(step worker.MergingBase) error {
	p, held, err := d.holdWorktree()
	if err != nil {
		return err
	}
	defer held.Close()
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
// branch, or checked out another: it has to start over from what's there now. If
// origin has the merge by then, starting over finds the branches diverged and
// waits, or moves the branch here up to origin's.
var errBranchMoved = errors.New("the branch moved while crew merged its base")

// mergeCurrentBase is mergeBase's work with the base, branch and worktree the
// task has now. It fails with errPlacementChanged when another command changed
// where the branch belongs meanwhile.
//
// It reads the base, branch and worktree once, and checks before the push that
// they're still the task's. A change after that check can't stop the push: the
// merge of the old base still goes to the branch the task had, never to another,
// and crew starts over with what the task has now. That's accepted, since the
// ledger can't be held during a push.
func (d driver) mergeCurrentBase(p *Project, step worker.MergingBase) error {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return err
	}
	placement, base := d.branchPlacement(p), "origin/"+d.task.Base()
	wt, branch := placement.worktree, placement.branch
	here, there, err := tips(wt, branch)
	if err != nil {
		return err
	}
	if err := waitIfDiverged(wt, branch, here, there); err != nil {
		return err
	}
	// git runs the repo's hooks, and a push can take long, so crew lets the
	// ledger go for them.
	relock := func() error {
		if err := d.lock(); err != nil {
			return err
		}
		// The placement's own base stays the same when a task whose parent has
		// merged leaves the parent's branch, but the one merged here doesn't.
		if d.branchPlacement(p) != placement || "origin/"+d.task.Base() != base {
			return errPlacementChanged
		}
		return nil
	}

	d.unlock()
	// Read once: a fetch for another task can move origin's branches meanwhile.
	tip, err := git(wt, "rev-parse", "--verify", "--quiet", "refs/remotes/"+base)
	if err != nil {
		return fail("%s doesn't exist, so there's nothing to merge into %s", base, branch)
	}
	merged, blocker, err := mergeFor(placement, here, there, base, tip)
	if err != nil {
		return err
	}
	if err := relock(); err != nil {
		return err
	}
	if blocker == "" {
		d.unlock()
		if err := d.pushCommit(wt, branch, merged, there); err != nil {
			return err
		}
		if blocker, err = moveToMerge(wt, branch, merged); err != nil {
			return err
		}
		if err := relock(); err != nil {
			return err
		}
	}
	if blocker != "" {
		why := fmt.Sprintf("crew couldn't bring the branch up to date with %s: %s", base, blocker)
		here, there, err := tips(wt, branch)
		if err != nil {
			return err
		}
		found := mergeConflict(wt, here, there, tip)
		// As when a file got in the way during crew's push. A call that merged the
		// base alone would make the two diverge.
		if ahead(wt, there, here) {
			why += fmt.Sprintf("\norigin/%s is ahead of the branch here, so bring it in first, and merge %s only if the branch still lacks it then", branch, base)
		}
		return d.ownMove(step, stepMove{moveConflicted, step.Conflicted(found)}, why)
	}
	return d.ownMove(step, stepMove{"Clean", step.Clean()}, "")
}

// mergeConflict is the merge of tip, the base's, that a call has to settle on the
// task's branch, which is at here in the worktree wt and at there on origin.
func mergeConflict(wt, here, there, tip string) worker.Conflict {
	return worker.Conflict{Was: newestOf(wt, here, there), Onto: worker.Commit(tip), Merge: true}
}

// mergeFor makes the commit that merges base, a branch of origin's at tip, into the
// task's branch, for crew to push. here and there are the commits the branch is at
// here and on origin, which haven't diverged: when origin's is ahead, the branch
// here moves up to it first. blocker is what keeps crew from the merge, for a call to
// settle: nothing of the merge is in the worktree. Call it without the ledger lock.
func mergeFor(placement branchPlacement, here, there, base, tip string) (merged, blocker string, err error) {
	wt, branch := placement.worktree, placement.branch
	on, err := checkedOut(wt)
	if err != nil {
		return "", "", fail("crew couldn't read which branch %s is on: %v", wt, err)
	}
	// A call can settle a worktree on the wrong branch, but not one crew can't read.
	if err := wrongBranch(branch, on, nil); err != nil {
		return "", err.Error(), nil
	}
	if gitOK(wt, "rev-parse", "--verify", "--quiet", "MERGE_HEAD") {
		return "", "the worktree holds a merge that was never finished", nil
	}
	// First the commits only origin's copy of the branch has, GitHub's "Update
	// branch" say. catchUp would fail the step where uncommitted changes are in
	// the way, and a call can settle those.
	if ahead(wt, there, here) {
		if blocker, err := moveToMerge(wt, branch, there); blocker != "" || err != nil {
			return "", blocker, err
		}
		here = there
	}
	return mergeOf(wt, branch, here, base, tip)
}

// mergeOf is the commit that merges theirs, a branch of origin's at tip, into the
// branch checked out in the worktree wt, which is at ours. It's ours when the
// branch holds tip already, and tip when that holds the branch.
// blocker is why git can't make the merge on its own, or can't bring it into the
// worktree. It fails with errBranchMoved when the branch has left ours by then.
//
// It changes neither the branch nor the worktree, so crew stopped partway leaves
// nothing half-made, and no option for git merge in the user's config, a strategy
// say, changes what's merged. As with GitHub's "Update branch", the repo's commit
// hooks don't run.
func mergeOf(wt, branch, ours, theirs, tip string) (merged, blocker string, err error) {
	switch {
	case holds(wt, ours, tip):
		return ours, "", nil
	case holds(wt, tip, ours):
		merged = tip
	default:
		var conflict string
		merged, conflict, err = mergeCommit(wt, ours, tip, fmt.Sprintf("Merge remote-tracking branch '%s' into %s", theirs, branch))
		if err != nil {
			return "", "", err
		}
		if conflict != "" {
			return "", fmt.Sprintf("the merge of %s conflicts %s", theirs, conflict), nil
		}
	}
	if at, _ := git(wt, "rev-parse", "HEAD"); at != ours || onBranch(wt, branch) != nil {
		return "", "", errBranchMoved
	}
	// Asked before the push, since a merge that can't come here isn't published.
	gitOK(wt, "update-index", "-q", "--refresh") // read-tree refuses files the index is behind on
	if out, err := gitCombined(wt, "read-tree", "--dry-run", "-m", "-u", ours, merged); err != nil {
		return "", stoppedMerge(theirs, whatGitSaid(string(out), err)), nil
	}
	return merged, "", nil
}

// moveToMerge fast-forwards the branch checked out in the worktree wt to the
// commit origin's copy of it is at. blocker is what git says is in the way
// there. It fails with errBranchMoved when the branch has a commit that one
// lacks, or isn't the one checked out.
func moveToMerge(wt, branch, commit string) (blocker string, err error) {
	if onBranch(wt, branch) != nil {
		return "", errBranchMoved
	}
	refused := moveUp(wt, branch, commit)
	at, _ := git(wt, "rev-parse", "refs/heads/"+branch)
	switch {
	case at == commit:
		return "", nil // even if refused: a post-merge hook took too long, once git had moved the branch
	case refused != nil && holds(wt, commit, at):
		return stoppedMerge("origin/"+branch, refused.Error()), nil
	}
	return "", errBranchMoved
}

// stoppedMerge is what a call is told of a merge of theirs that git couldn't
// bring into the worktree.
func stoppedMerge(theirs, said string) string {
	return fmt.Sprintf("git stopped the merge of %s: %s", theirs, said)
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
