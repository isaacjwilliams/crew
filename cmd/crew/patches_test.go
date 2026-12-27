package main

import (
	"slices"
	"testing"
)

// A patch's ID follows the change through a rebase, and through changes to the lines
// around it, and is another once the change itself differs, if only in whitespace.
func TestAPatchIsKnownByWhatItChanges(t *testing.T) {
	g := gitRepo{t, stackRepo(t)}
	const lines = "one\n\ntwo\n\nthree\n"
	base := g.commit("Base", "list.txt", lines)
	fix := g.commit("Fix", "list.txt", "one\n\ntwo, fixed\n\nthree\n")
	id := func(commit string) string {
		t.Helper()
		patches, err := patchesOf(g.repo, "--no-walk", commit)
		if err != nil || len(patches) != 1 || patches[0].Commit != commit {
			t.Fatalf("the patches of %s are %+v, %v, want its own", commit, patches, err)
		}
		return patches[0].ID
	}
	g.git("checkout", "-q", "--detach", base)
	g.commit("Above", "list.txt", "zero\n"+"one, changed\n\ntwo\n\nthree\n")
	g.git("cherry-pick", fix)
	if moved := g.git("rev-parse", "HEAD"); id(moved) != id(fix) {
		t.Error("the change has another ID once it's rebased")
	}
	for what, text := range map[string]string{
		"another change":           "one\n\ntwo, mended\n\nthree\n",
		"one of whitespace beside": "one\n\ntwo,  fixed\n\nthree\n",
	} {
		g.git("checkout", "-q", "--detach", base)
		if other := g.commit("Fix", "list.txt", text); id(other) == id(fix) {
			t.Errorf("%s has the same ID", what)
		}
	}
}

// A branch's own patches leave out its base's commits, and a commit that changes nothing.
// A merge is known by its own SHA.
func TestOwnPatches(t *testing.T) {
	_, task, wt := unreviewedTask(t, "1")
	start := wt.git("rev-parse", "HEAD")
	fix := wt.commit("Fix", "a.go", "package a // fixed\n")
	wt.git("checkout", "-q", "--detach", "origin/main")
	wt.git("update-ref", "refs/remotes/origin/main", wt.commit("The base's", "other.go", "package a\n"))
	wt.git("checkout", "-q", testBranch)
	wt.git("merge", "-q", "--no-ff", "-m", "Merge main", "origin/main")
	merge := wt.git("rev-parse", "HEAD")
	wt.git("commit", "-q", "--allow-empty", "-m", "Nothing")
	patches, err := ownPatches(task, start+"..HEAD")
	if err != nil || len(patches) != 2 || patches[0].Commit != fix || patches[1] != (Patch{merge, merge}) {
		t.Errorf("the branch's own patches are %+v, %v, want those of %s and the merge %s", patches, err, fix, merge)
	}
}

func TestPatchesNotIn(t *testing.T) {
	once, again, other := Patch{"c1", "same"}, Patch{"c2", "same"}, Patch{"c3", "other"}
	rebased := Patch{"r1", "same"}
	for name, c := range map[string]struct {
		known, patches, want []Patch
	}{
		"a change known by another commit":                 {[]Patch{rebased}, []Patch{once, other}, []Patch{other}},
		"a change made twice and known once":               {[]Patch{once}, []Patch{once, again}, []Patch{again}},
		"a change made twice and known from the second":    {[]Patch{again}, []Patch{once, again}, []Patch{once}},
		"a change made twice by a commit two reviews read": {[]Patch{once, once}, []Patch{once, again}, []Patch{again}},
		"a change made twice and known from two commits":   {[]Patch{once, again}, []Patch{once, again}, nil},
		"nothing known": {nil, []Patch{once, other}, []Patch{once, other}},
	} {
		if got := patchesNotIn(c.known, c.patches); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", name, got, c.want)
		}
	}
}
