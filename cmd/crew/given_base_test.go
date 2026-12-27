package main

import (
	"reflect"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// givenOther is the child of r given agent/other as its base, with the records of
// that and of what came after.
func (r parentAndChild) givenOther(parent Status, other string, since ...Payload) (Branches, Task, testRecords) {
	r.t.Helper()
	idx, child := r.childMoved(parent, "main", "agent/other", other)
	var records testRecords
	id := records.add(r.t, "2026-12-24 10:00", &BaseGiven{From: "agent/parent", To: "agent/other", Start: r.parent, Head: r.child})
	for _, p := range since {
		switch p := p.(type) {
		case *BaseCall:
			p.Given = id
		case *BaseFollowed:
			p.Given = id
		}
		records.add(r.t, "2026-12-24 10:00", p)
	}
	return idx, child, records
}

// A given base is still to be followed until it's on record that the branch has. A
// call sent there doesn't settle it, and nor does a base crew recorded and never set.
func TestAGivenBaseIsFollowedOnce(t *testing.T) {
	r := newParentAndChild(t)
	for _, c := range []struct {
		name  string
		since Payload
		want  bool
	}{
		{"a call was sent", &BaseCall{Onto: r.start}, true},
		{"its branch was found there", &BaseFollowed{}, false},
		{"crew was stopped as it gave it another", &BaseGiven{From: "agent/other", To: "main", Start: r.parent, Head: r.child}, true},
	} {
		idx, child, records := r.givenOther(PROpen, r.start, c.since)
		given := idx.givenBase(child, records, r.repo)
		if got := given != nil && given.latest().ID == records[0].ID; got != c.want {
			t.Errorf("%s: still to be followed = %v, want %v", c.name, got, c.want)
		}
	}
}

// The branch has moved since the task was given another base once it lost the commit
// it was at, or gained another base's. The task's own new commits don't move it.
func TestWhetherABranchMovedSinceItsBaseWasGiven(t *testing.T) {
	r := newParentAndChild(t)
	r.git("checkout", "-q", r.child)
	more := r.commit("more of the child's", "more", "more\n")
	r.git("checkout", "-q", r.parent)
	parentsNext := r.commit("parent's third", "parent3", "third\n")
	r.git("checkout", "-q", more)
	r.git("merge", "-q", "-m", "Merge the parent", parentsNext)
	merged := r.git("rev-parse", "HEAD")
	for _, c := range []struct {
		name, branch, parentAt string
		want                   bool
	}{
		{"still where it was", r.child, r.parent, false},
		{"with more of its own commits", more, r.parent, false},
		{"rebased", r.childOn(r.start), r.parent, true},
		{"with its old parent's new commits merged in", merged, parentsNext, true},
	} {
		idx, child, records := r.givenOther(PROpen, r.start)
		r.git("update-ref", "refs/heads/agent/child", c.branch)
		r.git("update-ref", "refs/remotes/origin/agent/parent", c.parentAt)
		if got := idx.givenBase(child, records, r.repo).moved; got != c.want {
			t.Errorf("%s: moved = %v, want %v", c.name, got, c.want)
		}
	}
}

// The branch has nothing to leave when it holds no commit of its old parent's that its
// base lacks. crew can't tell once someone has moved it.
func TestWhenABranchHasNothingToLeave(t *testing.T) {
	r := newParentAndChild(t)
	moved := r.childOn(r.start)
	for _, c := range []struct {
		name           string
		head, branch   string // the branch when its base was given, and now
		other          string // origin's agent/other
		merged, goBack bool   // the base's task has merged into main; the task got its first base back
		want           bool
	}{
		{name: "the base lacks its old parent's commits", head: r.child, branch: r.child, other: r.start},
		{name: "the base holds them", head: r.child, branch: r.child, other: r.parent, want: true},
		{name: "the base has merged, and main holds them", head: r.child, branch: r.child, other: r.start, merged: true, want: true},
		{name: "it has its first base back", head: r.child, branch: r.child, other: r.start, goBack: true, want: true},
		{name: "it was moved off them before", head: moved, branch: moved, other: r.start, want: true},
		{name: "it was moved since", head: r.child, branch: moved, other: r.parent},
	} {
		var since []Payload
		if c.goBack {
			since = append(since, &BaseGiven{From: "agent/other", To: "agent/parent", Start: r.parent, Head: c.head})
		}
		idx, child, records := r.givenOther(PROpen, c.other, since...)
		records[0].BaseGiven().Head = c.head
		r.git("update-ref", "refs/heads/agent/child", c.branch)
		if c.goBack {
			r.git("update-ref", "refs/remotes/origin/agent/parent", r.squashed) // rewritten meanwhile
			if err := child.Set("base", "agent/parent"); err != nil {
				t.Fatal(err)
			}
		}
		if c.merged {
			r.git("update-ref", "refs/remotes/origin/main", r.merged)
			other, _ := idx.parentWith(child, "agent/other")
			if err := other.Set("status", string(Merged)); err != nil {
				t.Fatal(err)
			}
		}
		if got := idx.nothingToLeave(child, idx.givenBase(child, records, r.repo), r.repo); got != c.want {
			t.Errorf("%s: nothingToLeave = %v, want %v", c.name, got, c.want)
		}
	}
}

// The base someone gave the task is why its branch has to move until the branch has been
// there. From then on, it's what became of the task whose branch that is.
func TestWhyABranchHasToMove(t *testing.T) {
	r := newParentAndChild(t)
	r.git("checkout", "-q", r.parent)
	other := r.commit("the other's, on the parent", "other", "other\n")
	next := r.commit("more of the other's", "other2", "other\n")
	r.git("checkout", "-q", r.start)
	apart := r.commit("the other's", "other", "other\n")
	const given, moved = "the task belongs on agent/other now", "002-other moved"
	prMoved := &Stepped{Step: worker.Retargeting{}.Name(), Move: moveBaseChanged}
	for _, c := range []struct {
		name          string
		since         []Payload
		branch, other string // the task's branch, and origin's agent/other
		merged        bool   // agent/other's task has merged
		want          string
	}{
		{name: "it still holds its old parent's commits", branch: r.child, other: apart, want: given},
		{name: "it had nothing to leave", since: []Payload{&BaseFollowed{}}, branch: r.child, other: other, want: given},
		{name: "it has moved there since", since: []Payload{&BaseFollowed{}}, branch: r.childOn(other), other: next, want: moved},
		{name: "it was there, so its PR alone moved", since: []Payload{&BaseFollowed{}, prMoved}, branch: r.child, other: other, want: moved},
		{name: "that base merged first", since: []Payload{&BaseFollowed{}}, branch: r.child, other: other, merged: true, want: "002-other merged"},
		{name: "it's on that base", since: []Payload{&BaseFollowed{}}, branch: r.child, other: r.parent},
	} {
		idx, child, records := r.givenOther(Merged, c.other, c.since...)
		r.git("update-ref", "refs/heads/agent/child", c.branch)
		if c.merged {
			task, _ := idx.parentWith(child, "agent/other")
			if err := task.Set("status", string(Merged)); err != nil {
				t.Fatal(err)
			}
		}
		if got := idx.whyMove(child, idx.givenBase(child, records, r.repo), records, r.repo); got != c.want {
			t.Errorf("%s: why it has to move = %q, want %q", c.name, got, c.want)
		}
	}
}

// A call is recorded with the commits it's to leave: the last ones the branch has of
// its other bases that the new one lacks.
func TestWhatACallIsToLeave(t *testing.T) {
	r := newParentAndChild(t)
	first := r.git("rev-parse", r.parent+"~1")
	for _, c := range []struct {
		name, onto, parentAt string
		start                string // where the branch started when the base was given
		want                 []string
	}{
		{"its old parent's", r.start, r.parent, r.parent, []string{r.parent}},
		{"where it started then and since, once its old parent was rewritten", r.start, r.squashed, first, []string{r.parent, first}},
		{"none, as the base holds them", r.parent, r.parent, r.parent, nil},
	} {
		idx, child, records := r.givenOther(PROpen, c.onto)
		records[0].BaseGiven().Start = c.start
		r.git("update-ref", "refs/remotes/origin/agent/parent", c.parentAt)
		got := idx.sentToACall(child, idx.givenBase(child, records, r.repo), c.onto, true, r.repo)
		if want := (&BaseCall{Given: records[0].ID, Onto: c.onto, Leaves: c.want, Stopped: true}); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the call is %+v, want %+v", c.name, got, want)
		}
	}
}

