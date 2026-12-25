package main

// What the driver does with the findings of a judging step, the observer or the
// security review, and with what the worker's session then did about each.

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

// readSecurityReviewed reads the return of step's call. What the review found
// goes on record with the move, before anything is fixed. A clean review is the
// whole of the task's security review, so that's what it records.
func readSecurityReviewed(step worker.SecurityReviewing) reading {
	check := func(_ driver, _ []Record, r worker.SecurityReviewed) error { return checkFindings(r.Findings) }
	return readResult(check, func(got *returned, r worker.SecurityReviewed) {
		next := stepMove{"Nothing", step.Nothing(r)}
		var record Payload = &SecurityReview{Findings: "/security-review found nothing."}
		if len(r.Findings) > 0 {
			next, record = stepMove{"Found", step.Found(r)}, &SecurityFindings{Findings: r.Findings}
		}
		got.next = func(driver) (stepMove, error) { return next, nil }
		got.records = func(driver) ([]Payload, error) { return []Payload{record}, nil }
	})
}

// readSecurityAddressed reads the return of step's call. It records the task's
// security review: each finding, with what was done about it.
func readSecurityAddressed(step worker.AddressingSecurity) reading {
	return readResult(checkAddressed(securityFindings), func(got *returned, r worker.Addressed) {
		got.next = func(d driver) (stepMove, error) { return d.afterSecurity(step, r) }
		got.records = func(d driver) ([]Payload, error) {
			records, err := d.task.Records()
			return []Payload{&SecurityReview{Findings: findingsHandled(securityFindings(records), r)}}, err
		}
	})
}

// afterSecurity is the move out of step, whose call did r. A branch whose own
// work the step changed is owed a review, whether or not a finding was taken.
func (d driver) afterSecurity(step worker.AddressingSecurity, r worker.Addressed) (stepMove, error) {
	records, err := d.task.Records()
	if err != nil {
		return stepMove{}, err
	}
	same, err := d.workUnchangedSince(sinceItCame(records)[0].Stepped().Head)
	if err != nil {
		return stepMove{}, err
	}
	if len(r.Taken) == 0 && same {
		return stepMove{"AllDeclined", step.AllDeclined(r)}, nil
	}
	return stepMove{"Addressed", step.Addressed(r)}, nil
}

// observersFindings are what the task's last observer found.
func observersFindings(records []Record) []string {
	observed, _ := lastResult[worker.Observed](records, worker.Observing{})
	return observed.Findings
}

// securityFindings are what the task's last security review to find anything
// found, dealt with or not.
func securityFindings(records []Record) []string {
	found, ok := newest(records, func(r Record) bool { return r.SecurityFindings() != nil })
	if !ok {
		return nil
	}
	return found.SecurityFindings().Findings
}

// checkAddressed checks what a call says it did about the findings of its step:
// each is named once, taken in a commit a call of the step made or declined with
// a reason.
func checkAddressed(findings func([]Record) []string) func(driver, []Record, worker.Addressed) error {
	return func(d driver, records []Record, r worker.Addressed) error {
		var errs []error
		refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

		count := len(findings(records))
		named := map[int]bool{}
		name := func(n int) {
			switch {
			case n < 1 || n > count:
				refuse("it names finding %d, but the findings are 1 to %d", n, count)
			case named[n]:
				refuse("it names finding %d more than once", n)
			}
			named[n] = true
		}
		for _, taken := range r.Taken {
			name(taken.Finding)
			// driver.check gives the reason for a commit that isn't on the branch.
			if branchHas(d.task.Worktree(), d.task.Branch(), taken.Commit) == nil && !d.madeAtThisStep(records, taken.Commit) {
				refuse("it says it took finding %d in %s, which no call of this step made", taken.Finding, taken.Commit)
			}
		}
		for _, declined := range r.Declined {
			name(declined.Finding)
			if strings.TrimSpace(declined.Why) == "" {
				refuse("it declines finding %d without saying why", declined.Finding)
			}
		}
		var missing []int
		for n := range count {
			if !named[n+1] {
				missing = append(missing, n+1)
			}
		}
		if len(missing) > 0 {
			refuse("it leaves out findings %s of %d", numberList(missing), count)
		}
		return errors.Join(errs...)
	}
}

// madeAtThisStep says whether a call made since the task came to its step made
// commit: the call that returned, or one before it that crew refused or that
// asked a question.
func (d driver) madeAtThisStep(records []Record, commit worker.Commit) bool {
	wt := d.task.Worktree()
	holds := func(head string) bool { return gitOK(wt, "merge-base", "--is-ancestor", string(commit), head) }
	entries := sinceItCame(records)
	calls := callsOn(records, func(c *Called) bool {
		return slices.ContainsFunc(entries, func(r Record) bool { return r.ID == c.Step })
	})
	return !heldByBase(d.task, wt, string(commit)) && slices.ContainsFunc(headsMoved(records, calls), func(m headMove) bool {
		return holds(m.to) && !holds(m.from)
	})
}

// findingsHandled lists findings, each with what r says was done about it.
func findingsHandled(findings []string, r worker.Addressed) string {
	done := make([]string, len(findings))
	for _, taken := range r.Taken {
		done[taken.Finding-1] = "Fixed in " + string(taken.Commit)
	}
	for _, declined := range r.Declined {
		done[declined.Finding-1] = "Not fixed: " + strings.TrimSpace(declined.Why)
	}
	for i, finding := range findings {
		done[i] = strings.TrimSpace(finding) + "\n" + done[i]
	}
	return numbered(done)
}

// numbered lists items, numbered from 1, with an item's later lines indented
// under its first.
func numbered(items []string) string {
	lines := make([]string, len(items))
	for i, item := range items {
		number := fmt.Sprintf("%d. ", i+1)
		lines[i] = number + strings.ReplaceAll(strings.TrimSpace(item), "\n", "\n"+strings.Repeat(" ", len(number)))
	}
	return strings.Join(lines, "\n")
}
