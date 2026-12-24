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
	"slices"
	"time"
)

// standingLimits are the usage limits with no lift time that nobody has lifted.
func standingLimits(records []Record) []Record {
	var standing []Record
	for _, limit := range items(records, kindOpenLimit) {
		if limit.Open() {
			standing = append(standing, limit.Record)
		}
	}
	return standing
}

// limitRecords are the task's records when they tell of a usage limit, and nil
// when they don't. Few tasks ever reach one, so crew parses only the files that
// name it: a driver reads every task's with the ledger lock held. So a file
// crew can't read holds the project's calls back only when it names a limit.
func limitRecords(t Task) ([]Record, error) {
	b, err := os.ReadFile(t.RecordsPath())
	if errors.Is(err, fs.ErrNotExist) || err == nil && !bytes.Contains(b, []byte(callUsageLimited)) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return t.Records()
}

// heldByLimit fails with a wait while a usage limit holds the project's calls
// back. It fails otherwise when it can't tell, naming every records file it
// can't read.
func (c *Crew) heldByLimit(project string) error {
	var unread error
	standing := false
	var lifts time.Time // when the last limit with a lift time lifts
	for _, t := range c.tasks(project) {
		records, err := limitRecords(t)
		unread = errors.Join(unread, err)
		standing = standing || len(standingLimits(records)) > 0
		for _, r := range records {
			if end := r.CallEnded(); end != nil && end.Until.After(lifts) {
				lifts = end.Until
			}
		}
	}
	switch {
	case unread != nil:
		return fmt.Errorf("crew can't tell whether a usage limit holds %s's calls back: %w", project, unread)
	case standing:
		return wait{"crew resume", fmt.Sprintf("%s is held for a usage limit with no lift time; 'crew resume %s' lets its calls start", project, scopeFlag(project))}
	case time.Now().Before(lifts):
		return wait{"the usage limit", fmt.Sprintf("%s is at a usage limit, which lifts at %s", project, lifts.Local().Format(logTime))}
	}
	return nil
}

// heldUntilResume is whether a usage limit with no lift time holds back the
// calls of the project whose tasks these are. It passes over a task whose
// records can't be read: a driver and crew resume say so (heldByLimit).
func heldUntilResume(tasks []Task) bool {
	return slices.ContainsFunc(tasks, func(t Task) bool {
		records, _ := limitRecords(t)
		return len(standingLimits(records)) > 0
	})
}

// liftLimits lifts every usage limit with no lift time that holds p's calls
// back, and says whether there was one. It fails, once it has lifted those it
// can, when it can't read or write a task's records. The caller holds the
// ledger lock.
func (c *Crew) liftLimits(p *Project) (lifted bool, err error) {
	for _, t := range c.tasks(p.Name) {
		records, _ := limitRecords(t) // heldByLimit, below, fails with what it can't read
		var lifts []Record
		for _, limit := range standingLimits(records) {
			r := newRecord("crew resume", append(records, lifts...))
			r.Payload = &LimitLifted{Limit: limit.ID}
			lifts = append(lifts, r)
		}
		if len(lifts) == 0 {
			continue
		}
		if unwritten := t.AddRecords(lifts...); unwritten != nil {
			err = errors.Join(err, unwritten)
			continue
		}
		lifted = true
	}
	if lifted {
		c.commit("lift the usage limit of " + p.Name)
		fmt.Printf("lifted %s's usage limit with no lift time\n", p.Name)
	}
	held := c.heldByLimit(p.Name)
	if unread := faultsIn(held); unread != nil || !lifted {
		return lifted, errors.Join(err, unread)
	}
	if held != nil {
		fmt.Println(held) // for another limit, with a lift time still to come
	} else {
		fmt.Printf("%s's calls may start again\n", p.Name)
	}
	return lifted, err
}
