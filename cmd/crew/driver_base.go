package main

// The base check a BaseChecked step starts with: whether the task's branch and
// its PR are where the task belongs now, and what crew does when they aren't.
// It reads where they are as crew check-base does (offBase), but has a branch
// that starts off its base settled even when its PR needn't move, which
// check-base lets through. It rebases the branch here only: whether origin takes
// the push holds up no step that doesn't need origin.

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
// refused it. So does the first call after an answer about edits the last one
// left uncommitted.
//
// When the check leaves the task at step, it still fails if the worktree is off
// the task's branch, so no call starts in another branch's checkout.
//
// What crew couldn't read or do is left for the next base check, except in
// HandingOver, which needs all of it: it waits for origin or GitHub, and fails
// on anything else.
func (d driver) checkBase(place taskPlace, step worker.BaseChecked) (leftStep bool, err error) {
	if len(callsSince(place.records, place.entry)) > 0 {
		return false, nil
	}
	if editsAnswered(place.records, place.entry) {
		return false, d.offBranchFault()
	}
	p, held, err := d.holdWorktree()
	if err != nil {
		return false, err
	}
	defer held.Close()
	ways := waysOut{
		conflicted: func(found worker.Conflict, why string, also ...Payload) error {
			return d.conflicted(step, found, why, also...)
		},
		abandoned: func(parent string) error { return d.askBase(step, parent) },
	}
	var undone error
	err = untilPlaced(func() (err error) {
		leftStep, undone, err = d.readThenPutOnBase(p, ways)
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
// or the PR, and settles any restack crew was stopped in there (settleRestack):
// one may have opened, and been left, since advance looked for it. Close held to
// let the lock go.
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

// lockAndSettleRestack is settleRestack for a caller that doesn't hold the
// task's worktree lock. While something else holds it,
// lockAndSettleRestack fails with what that is.
func (d driver) lockAndSettleRestack() error {
	_, held, err := d.holdWorktree()
	if err != nil {
		return err
	}
	return held.Close()
}

// settleRestack settles a restack that crew was stopped in, if one is open. It
// keeps a rebase that was made, and records the task's base for it. When none was,
// the branch is where it was, and putOnBase makes the rebase if it's still due. The
// worktree is on a branch again, or settleRestack fails, as when the restack waits
// for a person.
// Call it with the task's worktree lock held, and without the ledger lock.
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
	id, wt := d.task.ID(), p.taskWorktree(d.task)
	// The task file may name another worktree by now, where a rebase isn't
	// crew's to abort, and where the step's call would start.
	if !p.worktreeHere(d.task) {
		return fail("crew was stopped in %s's restack, and can settle it only in the task's own worktree, %s: check that it's there, and that the task file names it", id, wt)
	}
	d.fetch() // whatever stops it, takeRebase goes by what crew last fetched
	// A worktree still on no branch is as the stop left it, so only the record says
	// where the branches should be. One on a branch may hold work made since, which
	// takeRebase checks for.
	if detached(wt) {
		if err := d.checkStoppedRestack(p.Repo(), stopped); err != nil {
			return err
		}
	}
	_, err = d.endStoppedRestack(wt, stopped)
	return err
}

// endStoppedRestack ends stopped, a restack of the task that crew was stopped in,
// whose worktree is wt. It keeps a rebase that was made (takeRebase), and records the
// task's base for it. kept says there was one. When it fails, the restack stays open.
// Call it with the task's worktree lock held, and without the ledger lock.
func (d driver) endStoppedRestack(wt string, stopped Item) (kept bool, err error) {
	rebased, err := takeRebase(d.task, wt, stopped)
	if err != nil {
		return false, err
	}
	kept = rebased != ""

	defer d.unlock()
	if err := d.lock(); err != nil {
		return false, err
	}
	id := d.task.ID()
	if kept {
		if err := stopped.Restack().recordSettled(d.task); err != nil {
			return false, fail("crew was stopped in %s's restack, and couldn't record its base: %v", id, err)
		}
	}
	err = d.record("restack settled", func(add func(Payload) Record) error {
		return d.endRestack(stopped.Record, kept, add)
	})
	if err != nil {
		return false, fail("couldn't record how %s's restack ended (%v); its next driver, or 'crew restack %s --finish', finds out", id, err, d.taskArg(d.task))
	}
	return kept, nil
}

// editsAnswered says whether at, the task's last step, was entered by the lead's
// answer about uncommitted edits (askAboutEdits). They may still be there.
func editsAnswered(records []Record, at Record) bool {
	before, _ := stepBefore(records, at)
	if before.Stepped() == nil {
		return false
	}
	q, waited := questionOf(records, before)
	return waited && q.Question().Kind == QuestionEdits
}

// offBranchSinceRelease is why the first call after the user stopped and released
// the task may not start: they may have left the worktree on another branch
// meanwhile. It's nil at a step that settles a conflict, since a worktree off its
// branch can be what that step is there to put right.
func (d driver) offBranchSinceRelease(place taskPlace) error {
	if _, settling := place.step.(worker.Settling); settling || !releasedSinceLastCall(place.records) {
		return nil
	}
	return d.offBranchFault()
}

// releasedSinceLastCall says whether the user released the task, after stopping
// it, and no call has started since.
func releasedSinceLastCall(records []Record) bool {
	last, _ := lastDriverRecord(records, func(r Record) bool {
		s := r.Stepped()
		return r.Called() != nil || s != nil && s.Move == moveReleased
	})
	return last.Stepped() != nil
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
func (d driver) readThenPutOnBase(p *Project, ways waysOut) (leftStep bool, undone, err error) {
	unread, unfetched, err := d.readBases(p)
	if err != nil {
		return false, nil, err
	}
	behind := d.catchUp()
	leftStep, undone, err = d.putOnBase(p, ways, unfetched)
	return leftStep, errors.Join(unread, unfetched, behind, undone), err
}

// waysOut are the moves out of a step whose branch crew can't put on its base.
// Each lets go of the ledger lock.
type waysOut struct {
	// Moving the branch takes a call's judgment: found is the move to make, why tells
	// the call what it faces, and also goes on record with the move.
	conflicted func(found worker.Conflict, why string, also ...Payload) error
	abandoned  func(parent string) error // parent, the task it's stacked on, was abandoned, so the branch has nowhere to go
}

// putOnBase moves the task's branch onto its base, pushes it, and points its PR
// there, as far as each is due. When the branch can't go there, it moves the task
// out of its step by one of ways instead, and leftStep is true. undone is what
// waits, and why. unfetched is why the last fetch failed, or nil: with no fetch,
// putOnBase pushes nothing. It fails with errPlacementChanged when the task's
// placement changed meanwhile, and with a wait (leftOffBase) when a call left the
// branch off the base someone gave the task.
func (d driver) putOnBase(p *Project, ways waysOut, unfetched error) (leftStep bool, undone, err error) {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return false, nil, err
	}
	given, err := d.settleGivenBase(p)
	if err != nil {
		return false, nil, err
	}
	off, err := d.offBaseGiven(p, given)
	if err != nil {
		return false, nil, err
	}
	t, r, idx := d.task, off.rebase, d.branches(p.Name)
	placement := d.branchPlacement(p)
	parentMerged := placement.base != t.Base()
	onto := idx.restackTarget(t, p.Repo())
	// toCall makes the move to a call, which goes on record for a given base.
	toCall := func(why string, stopped bool) error {
		here, there, err := tips(placement.worktree, placement.branch)
		if err != nil {
			return err
		}
		found := worker.Conflict{
			Was:    newestOf(placement.worktree, here, there),
			Onto:   worker.Commit(onto),
			Leaves: []string{placement.baseSHA},
		}
		if given == nil {
			return ways.conflicted(found, why)
		}
		// A given base names all there is to leave. When that's none, base_sha still says
		// where to cut, unless someone has moved the branch since: then nothing does.
		sent := idx.sentToACall(t, given, onto, stopped, p.Repo())
		if given.moved || len(sent.Leaves) > 0 {
			found.Leaves = sent.Leaves
		}
		return ways.conflicted(found, why, sent)
	}
	// The order counts: each case takes it that none before it holds. A rebase crew makes
	// comes last, and it and a base origin lacks go on to the push below.
	switch {
	case off.abandoned != "":
		return true, nil, ways.abandoned(off.abandoned)
	case parentMerged && unfetched != nil && !r.holdsParentsWork(p.Repo()):
		// A rebase now would drop the parent's work from the branch.
		return false, originWait(idx.restackReason(t, p.Repo()) + ", and crew couldn't fetch the merge to rebase onto it"), nil
	case given != nil && given.waitsForSomeone(r, p.Repo()):
		return false, nil, leftOffBase(t, placement.base)
	case given != nil && onto == "":
		// The branch stays where it is until origin has the base, as a split's last
		// piece will once its worker pushes.
		undone = originWait(fmt.Sprintf("origin has no branch %s, the task's base", placement.base))
	case off.astray && onto == "":
		return false, nil, fail("origin/%s doesn't exist, so there's nothing to move %s's branch onto", placement.base, t.ID())
	case given != nil && !given.crewCanRebase(r, p.Repo()):
		// The branch has to leave the commits it was built on, an abandoned
		// parent's say, and its own work may need them: that takes judgment.
		return true, nil, toCall(given.moveTo(placement.base, onto), false)
	case off.astray:
		return true, nil, toCall(fmt.Sprintf("the task's base is %s now, and the branch doesn't start there: move it, keeping only the task's own commits, the ones after %s", placement.base, placement.baseSHA), false)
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
			return true, nil, toCall(why, true)
		}
	}
	d.unlock()
	if unfetched == nil {
		undone = errors.Join(undone, d.pushBranch())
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
		unread = gitHubWait(err.Error())
	}
	unfetched = d.fetch()

	defer d.unlock()
	if err := d.lock(); err != nil {
		return unread, unfetched, err
	}
	return unread, unfetched, d.noteBases(p, d.task, onGitHub, parentOnGitHub, byCrewDrive)
}

// recordOnBase records that the task's branch is on the task's base, and starts there at
// start. Call it with the ledger lock held.
func (d driver) recordOnBase(idx Branches, start string) error {
	t := d.task
	base := idx.effectiveBase(t)
	if start == t.Get("base_sha") && base == t.Base() {
		return nil
	}
	rs := &Restack{Onto: start, NewBase: base}
	ls, err := t.read()
	if err == nil {
		err = rs.recordBase(t, ls, fmt.Sprintf("restack: the branch is on %s at %s already", base, cut(start, 12)))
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
// couldn't finish the move: the next driver (settleRestack) or crew restack
// --finish (finishCutShort) settles it. When the task isn't placed as it was once git is
// done, it leaves the branch as it was, and fails with errPlacementChanged. Call
// it without the ledger lock.
func (d driver) rebaseHere(p *Project, off offBase, placement branchPlacement) (stop rebaseStop, err error) {
	t, r, wt := d.task, off.rebase, placement.worktree
	if stop, err := r.inTheWay(t, wt); stop.why != "" || err != nil {
		return stop, err
	}
	tip, err := git(wt, "rev-parse", "HEAD")
	if err != nil {
		return rebaseStop{}, fail("can't rebase %s: git rev-parse HEAD failed in %s", t.ID(), wt)
	}
	rs := r.record(t, tip)
	var started Record
	err = d.write("rebase", func(add func(Payload) Record) error {
		started = add(rs)
		return nil
	})
	if err != nil {
		return rebaseStop{}, fail("can't rebase %s: can't record it: %v", t.ID(), err)
	}
	// Nothing is pushed yet: putOnBase does that, once the branch here has moved.
	rebased, stop, err := r.run(t, wt, tip, func(rebased string) error {
		err := d.write("rebased", func(add func(Payload) Record) error {
			add(&Rebased{started.ID, rebased})
			return nil
		})
		if err != nil {
			return fail("can't rebase %s: can't record its rebase: %v", t.ID(), err)
		}
		return nil
	})
	if _, left := errors.AsType[leftOffBranch](err); left {
		return rebaseStop{}, err
	}
	if err == nil && stop.why == "" {
		if err = d.moveOnto(p, rs, rebased, placement); err != nil && !errors.Is(err, errPlacementChanged) {
			return rebaseStop{}, err
		}
	}
	onNewBase := err == nil && stop.why == ""
	ended := d.write("rebase ended", func(add func(Payload) Record) error {
		return d.endRestack(started, onNewBase, add)
	})
	if ended != nil {
		return rebaseStop{}, fail("couldn't record how %s's rebase ended: %v", t.ID(), ended)
	}
	return stop, err
}

// endRestack adds, with add, what goes on record as restack ends (endOfRestack).
func (d driver) endRestack(restack Record, onNewBase bool, add func(Payload) Record) error {
	ends, err := d.task.endOfRestack(restack, onNewBase)
	for _, p := range ends {
		add(p)
	}
	return err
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

// conflicted moves the task from step to have a call make the move found, which
// why tells what it faces, and puts also on record with the move. It lets go of
// the ledger lock.
func (d driver) conflicted(step worker.BaseChecked, found worker.Conflict, why string, also ...Payload) error {
	return d.ownMove(step, stepMove{moveConflicted, worker.Conflicted(step, found)}, why, also...)
}

// askForBase ends a question about which base a task should have. It takes the
// task's ID.
const askForBase = "What should its base be? Set it with `crew set %s base <branch>` before you answer."

// askBase asks the task's lead what its base should be, now that parent, which
// it's stacked on, was abandoned, and moves the task from step to wait on the
// answer. It lets go of the ledger lock.
func (d driver) askBase(step worker.BaseChecked, parent string) error {
	q := Question{Kind: QuestionBase, Asker: "crew", For: leadOf(d.task), Text: fmt.Sprintf(
		"%s, the task this branch is stacked on, was abandoned, so the branch has nowhere to move. "+askForBase, parent, d.task.ID())}
	askedBase := func(question string) stepMove { return stepMove{"AskedBase", worker.AskedBase(step, question)} }
	if err := d.leave(step, nil, &q, asking(askedBase)); err != nil {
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
		return gitHubWait(refused.Error())
	case !recorded:
		return gitHubWait("the task changed while GitHub moved its PR, so crew recorded no new base for the PR")
	}
	return nil
}

// retargetAndRecord points t's PR at base, and records it as pr_base, since that's
// GitHub's base now. When gh fails, it records nothing, and refused is what gh
// said. It also records nothing when the task's status or PR changed meanwhile.
//
// Call it with the ledger lock held. It lets go of the lock while GitHub
// answers, and returns holding it again, unless err says it couldn't take it
// back.
func (c *Crew) retargetAndRecord(p *Project, t Task, reason, base string) (recorded bool, refused, err error) {
	status, pr := t.Status(), t.PR()
	c.unlock()
	refused = p.retargetPR(pr, base)
	if err := c.lock(); err != nil {
		return false, refused, err
	}
	if refused != nil || t.Status() != status || t.PR() != pr {
		return false, refused, nil
	}
	t.Set("pr_base", base)
	t.Log(fmt.Sprintf("retarget (%s): the PR targets %s now", reason, base))
	return true, nil, nil
}
