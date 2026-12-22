package main

// The base check a BaseChecked step starts with: whether the task's branch and
// its PR are where the task belongs now, and what crew does when they aren't.
// It decides as crew check-base does (offBase), and moves the branch with crew
// restack's rebase, but on the branch here: whether origin takes the push
// holds up no step that doesn't need origin.

import (
	"fmt"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// checkBase puts the task's branch, and its PR, on the task's base before step
// starts, with no call. When it can't, it moves the task out of step instead,
// and moved is true:
//   - Conflicted, for a rebase that needs judgment;
//   - AskedBase, when only the lead can say what the base is.
//
// It goes by origin and GitHub as they are now, or as crew last read them when
// they don't answer. A PR it can't retarget yet is left for the next base
// check, except in HandingOver, which waits for it.
//
// Stopped anywhere, it leaves what the next one needs to finish: it decides
// from git, GitHub and the records again, and a rebase already made isn't due.
func (d driver) checkBase(step worker.BaseChecked) (moved bool, err error) {
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return false, err
	}
	held, err := d.worktreeLock(p, d.task)
	if err != nil {
		return false, err
	}
	defer held.Close()
	onGitHub, parentOnGitHub, err := d.readTaskPRs(p, d.task)
	d.noteWait("the base check goes by the PRs as crew last read them", err)
	unfetched := d.fetch()
	d.noteWait("the base check goes by origin as last fetched", unfetched)
	if unfetched != nil {
		// A parent GitHub says has merged is left for the next check: its merge
		// may not be in origin's base as last fetched, for a rebase to go onto.
		parentOnGitHub = nil
	}
	if err := d.settleRebase(); err != nil {
		return false, err
	}
	behind := d.catchUp()
	d.noteWait("the branch hasn't caught up with origin's", behind)

	defer d.unlock()
	if err := d.lock(); err != nil {
		return false, err
	}
	if err := d.noteBases(p, d.task, onGitHub, parentOnGitHub, "crew drive"); err != nil {
		return false, err
	}
	if err := d.noteRestacked(p); err != nil {
		return false, err
	}
	off, err := d.offBase(p, d.task)
	if err != nil {
		return false, err
	}
	switch {
	case off.abandoned != "":
		return true, d.askBase(step, fmt.Sprintf("%s, the task this branch is stacked on, was abandoned, so the branch has nowhere to move. What should its base be?", off.abandoned))
	case off.astray:
		return true, d.askBase(step, fmt.Sprintf("The PR has to move (%s), but the branch doesn't start on %s, so the PR would bring other commits there. What should its base be?", off.retarget, d.task.Base()))
	case off.rebase.reason != "":
		faces, err := d.rebaseHere(off)
		if err != nil {
			return false, err
		}
		if faces != "" {
			return true, d.ownMove(step, stepMove{"Conflicted", worker.Conflicted(step)}, faces)
		}
	}
	d.unlock()
	if unfetched == nil && behind == nil {
		d.noteWait("the branch isn't level with origin", d.pushBranch())
	}
	waits := d.retargetToBase(p)
	if _, handingOver := step.(worker.HandingOver); handingOver {
		return false, waits
	}
	d.noteWait("the PR doesn't target the task's base yet", waits)
	return false, nil
}

// settleRebase ends a rebase crew was stopped in, by an earlier base check or
// crew restack. crew restack may have pushed the rebase before it moved the
// branch here: then the branch moves to origin's. Otherwise it stays where it
// got to. Either way the worktree is on it again, and the check finds from git
// whether a rebase is still due.
func (d driver) settleRebase() error {
	records, err := d.task.Records()
	if err != nil {
		return fail("%v", err)
	}
	stopped, open := openRestack(records)
	if !open {
		return nil
	}
	rs, wt := stopped.Restack(), d.task.Worktree()
	gitOK(wt, "rebase", "--abort")
	here, there, err := d.tips()
	if err != nil {
		return err
	}
	_, pushed := rs.onOrigin(wt)
	var settled bool
	if pushed && here == rs.From {
		settled = switchTo(wt, "refs/heads/"+rs.Branch, there, "-C", rs.Branch, there)
	} else {
		settled = rs.reattach(wt, here)
	}
	if !settled {
		return fail("crew was stopped in %s's rebase, and couldn't check %s out again: read git status in %s", d.task.ID(), rs.Branch, wt)
	}
	return d.write("rebase settled", func(add func(Payload) Record) error {
		add(&RestackEnded{Restack: stopped.ID, Pushed: pushed})
		return nil
	})
}

