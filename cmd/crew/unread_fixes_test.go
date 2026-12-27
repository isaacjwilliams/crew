package main

import (
	"slices"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A fixing step's commits are the branch's own: what a merge of the base brought in
// was its own PR's to have read.
func TestAFixingStepsCommitsLeaveOutTheBases(t *testing.T) {
	f, task, wt := unreviewedTask(t, "1")
	f.enter(t, task, worker.FixingEvidence{})
	start := wt.git("rev-parse", "HEAD")
	add(t, task, Record{Payload: &Stepped{Step: worker.FixingEvidence{}.Name(), Move: "SomeFailed", Head: start}})
	fix := wt.commit("Page by cursor", "a.go", "package fixed\n")
	wt.git("checkout", "-q", "--detach", "origin/main")
	bases := wt.commit("Someone else's", "other.go", "package a\n")
	wt.git("update-ref", "refs/remotes/origin/main", bases)
	wt.git("checkout", "-q", testBranch)
	wt.git("merge", "-q", "--no-ff", "-m", "Merge main", "origin/main")
	head := wt.git("rev-parse", "HEAD")

	got, err := driver{Crew: f.Crew, task: task}.committedIn(recordsAfter(t, task, 0), head)
	want := []SteppedCommit{{fix, "Page by cursor"}, {head, "Merge main"}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("the step's commits are %+v, %v, want %+v", got, err, want)
	}
}
