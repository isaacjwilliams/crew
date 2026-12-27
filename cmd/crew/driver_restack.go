package main

// The steps that move a task that's with the user after its base: Restacking,
// for its branch, and Retargeting, for its PR alone. crew does their work itself.
// A call starts only for a rebase that needs judgment, in the step after.

import (
	"errors"
	"fmt"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// The moves of a handed-over task to its base: of its branch, and of its PR alone.
const (
	moveParentMoved = "ParentMoved"
	moveBaseChanged = "BaseChanged"
)

// followBase is the move of a task that's with the user to where its base went, and why
// (baseMove), or nil when it has nowhere to go for now. It records first that the branch
// is on the base someone gave the task, if it is. A move waits, and drive.log says why.
func (d driver) followBase(records []Record, step worker.WithUser) (*stepMove, string, error) {
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return nil, "", err
	}
	defer d.unlock()
	if err := d.lock(); err != nil {
		return nil, "", err
	}
	if !d.task.Status().InFlight() {
		return nil, "", nil // its PR merged, say, and GitHub deleted its branch
	}
	// Someone may have moved the branch there by hand: its PR can follow it then.
	given, err := d.settleGivenBase(p)
	if err != nil {
		return nil, "", err
	}
	next, why, err := d.baseMove(p, d.branches(p.Name), records, step, given)
	if _, waits := onlyWaits(err); waits {
		d.noteWait("the move to the task's base waits", err)
		return nil, "", nil
	}
	return next, why, err
}

// baseMove is followBase's move for a task that still has the base given to follow, or
// none when given is nil. It only reads, so crew tick asks it too (nextStep). When only
// the PR moves, it says why too, for what leads hear of it (baseMoveNews). It goes by
// what crew last read of origin and GitHub: the step it enters reads them again. The
// branch comes first, since its restack takes the PR along, so a restack that has to
// wait keeps the PR where it is too. The error is a wait:
//   - while the parent waits for its own restack: the branch would move twice;
//   - while origin has no branch to move onto;
//   - when the parent was abandoned, until the lead gives the task another base;
//   - when a call left the branch off the base someone gave the task
//     (leftOffBase);
//   - when the PR can't follow the branch there (prCanFollow): someone has to
//     move the branch. A given base goes to a call instead when the task had
//     another task's branch as its base, or its branch has moved since.
//
// It never makes the last such move again (unlessLast), except to a base someone
// gave the task while its branch is off it (settleGivenBase): the calls on record say
// when that move has to wait.
func (d driver) baseMove(p *Project, idx Branches, records []Record, step worker.WithUser, given *givenBase) (*stepMove, string, error) {
	t, repo := d.task, p.Repo()
	reason := idx.restackReason(t, repo)
	// A branch that may hold another task's commits has to move, stacked or not.
	if given != nil && (given.stacked || given.moved) {
		reason = "the task belongs on " + idx.effectiveBase(t) + " now"
	}
	if reason != "" {
		gone, abandoned := idx.abandonedParent(t)
		target := idx.restackTarget(t, repo)
		switch {
		case abandoned:
			return nil, "", personWait(fmt.Sprintf("%s was abandoned; give the task another base with 'crew set %s base <branch>'", gone.ID(), t.ID()))
		case target == "":
			return nil, "", originWait(fmt.Sprintf("%s, and origin has no branch %s", reason, idx.effectiveBase(t)))
		case idx.parentNeedsRestack(t, repo):
			return nil, "", wait{"its parent's restack", fmt.Sprintf("%s, and %s needs a restack of its own first", reason, t.Base())}
		case given != nil:
			off, err := d.offBaseGiven(p, given)
			if err != nil {
				return nil, "", err
			}
			if given.waitsForSomeone(off.rebase, repo) {
				return nil, "", leftOffBase(t)
			}
			// It needs no unlessLast: the step ends with the branch on its base, or
			// with a call on record (BaseCall), which waitsForSomeone reads.
			return &stepMove{moveParentMoved, step.ParentMoved(target)}, "", nil
		}
		return unlessLast(records, stepMove{moveParentMoved, step.ParentMoved(target)}, "")
	}
	reason = idx.retargetReason(t, repo)
	if reason == "" {
		return nil, "", nil
	}
	if !idx.prCanFollow(t, repo) {
		return nil, "", personWait(fmt.Sprintf("%s, but the branch holds commits %s lacks besides the task's own; moving it takes judgment", reason, t.Base()))
	}
	return unlessLast(records, stepMove{moveBaseChanged, step.BaseChanged(idx.effectiveBase(t))}, reason)
}

