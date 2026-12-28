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

// baseMove is the move of a task that's with the user to where its base went, and why,
// or nil when it has nowhere to go for now. given is the base someone gave it and its
// branch has yet to follow, if any. What git shows of the two is recorded first
// (recordItsBase). When only the PR moves, it says why too, for what leads hear of it
// (baseMoveNews). It only reads, and goes by what crew last read of origin and GitHub:
// the step it enters reads them again. The branch comes first, since its restack takes
// the PR along, so a restack that has to wait keeps the PR where it is too. The error is
// a wait:
//   - while the parent waits for its own restack: the branch would move twice;
//   - while origin has no branch to move onto, a new base not pushed yet, say;
//   - when the parent was abandoned, until the lead gives the task another base;
//   - when a move there already left the branch off its base (leftOffBase);
//   - when the PR can't follow the branch there (prCanFollow): someone has to
//     move the branch. A given base goes to a call instead when the task had
//     another task's branch as its base, or its branch has moved since.
//
// It never makes the last such move again (wasLastBaseMove), except to a base someone
// gave the task while its branch is off it (settleGivenBase): the calls on record say
// when that move has to wait. A PR that could follow, and is off its base after such a
// move, waits for nothing: someone has pointed it elsewhere since.
func (d driver) baseMove(p *Project, idx Branches, records []Record, step worker.WithUser, given *givenBase) (*stepMove, string, error) {
	t, repo := d.task, p.Repo()
	base := idx.effectiveBase(t)
	reason := idx.restackReason(t, repo)
	// A branch that may hold another task's commits has to move, stacked or not.
	if given != nil && (given.stacked || given.moved) {
		reason = "the task belongs on " + base + " now"
	}
	// With nothing to move, it doesn't matter whether origin has the base.
	if reason == "" && given == nil && !idx.prOffBase(t) {
		return nil, "", nil
	}
	target := idx.restackTarget(t, repo)
	if reason != "" {
		gone, abandoned := idx.abandonedParent(t)
		restack := stepMove{moveParentMoved, step.ParentMoved(target)}
		switch {
		case abandoned:
			return nil, "", personWait(fmt.Sprintf("%s was abandoned; give the task another base with 'crew set %s base <branch>'", gone.ID(), t.ID()))
		case target == "":
			return nil, "", originWait(fmt.Sprintf("%s, and origin has no branch %s", reason, base))
		case idx.parentNeedsRestack(t, repo):
			return nil, "", wait{"its parent's restack", fmt.Sprintf("%s, and %s needs a restack of its own first", reason, t.Base())}
		case given != nil:
			off, err := d.offBaseGiven(p, given)
			if err != nil {
				return nil, "", err
			}
			if given.waitsForSomeone(off.rebase, repo) {
				return nil, "", leftOffBase(t, base)
			}
			// It needs no wasLastBaseMove: the step ends with the branch on its base,
			// or with a call on record (BaseCall), which waitsForSomeone reads.
		case wasLastBaseMove(records, restack.to):
			return nil, "", leftOffBase(t, base)
		}
		return &restack, "", nil
	}
	// restackReason and retargetReason say nothing of a base that origin lacks.
	if target == "" {
		return nil, "", originWait(fmt.Sprintf("origin has no branch %s, the task's base", base))
	}
	reason = idx.retargetReason(t, repo)
	if reason == "" {
		return nil, "", nil
	}
	if !idx.prCanFollow(t, repo) {
		return nil, "", personWait(fmt.Sprintf("%s, but the branch holds commits %s lacks besides the task's own; moving it takes judgment", reason, t.Base()))
	}
	retarget := stepMove{moveBaseChanged, step.BaseChanged(base)}
	if wasLastBaseMove(records, retarget.to) {
		return nil, "", nil
	}
	return &retarget, reason, nil
}

// wasLastBaseMove says whether next is the step the task's last restack or retarget was,
// with the same target. That one is over, so another would only repeat what it
// couldn't settle (the branch of an abandoned parent, say), or undo what someone has
// done since (point the PR elsewhere, say).
func wasLastBaseMove(records []Record, next worker.Step) bool {
	last, _ := lastDriverRecord(records, func(r Record) bool {
		s := r.Stepped()
		return s != nil && (s.Step == worker.Restacking{}.Name() || s.Step == worker.Retargeting{}.Name())
	})
	s := last.Stepped()
	if s == nil {
		return false
	}
	was, err := s.Load()
	return err == nil && was == next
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

// retargetIfReady points the task's PR at its base (retargetToBase) if the branch is on
// it, and that brings only the task's own commits there (prCanFollow).
func (d driver) retargetIfReady(p *Project) error {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return err
	}
	if given, err := d.settleGivenBase(p); given != nil || err != nil {
		return err // someone gave the task another base since the step began, which the base check follows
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
