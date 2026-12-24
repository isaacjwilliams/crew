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
