package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A stepMove is a move the driver makes: its method in package worker, and the
// step it enters.
type stepMove struct {
	name string
	to   worker.Step
}

// returned is what crew takes from a call's return: the question it asks or,
// with none, the move its result leads to.
type returned struct {
	question string
	next     stepMove
	commits  []worker.Commit // every commit its result names
}

// A reading decodes a step's return, or says why it isn't one.
type reading func(json.RawMessage) (returned, error)

// readingOf is how the driver reads what step's call returns, or nil for a
// step it can't run yet. Each step is added here with its own checks, the
// records its result becomes and its prompt. The ones here are enough to run a
// task through several moves, to a question. ProposingSplit's own checks of its
// pieces are still to come, but its pieces name commits, which the checks every
// return has to pass (check) read.
func readingOf(step worker.Step) reading {
	switch s := step.(type) {
	case worker.ProposingSplit:
		return readAs(func(r worker.SplitPlan) stepMove { return stepMove{"Proposed", s.Proposed(r)} })
	case worker.Observing:
		return readAs(func(r worker.Observed) stepMove {
			if len(r.Findings) > 0 {
				return stepMove{"Found", s.Found(r)}
			}
			return stepMove{"Nothing", s.Nothing(r)}
		})
	case worker.AddressingObserver:
		return readAs(func(r worker.Addressed) stepMove { return stepMove{"Addressed", s.Addressed(r)} })
	case worker.SecurityReviewing:
		return readAs(func(r worker.SecurityReviewed) stepMove {
			if len(r.Findings) > 0 {
				return stepMove{"Found", s.Found(r)}
			}
			return stepMove{"Nothing", s.Nothing(r)}
		})
	}
	return nil
}

// readAs reads a return whose result is an R, and makes next's move from it.
// A return it refuses still gives the commits it names, so they're checked too.
func readAs[R any](next func(R) stepMove) reading {
	return func(b json.RawMessage) (returned, error) {
		ret, err := worker.ParseReturn[R](b)
		got := returned{question: strings.TrimSpace(ret.Question), commits: ret.Commits()}
		if err == nil && ret.Result != nil {
			got.next = next(*ret.Result)
		}
		return got, err
	}
}

// take is what crew takes from a call's return, read as its step's. Its error
// says why crew refuses the return: in the agent's own words, when its turn
// ended with no result that meets the schema.
func (read reading) take(ret agent.Return) (returned, error) {
	if ret.Err == nil {
		return read(ret.Result)
	}
	if ret.Message == "" {
		return returned{}, ret.Err
	}
	return returned{}, fmt.Errorf("%w: %s", ret.Err, ret.Message)
}

// check is what crew takes from the return of step's call, as read reads it,
// or every reason crew refuses it, all at once: take's, and that the call's
// work is safe on origin.
func (d driver) check(step worker.Caller, ret agent.Return, read reading) (returned, error) {
	got, err := read.take(ret)
	wt := d.task.Worktree()
	_, spike := step.(worker.Trying)
	return got, errors.Join(err, clean(wt), onOrigin(wt, spike, got.commits))
}

// clean checks that the worktree wt has no uncommitted changes.
func clean(wt string) error {
	out, err := git(wt, "status", "--porcelain")
	if err != nil {
		return fmt.Errorf("crew couldn't check that the worktree is clean: %w", err)
	}
	if out != "" {
		return errors.New("the worktree has uncommitted changes")
	}
	return nil
}

// onOrigin checks that origin has the commits of the worktree wt, and each
// commit in named, which must be given as a full SHA: HEAD, say, is a commit
// to git too, and which one it is depends on where git looks. A spike's own
// commits are the exception: its branch stays off origin. Its error gives every
// reason a check fails, and a check it can't make is one.
func onOrigin(wt string, spike bool, named []worker.Commit) error {
	var errs []error
	var full []worker.Commit
	for _, commit := range named {
		if fullSHA.MatchString(string(commit)) {
			full = append(full, commit)
		} else {
			errs = append(errs, fmt.Errorf("it names %q as a commit, which isn't a full SHA", commit))
		}
	}
	if spike && len(full) == 0 {
		return errors.Join(errs...) // nothing to look for on origin
	}

	// --prune, so a branch deleted on origin no longer counts.
	if out, err := gitCombined(wt, "fetch", "--quiet", "--prune", "origin"); err != nil {
		said, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		return errors.Join(append(errs, fmt.Errorf("crew couldn't fetch origin to check that it has the work: %s", cmp.Or(said, err.Error())))...)
	}
	if !spike {
		out, err := git(wt, "rev-list", "--count", "HEAD", "--not", "--remotes=origin")
		unpushed, notCount := strconv.Atoi(out)
		if err = cmp.Or(err, notCount); err != nil {
			errs = append(errs, fmt.Errorf("crew couldn't check that origin has the worktree's commits: %w", err))
		} else if unpushed > 0 {
			errs = append(errs, fmt.Errorf("the worktree has %s that origin doesn't", plural(unpushed, "commit")))
		}
	}
	for _, commit := range full {
		// After the fetch, a commit git doesn't know isn't on origin either.
		if branches, err := git(wt, "for-each-ref", "--contains", string(commit), "refs/remotes/origin"); err != nil || branches == "" {
			errs = append(errs, fmt.Errorf("it names commit %s, which isn't on origin", commit))
		}
	}
	return errors.Join(errs...)
}