// A call has put the branch on its base when it starts on the commit the call was
// given, or on the base's latest, and has left the other bases' commits.
func TestWhereABranchStartsAfterACall(t *testing.T) {
	r := newParentAndChild(t)
	r.git("checkout", "-q", r.start)
	onto := r.commit("the other's", "other", "other\n")
	next := r.commit("more of the other's", "other2", "other\n")
	r.git("checkout", "-q", r.child)
	r.git("merge", "-q", "-m", "Merge the base", onto)
	baseMerged := r.git("rev-parse", "HEAD")
	r.git("checkout", "-q", next)
	r.git("merge", "-q", "-m", "Merge the parent", r.parent)
	withParent := r.git("rev-parse", "HEAD")
	for _, c := range []struct {
		name, branch string
		other        string // origin's agent/other now
		want         string
	}{
		{"left where it was", r.child, onto, ""},
		{"moved there", r.childOn(onto), onto, onto},
		{"moved there, and the base got commits since", r.childOn(onto), next, onto},
		{"moved to the base's newer commits", r.childOn(next), next, next},
		{"moved there, and the base dropped that commit since", r.childOn(onto), r.start, onto},
		{"moved somewhere else", r.childOn(r.start), onto, ""},
		{"merged with the base, its old parent's commits kept", baseMerged, onto, ""},
		{"moved onto a base that has taken in its old parent", r.childOn(withParent), withParent, withParent},
	} {
		idx, child, records := r.givenOther(PROpen, c.other, &BaseCall{Onto: onto, Leaves: []string{r.parent}})
		r.git("update-ref", "refs/heads/agent/child", c.branch)
		if got := idx.startAfterCall(child, idx.givenBase(child, records, r.repo), r.repo); got != c.want {
			t.Errorf("%s: the branch starts at %q, want %q", c.name, got, c.want)
		}
	}
}

