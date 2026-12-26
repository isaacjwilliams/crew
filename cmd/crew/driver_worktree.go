package main

// How the driver makes a task's worktree when it isn't on this machine: the task
// moved here from another, say, or someone removed the folder
// (plans/worker-state-machine.md, "Another machine"). A task gets one only when
// the driver is about to work in it. Until then git works on the task's branch
// in the project's clone.

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// worktreeWait is the wait for a worktree crew can't make for now.
func worktreeWait(why string) wait { return wait{"its worktree", why} }

// worksInWorktree says whether the driver needs the worktree of the task at p
// whatever it does there next: the task isn't over, and its step isn't a resting
// one, or a restack is open. A path that moves a task on from a resting step
// calls needWorktree itself.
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
	if d.finishedWorktree(p, records) != "" {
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
	begun, unfinished := unfinishedWorktree(records, d.Host) // begun is empty with none
	if unfinished {
		if err := d.removeUnfinished(p, wt); err != nil {
			return err
		}
	}
	// A task that was on this machine before, and names another's path now, left
	// its worktree here. One that names no path left none: a worktree there may be
	// from a crew command that failed while it made it.
	leftHere := d.task.Worktree() != "" && p.isWorktree(wt)
	if exists(wt) && !leftHere {
		return worktreeWait(fmt.Sprintf("crew makes it at %s, and something else is there: move it or remove it", wt))
	}
	// A stopped restack leaves it on no branch until the driver settles that.
	stopped, restacking := openRestack(records)
	if leftHere && !restacking {
		if err := onBranch(wt, d.task.Branch()); err != nil {
			return worktreeWait(fmt.Sprintf("crew can't use %s: %v", wt, err))
		}
	}
	if err := d.bringBranch(p, stopped.Restack()); err != nil {
		return err
	}
	if leftHere {
		return d.recordWorktree(wt)
	}
	return d.makeWorktree(p, wt, begun.ID)
}

// removeUnfinished removes what a setup that didn't finish left at wt. No call
// ever ran there.
func (d driver) removeUnfinished(p *Project, wt string) error {
	if !p.isWorktree(wt) {
		return p.removePartial(wt)
	}
	// git locks a worktree while it makes it, and one that was killed left it so.
	gitOK(p.Repo(), "worktree", "unlock", wt)
	log := p.worktreeLog(d.task)
	switch removed, err := p.worktreeRemove(wt, true, log); {
	case err != nil:
		return worktreeWait(err.Error())
	case !removed:
		return worktreeWait(fmt.Sprintf("its last setup didn't finish, and crew couldn't remove what that left at %s (%s may say why)", wt, log))
	}
	return nil
}

// removePartial removes a folder at wt that git was killed while it made or
// removed, and so won't remove as a worktree. It's git's when the clone still
// lists it, or when it's empty, as git makes it. Any other folder may be
// someone's, and stays. When the folder is gone already, only git's lock on it
// is left to undo.
func (p *Project) removePartial(wt string) error {
	if exists(wt) && !p.listsWorktree(wt) {
		os.Remove(wt) // fails unless it's empty
		return nil
	}
	if err := os.RemoveAll(wt); err != nil {
		return worktreeWait(fmt.Sprintf("its last setup didn't finish, and crew couldn't remove what that left: %v", err))
	}
	// While it's locked, git neither forgets it nor makes another there. Unlocked
	// last, so that git still lists it if crew is stopped partway.
	gitOK(p.Repo(), "worktree", "unlock", wt)
	return nil
}

