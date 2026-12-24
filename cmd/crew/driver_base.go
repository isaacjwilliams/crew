package main

// The base check a BaseChecked step starts with: whether the task's branch and
// its PR are where the task belongs now, and what crew does when they aren't.
// It reads where they are as crew check-base does (offBase), but has a branch
// that starts off its base settled even when its PR needn't move, which
// check-base lets through. It moves the branch with crew restack's rebase, but
// on the branch here: whether origin takes the push holds up no step that
// doesn't need origin.

import (
	"errors"
	"fmt"
	"os"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// checkBase puts the task's branch, and its PR, on the task's base before step,
// which place is at, starts. When it can't, it moves the task out of step
// instead, and leftStep is true:
//   - Conflicted, for a move of the branch that needs judgment;
//   - AskedBase, when only the lead can say what the base is.
//
// It checks a step that makes a call only until the first one starts: a call
// that runs again carries on from the last one's work, and from why crew
// refused it. A restack crew was stopped in is settled first either way
// (settleRestack), since no call can work in the worktree it left.
//
// When the check leaves the task at step, it still fails if the worktree is off
// the task's branch, so no call starts in another branch's checkout.
//
// What crew couldn't read or do is left for the next base check, except in
// HandingOver, which needs all of it: it waits for origin or GitHub, and fails
// on anything else.
func (d driver) checkBase(place taskPlace, step worker.BaseChecked) (leftStep bool, err error) {
	calling := len(callsOn(place.records, func(c *Called) bool { return c.Step == place.at.ID })) > 0
	if _, restacking := openRestack(place.records); calling && !restacking {
		return false, nil
	}
	p, held, err := d.holdWorktree()
	if err != nil {
		return false, err
	}
	defer held.Close()
	if calling {
		return false, nil // the call carries on from the last one's work
	}
	ways := waysOut{
		conflicted: func(why string) error { return d.conflicted(step, why) },
		abandoned:  func(parent string) error { return d.askBase(step, parent) },
	}
	baseSet := baseJustSet(place.records, place.at)
	var undone error
	err = untilPlaced(func() (err error) {
		leftStep, undone, err = d.readThenPutOnBase(p, ways, baseSet)
		return err
	})
	if leftStep || err != nil {
		d.noteWait("the next base check has more to do", undone)
		return leftStep, err
	}
	fault := d.offBranchFault()
	if _, handingOver := step.(worker.HandingOver); handingOver {
		// A hand-over fails on every fault in what's left undone, and otherwise waits.
		fault = errors.Join(faultsIn(undone), fault)
		if fault == nil {
			return false, undone // drive logs the waits
		}
	}
	d.noteWait("the next base check has more to do", undone)
	return false, fault
}

// holdWorktree takes the task's worktree lock, for a step's work on the branch
// or the PR, and settles any restack crew was stopped in there (settleRestack).
// Close held to let the lock go.
func (d driver) holdWorktree() (p *Project, held *os.File, err error) {
	p, err = d.loadProject(d.task.Project())
	if err != nil {
		return nil, nil, err
	}
	held, err = d.worktreeLock(p, d.task)
	if err != nil {
		return nil, nil, err
	}
	if err := d.settleRestack(p); err != nil {
		held.Close()
		return nil, nil, err
	}
	return p, held, nil
}

// offBranchFault is why no step may start in the task's worktree: it isn't on
// the task's branch. It's nil when it is.
func (d driver) offBranchFault() error {
	wt := d.task.Worktree()
	on, unread := checkedOut(wt)
	err := wrongBranch(d.task.Branch(), on, unread)
	if err == nil {
		return nil
	}
	if unread == nil {
		if on == "" {
			on = "no branch"
		}
		err = fmt.Errorf("%w; %s is on %s", err, wt, on)
	}
	return fail("%s goes no further: %v", d.task.ID(), err)
}

// settleRestack settles a restack that crew was stopped in, if one is open,
// whether a base check or crew restack was making it. It keeps a rebase that was
// made, and records the task's base for it. When none was, the branch is where it
// was, and putOnBase makes the rebase if it's still due. The worktree is on a
// branch again, or settleRestack fails. Call it with the task's worktree lock
// held, and without the ledger lock.
func (d driver) settleRestack(p *Project) error {
	records, err := d.task.Records()
	if err != nil {
		return fail("%v", err)
	}
	stopped, open := openRestack(records)
	if !open {
		return nil
	}
	// It changes the worktree before it takes the ledger lock, which checks
	// the host too late for that.
	if err := d.requireHost(); err != nil {
		return err
	}
	id, wt, rs := d.task.ID(), p.taskWorktree(d.task), stopped.Restack()
	// The task file may name another worktree by now, where a rebase isn't
	// crew's to abort, and where the step's call would start.
	if !p.worktreeHere(d.task) {
		return fail("crew was stopped in %s's restack, and can settle it only in the task's own worktree, %s: check that it's there, and that the task file names it", id, wt)
	}
	gitOK(wt, "rebase", "--abort") // what git was still making was never pushed
	rebased, err := d.takeRebase(wt, stopped.Record)
	if err != nil {
		return err
	}
	here, _ := git(wt, "rev-parse", "--verify", "refs/heads/"+rs.Branch)
	if !rs.reattach(wt, here) {
		return fail("crew was stopped in %s's restack, and couldn't check %s out again: read git status in %s", id, rs.Branch, wt)
	}

	defer d.unlock()
	if err := d.lock(); err != nil {
		return err
	}
	if rebased {
		if err := d.recordSettled(rs); err != nil {
			return fail("crew was stopped in %s's restack, and couldn't record its base: %v", id, err)
		}
	}
	// crew restack pushes its rebase before the branch here moves to it. A base
	// check's rebase goes out later, with the driver's next push.
	pushed := rebased && stopped.By != byCrewDrive
	err = d.record("restack settled", func(add func(Payload) Record) error {
		add(&RestackEnded{Restack: stopped.ID, Pushed: pushed})
		return nil
	})
	if err != nil {
		return fail("couldn't record how %s's restack ended: %v", id, err)
	}
	return nil
}

// takeRebase says whether the rebase that crew was stopped in was made. When
// it's only on origin, it moves the branch here, checked out in the worktree wt,
// to it. A driver pushes a rebase once the branch here is on it, but crew restack
// pushes first. So when crew restack's isn't here, only origin can say, and
// takeRebase waits for it: a second rebase could never be pushed over the first.
func (d driver) takeRebase(wt string, stopped Record) (made bool, err error) {
	id, rs := d.task.ID(), stopped.Restack()
	branch := "refs/heads/" + rs.Branch
	if rs.madeIn(wt, branch) {
		return true, nil
	}
	if stopped.By == byCrewDrive {
		return false, nil
	}
	if err := d.fetch(); err != nil {
		// Still a wait when d.fetch's is: the next driver tries again.
		return false, fmt.Errorf("crew was stopped in %s's restack, and can't see whether origin has its rebase: %w", id, err)
	}
	// onOrigin's own answer isn't enough: a branch that merged its new base in
	// holds the commit it asks for.
	there, _ := rs.onOrigin(wt)
	if !rs.madeIn(wt, there) {
		return false, nil
	}
	if !gitOK(wt, "merge-base", "--is-ancestor", branch, rs.From) {
		return false, fail("crew was stopped in %s's restack after its push, and %s here has commits made since: in %s, move them onto origin/%s", id, rs.Branch, wt, rs.Branch)
	}
	if !rs.moveBranch(wt, there) {
		return false, fail("crew was stopped in %s's restack after its push, and couldn't move %s here to origin's: read git status in %s", id, rs.Branch, wt)
	}
	return true, nil
}

// recordSettled records the base of rs, whose rebase was made: the task's own
// commits start on the commit it moved the branch onto. That holds whatever
// base the task has been given since, so a base set since stays, and only
// base_sha moves. Call it with the ledger lock held.
func (d driver) recordSettled(rs *Restack) error {
	t := d.task
	ls, err := t.read()
	if err != nil {
		return err
	}
	base, _ := lookupKey(ls, "base")
	baseSHA, _ := lookupKey(ls, "base_sha")
	if t.Branch() != rs.Branch {
		return nil // rs says nothing of the branch the task has now
	}
	toRecord := *rs
	if base != rs.Base {
		toRecord.NewBase, toRecord.Retarget = base, ""
	}
	if base == toRecord.NewBase && baseSHA == rs.Onto {
		return nil // recorded before crew was stopped
	}
	return toRecord.recordBase(t, ls, fmt.Sprintf("restack (%s): crew was stopped once it had rebased the branch onto %s at %s", rs.Reason, rs.NewBase, cut(rs.Onto, 12)))
}

// baseJustSet says whether at, the task's newest step, was entered by the
// lead's answer to a question about the task's base.
func baseJustSet(records []Record, at Record) bool {
	before, _ := newest(records, func(r Record) bool { return r.Stepped() != nil && r.ID != at.ID })
	return before.Stepped() != nil && before.Stepped().Step == worker.BaseQuestion{}.Name()
}

// errPlacementChanged is work on the branch or the PR whose task got another
// placement while git or GitHub worked, with the ledger lock let go: what it did
// was for the old one, so it has to start over.
var errPlacementChanged = errors.New("where the task's branch belongs changed while crew worked on it")

// untilPlaced does work, and again each time the task's placement changed
// meanwhile (errPlacementChanged).
func untilPlaced(work func() error) error {
	for {
		if err := work(); !errors.Is(err, errPlacementChanged) {
			return err
		}
	}
}

// A branchPlacement is what the ledger says of where a task's branch belongs, and
// where it's worked on, which a base check and a merge of the base decide by.
// Another crew command can change any of it while git or GitHub works.
type branchPlacement struct {
	branch    string
	base      string // the branch it belongs on (effectiveBase)
	baseSHA   string // where it starts on that, as recorded
	abandoned string // the task it's stacked on (abandonedParent), when that was abandoned
	worktree  string
}

// branchPlacement is the task's placement now. Call it with the ledger lock held.
func (d driver) branchPlacement(p *Project) branchPlacement {
	t, idx := d.task, d.branches(p.Name)
	now := branchPlacement{branch: t.Branch(), base: idx.effectiveBase(t), baseSHA: t.Get("base_sha"), worktree: t.Worktree()}
	if gone, ok := idx.abandonedParent(t); ok {
		now.abandoned = gone.ID()
	}
	return now
}

// readThenPutOnBase is checkBase's work on the branch and the PR (putOnBase). It goes
// by origin and GitHub as they are now, or as crew last read them when they
// don't answer. undone is what it couldn't read or do, and why.
func (d driver) readThenPutOnBase(p *Project, ways waysOut, baseSet bool) (leftStep bool, undone, err error) {
	unread, unfetched, err := d.readBases(p)
	if err != nil {
		return false, nil, err
	}
	behind := d.catchUp()
	leftStep, undone, err = d.putOnBase(p, ways, baseSet, unfetched)
	return leftStep, errors.Join(unread, unfetched, behind, undone), err
}

// waysOut are the moves out of a step whose branch crew can't put on its base.
// Each lets go of the ledger lock.
type waysOut struct {
	conflicted func(why string) error    // moving the branch takes a call's judgment: why tells it what it faces
	abandoned  func(parent string) error // parent, the task it's stacked on, was abandoned, so the branch has nowhere to go
}

// putOnBase moves the task's branch onto its base, pushes it, and points its PR
// there, as far as each is due. When the branch can't go there, it moves the task
// out of its step by one of ways instead, and leftStep is true. undone is what
// waits, and why. baseSet says the lead has just set the task's base when crew
// asked (baseJustSet). unfetched is why the last fetch failed, or nil: with no fetch,
// putOnBase pushes nothing. It fails with errPlacementChanged when the task's
// placement changed meanwhile.
func (d driver) putOnBase(p *Project, ways waysOut, baseSet bool, unfetched error) (leftStep bool, undone, err error) {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return false, nil, err
	}
	if err := d.noteRestacked(p); err != nil {
		return false, nil, err
	}
	off, err := d.offBase(p, d.task)
	if err != nil {
		return false, nil, err
	}
	t, r, idx := d.task, off.rebase, d.branches(p.Name)
	placement := d.branchPlacement(p)
	parentMerged := placement.base != t.Base()
	switch {
	case off.abandoned != "":
		return true, nil, ways.abandoned(off.abandoned)
	case r.reason != "" && parentMerged && unfetched != nil && !r.holdsParentsWork(p.Repo()):
		// A rebase now would drop the parent's work from the branch.
		return false, originWait(r.reason + ", and crew couldn't fetch the merge to rebase onto it"), nil
	case off.astray, r.reason != "" && (baseSet || idx.leavesUnmergedParent(t, p.Repo())):
		// The branch has to leave the commits it was built on, an abandoned
		// parent's say, and its own work may need them: that takes judgment. On
		// another task's branch, one the lead has just set, a rebase can be due too.
		if idx.restackTarget(t, p.Repo()) == "" {
			return false, nil, fail("origin/%s doesn't exist, so there's nothing to move %s's branch onto", placement.base, t.ID())
		}
		return true, nil, ways.conflicted(fmt.Sprintf("the task's base is %s now, and the branch doesn't start there: move it, keeping only the task's own commits, the ones after %s", placement.base, placement.baseSHA))
	case r.reason != "":
		d.unlock() // git runs the repo's hooks
		stop, err := d.rebaseHere(p, off, placement)
		if err != nil {
			return false, nil, err
		}
		if err := d.lock(); err != nil {
			return false, nil, err
		}
		if stop.why == "" {
			placement.baseSHA = r.onto // the rebase was recorded
		}
		if d.branchPlacement(p) != placement {
			return false, nil, errPlacementChanged
		}
		if stop.why != "" {
			why := fmt.Sprintf("%s, and %s", r.reason, stop.why)
			if stop.detail != "" {
				why += ": " + stop.detail
			}
			return true, nil, ways.conflicted(why)
		}
	}
	d.unlock()
	if unfetched == nil {
		undone = d.pushBranch()
	}
	err = d.retargetToBase(p, placement)
	if w, waits := errors.AsType[wait](err); waits {
		return false, errors.Join(undone, w), nil
	}
	return false, undone, err
}

