package main

// What the driver does with the findings of a judging step, and with what the
// worker's session then did about each.

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// checkFindings checks a judging step's list of findings: each says something.
func checkFindings(findings []string) error {
	var errs []error
	for i, finding := range findings {
		if strings.TrimSpace(finding) == "" {
			errs = append(errs, fmt.Errorf("its finding %d is empty", i+1))
		}
	}
	return errors.Join(errs...)
}

// observersFindings are what the task's last observer found.
func observersFindings(records []Record) []string {
	observed, _ := lastResult[worker.Observed](records, worker.Observing{})
	return observed.Findings
}

// checkAddressed checks what a call says it did about the observer's findings:
// each is named once, taken in a commit a call of the step made or declined with
// a reason.
func checkAddressed(d driver, records []Record, r worker.Addressed) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	var named []int
	for _, taken := range r.Taken {
		named = append(named, taken.Finding)
		// driver.check looks for every commit a result names on the branch, and
		// refuses one that isn't there. This asks only who made one that is.
		if branchHas(d.task.Worktree(), d.task.Branch(), taken.Commit) == nil && !d.madeAtThisStep(records, taken.Commit) {
			refuse("it says it took finding %d in %s, which no call of this step made", taken.Finding, taken.Commit)
		}
	}
	for _, declined := range r.Declined {
		named = append(named, declined.Finding)
		if strings.TrimSpace(declined.Why) == "" {
			refuse("it declines finding %d without saying why", declined.Finding)
		}
	}
	return errors.Join(append(errs, checkNamedOnce(len(observersFindings(records)), named))...)
}

// checkNamedOnce checks that the findings a return names are those the call was
// given, 1 to count, each once.
func checkNamedOnce(count int, findings []int) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	named := map[int]bool{}
	for _, n := range findings {
		switch {
		case n < 1 || n > count:
			refuse("it names finding %d, but the findings are 1 to %d", n, count)
		case named[n]:
			refuse("it names finding %d more than once", n)
		}
		named[n] = true
	}
	var missing []int
	for n := 1; n <= count; n++ {
		if !named[n] {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		refuse("it leaves out findings %s of %d", numberList(missing), count)
	}
	return errors.Join(errs...)
}

// madeAtThisStep says whether a call made since the task came to its step made
// commit: the call that returned, or one before it that crew refused or that
// asked a question. A commit a call brought in from the base isn't its own.
func (d driver) madeAtThisStep(records []Record, commit worker.Commit) bool {
	wt := d.task.Worktree()
	if heldByBase(d.task, wt, string(commit)) {
		return false
	}
	entries := sinceItCame(records) // the task's moves into the step
	calls := callsOn(records, func(c *Called) bool {
		return slices.ContainsFunc(entries, func(r Record) bool { return r.ID == c.Step })
	})
	return slices.ContainsFunc(headsMoved(records, calls), func(m headMove) bool {
		return isAncestor(wt, string(commit), m.to) && !isAncestor(wt, string(commit), m.from)
	})
}

const prePRReviewHeading = "## Pre-PR review"

func init() { registerView(prePRReviewHeading, withDeclinedFindings) }

// withDeclinedFindings is the task file's lines with what became of the
// observer's findings under Pre-PR review, once the worker has dealt with them:
// how many there were and how many it took, then each one it declined, with its
// reason. It prints nothing when the records can't be read: crew show's other
// sections say so.
func withDeclinedFindings(t Task, ls []string) []string {
	records, _ := t.Records()
	addressed, ok := lastResult[worker.Addressed](records, worker.AddressingObserver{})
	if !ok {
		return ls
	}
	findings := observersFindings(records)
	lines := []string{fmt.Sprintf("The observer raised %d, and the worker took %d and declined %d.", len(findings), len(addressed.Taken), len(addressed.Declined))}
	for i, finding := range findings {
		for _, declined := range addressed.Declined {
			if declined.Finding == i+1 {
				lines = append(lines, "- "+indentRest(finding, "  "), "  Declined: "+indentRest(declined.Why, "  "))
			}
		}
	}
	return withRecorded(ls, prePRReviewHeading, lines, "")
}

// numbered lists items, numbered from 1, with an item's later lines indented
// under its first.
func numbered(items []string) string {
	lines := make([]string, len(items))
	for i, item := range items {
		number := fmt.Sprintf("%d. ", i+1)
		lines[i] = number + indentRest(item, strings.Repeat(" ", len(number)))
	}
	return strings.Join(lines, "\n")
}

// indentRest is text with each line after its first starting with indent, so it
// stays in the list item it's put in.
func indentRest(text, indent string) string {
	return strings.ReplaceAll(strings.TrimSpace(text), "\n", "\n"+indent)
}
