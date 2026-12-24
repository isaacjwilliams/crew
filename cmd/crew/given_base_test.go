package main

import (
	"cmp"
	"testing"
)

// A task is still off its old parent, on the base it was given last, until its
// branch starts somewhere else, or was found starting on that base.
func TestGivenOffParent(t *testing.T) {
	const parent, other = "agent/parent", "agent/other"
	r := newParentAndChild(t)
	moved := r.childOn(r.start)
	given := func(from, to string) *BaseGiven { return &BaseGiven{From: from, To: to, Start: r.parent} }
	toOther := []*BaseGiven{given(parent, other)}
	for _, c := range []struct {
		name   string
		given  []*BaseGiven // the bases on record, oldest first
		seenOn int          // the place, from 1, of the one the branch was found starting on; 0 for none
		base   string       // the task's base now
		branch string       // the task's branch; still on the old parent's commits when empty
		want   int          // the place, from 1, of the base it's still to be taken to; 0 for none
	}{
		{name: "given another base", given: toOther, base: other, want: 1},
		{name: "given one after another", given: []*BaseGiven{given(parent, "main"), given("main", other)}, base: other, want: 2},
		{name: "given its old base back", given: []*BaseGiven{given(parent, other), given(other, parent)}, base: parent},
		{name: "its branch built on the default branch", given: []*BaseGiven{given("main", other)}, base: other},
		{name: "its base cleared", given: []*BaseGiven{given(parent, "")}},
		{name: "its base changed since by no crew command", given: toOther, base: "main"},
		{name: "a later base recorded and never written", given: []*BaseGiven{given(parent, other), given(other, "main")}, base: other, want: 1},
		{name: "a base given again, since it wasn't written", given: []*BaseGiven{given(parent, other), given(other, "main"), given(other, "main")}, base: "main", want: 3},
		{name: "its base changed by crew's own restack in between", given: []*BaseGiven{given(parent, other), {From: "main", To: other, Start: r.start}}, base: other, branch: moved},
		{name: "found starting there", given: toOther, seenOn: 1, base: other},
		{name: "found starting on the base before", given: []*BaseGiven{given(parent, other), given(other, "main")}, seenOn: 1, base: "main", want: 2},
		{name: "its branch moved by someone", given: toOther, base: other, branch: moved},
	} {
		t.Run(c.name, func(t *testing.T) {
			idx, child := r.childMoved(PROpen, "main", c.base, r.start)
			r.git("update-ref", "refs/heads/agent/child", cmp.Or(c.branch, r.child))
			var records testRecords
			places := map[string]int{}
			for i, g := range c.given {
				id := records.add(t, "2026-12-24 10:00", g)
				places[id] = i + 1
				if c.seenOn == i+1 {
					records.add(t, "2026-12-24 10:00", &BaseFollowed{Given: id})
				}
			}
			got := 0
			if i := idx.givenOffParent(child, records, r.repo); i != nil {
				got = places[i.ID]
			}
			if got != c.want {
				t.Errorf("the base it's still to be taken to is number %d on record, want %d", got, c.want)
			}
		})
	}
}