// readBases records what GitHub says of the PRs of the task and its parent, and
// where the branch starts on the parent's, after a fetch. What it can't read
// stays as crew last read it: unread says why for the PRs, and unfetched for
// origin.
func (d driver) readBases(p *Project) (unread, unfetched, err error) {
	onGitHub, parentOnGitHub, err := d.readTaskPRs(p, d.task)
	if err != nil {
		unread = originWait(err.Error())
	}
	unfetched = d.fetch()

	defer d.unlock()
	if err := d.lock(); err != nil {
		return unread, unfetched, err
	}
	return unread, unfetched, d.noteBases(p, d.task, onGitHub, parentOnGitHub, byCrewDrive)
}

// noteRestacked records the task's base when the branch has been moved onto it
// already (restackedOnto). Call it with the ledger lock held.
func (d driver) noteRestacked(p *Project) error {
	t, idx := d.task, d.branches(p.Name)
	onto := idx.restackedOnto(t, p.Repo())
	if onto == "" {
		return nil
	}
	base := idx.effectiveBase(t)
	rs := &Restack{Onto: onto, NewBase: base, Retarget: base}
	ls, err := t.read()
	if err == nil {
		err = rs.recordBase(t, ls, fmt.Sprintf("restack: the branch is on %s at %s already", base, cut(onto, 12)))
	}
	if err == nil {
		err = d.commitWrite("on its base")
	}
	if err != nil {
		return fail("%s goes no further: crew couldn't record its base: %v", t.ID(), err)
	}
	return nil
}

