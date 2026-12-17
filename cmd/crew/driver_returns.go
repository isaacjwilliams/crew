package main

import (
	"encoding/json"
	"fmt"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A stepMove is a move the driver makes: its method in package worker, and the step it
// enters.
type stepMove struct {
	name string
	to   worker.Step
}

// returned is what crew takes from a call's return: the question it asks or,
// with none, the move its result leads to.
type returned struct {
	question string
	next     stepMove
	commits  []worker.Commit // every commit the result names
}

// A reading decodes a step's return.
type reading func(json.RawMessage) (returned, error)

// readingOf is how the driver reads what step's call returns, or nil for a
// step it can't run yet. Each step is added here with its own checks, the
// records its result becomes and its prompt. These four are enough to run a
// task through several steps, to a question of either kind.
func readingOf(step worker.Caller) reading {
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
// When it refuses the return, it still gives the commits it could read.
func readAs[R any](next func(R) stepMove) reading {
	return func(b json.RawMessage) (returned, error) {
		ret, err := worker.ParseReturn[R](b)
		got := returned{question: ret.Question, commits: ret.Commits()}
		if err == nil && ret.Result != nil {
			got.next = next(*ret.Result)
		}
		return got, err
	}
}

// check makes the checks every call's return has to pass: it holds what its
// step asks for, the worktree is clean, and origin has each commit it names. It
// gives every reason to refuse the return, and a check it can't make is one.
func (d driver) check(ret agent.Return, read reading) (returned, []string) {
	var got returned
	var refusals []string
	refuse := func(format string, a ...any) { refusals = append(refusals, fmt.Sprintf(format, a...)) }

	if ret.Err != nil {
		why := ret.Err.Error()
		if ret.Message != "" {
			why += ": " + ret.Message
		}
		refuse("%s", why)
	} else {
		var err error
		if got, err = read(ret.Result); err != nil {
			refuse("%v", err)
		}
	}

	wt := d.task.Worktree()
	if out, err := git(wt, "status", "--porcelain"); err != nil {
		refuse("crew couldn't check that the worktree is clean: %v", err)
	} else if out != "" {
		refuse("the worktree has uncommitted changes")
	}

	if len(got.commits) > 0 && !gitOK(wt, "fetch", "--quiet", "origin") {
		refuse("crew couldn't fetch origin to check the commits it names")
		return got, refusals
	}
	for _, commit := range got.commits {
		if !onOrigin(wt, string(commit)) {
			refuse("it names commit %s, which isn't on origin", commit)
		}
	}
	return got, refusals
}

// onOrigin: a branch of origin's holds commit, which is named in full. A name
// that isn't a full one is refused, since HEAD, say, is a commit to git too.
func onOrigin(repo, commit string) bool {
	if !fullSHA.MatchString(commit) {
		return false
	}
	branches, err := git(repo, "for-each-ref", "--contains", commit, "refs/remotes/origin")
	return err == nil && branches != ""
}