// crew can try the move to a given base itself when nobody has moved the branch, the
// old parent merged, and the commit to rebase onto has its work, wherever origin's
// branch has gone since.
func TestWhenCrewCanRebase(t *testing.T) {
	r := newParentAndChild(t)
	r.git("update-ref", "refs/remotes/origin/agent/other", r.squashed)
	onto := func(commit string) rebase {
		return rebase{reason: "001-parent merged", newBase: "agent/other", onto: commit, baseSHA: r.parent}
	}
	for _, c := range []struct {
		name   string
		parent Status // none when the branch was built on no task's
		moved  bool
		rebase rebase
		want   bool
	}{
		{"its parent merged, and the base has the work", Merged, false, onto(r.squashed), true},
		{"its parent merged, and the commit lacks the work", Merged, false, onto(r.start), false},
		{"its parent merged, and someone moved the branch", Merged, true, onto(r.squashed), false},
		{"its parent is live", PROpen, false, onto(r.squashed), false},
		{"its parent was abandoned", Abandoned, false, onto(r.squashed), false},
		{"it had no parent", "", false, onto(r.start), true},
		{"crew restacks nothing onto the base", Merged, false, rebase{}, false},
	} {
		given := givenBase{moved: c.moved, stacked: c.parent != ""}
		if given.stacked {
			given.parent = stackTask(t, t.TempDir(), "001-parent", "status: "+string(c.parent), "branch: agent/parent")
		}
		if got := given.crewCanRebase(c.rebase, r.repo); got != c.want {
			t.Errorf("%s: crewCanRebase = %v, want %v", c.name, got, c.want)
		}
	}
}

// Once a call left the branch off a given base, the task waits for a person, unless
// crew can make the move itself and hasn't tried.
func TestWaitsForSomeone(t *testing.T) {
	r := newParentAndChild(t)
	sent, stopped := &BaseCall{Onto: r.squashed}, &BaseCall{Onto: r.squashed, Stopped: true}
	for _, c := range []struct {
		name   string
		calls  []Payload // the calls sent to take the branch there, oldest first
		parent Status
		want   bool
	}{
		{"no call yet", nil, PROpen, false},
		{"left off by a call", []Payload{sent}, PROpen, true},
		{"left off by a call, and crew can move it now", []Payload{sent}, Merged, false},
		{"left off by a call, and crew's own rebase stops", []Payload{sent, stopped}, Merged, true},
		{"left off by a call for crew's own rebase", []Payload{stopped}, Merged, true},
	} {
		idx, child, records := r.givenOther(c.parent, r.squashed, c.calls...)
		rebase := rebase{reason: "001-parent merged", onto: r.squashed, baseSHA: r.parent}
		if got := idx.givenBase(child, records, r.repo).waitsForSomeone(rebase, r.repo); got != c.want {
			t.Errorf("%s: waitsForSomeone = %v, want %v", c.name, got, c.want)
		}
	}
}
