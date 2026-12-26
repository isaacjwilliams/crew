package main

// Resolving and ResolvingRestack, the steps for a merge of the base, or a move of
// the branch onto it, that crew couldn't make itself. Their call does that, and crew
// checks where it left the branch. Until that holds, nothing the call did goes to
// origin (syncWithOrigin). Then the next step's base check pushes the branch and
// points the PR at its base.

import (
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// conflictTold tells a call how to bring the branch up to its base, with the
// commits to do it with.
func conflictTold(c worker.Conflict, branch string) string {
	if c.Merge {
		return fmt.Sprintf("Merge the base's newest commit into the branch: `git merge %s`. Never rebase, reset or amend: the branch has to keep every commit it had, up to %s. If that one is only on origin, bring it in first: `git merge --ff-only origin/%s`, or `git merge origin/%s` when the branch here has commits origin's lacks.", c.Onto, c.Was, branch, branch)
	}
	var cut string
	switch len(c.Leaves) {
	case 0:
		cut = "Find the task's own commits, from `git log` and the task file, and rebase only those."
	case 1: // givenBase.moveTo is what says crew can't tell
		cut = fmt.Sprintf("%s is the last commit in the branch that isn't the task's own. Unless crew says below that it can't tell which are, run `git rebase --onto %s %s`.", c.Leaves[0], c.Onto, c.Leaves[0])
	default:
		cut = fmt.Sprintf("None of these commits is the task's own, nor is any before them, so `git rebase --onto` has to leave them all behind: %s.", strings.Join(c.Leaves, ", "))
	}
	return fmt.Sprintf(`Move the task's own commits, and no others, onto %s, the base's newest commit.
   - The branch was at %s. If that commit is only on origin, bring it in first: `+"`git merge --ff-only origin/%s`"+`, or `+"`git rebase origin/%s`"+` when the branch here has commits origin's lacks.
   - %s
   - Don't rebase onto the base without `+"`--onto`"+`, or merge the base in: either can bring back commits that aren't the task's, a squash-merged parent's say.
   - A rebase drops what only a merge commit changed, how it resolved a conflict say. Put that back in a commit of its own.
   - `+"`git log --oneline %s..HEAD`"+` should then list the task's own commits and nothing else, with no merge among them.`, c.Onto, c.Was, branch, branch, cut, c.Onto)
}

// readResolved reads the return of a call that settled c, which takes the task to
// next's step. It never makes ResolvedAfterReview: JudgingResolution's call has no
// reading yet.
func readResolved[S worker.Step](c worker.Conflict, next func(worker.Resolved) S) reading {
	check := func(d driver, records []Record, r worker.Resolved) error { return checkResolved(d, records, c, r) }
	return readResult(check, func(got *returned, r worker.Resolved) {
		got.next = func(driver) (stepMove, []Payload, error) { return stepMove{moveResolved, next(r)}, nil, nil }
		got.work = func(d driver) error { return d.recordResolved(c) }
	})
}

// checkResolved checks that a call settled c: the branch holds the base's commit,
// with every commit it had after a merge, and with only the task's own commits past
// the base after a move. Its changes hold no conflict marker the call left.
func checkResolved(d driver, records []Record, c worker.Conflict, r worker.Resolved) error {
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	idx, wt, was := d.branches(p.Name), d.task.Worktree(), string(c.Was)
	errs := []error{namesHead(records, r.Head)}
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	base := idx.effectiveBase(d.task)
	start := idx.startFrom(d.task, string(c.Onto), p.Repo())
	if start == "" {
		refuse("the branch isn't on its base: it lacks %s, the commit of %s it has to hold", c.Onto, base)
		start = lastCommitOf(d.task, base, p.Repo()) // for what else is wrong with it
	}
	switch {
	case !held(wt, d.task.Branch(), was): // now or before a rebase
		refuse("the branch here never held %s, which origin's has: bring that in first", was)
	case c.Merge && !holds(wt, "HEAD", was):
		refuse("the branch lost commits it had: it has to keep each one up to %s", was)
	}
	if !c.Merge {
		errs = append(errs, onlyOwnCommits(wt, start, c))
	}
	return errors.Join(append(errs, noMarkersLeft(wt, start, was))...)
}

// recordResolved records where a move of the branch that a call made left the task's
// own commits, before the next fetch: the base may have been rebased or merged again
// during the call, and later nothing tells its commits from the task's.
func (d driver) recordResolved(c worker.Conflict) error {
	if c.Merge {
		return nil // a merge of the base moves no start
	}
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	defer d.unlock()
	if err := d.lock(); err != nil {
		return err
	}
	if given, err := d.settleGivenBase(p); given != nil || err != nil {
		return err // someone gave the task another base meanwhile, which the base check follows
	}
	idx, repo := d.branches(p.Name), p.Repo()
	switch start := idx.startFrom(d.task, string(c.Onto), repo); start {
	case "":
		return nil // someone has moved the branch since the call returned
	case lastCommitOf(d.task, idx.effectiveBase(d.task), repo):
		return d.recordOnBase(idx, start)
	default:
		// It's on the base as it was, so the next base check moves it on from there.
		return d.recordStart(start)
	}
}

// onlyOwnCommits checks that the branch checked out in the worktree wt holds only
// the task's own commits past start: no merge, and none of those c leaves behind that
// start lacks, nor a copy a rebase made of one.
func onlyOwnCommits(wt, start string, c worker.Conflict) error {
	merges, err := git(wt, "log", "--merges", "--format=%h (%s)", start+"..HEAD")
	if err != nil {
		return fmt.Errorf("crew couldn't read the branch's merges: %w", err)
	}
	if merges != "" {
		err = fmt.Errorf("the branch holds merges past its base, where only the task's own commits belong: %s", oneLine(merges))
	}
	if len(c.Leaves) == 0 {
		return err
	}
	notOwn, errNotOwn := commitLooks(wt, append(slices.Clone(c.Leaves), "--not", start)...)
	// What the branch merged in, its rebased parent's commits say, isn't the task's own.
	own, errOwn := commitLooks(wt, append([]string{"--first-parent", string(c.Was), "--not"}, c.Leaves...)...)
	onBranch, errOnBranch := commitLooks(wt, "--reverse", start+"..HEAD")
	source, errSource := copySources(wt, start, string(c.Was))
	if unread := errors.Join(errNotOwn, errOwn, errOnBranch, errSource); unread != nil {
		return errors.Join(err, fmt.Errorf("crew couldn't read whose commits the branch holds: %w", unread))
	}
	var kept []string
	for _, commit := range onBranch {
		looksLeft := slices.ContainsFunc(notOwn, func(left commitLook) bool { return left.look == commit.look })
		// One of the task's own can look like a parent's commit made in the same second.
		if looksLeft && !slices.Contains(own, commitLook{source[commit.id], commit.look}) {
			subject, _, _ := strings.Cut(commit.look, "\x00")
			kept = append(kept, subject)
		}
	}
	if len(kept) > 0 {
		err = errors.Join(err, fmt.Errorf("the branch holds commits past its base that aren't the task's own, or copies of them: %s", strings.Join(kept, "; ")))
	}
	return err
}

// commitLook is a commit and what a copy a rebase makes of it keeps: its subject, its
// author and the time it was written.
type commitLook struct{ id, look string }

// commitLooks are the commits git log lists for args, in the worktree wt.
func commitLooks(wt string, args ...string) ([]commitLook, error) {
	out, err := git(wt, append([]string{"log", "--format=%H %s%x00%an%x00%ae%x00%at"}, args...)...)
	var commits []commitLook
	for line := range strings.Lines(out) {
		id, look, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		commits = append(commits, commitLook{id, look})
	}
	return commits, err
}

// copySources says which commit each one on the branch past start is a copy of: of the
// commits up to was, the branch's tip before, the one git finds nearest by its change.
func copySources(wt, start, was string) (map[string]string, error) {
	// At 100, a commit is paired with the nearest one however much a conflict changed it.
	out, err := git(wt, "-c", "core.abbrev=no", "range-diff", "--no-color", "--no-patch", "--creation-factor=100", start, was, "HEAD")
	sources := map[string]string{}
	for line := range strings.Lines(out) {
		// "2:  <old commit> ! 1:  <new commit> <subject>", with dashes for one that has no pair.
		if f := strings.Fields(line); len(f) > 4 {
			sources[f[4]] = f[1]
		}
	}
	return sources, err
}

// noMarkersLeft checks the branch checked out in the worktree wt for conflict markers.
// One counts only when it's new both to the base, at start, and to the branch as it was
// before the call, at was: the task may have meant to add some, in a test's data say.
func noMarkersLeft(wt, start, was string) error {
	markersSince := func(commit string) ([]string, error) {
		// It exits 2 for whatever it finds, bad whitespace too.
		out, err := git(wt, "diff", "--check", "--no-color", "--no-renames", "--no-ext-diff", "--no-textconv", commit, "HEAD")
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 2 {
			err = nil
		}
		var markers []string
		for line := range strings.Lines(out) {
			if at, ok := strings.CutSuffix(strings.TrimSpace(line), ": leftover conflict marker"); ok {
				markers = append(markers, at)
			}
		}
		return markers, err
	}
	newToBase, err := markersSince(start)
	newToBranch, errToo := markersSince(was)
	if err := errors.Join(err, errToo); err != nil {
		return fmt.Errorf("crew couldn't look for conflict markers in the branch's changes: %w", err)
	}
	left := slices.DeleteFunc(newToBase, func(at string) bool { return !slices.Contains(newToBranch, at) })
	if len(left) > 0 {
		return fmt.Errorf("the branch's changes hold conflict markers: %s", strings.Join(left, ", "))
	}
	return nil
}