// rebaseHere makes the rebase off says is due, on the branch here, and records
// the task's new base once it's made. stop says what stopped a rebase that
// needs judgment, which leaves the branch and the worktree as they were. The
// restack it records stays open only when crew couldn't put the branch back, or
// couldn't finish the move: the next base check settles it (settleRestack). When
// the task isn't placed as it was once git is done, it leaves the branch as it
// was, and fails with errPlacementChanged. Call it without the ledger lock.
func (d driver) rebaseHere(p *Project, off offBase, placement branchPlacement) (stop rebaseStop, err error) {
	t, r, wt := d.task, off.rebase, placement.worktree
	if stop, err := r.inTheWay(t, wt); stop.why != "" || err != nil {
		return stop, err
	}
	tip, err := git(wt, "rev-parse", "HEAD")
	if err != nil {
		return rebaseStop{}, fail("can't rebase %s: git rev-parse HEAD failed in %s", t.ID(), wt)
	}
	_, retargetTo := r.afterPush(t, off.retarget)
	rs := r.record(t, tip, retargetTo)
	var started Record
	err = d.write("rebase", func(add func(Payload) Record) error {
		started = add(rs)
		return nil
	})
	if err != nil {
		return rebaseStop{}, fail("can't rebase %s: can't record it: %v", t.ID(), err)
	}
	noPush := func(string) error { return nil } // putOnBase pushes, once the branch here has moved
	rebased, stop, err := r.run(t, wt, tip, noPush)
	if _, left := errors.AsType[leftOffBranch](err); left {
		return rebaseStop{}, err
	}
	if err == nil && stop.why == "" {
		if err = d.moveOnto(p, rs, rebased, placement); err != nil && !errors.Is(err, errPlacementChanged) {
			return rebaseStop{}, err
		}
	}
	ended := d.write("rebase ended", func(add func(Payload) Record) error {
		add(&RestackEnded{Restack: started.ID})
		return nil
	})
	if ended != nil {
		return rebaseStop{}, fail("couldn't record how %s's rebase ended: %v", t.ID(), ended)
	}
	return stop, err
}

