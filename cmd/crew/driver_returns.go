package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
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

// end says how a call ended, from its last return (nil when no turn ended) and
// crash (why its process didn't exit of its own accord, nil if it did), and
// what crew takes from its return: a return it refuses still gives the commits
// it names, for check. The first that holds:
//   - no turn ended: the call was cut short;
//   - the last turn ended at a usage limit or in the agent's error: that,
//     whatever the process did next;
//   - the process didn't exit of its own accord: cut short too, since a later
//     turn might have replaced the last return;
//   - otherwise crew takes the return, or refuses it.
//
// Where the agent gave no reason, the reason names the call's output.
func (read reading) end(last *agent.Return, crash error, output string) (CallEnded, returned) {
	ended := CallEnded{Exited: crash == nil}
	seeOutput := " (its output is in " + output + ")"
	if last == nil {
		why := "it exited before a turn ended"
		if crash != nil {
			why += ": " + crash.Error()
		}
		ended.Outcome, ended.Why = callCutShort, why+seeOutput
		return ended, returned{}
	}
	ended.Turns, ended.Usage = last.Turns, last.Usage
	limit, limited := errors.AsType[agent.UsageLimit](last.Err)
	switch {
	case limited:
		ended.Outcome, ended.Until = callUsageLimited, limit.Until
	case last.Err != nil && !errors.Is(last.Err, agent.ErrNoResult):
		// A fresh call never meets agent.ErrCannotResume, so it counts as the
		// agent's error like any other.
		ended.Outcome, ended.Why = callFailed, cmp.Or(last.Err.Error(), "the agent gave no reason"+seeOutput)
	case crash != nil:
		ended.Outcome, ended.Why = callCutShort, "it didn't exit of its own accord after a turn ended: "+crash.Error()+seeOutput
	default:
		got, err := read.take(*last)
		if err != nil {
			ended.Outcome, ended.Why = callRefused, err.Error()
			return ended, got
		}
		ended.Outcome, ended.Result = callReturned, last.Result
		return ended, got
	}
	return ended, returned{}
}

// take is what crew takes from a call's return, read as its step's. Its error
// says why crew refuses the return: in the agent's own words, when its turn
// ended with no result that meets the schema. A return it refuses may still
// name commits, and check checks those too.
func (read reading) take(ret agent.Return) (returned, error) {
	if ret.Err == nil {
		return read(ret.Result)
	}
	if ret.Message == "" {
		return returned{}, ret.Err
	}
	return returned{}, fmt.Errorf("%w: %s", ret.Err, ret.Message)
}

// check is how step's call ended once crew has checked that the work of a
// call that returned is safe on origin. A return that fails a check is
// refused, with every reason at once: take's first, if it refused it too. A
// call that didn't return ended as it did.
func (d driver) check(step worker.Caller, ended CallEnded, got returned) CallEnded {
	if ended.Outcome != callReturned && ended.Outcome != callRefused {
		return ended
	}
	wt := d.task.Worktree()
	err := clean(wt)
	// A spike's commits stay off origin, and its result names none.
	if _, spike := step.(worker.Trying); !spike {
		err = errors.Join(err, onOrigin(wt, got.commits))
	}
	if err == nil {
		return ended
	}
	if ended.Outcome == callRefused {
		err = errors.Join(errors.New(ended.Why), err)
	}
	ended.Outcome, ended.Why, ended.Result = callRefused, err.Error(), nil
	return ended
}

// clean checks that the worktree wt has no uncommitted changes.
func clean(wt string) error {
	out, err := uncommitted(wt)
	if err != nil {
		return fmt.Errorf("crew couldn't check that the worktree is clean: %w", err)
	}
	if out != "" {
		return errors.New("the worktree has uncommitted changes")
	}
	return nil
}

// onOrigin checks that origin has the worktree wt's commits, and each commit
// in named. Its error gives every reason a check fails, and a check it can't
// make is one.
func onOrigin(wt string, named []worker.Commit) error {
	full, errs := fullSHAs(named)
	if err := refreshOrigin(wt); err != nil {
		return errors.Join(append(errs, err)...)
	}
	errs = append(errs, pushed(wt))
	for _, commit := range full {
		errs = append(errs, originHas(wt, commit))
	}
	return errors.Join(errs...)
}

// fullSHAs are the commits in named given as a full SHA, and a reason for each
// one that isn't: HEAD, say, is a commit to git too, and which one it is
// depends on where git looks.
func fullSHAs(named []worker.Commit) ([]worker.Commit, []error) {
	var full []worker.Commit
	var errs []error
	for _, commit := range named {
		if fullSHA.MatchString(string(commit)) {
			full = append(full, commit)
		} else {
			errs = append(errs, fmt.Errorf("it names %q as a commit, which isn't a full SHA", commit))
		}
	}
	return full, errs
}

// originBranches is where crew keeps its own copy of origin's branches, for
// the checks below. It's crew's, not the clone's refs/remotes/origin, so a
// fetch there leaves the user's remote-tracking refs as their config has them.
const originBranches = "refs/crew/origin"

// refreshOrigin brings originBranches up to date with every branch on origin.
// --prune, so a branch deleted on origin no longer counts.
func refreshOrigin(wt string) error {
	out, err := gitCombined(wt, "fetch", "--quiet", "--prune", "origin", "+refs/heads/*:"+originBranches+"/*")
	if err == nil {
		return nil
	}
	said, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if said == "" {
		said = err.Error()
	}
	return fmt.Errorf("crew couldn't fetch origin to check that it has the work: %s", said)
}

// pushed checks that origin has every commit of the worktree wt.
func pushed(wt string) error {
	unpushed, err := git(wt, "rev-list", "HEAD", "--not", "--glob="+originBranches)
	if err != nil {
		return fmt.Errorf("crew couldn't check that origin has the worktree's commits: %w", err)
	}
	if n := len(strings.Fields(unpushed)); n > 0 {
		return fmt.Errorf("the worktree has %s that origin doesn't", plural(n, "commit"))
	}
	return nil
}

// originHas checks that one of origin's branches holds commit. Once origin is
// fetched, a commit git doesn't know isn't on origin either: rev-parse exits 1
// for it.
func originHas(wt string, commit worker.Commit) error {
	missing := fmt.Errorf("it names commit %s, which isn't on origin", commit)
	_, err := git(wt, "rev-parse", "--verify", "--quiet", string(commit)+"^{commit}")
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
		return missing
	}
	branches := ""
	if err == nil {
		branches, err = git(wt, "for-each-ref", "--contains", string(commit), originBranches)
	}
	if err != nil {
		return fmt.Errorf("crew couldn't check that origin has commit %s: %w", commit, err)
	}
	if branches == "" {
		return missing
	}
	return nil
}