// noteRestacked records the task's new base when its parent has merged and its
// branch is on what the parent merged into already: a call that settled a
// conflict rebased it, or a base check did, stopped before it recorded that.
// Call it with the ledger lock held.
func (d driver) noteRestacked(p *Project) error {
	idx := d.branches(p.Name)
	parent, stacked := idx.parentOf(d.task)
	if !stacked || parent.Status() != Merged {
		return nil
	}
	newBase := idx.effectiveBase(d.task)
	onto := idx.restackedOnto(d.task, p.Repo())
	if onto == "" {
		return nil
	}
	ls, err := d.task.read()
	if err != nil {
		return err
	}
	rs := &Restack{Onto: onto, NewBase: newBase, Retarget: newBase}
	if err := rs.recordBase(d.task, ls, fmt.Sprintf("restack (%s merged): the branch is on %s at %s already", parent.ID(), newBase, cut(onto, 12))); err != nil {
		return fail("%s: can't record its base: %v", d.task.ID(), err)
	}
	return d.commitWrite("restack " + d.task.ID())
}

// rebaseHere makes the rebase off says is due, on the branch here, and records
// the task's new base once it's made. Faces says what stopped a rebase that
// needs judgment, which leaves the branch and the worktree as they were. When
// it fails partway, the restack it recorded stays open, for the next base
// check to settle. Call it with the ledger lock held.
func (d driver) rebaseHere(off offBase) (faces string, err error) {
	t, r, wt := d.task, off.rebase, d.task.Worktree()
	if faces, err := r.inTheWay(t, wt); faces != "" || err != nil {
		return faces, err
	}
	tip, err := git(wt, "rev-parse", "HEAD")
	if err != nil {
		return "", fail("can't rebase %s: git rev-parse HEAD failed in %s", t.ID(), wt)
	}
	_, retargetTo := r.afterPush(t, off.retarget)
	rs := r.record(t, tip, retargetTo)
	var started Record
	err = d.record("rebase", func(add func(Payload) Record) error {
		started = add(rs)
		return nil
	})
	if err != nil {
		return "", fail("can't rebase %s: can't record it: %v", t.ID(), err)
	}
	rebased, faces, err := r.run(t, wt, tip)
	if err != nil {
		return "", err
	}
	if faces == "" {
		if err := d.moveOnto(rs, rebased); err != nil {
			return "", err
		}
	}
	err = d.record("rebase ended", func(add func(Payload) Record) error {
		add(&RestackEnded{Restack: started.ID})
		return nil
	})
	if err != nil {
		return "", fail("couldn't record how %s's rebase ended: %v", t.ID(), err)
	}
	return faces, nil
}

// moveOnto moves the branch here to rebased, the result of rs, and records the
// task's new base.
func (d driver) moveOnto(rs *Restack, rebased string) error {
	t, wt := d.task, d.task.Worktree()
	if !switchTo(wt, "refs/heads/"+rs.Branch, rebased, "-C", rs.Branch, rebased) {
		return fail("rebased %s, but couldn't move %s here to %s: read git status in %s", t.ID(), rs.Branch, cut(rebased, 12), wt)
	}
	ls, err := t.read()
	if err == nil {
		err = rs.recordBase(t, ls, fmt.Sprintf("restack (%s): crew rebased the branch here onto %s at %s", rs.Reason, rs.NewBase, cut(rs.Onto, 12)))
	}
	if err != nil {
		return fail("rebased %s onto %s, but couldn't record its base: %v", t.ID(), rs.NewBase, err)
	}
	return nil
}

// askBase asks the lead what the task's base should be, and moves the task
// from step to wait on the answer, in one commit. Call it with the ledger lock
// held.
func (d driver) askBase(step worker.BaseChecked, text string) error {
	q := Question{Kind: QuestionBase, Asker: "crew", For: "lead", Text: text}
	var asked Record
	next := stepMove{name: "AskedBase"}
	err := d.record("from "+step.Name(), func(add func(Payload) Record) error {
		asked = add(&q)
		next.to = worker.AskedBase(step, asked.ID)
		stepped, err := d.stepped(next)
		if err != nil {
			return err
		}
		add(stepped)
		return nil
	})
	if err != nil {
		return fail("%s goes no further: crew couldn't record its question about the task's base: %v", d.task.ID(), err)
	}
	d.list(asked)
	d.printf("%s: %s, now %s\n", d.task.ID(), next.name, next.to.Name())
	return nil
}

// retargetToBase points the task's PR at its base when it targets another
// branch. It waits until origin's branch is on that base, so the PR never
// shows commits that aren't the task's own, and until GitHub takes it.
func (d driver) retargetToBase(p *Project) error {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return err
	}
	t, base := d.task, d.task.Base()
	reason := d.branches(p.Name).retargetReason(t, p.Repo())
	if reason == "" {
		return nil
	}
	if !gitOK(p.Repo(), "merge-base", "--is-ancestor", t.Get("base_sha"), "refs/remotes/origin/"+t.Branch()) {
		return wait{fmt.Sprintf("%s, and origin doesn't have the branch on %s yet", reason, base)}
	}
	refused, err := d.retargetUnlocked(p, t, reason, base)
	if err != nil {
		return err
	}
	if refused != nil {
		return wait{refused.Error()}
	}
	t.Touch()
	return d.commitWrite("retarget " + t.ID())
}
