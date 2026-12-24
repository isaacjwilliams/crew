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
		{name: "given it when the branch started elsewhere", given: []*BaseGiven{{From: parent, To: other, Start: r.start}}, base: other},
		{name: "found starting there", given: toOther, seenOn: 1, base: other},
		{name: "found starting on the base before", given: []*BaseGiven{given(parent, other), given(other, "main")}, seenOn: 1, base: "main", want: 2},
		{name: "its branch moved by someone", given: toOther, base: other, branch: moved},
	} {
		t.Run(c.name, func(t *testing.T) {
			idx, child := r.childMoved(PROpen, "main", c.base, r.start)
			r.git("update-ref", "refs/heads/agent/child", cmp.Or(c.branch, r.child))
			var records []Record
			add := func(p Payload) string {
				added := newRecord("test", records)
				added.Payload = p
				records = append(records, added)
				return added.ID
			}
			places := map[string]int{}
			for i, g := range c.given {
				id := add(g)
				places[id] = i + 1
				if c.seenOn == i+1 {
					add(&BaseFollowed{Given: id})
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

// A branch someone moved is off its base again when it starts on commits of its old
// parent's that neither it nor its base had before.
func TestMovedWithOldParent(t *testing.T) {
	const parent, other = "agent/parent", "agent/other"
	r := newParentAndChild(t)
	for _, c := range []struct {
		name     string
		base     string // the task's base now; other when empty
		status   Status // the old parent's; pr-open when empty
		parentAt string // origin's agent/parent
		otherAt  string // origin's agent/other; the same as main when empty
		onto     string // where the branch was moved
		baseSHA  string // the task's; where the branch started when it was given the base, when empty
		want     string
	}{
		{name: "onto its old parent's new tip", parentAt: r.squashed, onto: r.squashed, want: r.squashed},
		{name: "onto that tip, when the base has it", parentAt: r.squashed, otherAt: r.squashed, onto: r.squashed},
		{name: "onto that tip, when it started on work that had it", parentAt: r.squashed, onto: r.squashed, baseSHA: r.childOn(r.squashed)},
		{name: "onto that tip, with its old base back, whose task has merged", base: parent, status: Merged, parentAt: r.squashed, onto: r.squashed},
		{name: "keeping some of its old parent's commits", parentAt: r.parent, onto: r.parent + "~1", baseSHA: r.start},
	} {
		t.Run(c.name, func(t *testing.T) {
			idx, child := r.childMoved(cmp.Or(c.status, PROpen), "main", cmp.Or(c.base, other), cmp.Or(c.otherAt, r.start))
			r.git("update-ref", "refs/remotes/origin/agent/parent", c.parentAt)
			r.git("update-ref", "refs/heads/agent/child", r.childOn(c.onto))
			if err := child.Set("base_sha", cmp.Or(c.baseSHA, r.parent)); err != nil {
				t.Fatal(err)
			}
			given := newRecord("test", nil)
			given.Payload = &BaseGiven{From: parent, To: other, Start: r.parent}
			got := ""
			if again := idx.movedWithOldParent(child, []Record{given}, r.repo); again != nil {
				got = again.Start
			}
			if got != c.want {
				t.Errorf("it's given its base again from %q, want %q", got, c.want)
			}
		})
	}
}