// A branch someone has moved is still off its base when it starts on newer commits
// of its old parent's, and that's where a move to the base has to cut.
func TestWhereAMovedBranchIsOffItsBase(t *testing.T) {
	const parent, other = "agent/parent", "agent/other"
	r := newParentAndChild(t)
	toOther := []*BaseGiven{{From: parent, To: other, Start: r.parent}}
	for _, c := range []struct {
		name       string
		given      []*BaseGiven // oldest first; toOther when empty
		sentFrom   string       // where the branch started when the first one was sent to a call, if it was
		parentBase string       // the old parent's; main when empty
		parentAt   string       // origin's agent/parent; where it was when empty
		otherAt    string       // origin's agent/other; the same as main when empty
		onto       string       // where the branch was moved
		want       string
	}{
		{name: "on its old parent's newer commits", given: []*BaseGiven{{From: parent, To: other, Start: r.start}}, onto: r.parent, want: r.parent},
		{name: "on its old parent's rebased commits", parentAt: r.squashed, onto: r.squashed, want: r.squashed},
		{name: "on commits its base has too", parentAt: r.squashed, otherAt: r.squashed, onto: r.squashed},
		{name: "on some of the commits it had", onto: r.parent + "~1"},
		{name: "on its old parent's, rebased again since a call got it", sentFrom: r.squashed, onto: r.squashed, want: r.squashed},
		{name: "on its old parent's, with its start noted on the base before",
			given:    []*BaseGiven{{From: parent, To: other, Start: r.parent}, {From: other, To: "main", Start: r.start}},
			parentAt: r.squashed, onto: r.squashed, want: r.squashed},
		{name: "on the base before, which was rebased since",
			given: []*BaseGiven{{From: parent, To: other, Start: r.parent}, {From: other, To: "main", Start: r.squashed}},
			onto:  r.squashed, want: r.squashed},
		{name: "with its old parent stacked on it now", parentBase: "agent/child", parentAt: r.childOn(r.squashed), onto: r.squashed},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.given == nil {
				c.given = toOther
			}
			base := c.given[len(c.given)-1].To
			idx, child := r.childMoved(PROpen, cmp.Or(c.parentBase, "main"), base, cmp.Or(c.otherAt, r.start))
			r.git("update-ref", "refs/remotes/origin/agent/parent", cmp.Or(c.parentAt, r.parent))
			r.git("update-ref", "refs/heads/agent/child", r.childOn(c.onto))
			var records testRecords
			for i, g := range c.given {
				id := records.add(t, "2026-12-24 10:00", g)
				if i == 0 && c.sentFrom != "" {
					records.add(t, "2026-12-24 10:00", &BaseFollowed{Given: id, ByCall: true, Start: c.sentFrom})
				}
			}
			got := ""
			if given := idx.givenOffParent(child, records, r.repo); given != nil {
				got = given.start
			}
			if got != c.want {
				t.Errorf("off its base from %q, want %q", got, c.want)
			}
		})
	}
}

// crew can try the move to a given base itself when the old parent merged and the
// commit to rebase onto has its work, wherever origin's branch has gone since.
func TestTakenBy(t *testing.T) {
	r := newParentAndChild(t)
	r.git("update-ref", "refs/remotes/origin/agent/other", r.squashed)
	onto := func(commit string) rebase {
		return rebase{reason: "001-parent merged", newBase: "agent/other", onto: commit, baseSHA: r.parent}
	}
	for _, c := range []struct {
		name   string
		parent Status
		rebase rebase
		want   bool
	}{
		{"its parent merged, and the base has the work", Merged, onto(r.squashed), true},
		{"its parent merged, and the commit lacks the work", Merged, onto(r.start), false},
		{"its parent is live", PROpen, onto(r.squashed), false},
		{"its parent was abandoned", Abandoned, onto(r.squashed), false},
		{"crew restacks nothing onto the base", Merged, rebase{}, false},
	} {
		given := givenBase{parent: stackTask(t, t.TempDir(), "001-parent", "status: "+string(c.parent), "branch: agent/parent")}
		if got := given.takenBy(c.rebase, r.repo); got != c.want {
			t.Errorf("%s: takenBy = %v, want %v", c.name, got, c.want)
		}
	}
}

// Once a call left the branch off a given base, the task waits for a person, unless
// crew can make the move itself and hasn't tried.
func TestWaitsForSomeone(t *testing.T) {
	r := newParentAndChild(t)
	const sent, stopped = "a call was sent", "a call was sent once crew's own rebase stopped"
	for _, c := range []struct {
		name   string
		called []string // the calls sent to take the branch there, oldest first
		parent Status
		want   bool
	}{
		{"no call yet", nil, PROpen, false},
		{"left off by a call", []string{sent}, PROpen, true},
		{"left off by a call, and crew can move it now", []string{sent}, Merged, false},
		{"left off by a call, and crew's own rebase stops", []string{sent, stopped}, Merged, true},
		{"left off by a call for crew's own rebase", []string{stopped}, Merged, true},
	} {
		var records testRecords
		id := records.add(t, "2026-12-24 10:00", &BaseGiven{From: "agent/parent", To: "agent/other", Start: r.parent})
		for _, call := range c.called {
			records.add(t, "2026-12-24 10:00", &BaseFollowed{Given: id, ByCall: true, Start: r.parent, Stopped: call == stopped})
		}
		given := givenBase{Item: items(records, kindBaseGiven)[0], parent: stackTask(t, t.TempDir(), "001-parent", "status: "+string(c.parent), "branch: agent/parent")}
		rebase := rebase{reason: "001-parent merged", onto: r.squashed, baseSHA: r.parent}
		if got := given.waitsForSomeone(rebase, r.repo); got != c.want {
			t.Errorf("%s: waitsForSomeone = %v, want %v", c.name, got, c.want)
		}
	}
}
