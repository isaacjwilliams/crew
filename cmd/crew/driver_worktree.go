package main

// How the driver makes a task's worktree when it isn't on this machine: the task
// moved here from another, say, or someone removed the folder
// (plans/worker-state-machine.md, "Another machine"). A task gets one only when
// the driver is about to work in it or has commits to push from it, or a stop or a
// release needs it to record its move, which names the branch's head there. Until
// then git works on the task's branch in the project's clone.

import (
	"cmp"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// worktreeWait is the wait for a worktree crew can't make for now.
func worktreeWait(why string) wait { return wait{"its worktree", why} }

// personWait is the wait for a person to settle what crew's records don't.
func personWait(why string) wait { return wait{"a person", why} }

// worksInWorktree says whether the driver needs the worktree of the task at p
// whatever it does there next: the task isn't over, and its step isn't a resting
// one, or a restack is open. A push needs it too (lacksWorktree), and a path that
// moves a task on from a resting step calls needWorktree itself.
func worksInWorktree(p taskPlace) bool {
	_, ongoing := p.step.(worker.Ongoing)
	_, resting := p.step.(worker.Resting)
	_, restacking := openRestack(p.records)
	return ongoing && p.over == nil && (!resting || restacking)
}

// hasFinishedWorktree says whether the worktree the task has on record is on this
// machine, and its setup here has finished. records are the task's.
func (d driver) hasFinishedWorktree(p *Project, records []Record) bool {
	_, unfinished := unfinishedWorktree(records, d.Host)
	return !unfinished && p.isWorktree(d.task.Worktree())
}

// lacksWorktree says whether the task at place has something to do that needs its
// worktree, a push included, and has no finished one here.
func (d driver) lacksWorktree(place taskPlace) (bool, error) {
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return false, err
	}
	return !d.hasFinishedWorktree(p, place.records) && (worksInWorktree(place) || d.hasWorkToPush(p, place)), nil
}

// makeLackingWorktree makes the worktree the task at place lacks (lacksWorktree). made is
// whether it lacked one.
func (d driver) makeLackingWorktree(place taskPlace) (made bool, err error) {
	if lacks, err := d.lacksWorktree(place); err != nil || !lacks {
		return false, err
	}
	err = d.needWorktree()
	return err == nil, err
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
	if d.hasFinishedWorktree(p, records) {
		return nil
	}
	begun, unfinished := unfinishedWorktree(records, d.Host) // begun is empty with none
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
	// A task that was on this machine before, and names another's path now, left
	// its worktree here. One that names no path left none: a worktree there may be
	// from a crew command that failed while it made it.
	leftHere := d.task.Worktree() != "" && p.isWorktree(wt)
	if exists(wt) && !leftHere {
		return worktreeWait(fmt.Sprintf("crew makes it at %s, and something else is there: move it or remove it", wt))
	}
	stopped, restacking := openRestack(records)
	// A restack crew was stopped in may have left it on no branch. Settling the
	// restack puts it back on the task's.
	if leftHere && !(restacking && detached(wt)) {
		if err := onBranch(wt, d.task.Branch()); err != nil {
			return worktreeWait(fmt.Sprintf("crew can't use %s: %v", wt, err))
		}
	}
	if restacking {
		err = d.bringStoppedRestack(p, stopped)
	} else {
		err = d.bringBranch(p)
	}
	if err != nil {
		return err
	}
	if leftHere {
		return d.recordWorktree(wt)
	}
	return d.makeWorktree(p, wt, begun.ID)
}

// removeUnfinished has the worktree tool remove the worktree that a setup left
// unfinished at wt, where no call ever ran. What it won't remove waits for a
// person: a worktree git still locks, as when it was killed making it, or a
// folder git hadn't made a worktree yet.
func (d driver) removeUnfinished(p *Project, wt string) error {
	refused := ""
	if p.isWorktree(wt) {
		var err error
		if refused, err = p.worktreeRemove(wt, true, p.worktreeLog(d.task)); err != nil {
			return worktreeWait(err.Error())
		}
	}
	if !exists(wt) {
		return nil
	}
	why := fmt.Sprintf("its last setup didn't finish, and crew can't remove what's at %s. If git has it locked, run: git -C %s worktree unlock %s. Remove it yourself only if the next driver still can't", wt, p.Repo(), wt)
	if refused != "" {
		why += ". The worktree tool says:\n" + refused
	}
	return worktreeWait(why)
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
		return personWait(fmt.Sprintf("%s here and on origin differ, and crew can't tell how to bring them together: %v", branch, diverged))
	}
	return nil
}

