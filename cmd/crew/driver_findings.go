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
		got.next = func(driver) (stepMove, []Payload, error) {
			if len(r.Findings) > 0 {
				return stepMove{"Found", step.Found(r)}, []Payload{(*SecurityFindings)(&r)}, nil
			}
			return stepMove{"Nothing", step.Nothing(r)}, []Payload{&SecurityReview{Findings: "/security-review found nothing."}}, nil
		}
	})
}

// readSecurityAddressed reads the return of step's call. It records the task's
// security review: each finding, with what was done about it.
func readSecurityAddressed(step worker.AddressingSecurity) reading {
	check := func(d driver, records []Record, r worker.SecurityAddressed) error {
		return checkAddressed(d, records, securityFindingTexts(records), r.Addressed)
	}
	return readResult(check, func(got *returned, r worker.SecurityAddressed) {
		got.prBody = r.PRBody
		got.next = func(d driver) (stepMove, []Payload, error) {
			records, err := d.task.Records()
			if err != nil {
				return stepMove{}, nil, err
			}
			return d.afterSecurity(step, r, records), []Payload{&SecurityReview{Findings: findingsHandled(securityFindingTexts(records), r.Addressed)}}, nil
		}
	})
}

// afterSecurity is the move out of step, whose call did r. Once the branch's own
// work has changed at the step, it's owed a review, whether or not a finding was
// taken.
func (d driver) afterSecurity(step worker.AddressingSecurity, r worker.SecurityAddressed, records []Record) stepMove {
	if len(r.Taken) == 0 && !d.committedAtStep(records) {
		return stepMove{"AllDeclined", step.AllDeclined(r)}
	}
	return stepMove{"Addressed", step.Addressed(r)}
}

// observersFindings are what the task's last observer found.
func observersFindings(records []Record) []string {
	observed, _, _ := lastResult[worker.Observed](records, worker.Observing{})
	return observed.Findings
}

// securityFindingTexts are what the task's last security review to find something
// found, whether or not it's settled yet: the call that settles it answers these,
// even when someone records a security review of their own meanwhile.
func securityFindingTexts(records []Record) []string {
	if found, ok := lastSecurityFindings(records); ok {
		return found.SecurityFindings().Findings
	}
	return nil
}

// moveSecurityOwed goes back to the security review.
const moveSecurityOwed = "SecurityOwed"

// owesSecurity says whether the task has to go to its security review before it
// goes on. It does while a finding is still open. It does too when it's high risk
// with no review on record, as when it was raised since, but only until its PR is
// open: from then on, the hand-over asks for the missing review.
func (d driver) owesSecurity(records []Record) bool {
	if _, open := openSecurityFindings(records); open {
		return true
	}
	_, reviewed := securityReviewRecord(records)
	return !reviewed && d.task.Risk() == RiskHigh && d.task.PR() == ""
}

// checkAddressed checks what a call says it did about its step's findings: each
// is named once, taken in a commit a call of the step made or declined with a
// reason.
func checkAddressed(d driver, records []Record, findings []string, r worker.Addressed) error {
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
	return errors.Join(append(errs, checkNamedOnce(len(findings), named))...)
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
	addressed, before, ok := lastResult[worker.Addressed](records, worker.AddressingObserver{})
	if !ok {
		return ls
	}
	findings := observersFindings(before) // those it answered: the observer may have run again since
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

// findingsHandled lists findings, each with what r says was done about it.
func findingsHandled(findings []string, r worker.Addressed) string {
	done := map[int]string{} // by the finding's number
	for _, taken := range r.Taken {
		done[taken.Finding] = "Fixed in " + string(taken.Commit)
	}
	for _, declined := range r.Declined {
		done[declined.Finding] = "Not fixed: " + strings.TrimSpace(declined.Why)
	}
	handled := make([]string, len(findings))
	for i, finding := range findings {
		handled[i] = strings.TrimSpace(finding) + "\n" + done[i+1]
	}
	return numbered(handled)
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
