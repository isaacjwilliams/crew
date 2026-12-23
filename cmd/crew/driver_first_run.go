package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// checkImplemented checks an implementing call's result against the branch
// here: it names the branch's head, it says which commit pins the change's
// behaviour or why none does, and a fix's test comes before the fix. Whether the
// tests it names pass or fail is the agent's to say.
func checkImplemented(d driver, _ []Record, r worker.Implemented) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	head, err := branchHead(d.task)
	if err != nil {
		refuse("crew couldn't read the branch's head: %w", err)
	} else if string(r.Head) != head {
		refuse("it gives %s as the branch's head, which is %s", r.Head, head)
	}

	own, err := ownCommits(d.task)
	if err != nil {
		return errors.Join(append(errs, fmt.Errorf("crew couldn't list the branch's own commits: %w", err))...)
	}
	before := func(a, b worker.Commit) bool {
		at := slices.Index(own, a)
		return at >= 0 && at < slices.Index(own, b)
	}
	change := r.Head
	switch {
	case r.Proven != nil:
		change = r.Proven.Fix
		if !before(r.Proven.Test, change) {
			refuse("its test commit, %s, isn't one of the branch's own commits before its fix commit, %s", r.Proven.Test, change)
		}
	case d.task.Kind() == KindFix:
		refuse("the task is a fix, and it doesn't name the commit whose test fails on the defect and the one that fixes it (proven)")
	}
	switch noPin := strings.TrimSpace(r.NoPin) != ""; {
	case r.Pinned != nil && noPin:
		refuse("it gives both a commit that pins behaviour (pinned) and why there's none (no_pin)")
	case r.Pinned == nil && !noPin:
		refuse("it gives neither a commit that pins behaviour (pinned) nor why there's none (no_pin)")
	case r.Pinned != nil:
		if !before(r.Pinned.Commit, change) {
			refuse("its pin commit, %s, isn't one of the branch's own commits before the change, %s", r.Pinned.Commit, change)
		}
		if strings.TrimSpace(r.Pinned.What) == "" {
			refuse("it doesn't say what its pin commit pins")
		}
	}
	return errors.Join(errs...)
}

// checkExhaled checks an exhale's counts: it takes no more findings than it
// raised, says what became of them, and takes some only if a call of the exhale
// made a commit.
func checkExhaled(d driver, records []Record, r worker.Exhaled) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if r.Taken > r.Raised {
		refuse("it says it took %s, but raised only %d", plural(r.Taken, "finding"), r.Raised)
	}
	if r.Raised > 0 && strings.TrimSpace(r.Kept) == "" {
		refuse("it says it raised %s, but not what it kept and what it reverted (kept)", plural(r.Raised, "finding"))
	}
	if r.Taken > 0 {
		committed, err := exhaleCommitted(d.task.Worktree(), records)
		if err != nil {
			refuse("crew couldn't check whether the exhale committed anything: %w", err)
		} else if !committed {
			refuse("it says it took %s, but the exhale committed nothing", plural(r.Taken, "finding"))
		}
	}
	return errors.Join(errs...)
}

// exhaleCommitted says whether a call of the exhale made a commit, the call
// that returned or one before it: one crew refused, or one that asked a
// question. It counts what each call added to the branch between its start and
// its end, so a rebase between two calls is never taken for the exhale's work.
func exhaleCommitted(wt string, records []Record) (bool, error) {
	entered := map[string]bool{}
	for _, r := range records {
		if s := r.Stepped(); s != nil && s.Step == (worker.Exhaling{}).Name() {
			entered[r.ID] = true
		}
	}
	for _, r := range records {
		called := r.Called()
		if called == nil || !entered[called.Step] {
			continue
		}
		end, ok := endOf(records, r.ID)
		if !ok || end.CallEnded().Head == "" {
			continue
		}
		added, err := git(wt, "rev-list", "--count", called.Head+".."+end.CallEnded().Head)
		if err != nil || added != "0" {
			return err == nil, err
		}
	}
	return false, nil
}

// ownCommits are the commits of t's branch that its base lacks, as origin had
// the base when crew last fetched, each after its parents.
func ownCommits(t Task) ([]worker.Commit, error) {
	out, err := git(t.Worktree(), "rev-list", "--reverse", "--topo-order", "refs/remotes/origin/"+t.Base()+"..refs/heads/"+t.Branch())
	if err != nil {
		return nil, err
	}
	var own []worker.Commit
	for sha := range strings.FieldsSeq(out) {
		own = append(own, worker.Commit(sha))
	}
	return own, nil
}
