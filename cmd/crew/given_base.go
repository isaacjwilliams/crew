package main

// Taking a task's branch to a base someone gave the task (BaseGiven): whether the
// branch is there, and whether crew can move it itself or that takes a call.

import (
	"fmt"
	"slices"
)

// givenBase is the base someone gave a task last (the Item), while its branch isn't
// known to be on it.
type givenBase struct {
	Item
	given []Item // every base given since the branch was last known to be on its base, oldest first
	// parent is the task whose branch it was built on then, if it was stacked on one.
	parent  Task
	stacked bool
	// moved says someone has moved the branch since the first of those bases was given.
	// crew can't tell then where the task's own commits start.
	moved bool
}

// givenBase is the base t was given last, or nil when nobody gave it one since a
// driver found its branch on its base, or a rebase of crew's own put it there.
func (idx Branches) givenBase(t Task, records []Record, repo string) *givenBase {
	since, start := 0, t.Get("base_sha")
	for i, r := range records {
		followed, rebased := r.BaseFollowed(), r.Restack()
		if followed != nil && !followed.byCall() || rebased != nil && rebased.Onto == start {
			since = i + 1
		}
	}
	given := items(records[since:], kindBaseGiven)
	if len(given) == 0 || t.Base() == "" {
		return nil
	}
	g := &givenBase{Item: given[len(given)-1], given: given}
	first := g.first()
	g.parent, g.stacked = idx.parentWith(t, first.From)
	gained := func(commit string) bool { return !isAncestor(repo, commit, first.Head) }
	g.moved = !isAncestor(repo, first.Head, "refs/heads/"+t.Branch()) ||
		slices.ContainsFunc(idx.fromOtherBases(t, g, repo), gained)
	return g
}

func (g *givenBase) first() *BaseGiven { return g.given[0].BaseGiven() }

// fromOtherBases are the last commits t's branch has of each other base t has had
// since the first one in g. It skips a task stacked on t, whose branch holds t's own.
func (idx Branches) fromOtherBases(t Task, g *givenBase, repo string) []string {
	bases := []string{g.first().From}
	for _, i := range g.given {
		bases = append(bases, i.BaseGiven().To)
	}
	var commits []string
	for _, base := range bases {
		other, ok := idx.parentWith(t, base)
		if base == t.Base() || ok && idx.below(other, t) {
			continue
		}
		if commit := lastCommitOf(t, base, repo); commit != "" {
			commits = append(commits, commit)
		}
	}
	return commits
}

// nothingToLeave says whether t's branch, which nobody moved, can stay a clean
// restack away from its base: t has the base it was built on back, or its base holds
// the commit its own commits start at.
func (idx Branches) nothingToLeave(t Task, g *givenBase, repo string) bool {
	start := g.first().Start
	holds := func(base string) bool { return isAncestor(repo, start, "refs/remotes/origin/"+base) }
	return !g.moved && (g.first().From == t.Base() || !isAncestor(repo, start, "refs/heads/"+t.Branch()) ||
		holds(t.Base()) || holds(idx.effectiveBase(t)))
}

// startAfterCall is where t's own commits start once a call has put its branch on
// the base g. It's empty while no call has: the branch lacks the commit the call was
// to move it to, or still holds one the call was to leave.
func (idx Branches) startAfterCall(t Task, g *givenBase, repo string) string {
	calls := g.calls()
	if len(calls) == 0 {
		return ""
	}
	call, branch := calls[len(calls)-1], "refs/heads/"+t.Branch()
	start := lastCommitOf(t, idx.effectiveBase(t), repo)
	if !isAncestor(repo, call.Onto, start) {
		if isAncestor(repo, call.Onto, branch) {
			start = call.Onto // the base's branch has dropped it since
		} else if start != idx.restackTarget(t, repo) {
			return ""
		}
	}
	stillHeld := func(commit string) bool { return heldPast(t, commit, start, repo) }
	if slices.ContainsFunc(call.Leaves, stillHeld) {
		return ""
	}
	return start
}

// heldPast says whether t's branch holds commit, and start doesn't.
func heldPast(t Task, commit, start, repo string) bool {
	return isAncestor(repo, commit, "refs/heads/"+t.Branch()) && !isAncestor(repo, commit, start)
}