// unlessLast is next, a move into Restacking or Retargeting, and why, the reason to
// record with it, or nothing when the last such move had the same target. That one
// is over, so another would only repeat what it couldn't settle (the branch of an
// abandoned parent, say), or undo what someone has done since (point the PR
// elsewhere, say).
func unlessLast(records []Record, next stepMove, why string) (*stepMove, string, error) {
	last, _ := lastDriverRecord(records, func(r Record) bool {
		s := r.Stepped()
		return s != nil && (s.Step == worker.Restacking{}.Name() || s.Step == worker.Retargeting{}.Name())
	})
	if s := last.Stepped(); s != nil {
		if was, err := s.Load(); err == nil && was == next.to {
			return nil, "", nil
		}
	}
	return &next, why, nil
}

// restackStep is Restacking's work: it puts the branch on its base, on origin too,
// and points the PR there. The hand-over comes next, or a call when moving the
// branch needs judgment. What a driver before this one got done stays: only the
// rest is still due.
func (d driver) restackStep(step worker.Restacking) error {
	p, held, err := d.holdWorktree()
	if err != nil {
		return err
	}
	defer held.Close()
	clean := stepMove{"Clean", step.Clean()}
	ways := waysOut{
		conflicted: func(found worker.Conflict, why string, also ...Payload) error {
			return d.ownMove(step, stepMove{moveConflicted, step.Conflicted(found)}, why, also...)
		},
		// The hand-over's base check asks the lead for another base.
		abandoned: func(parent string) error {
			return d.ownMove(step, clean, parent+" was abandoned, so crew left the branch where it was")
		},
	}
	var unfetched error // none: readAfresh waits for the fetch
	return untilPlaced(func() error {
		if err := d.readAfresh(p); err != nil {
			return err
		}
		// Uncommitted changes, say, can keep the branch from catching up. When the
		// rebase is due, putOnBase leaves them to a call, and behind is dropped:
		// syncWithOrigin puts it in drive.log.
		behind := d.catchUp()
		leftStep, undone, err := d.putOnBase(p, ways, unfetched)
		if leftStep || err != nil {
			return err
		}
		if err := errors.Join(behind, undone); err != nil {
			return err
		}
		return d.ownMove(step, clean, "")
	})
}

// retargetStep is Retargeting's work: it points the task's PR at its base, once
// origin has the branch as it is here. The hand-over comes next. When the PR can't
// follow the branch there yet (prCanFollow), it stays: the hand-over's base check
// moves them both.
func (d driver) retargetStep(step worker.Retargeting) error {
	p, held, err := d.holdWorktree()
	if err != nil {
		return err
	}
	defer held.Close()
	return untilPlaced(func() error {
		if err := d.readAfresh(p); err != nil {
			return err
		}
		behind := d.catchUp()
		if err := errors.Join(behind, d.pushBranch()); err != nil {
			return err
		}
		if err := d.retargetIfReady(p); err != nil {
			return err
		}
		return d.ownMove(step, stepMove{"Retargeted", step.Retargeted()}, "")
	})
}

// retargetIfReady points the task's PR at its base (retargetToBase) if that
// brings only the task's own commits there (prCanFollow).
func (d driver) retargetIfReady(p *Project) error {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return err
	}
	if !d.branches(p.Name).prCanFollow(d.task, p.Repo()) {
		return nil
	}
	return d.retargetToBase(p, d.branchPlacement(p))
}

// readAfresh reads where the task's branch and PR are, and belong, for a step
// that does nothing until it has read them all (readBases). It waits too while
// origin's branch and the one here have each gone their own way.
func (d driver) readAfresh(p *Project) error {
	unread, unfetched, err := d.readBases(p)
	if err := errors.Join(err, unread, unfetched); err != nil {
		return err
	}
	wt, branch := d.task.Worktree(), d.task.Branch()
	here, there, err := tips(wt, branch)
	if err != nil {
		return err
	}
	return waitIfDiverged(wt, branch, here, there)
}
