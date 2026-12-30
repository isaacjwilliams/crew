package main

// Once a call reaches a usage limit, its project's other calls would reach it
// too, so none starts for any of the project's tasks until it lifts. crew reads
// the limit from the record of the call's end, in whichever task that is. Unlike
// a pause, a limit stops nothing that already runs.

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"
)

// openLimits are the usage limits with no lift time that nobody has lifted.
func openLimits(records []Record) []Record {
	var open []Record
	for _, limit := range items(records, kindOpenLimit) {
		if limit.Open() {
			open = append(open, limit.Record)
		}
	}
	return open
}

// recordsIfLimited are the task's records when they tell of a usage limit, and
// nil when they don't. Few tasks ever reach one, so crew parses only the files
// that name it: a driver reads every task's with the ledger lock held. So a file
// crew can't parse holds the project's calls back only when it names a limit. One
// it can't open always does.
func recordsIfLimited(t Task) ([]Record, error) {
	named, err := t.namesUsageLimit()
	if err != nil || !named {
		return nil, err
	}
	return t.Records()
}

// namesUsageLimit is whether the task's records file has a usage limit's name in it.
func (t Task) namesUsageLimit() (bool, error) {
	read := func() (bool, error) {
		b, err := os.ReadFile(t.RecordsPath())
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return bytes.Contains(b, []byte(callUsageLimited)), err
	}
	if t.snapshot != nil {
		return t.snapshot.limited.of(t.RecordsPath(), read)
	}
	return read()
}

// usageLimits are the limits the project's tasks tell of: whether one with no
// lift time still stands, and when the last of the others lifts. unread names
// every records file crew can't read, which may hold a limit too.
func usageLimits(project string, tasks []Task) (untimed bool, lifts time.Time, unread error) {
	for _, t := range tasks {
		records, err := recordsIfLimited(t)
		unread = errors.Join(unread, err)
		untimed = untimed || len(openLimits(records)) > 0
		for _, r := range records {
			if end := r.CallEnded(); end != nil && end.Until.After(lifts) {
				lifts = end.Until
			}
		}
	}
	if unread != nil {
		unread = fmt.Errorf("crew can't tell whether a usage limit holds %s's calls back: %w", project, unread)
	}
	return untimed, lifts, unread
}

// heldByLimit fails with a wait while a usage limit holds the project's calls
// back, and otherwise when crew can't tell.
func (c *Crew) heldByLimit(project string) error {
	untimed, lifts, unread := usageLimits(project, c.tasks(project))
	switch {
	case unread != nil:
		return unread
	case untimed:
		return wait{"crew resume", fmt.Sprintf("%s is held for a usage limit with no lift time; 'crew resume %s' lets its calls start", project, scopeFlag(project))}
	case time.Now().Before(lifts):
		return wait{"the usage limit", fmt.Sprintf("%s is at a usage limit, which lifts at %s", project, lifts.Local().Format(logTime))}
	}
	return nil
}

// liftLimits lifts every usage limit with no lift time that holds p's calls
// back, and says whether there was one. It fails when it can't write a lift, or
// can't read a task's records, once it has lifted the others. The caller holds
// the ledger lock.
func (c *Crew) liftLimits(p *Project) (found bool, err error) {
	for _, t := range c.tasks(p.Name) {
		records, _ := recordsIfLimited(t) // heldByLimit, below, fails with what it can't read
		var lifts []Record
		for _, limit := range openLimits(records) {
			r := newRecord("crew resume", append(records, lifts...))
			r.Payload = &LimitLifted{Limit: limit.ID}
			lifts = append(lifts, r)
		}
		if len(lifts) > 0 {
			found = true
			err = errors.Join(err, t.AddRecords(lifts...))
		}
	}
	if found {
		c.commit("lift the usage limit of " + p.Name)
	}
	if found && err == nil {
		fmt.Printf("lifted %s's usage limit with no lift time\n", p.Name)
	}

	// Once those are lifted, only a limit with a lift time can still hold p.
	held := c.heldByLimit(p.Name)
	err = errors.Join(err, faultsIn(held))
	switch {
	case !found || err != nil:
		return found, err
	case held != nil:
		fmt.Println(held)
	default:
		fmt.Printf("%s's calls may start again\n", p.Name)
	}
	return found, nil
}
