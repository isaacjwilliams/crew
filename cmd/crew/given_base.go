package main

// Whether a branch can follow a base someone gave its task (BaseGiven), or needs
// a call to take it there.

import (
	"fmt"
	"slices"
)

// givenBase is a base someone gave a task whose branch still starts on the branch
// of its old parent: the record of it, that parent, and the last of that parent's
// commits in the task's branch.
type givenBase struct {
	Item
	parent Task
	start  string
}

// givenOffParent is the base t was given last, while its branch still starts on
// another task's branch: it may hold work of that task which the base lacks. It's
// nil when t has its old base back, or its branch starts on the base it has now.
//
// t may have been given several bases before any driver ran, and someone may have
// moved its branch at any point. So it follows the branch from the base it was built
// on, through each base given, for as far as the branch went along.
func (idx Branches) givenOffParent(t Task, records []Record, repo string) *givenBase {
	pending := basesToFollow(t, records)
	if len(pending) == 0 || t.Base() == "" {
		return nil
	}
	on, start := pending[0].BaseGiven().From, ""
	var known []string // commits the branch started at while it was built on that base
	for _, i := range pending {
		g := i.BaseGiven()
		known = append(known, i.starts()...)
		start = startsAt(t, on, known, repo)
		if start == "" || idx.baseHolds(t, g.To, start, repo) {
			on, known = g.To, nil
		}
	}
	parent, stacked := idx.parentWith(t, on)
	if !stacked || on == t.Base() || idx.below(parent, t) {
		return nil // built on main, say, or under the task that was its parent
	}
	return &givenBase{pending[len(pending)-1], parent, start}
}

// basesToFollow are the bases someone gave t one after another, oldest first, since
// its branch was last known to start on its base. The last is the base t has now.
func basesToFollow(t Task, records []Record) []Item {
	var bases []Item
	given := items(records, kindBaseGiven)
	for len(given) > 0 && given[len(given)-1].BaseGiven().To != t.Base() {
		given = given[:len(given)-1] // recorded, and never written
	}
	for _, i := range given {
		g := i.BaseGiven()
		// A base another one wasn't given in place of was never written, or crew
		// has moved the branch, and the task's base with it, since.
		for len(bases) > 0 && bases[len(bases)-1].BaseGiven().To != g.From {
			bases = bases[:len(bases)-1]
		}
		bases = append(bases, i)
		first := bases[0].BaseGiven()
		if setBack := g.To == first.From && g.Start == first.Start; setBack || i.seenOnBase() {
			bases = nil
		}
	}
	return bases
}

// startsAt is the last commit of the branch on that t's branch holds, when t's own
// commits still start there. known are the commits they started at before, while they
// were built on that branch. It's empty once t's branch has left them, and holds
// nothing newer of that branch's: a call may have kept some older ones.
func startsAt(t Task, on string, known []string, repo string) string {
	branch := "refs/heads/" + t.Branch()
	isAncestor := func(commit, of string) bool { return gitOK(repo, "merge-base", "--is-ancestor", commit, of) }
	start, _ := git(repo, "merge-base", "refs/remotes/origin/"+on, branch)
	if slices.ContainsFunc(known, func(k string) bool { return isAncestor(start, k) }) {
		start = ""
	}
	for _, k := range known {
		if isAncestor(k, branch) && (start == "" || !isAncestor(k, start)) {
			start = k
		}
	}
	return start
}

// baseHolds says whether commit is on origin's branch base, as last fetched, or, once
// that branch's task has merged, on the one it merged into.
func (idx Branches) baseHolds(t Task, base, commit, repo string) bool {
	isOn := func(branch string) bool {
		return gitOK(repo, "merge-base", "--is-ancestor", commit, "refs/remotes/origin/"+branch)
	}
	parent, stacked := idx.parentWith(t, base)
	return isOn(base) || stacked && parent.Status() == Merged && isOn(idx.effectiveBase(parent))
}

// takenBy says whether crew can try r, the rebase onto the base, itself: the old
// parent merged, and r loses none of its work. It's false when r is the zero rebase,
// as it is for a base that's no task's branch: crew restacks nothing onto one.
func (g givenBase) takenBy(r rebase, repo string) bool {
	return r.reason != "" && g.parent.Status() == Merged && r.holdsParentsWork(repo)
}

// waitsForSomeone says whether only a person can take the branch to the base: a call
// left it off, and crew can't try r, the rebase there, or its try already stopped.
func (g givenBase) waitsForSomeone(r rebase, repo string) bool {
	tried := func(r Record) bool { return r.BaseFollowed().Stopped }
	return g.sentToACall() && (slices.ContainsFunc(g.Settled(), tried) || !g.takenBy(r, repo))
}

// starts are the commits the branch is known to have started at after the task was
// given the base i, and before it moved there.
func (i Item) starts() []string {
	starts := []string{i.BaseGiven().Start}
	for _, r := range i.Settled() {
		if start := r.BaseFollowed().Start; start != "" {
			starts = append(starts, start)
		}
	}
	return starts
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

// noteStart records where the branch starts, when someone has moved it, and returns
// the base someone gave the task while the branch is off it (givenOffParent): the
// task's own work may need what the base lacks of its old parent's, so only a call can
// take the branch there, unless a clean rebase loses nothing (takenBy). It's still the
// answer when a call was sent and left the branch off the base (waitsForSomeone).
//
// Once the branch starts on the base, that goes on record, so whatever the new
// parent's branch drops later, in a squash merge say, takes only a clean restack, and
// whatever becomes of the old parent's branch takes nothing. Choose the commit to
// rebase onto after it, never before: origin's branches can move in between. Call it
// with the ledger lock held.
func (d driver) noteStart(p *Project) (*givenBase, error) {
	t, idx := d.task, d.branches(p.Name)
	records, err := t.Records()
	if err != nil {
		return nil, err
	}
	if given := idx.givenOffParent(t, records, p.Repo()); given != nil {
		if given.start == t.Get("base_sha") {
			return given, nil
		}
		// Someone moved the branch along with its old parent's.
		err := moveBaseSHA(t, given.start)
		if err == nil {
			err = d.commitWrite("where its branch starts")
		}
		return given, err
	}
	base, pending := t.Base(), basesToFollow(t, records)
	if err := d.noteRestacked(p); err != nil {
		return nil, err
	}
	if len(pending) == 0 || !idx.baseHolds(t, base, t.Get("base_sha"), p.Repo()) {
		return nil, nil
	}
	return nil, d.record("starts on its base", func(add func(Payload) Record) error {
		add(&BaseFollowed{Given: pending[len(pending)-1].ID})
		return nil
	})
}

// leftOffBase is the wait of a task whose branch a call was to take to its base,
// and left off it. Another call would face the same, so crew starts none
// (waitsForSomeone).
func leftOffBase(t Task) wait {
	return wait{"someone to move the branch", fmt.Sprintf(
		"a call left the branch off %s, the task's base; move it there, or give the task another base with 'crew set %s base <branch>'", t.Base(), t.ID())}
}