// moveOnto moves the branch to rebased, the result of rs, in the worktree it was
// rebased in (placement's), and records the task's new base. When the task isn't placed as
// it was, it puts the branch back instead, and fails with errPlacementChanged.
// Call it without the ledger lock.
func (d driver) moveOnto(p *Project, rs *Restack, rebased string, placement branchPlacement) error {
	t, wt := d.task, placement.worktree
	if !rs.moveBranch(wt, rebased) {
		return fail("rebased %s, but couldn't move %s here to %s: read git status in %s", t.ID(), rs.Branch, cut(rebased, 12), wt)
	}
	err := d.recordMove(p, rs, placement)
	if errors.Is(err, errPlacementChanged) && !rs.moveBranch(wt, rs.From) {
		return fail("where %s's branch belongs changed while crew rebased it, and crew couldn't move %s here back to %s: read git status in %s", t.ID(), rs.Branch, cut(rs.From, 12), wt)
	}
	return err
}

// recordMove records that the task's branch is on rs's new base, unless the
// task isn't placed as it was (errPlacementChanged).
func (d driver) recordMove(p *Project, rs *Restack, placement branchPlacement) error {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return err
	}
	if d.branchPlacement(p) != placement {
		return errPlacementChanged
	}
	t := d.task
	ls, err := t.read()
	if err == nil {
		err = rs.recordBase(t, ls, fmt.Sprintf("restack (%s): crew rebased the branch here onto %s at %s", rs.Reason, rs.NewBase, cut(rs.Onto, 12)))
	}
	if err != nil {
		return fail("rebased %s onto %s, but couldn't record its base: %v", t.ID(), rs.NewBase, err)
	}
	return nil
}