// bringStoppedRestack is bringBranch for a task whose restack crew was stopped in.
// It leaves the branch here and origin's where they are, for settleRestack to bring
// together in the worktree, and makes the one here from origin's when there's none.
func (d driver) bringStoppedRestack(p *Project, stopped Item) error {
	if err := d.fetch(); err != nil {
		return err
	}
	repo, branch := p.Repo(), d.task.Branch()
	if err := d.checkStoppedRestack(repo, stopped); err != nil {
		return err
	}
	if hasBranch(repo, branch) {
		return nil
	}
	if err := p.catchUpInClone(branch); err != nil {
		return worktreeWait(err.Error())
	}
	return nil
}

// checkStoppedRestack waits for a person unless the record of stopped, a restack crew
// was stopped in, says how to finish it. It does when the branch here and origin's, in
// repo as last fetched, are each at the commit the rebase made or where the restack
// found them: one has the rebase and the other can follow, or neither has and it can
// be made again. The branch may also be missing here, as on another machine. When
// origin lacks it too, its commits may be on the machine that had the task before.
func (d driver) checkStoppedRestack(repo string, stopped Item) error {
	rs, made, branch := stopped.Restack(), rebasedCommit(stopped), d.task.Branch()
	unclear := func(format string, args ...any) error {
		id, why := d.task.ID(), fmt.Sprintf(format, args...)
		return personWait(fmt.Sprintf("crew was stopped in %s's restack, and its record doesn't say how to finish it: %s. Look at both branches, then run crew restack %s --finish: it settles the restack, or says what to do first, and drops no commits", id, why, id))
	}
	if !hasBranch(repo, branch) && !gitOK(repo, "show-ref", "--verify", "--quiet", "refs/remotes/origin/"+branch) {
		return personWait(fmt.Sprintf("crew was stopped in %s's restack of %s, which it found at %s. The task's branch, %s, is neither here nor on origin: make it here again at its last commit, fetched from the machine that has it if this one doesn't", d.task.ID(), rs.Branch, rs.From, branch))
	}
	if branch != rs.Branch {
		return unclear("it moved %s, and the task's branch is %s now", rs.Branch, branch)
	}
	if made != "" && !hasCommit(repo, made) {
		return unclear("it made %s, a commit this machine doesn't have", made)
	}
	onRecord := func(tip string) bool { return tip != "" && (tip == rs.From || tip == made) }
	here, _ := commitOf(repo, "refs/heads/"+branch)
	there := rs.tipOnOrigin(repo)
	// Origin's may also be behind where the restack found the branch here, or be
	// missing: then it has nothing of its own to lose.
	originHasNothingNew := here != "" && (there == "" || holds(repo, rs.From, there))
	switch {
	case here != "" && !onRecord(here):
		return unclear("%s here is at %s, which it doesn't name", branch, here)
	case !onRecord(there) && !originHasNothingNew:
		return unclear("origin's %s is at %s, which it doesn't name", branch, there)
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
			why += "\nIts setup didn't finish: the next driver removes " + wt + ", and makes it again"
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
	if dir == "" {
		return false
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	// git gives the top of the worktree that dir is in, then the clone's .git. dir is
	// that top only when the first line is dir itself. ownRepo and repoRoot ask these
	// too, but with a git each.
	out, err := git(dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir")
	common, isTop := strings.CutPrefix(out, resolved+"\n")
	return err == nil && isTop && sameFile(filepath.Dir(common), p.Repo())
}

// hasBranch says whether the clone repo has the branch. It asks git, where commitOf would
// read a file: git also says no for a branch at a commit the clone lacks.
func hasBranch(repo, branch string) bool {
	return gitOK(repo, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
}
