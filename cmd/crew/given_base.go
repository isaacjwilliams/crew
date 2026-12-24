package main

// Whether a branch can follow a base someone gave its task (BaseGiven), or needs
// a call to take it there.

import (
	"fmt"
	"slices"
)

// givenBase is a base someone gave a task whose branch still starts on the branch
// of its old parent: the record of it, and that parent.
type givenBase struct {
	Item
	parent Task
}

// givenOffParent is the base t was given last, while its branch still starts
// where it did on another task's branch: it may hold work of that task which
// the base lacks. It's nil when t has its old base back, or when the driver found
// the branch starting on the base t has now.
//
// base_sha tells where the branch starts: every move of it leaves another.
func (idx Branches) givenOffParent(t Task, records []Record, repo string) *givenBase {
	start := t.Get("base_sha")
	var since []Item // the bases t was given while its branch started where it does
	for _, g := range items(records, kindBaseGiven) {
		if g.BaseGiven().Start == start {
			since = append(since, g)
		}
	}
	if len(since) == 0 {
		return nil
	}
	builtOn := since[0].BaseGiven().From
	if t.Base() == "" || t.Base() == builtOn {
		return nil // cleared, or set back
	}
	since = slices.DeleteFunc(since, func(g Item) bool { return g.BaseGiven().To != t.Base() })
	if len(since) == 0 {
		return nil // changed by no crew command
	}
	parent, stacked := idx.parentWith(t, builtOn)
	if !stacked {
		return nil // built on main, say: it holds no other task's commits
	}
	if slices.ContainsFunc(since, Item.seenOnBase) {
		return nil
	}
	if !gitOK(repo, "merge-base", "--is-ancestor", start, "refs/heads/"+t.Branch()) {
		return nil // someone has moved the branch
	}
	return &givenBase{since[len(since)-1], parent}
}

// takenBy says whether r, the rebase onto the base, needs no call: the old parent
// merged, and r loses none of its work. It's false when r is the zero rebase, as it
// is for a base that's no task's branch: crew restacks nothing onto one.
func (g givenBase) takenBy(r rebase, repo string) bool {
	return r.reason != "" && g.parent.Status() == Merged && r.holdsParentsWork(repo)
}

// seenOnBase says whether the driver has found the branch starting on the given
// base i.
func (i Item) seenOnBase() bool {
	return slices.ContainsFunc(i.Settled(), func(r Record) bool { return !r.BaseFollowed().ByCall })
}

// sentToACall says whether a call was sent to take the branch to the given base i.
func (i Item) sentToACall() bool {
	return slices.ContainsFunc(i.Settled(), func(r Record) bool { return r.BaseFollowed().ByCall })
}

// offGivenBase is the base someone gave the task, while the branch holds commits of
// the task it was stacked on (givenOffParent): the task's own work may need what the
// base lacks of them, so only a call can take the branch there, unless a clean
// rebase loses nothing (takenBy). It's still the answer when a call was sent
// (sentToACall) and left the branch off the base.
//
// It records that the branch starts on the base when it does, so whatever the new
// parent's branch drops later, in a squash merge say, takes only a clean restack.
// Call it with the ledger lock held.
func (d driver) offGivenBase(idx Branches, repo string) (*givenBase, error) {
	t := d.task
	records, err := t.Records()
	if err != nil {
		return nil, err
	}
	given := idx.givenOffParent(t, records, repo)
	if given == nil || !startsOn(t, t.Base(), repo) && !startsOn(t, idx.effectiveBase(t), repo) {
		return given, nil
	}
	return nil, d.record("starts on its base", func(add func(Payload) Record) error {
		add(&BaseFollowed{Given: given.ID})
		return nil
	})
}

// leftOffBase is the wait of a task whose branch a call was to take to its base,
// and left off it. Another call would face the same, so crew starts none.
func leftOffBase(t Task) wait {
	return wait{"someone to move the branch", fmt.Sprintf(
		"a call left the branch off %s, the task's base; move it there, or give the task another base with 'crew set %s base <branch>'", t.Base(), t.ID())}
}
