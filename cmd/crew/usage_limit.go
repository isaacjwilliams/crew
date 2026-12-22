package main

// A usage limit is the account's, so once a call reaches one, no call may start
// for any task of its project until it lifts. Until then crew reads the limit
// from the record of that call's end, wherever in the project that is. Unlike a
// pause, it stops nothing that already runs.

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"time"
)

// kindOpenLimit is a usage limit whose call_ended record gives no time it
// lifts. It holds the project's calls until the user lifts it: crew resume.
const kindOpenLimit = "a usage limit with no lift time"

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
// name it: a driver reads every task's with the ledger lock held, and the live
// view does so every few seconds.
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

// heldByLimit returns why a usage limit holds the project's calls back now
// (heldBack), or nil when none does. It fails when it can't read a task's
// limits.
func (c *Crew) heldByLimit(project string) error {
	var lifts time.Time
	for _, t := range c.tasks(project) {
		records, err := limitRecords(t)
		if err != nil {
			return fmt.Errorf("crew can't tell whether a usage limit holds %s's calls back: %w", project, err)
		}
		if len(standingLimits(records)) > 0 {
			return heldBack{fmt.Sprintf("%s is held for a usage limit with no lift time; '%s' lets its calls start", project, resumeCommand(project))}
		}
		for _, r := range records {
			if end := r.CallEnded(); end != nil && end.Until.After(lifts) {
				lifts = end.Until
			}
		}
	}
	if time.Now().Before(lifts) {
		return heldBack{fmt.Sprintf("%s is at a usage limit, which lifts at %s", project, lifts.Local().Format(logTime))}
	}
	return nil
}

// waitsForResume is whether a usage limit with no lift time holds the project's
// calls back. It passes over a task whose records can't be read: a driver that
// needs to know says so (heldByLimit).
func waitsForResume(tasks []Task) bool {
	return slices.ContainsFunc(tasks, func(t Task) bool {
		records, _ := limitRecords(t)
		return len(standingLimits(records)) > 0
	})
}

// liftLimits lets the calls of p start again after every usage limit with no
// lift time, and says whether there was one.
func (c *Crew) liftLimits(p *Project) (lifted bool, err error) {
	if err := c.lock(); err != nil {
		return false, err
	}
	defer c.unlock()
	for _, t := range c.tasks(p.Name) {
		records, _ := limitRecords(t) // see waitsForResume
		var lifts []Record
		for _, limit := range standingLimits(records) {
			r := newRecord("crew resume", append(records, lifts...))
			r.Payload = &LimitLifted{Limit: limit.ID}
			lifts = append(lifts, r)
		}
		if len(lifts) == 0 {
			continue
		}
		if err := t.AddRecords(lifts...); err != nil {
			return lifted, err
		}
		lifted = true
	}
	if lifted {
		c.commit("resume " + p.Name + " after a usage limit")
		fmt.Printf("%s's calls may start again after its usage limit\n", p.Name)
	}
	return lifted, nil
}

// resumeCommand is the command that lets a project's work go on.
func resumeCommand(project string) string { return "crew resume --project " + project }
