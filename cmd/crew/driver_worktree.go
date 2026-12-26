package main

// How the driver makes a task's worktree when it isn't on this machine: the task
// moved here from another, say, or someone removed the folder
// (plans/worker-state-machine.md, "Another machine"). A task gets one only when
// the driver is about to work in it. Until then git works on the task's branch
// in the project's clone (branchDir).

import (
	"cmp"
	"fmt"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// worktreeWait is the wait for a worktree crew can't make for now.
func worktreeWait(why string) wait { return wait{"its worktree", why} }

// worksInWorktree says whether what the driver does next with the task at p
// needs its worktree. A task that waits on someone needs none until it has a move
// to make, but for a restack to settle. One that's over never does.
func worksInWorktree(p taskPlace) bool {
	_, ongoing := p.step.(worker.Ongoing)
	_, resting := p.step.(worker.Resting)
	_, restacking := openRestack(p.records)
	return ongoing && p.over == nil && (!resting || restacking)
}

// needWorktree makes the task's worktree when it isn't on this machine. When it
// can't, it fails with a wait, and has lost nothing: the next driver tries again.
// A worktree that's here is left as it is.
func (d driver) needWorktree() error {
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	records, err := d.task.Records()
	if err != nil {
		return fail("%v", err)
	}
	begun, unfinished := unfinishedWorktree(records, d.Host)
	if !unfinished && p.isWorktree(d.task.Worktree()) {
		return nil
	}
	held, err := d.worktreeLock(p, d.task)
	if err != nil {
		return err
	}
	defer held.Close()
	// It changes the clone before it takes the ledger lock, which checks the
	// host too late for that.
	if err := d.requireHost(); err != nil {
		return err
	}
	if err := d.refuseIfOver(); err != nil {
		return err
	}
	wt := p.taskWorktree(d.task)
	if unfinished {
		if err := d.removeUnfinished(p, wt); err != nil {
			return err
		}
	}
	// The task was here before it went to another machine, whose path it names:
	// this is the worktree it left.
	left := d.task.Worktree() != "" && p.isWorktree(wt)
	if exists(wt) && !left {
		return worktreeWait(fmt.Sprintf("crew makes it at %s, and something else is there: move it or remove it", wt))
	}
	if err := d.bringBranch(p); err != nil {
		return err
	}
	if left {
		return d.recordWorktree(wt)
	}
	return d.makeWorktree(p, wt, begun.ID)
}

// removeUnfinished removes what a setup that didn't finish left at wt. No call
// ever ran there.
func (d driver) removeUnfinished(p *Project, wt string) error {
	// git locks a worktree while it makes it, and one that was killed left it so.
	gitOK(p.Repo(), "worktree", "unlock", wt)
	if !p.isWorktree(wt) {
		return nil
	}
	log := p.worktreeLog(d.task)
	switch removed, err := p.worktreeRemove(wt, true, log); {
	case err != nil:
		return worktreeWait(err.Error())
	case !removed:
		return worktreeWait(fmt.Sprintf("its last setup didn't finish, and crew couldn't remove what that left at %s (%s may say why)", wt, log))
	}
	return nil
}

// bringBranch has the task's branch here, with every commit it has here or on
// origin, for a worktree about to be made on it. A branch that's in neither
// place starts from the task's base. It waits when origin can't say what it has,
// and for a person when the two have gone different ways. A spike's branch is
// never pushed, so only the one here counts.
func (d driver) bringBranch(p *Project) error {
	repo, branch := p.Repo(), d.task.Branch()
	spike := d.task.Kind() == KindSpike
	if spike && hasBranch(repo, branch) {
		return nil
	}
	if err := d.fetch(); err != nil {
		return err
	}
	if !spike {
		if err := d.catchUp(); err != nil {
			return worktreeWait(err.Error())
		}
	}
	if !hasBranch(repo, branch) {
		return d.startBranch(p)
	}
	here, there, err := tips(repo, branch)
	if err != nil {
		return err
	}
	if diverged := waitIfDiverged(repo, branch, here, there); diverged != nil {
		return wait{"a person", fmt.Sprintf("%s here and on origin differ, and crew can't tell how to bring them together: %v", branch, diverged)}
	}
	return nil
}

// startBranch starts the task's branch from its base on origin, and records
// where. The record comes first, so a branch that's here always has it right.
func (d driver) startBranch(p *Project) error {
	branch, base := d.task.Branch(), cmp.Or(d.branches(p.Name).effectiveBase(d.task), p.DefaultBranch())
	start, err := git(p.Repo(), "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+base+"^{commit}")
	if err != nil {
		return originWait(fmt.Sprintf("origin has no branch %s, which %s starts from", base, branch))
	}
	if err := d.setKey("base_sha", start, "its branch starts over"); err != nil {
		return err
	}
	if out, err := gitCombined(p.Repo(), "branch", "--no-track", branch, start); err != nil {
		return worktreeWait(fmt.Sprintf("git couldn't start %s: %s", branch, whatGitSaid(string(out), err)))
	}
	d.printf("%s: %s is neither here nor on origin, so it starts over from %s\n", d.task.ID(), branch, base)
	return nil
}

// makeWorktree makes the task's worktree at wt, on its branch, and records it
// once its setup has finished. begun is the record of an earlier try that
// didn't, or "". It holds no ledger lock while the worktree tool's hooks run.
func (d driver) makeWorktree(p *Project, wt, begun string) error {
	if begun == "" {
		err := d.write("begins its worktree", func(add func(Payload) Record) error {
			begun = add(&WorktreeBegun{Host: d.Host}).ID
			return nil
		})
		if err != nil {
			return fail("crew couldn't record that it begins %s's worktree: %v", d.task.ID(), err)
		}
	}
	err := p.worktreeCreate(wt, d.task.Branch(), "", p.worktreeLog(d.task), d.out())
	if err == nil {
		err = p.copyIntoWorktree(wt)
	}
	if err != nil {
		why := err.Error()
		if exists(wt) {
			why += "\nIts setup didn't finish: the next driver removes " + wt + " and makes it again"
		}
		return worktreeWait(why)
	}
	return d.recordWorktree(wt, &WorktreeMade{Begun: begun})
}

// recordWorktree records that the task's worktree is at wt, with what goes on
// record beside that.
func (d driver) recordWorktree(wt string, also ...Payload) error {
	err := d.setKey("worktree", wt, "its worktree is here", also...)
	if err == nil {
		d.printf("%s: its worktree is at %s\n", d.task.ID(), wt)
	}
	return err
}

// setKey sets one of the task's front-matter keys and adds also to its records,
// in one commit that says what.
func (d driver) setKey(key, value, what string, also ...Payload) error {
	defer d.unlock()
	err := d.lock()
	if err == nil {
		err = d.task.Set(key, value)
	}
	if err == nil && len(also) == 0 {
		err = d.commitWrite(what)
	} else if err == nil {
		err = d.record(what, func(add func(Payload) Record) error {
			for _, p := range also {
				add(p)
			}
			return nil
		})
	}
	if err != nil {
		return fail("crew couldn't record %s's %s: %v", d.task.ID(), key, err)
	}
	return nil
}

// worktreeOf is t's worktree on this machine, or "" when it has none: the one it
// records, or, when that's another machine's, one it left here before it moved.
func (p *Project) worktreeOf(t Task) string {
	for _, wt := range []string{t.Worktree(), p.taskWorktree(t)} {
		if p.isWorktree(wt) {
			return wt
		}
	}
	return ""
}

// branchDir is where git works on t's branch: in its worktree, or in the
// project's clone while there's none on this machine.
func (p *Project) branchDir(t Task) string { return cmp.Or(p.worktreeOf(t), p.Repo()) }

// isWorktree says whether dir is the top folder of a worktree of the project's
// clone.
func (p *Project) isWorktree(dir string) bool {
	if dir == "" || !isDir(dir) {
		return false
	}
	inside, err := git(dir, "rev-parse", "--show-prefix")
	if err != nil || inside != "" {
		return false
	}
	repo, ok := repoRoot(dir)
	return ok && sameFile(repo, p.Repo())
}

// hasBranch says whether the clone repo has the branch.
func hasBranch(repo, branch string) bool {
	return gitOK(repo, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
}

// catchUpInClone is catchUp for a branch with no worktree on this machine: it
// moves the branch alone, or makes it when it isn't here and origin has it.
func (p *Project) catchUpInClone(branch string) error {
	repo := p.Repo()
	origins := "refs/remotes/origin/" + branch
	if hasBranch(repo, branch) {
		here, there, err := tips(repo, branch)
		if err != nil || !ahead(repo, there, here) {
			return err
		}
	} else if !gitOK(repo, "show-ref", "--verify", "--quiet", origins) {
		return nil
	}
	p.pruneWorktrees() // git moves no branch that a worktree has checked out, even one that's gone
	if out, err := gitCombined(repo, "branch", "--quiet", "--no-track", "--force", branch, origins); err != nil {
		return fmt.Errorf("crew couldn't bring %s level with origin's: %s", branch, whatGitSaid(string(out), err))
	}
	return nil
}