// conflicted moves the task from step to have its branch moved by a call, which
// why tells what it faces. It lets go of the ledger lock.
func (d driver) conflicted(step worker.BaseChecked, why string) error {
	return d.ownMove(step, stepMove{moveConflicted, worker.Conflicted(step)}, why)
}

// askBase asks the lead what the task's base should be, now that parent, which
// it's stacked on, was abandoned, and moves the task from step to wait on the
// answer. It lets go of the ledger lock.
func (d driver) askBase(step worker.BaseChecked, parent string) error {
	q := Question{Kind: QuestionBase, Asker: "crew", For: "lead", Text: fmt.Sprintf(
		"%s, the task this branch is stacked on, was abandoned, so the branch has nowhere to move. What should its base be? Set it with `crew set %s base <branch>` before you answer.", parent, d.task.ID())}
	askedBase := func(question string) stepMove { return stepMove{"AskedBase", worker.AskedBase(step, question)} }
	if err := d.leave(step, nil, &q, askedBase); err != nil {
		return fail("%s goes no further: crew couldn't record its question about the task's base: %v", d.task.ID(), err)
	}
	return nil
}

// retargetToBase points the task's PR at its base, the one its branch is on
// here, when it targets another branch. It waits until origin has the branch as
// it is here, so the PR never shows commits that aren't the task's own, and
// until GitHub takes it. It fails with errPlacementChanged when the task isn't
// placed as it was, before GitHub moved the PR or after.
func (d driver) retargetToBase(p *Project, placement branchPlacement) error {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return err
	}
	if d.branchPlacement(p) != placement {
		return errPlacementChanged
	}
	t := d.task
	reason := d.branches(p.Name).retargetReason(t, p.Repo())
	if reason == "" {
		return nil
	}
	here, _, err := tips(placement.worktree, placement.branch)
	if err != nil {
		return err
	}
	if !d.originHolds(here) {
		return originWait(fmt.Sprintf("%s, and origin doesn't have the branch on %s yet", reason, placement.base))
	}
	recorded, refused, err := d.retargetAndRecord(p, t, reason, placement.base)
	if err != nil {
		return err
	}
	if recorded {
		t.Touch()
		if err := d.commitWrite("retarget"); err != nil {
			return fail("%s goes no further: crew couldn't record its PR's new base: %v", t.ID(), err)
		}
	}
	switch {
	case d.branchPlacement(p) != placement:
		return errPlacementChanged
	case refused != nil:
		return originWait(refused.Error())
	case !recorded:
		return originWait("the task changed while GitHub moved its PR, so crew recorded no new base for the PR")
	}
	return nil
}
