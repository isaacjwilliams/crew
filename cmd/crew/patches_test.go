package main

import (
	"fmt"
	"slices"
	"strings"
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

// The commits a task's own work comes after can include one the clone lacks, as when a
// rebased parent's old commits were never fetched here. The others still count.
func TestOwnPatchesPastABaseTheCloneLacks(t *testing.T) {
	g := gitRepo{t, stackRepo(t)}
	g.git("checkout", "-q", "-b", testBranch)
	start := g.commit("The parent's", "parent.go", "package a\n")
	own := g.commit("Own", "a.go", "package a\n")
	task := stackTask(t, t.TempDir(), testTask, "base: gone", "base_sha: "+strings.Repeat("2", 40), "earlier_base_shas: "+start,
		"branch: "+testBranch, "worktree: "+g.repo)
	patches, err := ownPatches(task, "HEAD")
	if err != nil || len(patches) != 1 || patches[0].Commit != own {
		t.Errorf("the branch's own patches are %+v, %v, want that of %s", patches, err, own)
	}
}

// Whatever else is asked about, crew finds each commit the clone has, in the order asked.
func TestCommitsHere(t *testing.T) {
	g := gitRepo{t, stackRepo(t)}
	first, second := g.git("rev-parse", "HEAD"), g.commit("more")
	lacked, damaged := strings.Repeat("2", 40), corruptCommit(g)
	tree := g.git("rev-parse", "HEAD^{tree}")
	for name, c := range map[string]struct{ asked, here []string }{
		"none asked about":             {nil, nil},
		"both here":                    {[]string{second, first}, []string{second, first}},
		"by name":                      {[]string{"main"}, []string{"main"}},
		"one the clone lacks, first":   {[]string{lacked, first, second}, []string{first, second}},
		"one the clone lacks, between": {[]string{second, lacked, first}, []string{second, first}},
		"something else's SHA":         {[]string{tree, first}, []string{first}},
		"no SHA at all":                {[]string{"", first}, []string{first}},
		"a damaged one, first":         {[]string{damaged, second, first}, []string{second, first}},
		"a damaged one, last":          {[]string{first, lacked, damaged}, []string{first}},
		"none of them":                 {[]string{lacked, tree}, nil},
	} {
		if here := commitsHere(g.repo, c.asked); !slices.Equal(here, c.here) {
			t.Errorf("%s: of %q, the clone has %q, want %q", name, c.asked, here, c.here)
		}
	}
}

func TestPatchesNotIn(t *testing.T) {
	once, again, other := Patch{"c1", "same"}, Patch{"c2", "same"}, Patch{"c3", "other"}
	rebased, rebasedAgain := Patch{"r1", "same"}, Patch{"r2", "same"}
	for name, c := range map[string]struct {
		known, patches, want []Patch
	}{
		"a change known by another commit":                 {[]Patch{rebased}, []Patch{once, other}, []Patch{other}},
		"a change made twice and known once":               {[]Patch{once}, []Patch{once, again}, []Patch{again}},
		"a change made twice and known from the second":    {[]Patch{again}, []Patch{once, again}, []Patch{once}},
		"a change made twice by a commit two reviews read": {[]Patch{once, once}, []Patch{once, again}, []Patch{again}},
		"a change made twice and known from two commits":   {[]Patch{once, again}, []Patch{once, again}, nil},
		"a change made twice, once known, both rebased":    {[]Patch{once}, []Patch{rebased, rebasedAgain}, []Patch{rebasedAgain}},
		"a change made twice, both known, one rebased":     {[]Patch{once, again}, []Patch{once, rebasedAgain}, nil},
		"nothing known": {nil, []Patch{once, other}, []Patch{once, other}},
	} {
		if got := patchesNotIn(c.known, c.patches); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", name, got, c.want)
		}
	}
}

// A review adds what it read to what the earlier ones did, unless it read the whole
// change: then it alone counts.
func TestPatchesRead(t *testing.T) {
	const fork = "f"
	first, second := Patch{"c1", "first"}, Patch{"c2", "second"}
	review := func(n int, from string, read ...Patch) AutomatedReview {
		return AutomatedReview{Number: n, From: from, Fork: fork, Reviewers: []string{reviewerClaude}, Read: read}
	}
	unfinished := review(2, "c1", second)
	unfinished.Failed = unfinished.Reviewers
	for name, c := range map[string]struct {
		reviews    []AutomatedReview
		read       []Patch
		unrecorded int
	}{
		"two reviews, the second of what followed the first":       {[]AutomatedReview{review(1, fork, first), review(2, "c1", second)}, []Patch{first, second}, 0},
		"one no reviewer finished":                                 {[]AutomatedReview{review(1, fork, first), unfinished}, []Patch{first}, 0},
		"one of the whole change, after a rebase":                  {[]AutomatedReview{review(1, fork, first), review(2, fork, Patch{"r1", "first"})}, []Patch{{"r1", "first"}}, 0},
		"one with no reading on record, and what followed":         {[]AutomatedReview{review(1, fork), review(2, "c1", second)}, []Patch{second}, 1},
		"one with no reading on record, and then the whole change": {[]AutomatedReview{review(1, fork), review(2, fork, first, second)}, []Patch{first, second}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			var records []Record
			for _, r := range c.reviews {
				records = append(records, Record{ID: fmt.Sprint("r", r.Number), Payload: &r})
			}
			read, unrecorded := patchesRead(records)
			if !slices.Equal(read, c.read) || unrecorded != c.unrecorded {
				t.Errorf("read is %+v, and unrecorded %d; want %+v and %d", read, unrecorded, c.read, c.unrecorded)
			}
		})
	}
}
