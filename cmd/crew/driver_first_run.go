package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// checkImplemented checks an implementing call's result against the branch
// here: it names the branch's head; it says which commit, before the change,
// pins behaviour, or why none does; and a fix's test comes before the fix.
// Whether the tests it names pass or fail is the agent's to say.
func checkImplemented(d driver, records []Record, r worker.Implemented) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	// The last record is this call's end. It has no head when crew couldn't read
	// it, and driver.check refuses the return for that.
	if head := records[len(records)-1].CallEnded().Head; head != "" && string(r.Head) != head {
		refuse("it gives %s as the branch's head, which is %s", r.Head, head)
	}

	holds := func(at string, commit worker.Commit) bool {
		return gitOK(d.task.Worktree(), "merge-base", "--is-ancestor", string(commit), at)
	}
	// ownBefore says whether commit is one of the branch's own, not its base's,
	// and at was built on it.
	ownBefore := func(commit, at worker.Commit) bool {
		return commit != at && holds(string(at), commit) && !holds("refs/remotes/origin/"+d.task.Base(), commit)
	}
	// change is the commit that changes behaviour: a fix's fix, or else the head,
	// since only the agent knows which of the others do.
	change := r.Head
	switch {
	case r.Proven != nil:
		change = r.Proven.Fix
		if !ownBefore(r.Proven.Test, change) {
			refuse("its test commit, %s, isn't one of the branch's own commits before its fix commit, %s", r.Proven.Test, change)
		}
	case d.task.Kind() == KindFix:
		refuse("the task is a fix, and it doesn't name the commit whose test fails on the defect and the one that fixes it (proven)")
	}
	noPin := strings.TrimSpace(r.NoPin) != ""
	switch {
	case r.Pinned != nil && noPin:
		refuse("it gives both a commit that pins behaviour (pinned) and why there's none (no_pin)")
	case r.Pinned == nil && !noPin:
		refuse("it gives neither a commit that pins behaviour (pinned) nor why there's none (no_pin)")
	case r.Pinned != nil:
		if !ownBefore(r.Pinned.Commit, change) {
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
// A call whose end has no head, since crew couldn't read it, counts for nothing.
func exhaleCommitted(wt string, records []Record) (bool, error) {
	calls := callsOfStep(records, worker.Exhaling{})
	for _, r := range records {
		if !calls[r.ID] {
			continue
		}
		end, ok := endOf(records, r.ID)
		if !ok || end.CallEnded().Head == "" {
			continue
		}
		added, err := git(wt, "rev-list", "--count", r.Called().Head+".."+end.CallEnded().Head)
		if err != nil {
			return false, err
		}
		if added != "0" {
			return true, nil
		}
	}
	return false, nil
}
