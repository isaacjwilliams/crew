package main

// Fingerprints of what commits change, by which crew knows a commit again once a rebase
// has given it another SHA, and which of a branch's changes a review has read.

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
)

// A Patch is a commit and the fingerprint of what it changes. The fingerprint is the same
// wherever a rebase puts the commit, and differs once the change itself does, whitespace
// included. A merge's is its own SHA, since a rebase drops it rather than moving it.
type Patch struct {
	Commit string `json:"commit"` // in full
	ID     string `json:"id"`     // as git patch-id gives it, or a merge's SHA
}

// patchesOf are the patches of the commits that git rev-list gives for revs in repo,
// oldest first, and never nil. A commit that changes nothing has none.
func patchesOf(repo string, revs ...string) ([]Patch, error) {
	commits, err := git(repo, append([]string{"rev-list", "--reverse", "--topo-order", "--parents"}, revs...)...)
	if err != nil {
		return nil, fmt.Errorf("crew couldn't list the commits of %s: %w", strings.Join(revs, " "), err)
	}
	// With no lines of context, a change nearby leaves the fingerprint as it was.
	// crew compares fingerprints saved before a git upgrade with ones made after it,
	// so it assumes a newer git gives a commit the same one.
	changes, err := gitReading([]byte(commits+"\n"), repo, "diff-tree", "--stdin", "--root", "-p", "-U0", "--full-index", "--no-renames")
	if err != nil {
		return nil, fmt.Errorf("crew couldn't read what the commits of %s change: %w", strings.Join(revs, " "), err)
	}
	fingerprints, err := gitReading(changes, repo, "patch-id", "--verbatim")
	if err != nil {
		return nil, fmt.Errorf("crew couldn't fingerprint what the commits of %s change: %w", strings.Join(revs, " "), err)
	}
	ids := map[string]string{} // by commit
	for line := range strings.Lines(string(fingerprints)) {
		id, commit, _ := strings.Cut(strings.TrimSpace(line), " ")
		ids[commit] = id
	}
	patches := []Patch{}
	for line := range strings.Lines(commits) {
		withParents := strings.Fields(line)
		commit := withParents[0]
		if len(withParents) > 2 {
			ids[commit] = commit
		}
		if id := ids[commit]; id != "" {
			patches = append(patches, Patch{commit, id})
		}
	}
	return patches, nil
}

// gitReading runs git in dir with input on its stdin, and gives its output as it is.
func gitReading(input []byte, dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Stdin = bytes.NewReader(input)
	return outputWithin(cmd, gitLimitOf(args))
}

// ownPatches is patchesOf for the commits of t's branch that it doesn't have from its base.
func ownPatches(t Task, revs ...string) ([]Patch, error) {
	revs = append(revs, "--not")
	return patchesOf(t.Worktree(), append(revs, commitsHere(t.Worktree(), basesOf(t))...)...)
}

// heldByBase says whether the task's branch has commit sha only from its base.
func heldByBase(t Task, checkout, sha string) bool {
	return slices.ContainsFunc(basesOf(t), func(base string) bool { return gitOK(checkout, "merge-base", "--is-ancestor", sha, base) })
}

// basesOf are the commits the task's own work comes after: its base, and each commit
// crew recorded it starting from: base_sha, and the earlier_base_shas a restack moved
// it from, which a rebased parent no longer has.
func basesOf(t Task) []string {
	return append([]string{"refs/remotes/origin/" + t.Base()}, strings.Fields(t.Get("base_sha")+" "+t.Get("earlier_base_shas"))...)
}

// hasCommit says whether the clone at repo has commit.
func hasCommit(repo, commit string) bool {
	return gitOK(repo, "cat-file", "-e", commit+"^{commit}")
}

// commitsHere are those of commits that the clone at repo has, from one git where it can.
func commitsHere(repo string, commits []string) []string {
	var names bytes.Buffer
	for _, commit := range commits {
		fmt.Fprintf(&names, "%s^{commit}\n", commit)
	}
	// It prints a line for each name, in order, and says "missing" in the line of one the clone lacks.
	types, err := gitReading(names.Bytes(), repo, "cat-file", "--batch-check=%(objecttype)")
	// A damaged commit fails this git before it gets to the rest, so then crew asks for each alone.
	if _, failed := errors.AsType[*exec.ExitError](err); failed {
		return slices.DeleteFunc(slices.Clone(commits), func(commit string) bool { return !hasCommit(repo, commit) })
	}
	var here []string
	for i, line := range strings.Split(strings.TrimSpace(string(types)), "\n") {
		if line == "commit" {
			here = append(here, commits[i])
		}
	}
	return here
}

// counterparts gives, for each commit of known that patches holds, the commit it is there:
// itself, or else one that makes the same change, as after a rebase. When several make it,
// they pair up in order, so known has to list every commit that made the change by then.
func counterparts(known, patches []Patch) map[string]string {
	same := map[string]string{}
	for _, k := range known {
		if slices.ContainsFunc(patches, func(p Patch) bool { return p.Commit == k.Commit }) {
			same[k.Commit] = k.Commit
		}
	}
	left := map[string][]string{} // by change, the commits of patches known doesn't hold
	for _, p := range patches {
		if same[p.Commit] == "" {
			left[p.ID] = append(left[p.ID], p.Commit)
		}
	}
	for _, k := range known {
		if commits := left[k.ID]; same[k.Commit] == "" && len(commits) > 0 {
			same[k.Commit], left[k.ID] = commits[0], commits[1:]
		}
	}
	return same
}

// patchesNotIn are those of patches that are no commit's counterpart in known, in order.
func patchesNotIn(known, patches []Patch) []Patch {
	held := map[string]bool{}
	for _, commit := range counterparts(known, patches) {
		held[commit] = true
	}
	var others []Patch
	for _, p := range patches {
		if !held[p.Commit] {
			others = append(others, p)
		}
	}
	return others
}

// patchesRead are what the finished reviews on record have read of the branch, for
// patchesNotIn to say which of its changes none has. A review whose record
// doesn't say what it read (AutomatedReview.Read) leaves that unknown, until a later one
// reads the whole change: unrecorded is the last such review's number, or 0.
func patchesRead(records []Record) (read []Patch, unrecorded int) {
	for _, r := range wholeReviews(records) {
		review := r.AutomatedReview()
		if review.noneReported() {
			continue
		}
		if review.readWholeChange() { // after a rebase, the earlier reads would count its changes twice
			read, unrecorded = nil, 0
		}
		if review.Read == nil {
			unrecorded = review.Number
		}
		read = slices.Concat(read, review.Read)
	}
	return read, unrecorded
}