// sentToACall is the record that a call was sent to move t's branch to onto, the
// latest commit of the base g. stopped says crew's own rebase there stopped first.
func (idx Branches) sentToACall(t Task, g *givenBase, onto string, stopped bool, repo string) *BaseFollowed {
	sent := &BaseFollowed{Given: g.ID, Onto: onto, Stopped: stopped}
	others := append(idx.fromOtherBases(t, g, repo), t.Get("base_sha"))
	for _, i := range g.given {
		others = append(others, i.BaseGiven().Start)
	}
	for _, commit := range others {
		if heldPast(t, commit, onto, repo) && !slices.Contains(sent.Leaves, commit) {
			sent.Leaves = append(sent.Leaves, commit)
		}
	}
	return sent
}

// calls are the calls sent to move the branch to the base, oldest first.
func (g *givenBase) calls() []*BaseFollowed {
	var calls []*BaseFollowed
	for _, r := range g.Settled() {
		calls = append(calls, r.BaseFollowed()) // each is byCall: any other ends the base's turn (givenBase)
	}
	return calls
}

// takenBy says whether crew can try r, the rebase onto the base, itself: it loses no
// work of another task's. It's false when r is the zero rebase, as it is for a base
// that's no task's branch: crew restacks nothing onto one.
func (g *givenBase) takenBy(r rebase, repo string) bool {
	return r.reason != "" && !g.moved && (!g.stacked || g.parent.Status() == Merged && r.holdsParentsWork(repo))
}

// waitsForSomeone says whether only a person can take the branch to the base: a call
// left it off, and crew can't try r, the rebase there, or its try already stopped.
func (g *givenBase) waitsForSomeone(r rebase, repo string) bool {
	calls := g.calls()
	stopped := slices.ContainsFunc(calls, func(f *BaseFollowed) bool { return f.Stopped })
	return len(calls) > 0 && (stopped || !g.takenBy(r, repo))
}

// moveTo tells a call what it takes to move the branch to onto, the latest commit of
// base, the task's base now.
func (g *givenBase) moveTo(base, onto string) string {
	if g.moved {
		return fmt.Sprintf("the task's base is %s now: move the branch onto %s, keeping only the task's own commits. Someone has moved the branch since the task was given another base, so crew can't tell which commits those are", base, onto)
	}
	return fmt.Sprintf("the task's base is %s now, and the branch doesn't start there: move it onto %s, keeping only the task's own commits, which come after %s", base, onto, g.first().Start)
}

// baseToFollow is the base someone gave the task, while its branch isn't there yet,
// or nil. It notes where the branch starts, and puts it on record once it's on the
// base: from then on, whatever the new parent's branch drops, in a squash merge say,
// takes only a clean restack, and what becomes of the old parent's takes nothing.
//
// Choose the commit to rebase onto after it, never before: origin's branches can move
// in between. Call it with the ledger lock held.
func (d driver) baseToFollow(p *Project) (*givenBase, error) {
	t, idx, repo := d.task, d.branches(p.Name), p.Repo()
	records, err := t.Records()
	if err != nil {
		return nil, err
	}
	g := idx.givenBase(t, records, repo)
	if g == nil {
		return nil, d.noteRestacked(p, idx)
	}
	if idx.nothingToLeave(t, g, repo) {
		err = d.noteRestacked(p, idx)
	} else if start := idx.startAfterCall(t, g, repo); start != "" {
		err = d.recordOnBase(idx, start)
	} else {
		if start := g.first().Start; !g.moved && start != t.Get("base_sha") {
			if err = moveBaseSHA(t, start); err == nil {
				err = d.commitWrite("where its branch starts")
			}
		}
		return g, err
	}
	if err != nil {
		return nil, err
	}
	return nil, d.record("on its base", func(add func(Payload) Record) error {
		add(&BaseFollowed{Given: g.ID})
		return nil
	})
}

// offBaseGiven is offBase for the task given the base given, if any. When someone has
// moved the branch, crew may find no start to rebase from: the call it goes to finds
// out where that is.
func (d driver) offBaseGiven(p *Project, given *givenBase) (offBase, error) {
	off, err := d.offBase(p, d.task)
	if given != nil && given.moved {
		err = nil
	}
	return off, err
}

// leftOffBase is the wait of a task whose branch a call was to take to its base,
// and left off it. Another call would face the same, so crew starts none
// (waitsForSomeone).
func leftOffBase(t Task) wait {
	return wait{"someone to move the branch", fmt.Sprintf(
		"a call left the branch off %s, the task's base; move it there, or give the task another base with 'crew set %s base <branch>'", t.Base(), t.ID())}
}
