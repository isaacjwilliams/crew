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
	from := builtOn(records, start)
	parent, stacked := idx.parentWith(t, from)
	if !stacked {
		return nil // built on main, say: it holds no other task's commits
	}
	if t.Base() == "" || t.Base() == from {
		return nil // cleared, or set back
	}
	var since []Item // t's base, each time it was given while the branch started where it does
	for _, g := range items(records, kindBaseGiven) {
		if g.BaseGiven().Start == start && g.BaseGiven().To == t.Base() {
			since = append(since, g)
		}
	}
	if len(since) == 0 {
		return nil // changed by no crew command
	}
	if slices.ContainsFunc(since, Item.seenOnBase) {
		return nil
	}
	if !gitOK(repo, "merge-base", "--is-ancestor", start, "refs/heads/"+t.Branch()) {
		return nil // someone has moved the branch
	}
	return &givenBase{since[len(since)-1], parent}
}

// builtOn is the base a task had when its branch started at start, before anyone
// gave it another. It's empty when nobody has.
func builtOn(records []Record, start string) string {
	for _, g := range items(records, kindBaseGiven) {
		if g.BaseGiven().Start == start {
			return g.BaseGiven().From
		}
	}
	return ""
}

// movedWithOldParent is t's base, to be given again from where its branch starts
// now, when someone has moved the branch along with its old parent's since: onto
// that parent's rebased commits, say. The branch has left the commit it started at,
// but it's still off its base. It's nil when there's nothing to give again.
func (idx Branches) movedWithOldParent(t Task, records []Record, repo string) *BaseGiven {
	given := items(records, kindBaseGiven)
	if len(given) == 0 {
		return nil
	}
	was := given[len(given)-1].BaseGiven().Start
	from := builtOn(records, was)
	if _, stacked := idx.parentWith(t, from); !stacked || t.Base() == "" || t.Base() == from {
		return nil
	}
	start, err := git(repo, "merge-base", "refs/remotes/origin/"+from, "refs/heads/"+t.Branch())
	if err != nil {
		return nil
	}
	// The old parent's commits up to start are news only when they're in none of
	// these: a call may have kept some that were there before.
	for _, known := range []string{was, t.Get("base_sha"), "refs/remotes/origin/" + idx.effectiveBase(t)} {
		if gitOK(repo, "merge-base", "--is-ancestor", start, known) {
			return nil
		}
	}
	return &BaseGiven{From: from, To: t.Base(), Start: start}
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