// bringBranch has the task's branch here, with every commit it has here or on
// origin, for a worktree about to be made on it. A branch that's in neither
// place starts from the task's base. It waits when origin can't say what it has,
// and for a person when the two have gone different ways, unless it's by stopped,
// the restack crew was stopped in, if any: once there's a worktree, settleRestack
// brings the branch here to a rebase that crew pushed. A spike's branch is never
// pushed, so only the one here counts.
func (d driver) bringBranch(p *Project, stopped *Restack) error {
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
	if stopped != nil && stopped.madeIn(repo, there) {
		return nil
	}
	if diverged := waitIfDiverged(repo, branch, here, there); diverged != nil {
		return wait{"a person", fmt.Sprintf("%s here and on origin differ, and crew can't tell how to bring them together: %v", branch, diverged)}
	}
	return nil
}

// startBranch starts the task's branch from its base on origin. It
// writes base_sha before it makes the branch, so a branch that's here always has
// the right one.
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
	d.logLine(fmt.Sprintf("started %s from origin/%s: it was neither here nor on origin", branch, base))
	return nil
}

// logLine writes line in the task's Log, for people, and commits it. crew has
// done what it says by then, so logLine only warns when it can't.
func (d driver) logLine(line string) {
	defer d.unlock()
	err := d.lock()
	if err == nil {
		err = d.task.Log(line)
	}
	if err == nil {
		err = d.commitWrite(line)
	}
	if err != nil {
		d.warn("crew couldn't log %q in %s: %v", line, d.task.Path, err)
	}
}

// makeWorktree makes the task's worktree at wt, on its branch, and records it
// once its setup has finished. begunID is the record of an earlier try that
// didn't, or "". It holds no ledger lock while the worktree tool's hooks run.
func (d driver) makeWorktree(p *Project, wt, begunID string) error {
	if begunID == "" {
		err := d.write("begins its worktree", func(add func(Payload) Record) error {
			begunID = add(&WorktreeBegun{Host: d.Host}).ID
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
	return d.recordWorktree(wt, &WorktreeMade{Begun: begunID})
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
// in one commit that says what. When it fails, the key may stay set, which does no
// harm: base_sha is written again before the branch is made, and a worktree isn't
// taken as finished while its worktree_begun record is open.
func (d driver) setKey(key, value, what string, also ...Payload) error {
	err := d.write(what, func(add func(Payload) Record) error {
		for _, p := range also {
			add(p)
		}
		return d.task.Set(key, value)
	})
	if err != nil {
		return fail("crew couldn't record %s's %s: %v", d.task.ID(), key, err)
	}
	return nil
}

// finishedWorktree is the worktree the task has on record, or "" when it isn't on
// this machine or its setup here hasn't finished. Calls and pushes run only there.
func (d driver) finishedWorktree(p *Project, records []Record) string {
	if _, unfinished := unfinishedWorktree(records, d.Host); unfinished || !p.isWorktree(d.task.Worktree()) {
		return ""
	}
	return d.task.Worktree()
}

// worktreeOf is t's worktree on this machine, or "" when it has none: the one it
// records, or one at this machine's path when that isn't here. It's where the
// task's branch may be checked out, so moving the branch has to go through it.
func (p *Project) worktreeOf(t Task) string {
	for _, wt := range []string{t.Worktree(), p.taskWorktree(t)} {
		if p.isWorktree(wt) {
			return wt
		}
	}
	return ""
}

// isWorktree says whether dir is the top folder of a worktree of the project's
// clone.
func (p *Project) isWorktree(dir string) bool {
	if dir == "" || ownRepo(dir) != nil {
		return false
	}
	repo, ok := repoRoot(dir)
	return ok && sameFile(repo, p.Repo())
}

// listsWorktree says whether the project's clone lists a worktree at wt, a folder
// that exists, even one that git can't work in.
func (p *Project) listsWorktree(wt string) bool {
	out, _ := git(p.Repo(), "worktree", "list", "--porcelain")
	return slices.ContainsFunc(strings.Split(out, "\n"), func(l string) bool {
		path, ok := strings.CutPrefix(l, "worktree ")
		return ok && sameFile(path, wt)
	})
}

// hasBranch says whether the clone repo has the branch.
func hasBranch(repo, branch string) bool {
	return gitOK(repo, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
}
