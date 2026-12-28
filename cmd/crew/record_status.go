package main

import (
	"fmt"
	"slices"
)

// StatusChanged, a status record, says a task's status changed to To.
// Task.SetStatus writes one, under the name of the command that made the change.
// A change made by a step has none: once a driver runs a task, its status history
// (StatusHistory) comes from its steps as well as from these. crew migrate made
// the records of a task older than them from its Log.
type StatusChanged struct {
	To Status `json:"to"`
	// Commit is the one GitHub merged the task's PR as, in full. Only a merge that crew
	// learned of from GitHub has one.
	Commit string `json:"commit,omitempty"`
}

func init() {
	registerPayload("status", &StatusChanged{})
	registerView(statusHistoryHeading, withStatusHistory)
}

func (r Record) StatusChanged() *StatusChanged { p, _ := r.Payload.(*StatusChanged); return p }

func (s *StatusChanged) check() error {
	if !slices.Contains(taskStatuses, s.To) {
		return fmt.Errorf("a status record needs a task's status, not %q", s.To)
	}
	if s.Commit != "" && s.To != Merged {
		return fmt.Errorf("a status record names a commit only for a merge, not for %q", s.To)
	}
	return nil
}

// mergedAs is the commit that t's PR was merged as, or empty when t isn't merged or
// its records name none.
func mergedAs(t Task) string {
	records, _ := t.Records()
	if latest, ok := newest(records, func(r Record) bool { return r.StatusChanged() != nil }); ok {
		return latest.StatusChanged().Commit // only a merge has one
	}
	return ""
}

// lastChange is the newest change in a task's status history (StatusHistory)
// to a status that picks, if there is one.
func lastChange(history []Record, picks func(Status) bool) (Record, bool) {
	return newest(history, func(r Record) bool { return picks(r.StatusChanged().To) })
}
